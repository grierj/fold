package app

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"fold/internal/accounts"
	"fold/internal/auditreq"
	"fold/internal/events"
	"fold/internal/notices"
	"fold/internal/policy"
	"fold/internal/write"
)

// Asking to open the sealed audit log (P17, R16, R17, R79): the ask page,
// and each request's page, where another admin decides, the asker
// withdraws, and the asker downloads the release. Every change is a POST
// behind a code given just now, but the asker withdrawing.

const auditPath = "/admin/audit"

const (
	auditMoved    = "That could not be done: the request has moved on since the page was opened. Here's where it stands now."
	auditUnopened = "The file could not be opened, because the site's secret key was changed since it was made, so it was deleted. Ask for the audit log again."
	auditLimit    = "Someone with access to the server itself could read or destroy the file. The sealed record shows whether it was changed; it can't make changing it impossible."
)

var auditChoices = map[string][][2]string{
	"purpose": {{policy.AuditSafeguarding, "A safeguarding concern"}, {policy.AuditLegal, "A legal request"}, {policy.AuditSecurity, "A security incident"}},
	"scope":   {{policy.AuditPerson, "Everything about one person"}, {policy.AuditDates, "A range of dates"}, {policy.AuditAll, "Everything"}},
}

type auditAskView struct {
	Refused  *Notice
	Code     *LinkButton
	Purposes []Choice
	Scopes   []Choice
	Person   Select
	From, To Field
	Errors   []FieldError
	Limit    string
}

func (a *App) getAudit(w http.ResponseWriter, r *http.Request) {
	a.showAudit(w, r, http.StatusOK, url.Values{}, nil)
}

// showAudit is the ask page: what asking does, then why they may not ask
// now, the code first, or the form.
func (a *App) showAudit(w http.ResponseWriter, r *http.Request, status int, form url.Values, errs map[string]string) {
	var facts auditreq.Asking
	var found []personRow
	f, ok := a.adminPage(w, r, func(q *sql.Tx, f *pageFacts) error {
		var err error
		if facts, err = auditreq.Facts(r.Context(), q, f.session.Person.ID, a.clock.Now()); err != nil {
			return err
		}
		found, err = findPeople(r.Context(), q, "", 2000)
		return err
	})
	if !ok {
		return
	}
	now := a.clock.Now()
	v := auditAskView{Limit: auditLimit, Person: Select{ID: "person", Name: "person", Label: "The person", Hint: "For everything about one person: what they did, and what was done about them.",
		Options: []Option{{Label: "Choose a person"}}, Error: errs["person"]},
		From: Field{ID: "from", Name: "from", Label: "First day", Hint: "For a range of dates.", Type: "date", Value: form.Get("from"), Error: errs["from"]},
		To:   Field{ID: "to", Name: "to", Label: "Last day", Type: "date", Value: form.Get("to"), Error: errs["to"]}}
	radios := func(name string) []Choice {
		var out []Choice
		for _, c := range auditChoices[name] {
			out = append(out, Choice{ID: name + "-" + c[0], Name: name, Type: "radio", Value: c[0], Label: c[1], Checked: form.Get(name) == c[0]})
		}
		out[0].Error = errs[name] // the error summary leads to the first
		return out
	}
	v.Purposes, v.Scopes = radios("purpose"), radios("scope")
	for _, p := range found {
		v.Person.Options = append(v.Person.Options, Option{Value: p.UID, Label: p.Name + " (" + p.Email + ")", Selected: form.Get("person") == p.UID})
	}
	v.Errors = errorSummary(Field{ID: v.Purposes[0].ID, Error: errs["purpose"]}, Field{ID: v.Scopes[0].ID, Error: errs["scope"]},
		Field{ID: "person", Error: errs["person"]}, v.From, v.To)
	switch policy.AuditRefusal(facts.AuditAsk, now) {
	case policy.AuditNoOffice:
		v.Refused = &Notice{Tone: "info", Title: "First, add the church office's email", Text: "Asking tells the church office at once, so it needs an address someone reads. Add it under Your church in Settings, then come back.",
			Links: []LinkButton{{Label: "Go to Settings", Href: "/admin/settings"}}}
	case policy.AuditBusy:
		v.Refused = &Notice{Tone: "info", Title: "A request is already under way", Text: "The church has one request at a time. You can ask once it has finished.",
			Links: []LinkButton{{Label: "See the request", Href: auditPath + "/" + facts.Current}}}
	case policy.AuditToday:
		v.Refused = &Notice{Tone: "info", Title: "You asked in the last day", Text: "Each administrator can ask once a day. You can ask again after " + stamp(facts.LastAsked.Add(policy.AuditAskEvery), viewerZone(f)) + "."}
	case policy.AuditAlone:
		v.Refused = &Notice{Tone: "info", Title: "First, the church needs someone else to tell", Text: "No other administrator has been one for 30 days or more, and nobody else leads an active group, so there's nobody else to tell. Make someone else an administrator from their page under People; you can ask once they've been one for 30 days, or once someone else leads an active group.",
			Links: []LinkButton{{Label: "Go to People", Href: "/admin/people"}}}
	default:
		if !policy.FreshCode(f.session.CodeAt, now) {
			v.Code = &LinkButton{Kind: "primary", Label: "Enter your code", Href: "/second-factor?next=" + url.QueryEscape(auditPath)}
		}
	}
	f.Data = v
	a.render(w, r, status, "admin_audit", "", f.page)
}

func (a *App) postAudit(w http.ResponseWriter, r *http.Request) {
	f, ok := a.adminPage(w, r, nil)
	if !ok || !a.needFreshCode(w, r, f, auditPath) {
		return
	}
	r.ParseForm()
	c := &auditreq.Ask{Purpose: r.PostForm.Get("purpose"), Scope: r.PostForm.Get("scope"), PersonUID: r.PostForm.Get("person"),
		FromDay: r.PostForm.Get("from"), ToDay: r.PostForm.Get("to")}
	errs := map[string]string{}
	if _, ok := policy.AuditPurposes[c.Purpose]; !ok {
		errs["purpose"] = "Choose why you're asking."
	}
	from, ferr := time.Parse(events.DayLayout, c.FromDay)
	to, terr := time.Parse(events.DayLayout, c.ToDay)
	switch c.Scope {
	case policy.AuditPerson:
		if c.PersonUID == "" {
			errs["person"] = "Choose the person."
		}
	case policy.AuditDates:
		if ferr != nil {
			errs["from"] = "Enter the first day."
		}
		if terr != nil || (ferr == nil && to.Before(from)) {
			errs["to"] = "Enter the last day, no earlier than the first."
		}
	case policy.AuditAll:
	default:
		errs["scope"] = "Choose what you're asking for."
	}
	if len(errs) > 0 {
		a.showAudit(w, r, http.StatusUnprocessableEntity, r.PostForm, errs)
		return
	}
	switch err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), c); {
	case errors.Is(err, auditreq.ErrChoice):
		a.showAudit(w, r, http.StatusUnprocessableEntity, r.PostForm, map[string]string{"person": "Choose the person."})
	case errors.Is(err, auditreq.ErrRefused):
		a.showAudit(w, r, http.StatusConflict, r.PostForm, nil) // the page says why
	default:
		a.auditDone(w, r, err, auditPath, func() { http.Redirect(w, r, auditPath+"/"+c.UID, http.StatusSeeOther) })
	}
}

// auditDone answers a step's outcome.
func (a *App) auditDone(w http.ResponseWriter, r *http.Request, err error, back string, done func()) {
	switch {
	case errors.Is(err, write.ErrStaleCode):
		a.askAgain(w, r, back)
	case errors.Is(err, write.ErrNotAllowed):
		a.showAuditRequest(w, r, http.StatusConflict, auditMoved)
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
	case err != nil:
		a.serverError(w, r, err)
	default:
		done()
	}
}

type auditRequestView struct {
	UID, Asked, Outcome, Waiting, Problem, Limit string
	Live, Refuse, Withdraw, Download             bool
	LiveVer                                      uint64
	Approve                                      *Dialog
	Code                                         *LinkButton
}

func (a *App) getAuditRequest(w http.ResponseWriter, r *http.Request) {
	a.showAuditRequest(w, r, http.StatusOK, "")
}

func (a *App) showAuditRequest(w http.ResponseWriter, r *http.Request, status int, problem string) {
	liveVer := a.live.Version("audit:" + r.PathValue("uid"))
	var req auditreq.Request
	var asked, outcome notices.Notice
	var mails policy.AuditMails
	found := false
	f, ok := a.adminPage(w, r, func(q *sql.Tx, f *pageFacts) error {
		var err error
		req, err = auditreq.ByUID(r.Context(), q, r.PathValue("uid"))
		if errors.Is(err, auditreq.ErrGone) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		if asked, err = notices.AuditWords(r.Context(), q, req.ID, notices.AuditAsked); err != nil {
			return err
		}
		// How it ended, or for one approved and released, the approval.
		kind := "audit." + req.State
		if req.State == policy.AuditReleased && !req.Lone {
			kind = notices.AuditApproved
		}
		if outcome, err = notices.AuditWords(r.Context(), q, req.ID, kind); err != nil {
			return err
		}
		mails, err = auditreq.Mails(r.Context(), q, req.ID)
		return err
	})
	if !ok {
		return
	}
	if !found {
		if r.Header.Get("HX-Request") == "true" {
			w.Header().Set("HX-Refresh", "true")
		}
		a.notFound(w, r)
		return
	}
	p, now, loc := f.session.Person.Policy(), a.clock.Now(), viewerZone(f)
	fresh, mine := policy.FreshCode(f.session.CodeAt, now), req.AskerID == f.session.Person.ID
	v := auditRequestView{UID: req.UID, Asked: asked.Text, Outcome: outcome.Text, Problem: problem, Limit: auditLimit,
		Live:     req.State == policy.AuditOpen || req.State == policy.AuditApproved || req.State == policy.AuditReleased,
		LiveVer:  liveVer,
		Withdraw: policy.CanWithdrawAudit(p, req.AuditRequest, now)}
	code := &LinkButton{Kind: "primary", Label: "Enter your code", Href: "/second-factor?next=" + url.QueryEscape(auditPath+"/"+req.UID)}
	switch {
	case policy.CanDecideAudit(p, req.AuditRequest, now) && !fresh, policy.CanDownloadAudit(p, req.AuditRequest, now) && !fresh:
		v.Code = code
	case policy.CanDecideAudit(p, req.AuditRequest, now):
		v.Refuse = true
		v.Approve = &Dialog{ID: "approve", OpenLabel: "Approve", OpenKind: "primary", Title: "Approve this request?",
			Text:        "The entries asked for are put together into one file for the person who asked, to download once within 24 hours. Every administrator and the church office are told.",
			CancelLabel: "Cancel", ConfirmLabel: "Approve", ConfirmKind: "primary", Action: auditPath + "/" + req.UID + "/approve", CSRF: a.csrfToken(r)}
	case policy.CanDownloadAudit(p, req.AuditRequest, now):
		v.Download = true
	}
	until := stamp(req.ReadyAt.Add(policy.AuditKept), loc)
	switch {
	case policy.AuditHeld(req.AuditRequest, mails):
		lapses := req.AskedAt
		if req.State == policy.AuditApproved {
			lapses = req.DecidedAt
		}
		v.Waiting = "An email telling of it could not be sent, so nothing will be released. It lapses on " + stamp(lapses.Add(policy.AuditLapse), loc) + "."
	case req.State == policy.AuditOpen && req.Lone:
		v.Waiting = "No other administrator has been one for 30 days or more to approve it, so every group leader is being emailed, with every administrator and the church office. The file is put together once those emails have gone."
	case req.State == policy.AuditOpen:
		v.Waiting = "Waiting for another administrator to approve or refuse it. If nobody does, it lapses on " + stamp(req.AskedAt.Add(policy.AuditLapse), loc) + "."
	case req.State == policy.AuditApproved:
		v.Waiting = "Putting the file together now."
	case req.State == policy.AuditReleased && mine:
		v.Waiting = "It's ready. Only you can download it, once, until " + until + ". Downloading deletes it from the server, and every administrator and the church office are told."
	case req.State == policy.AuditReleased:
		v.Waiting = "It's ready for the person who asked to download, once, until " + until + "."
	}
	f.Data = v
	block := ""
	if r.Header.Get("HX-Request") == "true" {
		block = "auditstate" // live fragment refresh when the request moves on
	}
	a.render(w, r, status, "admin_audit_request", block, f.page)
}

// postAuditStep approves, refuses or withdraws a request; withdrawing
// alone needs no code given just now.
func (a *App) postAuditStep(to string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		back := auditPath + "/" + r.PathValue("uid")
		f, ok := a.adminPage(w, r, nil)
		if !ok || (to != policy.AuditWithdrawn && !a.needFreshCode(w, r, f, back)) {
			return
		}
		err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), auditreq.Move{UID: r.PathValue("uid"), To: to})
		a.auditDone(w, r, err, back, func() { http.Redirect(w, r, back, http.StatusSeeOther) })
	}
}

func (a *App) postAuditDownload(w http.ResponseWriter, r *http.Request) {
	back := auditPath + "/" + r.PathValue("uid")
	f, ok := a.adminPage(w, r, nil)
	if !ok || !a.needFreshCode(w, r, f, back) {
		return
	}
	c := &auditreq.Download{Store: a.audits, UID: r.PathValue("uid")}
	as := write.Session(accounts.Hash(a.sessionToken(r)))
	err := a.exec.Run(r.Context(), as, c)
	if errors.Is(err, auditreq.ErrUnopened) {
		if err = a.exec.Run(r.Context(), as, auditreq.Unopened{Store: a.audits, UID: c.UID}); err == nil {
			a.showAuditRequest(w, r, http.StatusConflict, auditUnopened)
			return
		}
	}
	a.auditDone(w, r, err, back, func() {
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("Content-Disposition", `attachment; filename="`+auditreq.FileName+`"`)
		w.Header().Set("Content-Length", strconv.Itoa(len(c.File)))
		w.Write(c.File)
	})
}
