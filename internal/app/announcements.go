package app

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"fold/internal/accounts"
	"fold/internal/announce"
	"fold/internal/db"
	"fold/internal/events"
	"fold/internal/groups"
	"fold/internal/mail"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/write"
)

// Announcements (R54, R55, R61, R63): the composer with its preview and who
// it will reach, the author's and admins' list, the page each one has, and
// the lists on group, event and date pages.

// newsItem is one announcement in a page's list.
type newsItem struct{ UID, Subject, When string }

// newsBlock is a page's announcements and, for someone who may write to its
// people, the way to the composer.
type newsBlock struct {
	Items             []newsItem
	Write, WriteLabel string
}

// newsFor reads a page's news block: what the viewer may read, and whether
// they may write to the audience.
func (a *App) newsFor(ctx context.Context, q db.Querier, f pageFacts, aud announce.Audience, uid, label string) (newsBlock, error) {
	var b newsBlock
	var err error
	if b.Items, err = a.news(ctx, q, f, aud.GroupID, aud.EventID, aud.DateID); err != nil {
		return b, err
	}
	ok, err := a.mayWrite(ctx, q, f, aud)
	if ok {
		b.Write, b.WriteLabel = writeHref(aud.Kind, uid), label
	}
	return b, err
}

// news lists the announcements sent to a group's, an event's or a date's
// people that the viewer may read now (R55, R63).
func (a *App) news(ctx context.Context, q db.Querier, f pageFacts, groupID, eventID, dateID int64) ([]newsItem, error) {
	who := f.someone()
	if who == nil {
		return nil, nil
	}
	// Filtered before limiting (docs/HAZARDS.md section 2): another date's
	// announcements must not crowd out this viewer's.
	list, err := announce.Sent(ctx, q, groupID, eventID, dateID, 200)
	if err != nil {
		return nil, err
	}
	var out []newsItem
	for _, m := range list {
		if len(out) == 10 {
			break
		}
		ok, err := announce.Readable(ctx, q, m.Message, &who.Person, a.clock.Now())
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, newsItem{UID: m.UID, Subject: m.Subject, When: stamp(m.SentAt, viewerZone(f))})
		}
	}
	return out, nil
}

// mayWrite asks whether the signed-in person may write to an audience.
func (a *App) mayWrite(ctx context.Context, q db.Querier, f pageFacts, aud announce.Audience) (bool, error) {
	if f.session == nil {
		return false, nil
	}
	facts, err := announce.Facts(ctx, q, aud, f.session.Person.ID, a.clock.Now())
	if err != nil {
		return false, err
	}
	return policy.CanAnnounce(f.session.Person.Policy(), facts), nil
}

// writeHref is the composer for an audience.
func writeHref(kind, uid string) string {
	if kind == policy.AudienceChurch {
		return "/announcements/new?to=church"
	}
	return "/announcements/new?" + kind + "=" + uid
}

// composeFacts is what the composer reads: the audience, its name, where
// it came from, and what a preview shows.
type composeFacts struct {
	pageFacts
	audience announce.Audience
	name     string
	back     string
	from     url.Values // the audience's own fields, carried by the form
	message  announce.Message
	sentDay  int // announcements the author sent these people in the last day
	reach    []announce.Reached
	tooMany  bool // the composer's own limit, spent before the list is built
}

// loadCompose reads the composer's audience from a group, event or date uid
// (or the church), or from the announcement being edited, and asks policy;
// anyone who may not write to it gets the not-found page, and an author
// editing one that has gone goes to its page. With preview set it spends
// the composer's limit and counts R61's, and within both builds the list.
func (a *App) loadCompose(w http.ResponseWriter, r *http.Request, editing, preview bool, answers []string) (composeFacts, bool) {
	var c composeFacts
	allowed, gone := false, false
	vals := r.URL.Query()
	if r.Method == http.MethodPost {
		vals = r.PostForm
	}
	err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
		ctx := r.Context()
		var err error
		if c.pageFacts, err = a.load(ctx, r, q); err != nil || c.session == nil {
			return err
		}
		if editing {
			c.message, err = announce.ByUID(ctx, q, r.PathValue("uid"))
			if errors.Is(err, announce.ErrNotFound) || (err == nil && c.message.AuthorID != c.session.Person.ID) {
				return nil
			}
			if gone = err == nil && c.message.State != "scheduled"; gone {
				return nil
			}
			c.audience = c.message.Audience
		} else if c.audience, c.back, c.from, err = audienceOf(ctx, q, vals); errors.Is(err, announce.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if allowed, err = a.mayWrite(ctx, q, c.pageFacts, c.audience); err != nil || !allowed {
			return err
		}
		if c.name, err = announce.Name(ctx, q, c.audience, c.Church); err != nil {
			return err
		}
		if c.back == "" {
			c.back = "/announcements/" + c.message.UID
		}
		if c.audience.Kind == policy.AudienceEvent || c.audience.Kind == policy.AudienceDate {
			c.audience.Answers = answers
		}
		if !preview || !c.audience.ValidAnswers() {
			return nil
		}
		if c.tooMany = !a.limits.announce.Allow(c.session.Person.UID); c.tooMany {
			return nil
		}
		if c.sentDay, err = announce.SentToday(ctx, q, c.session.Person.ID, c.audience, true, a.clock.Now()); err != nil || !policy.WithinAnnounceLimit(c.session.Person.Policy(), c.sentDay) {
			return err
		}
		c.reach, err = announce.Reach(ctx, q, c.audience, a.clock.Now())
		return err
	})
	if err != nil {
		a.serverError(w, r, err)
		return c, false
	}
	switch {
	case c.session == nil:
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
	case gone:
		http.Redirect(w, r, "/announcements/"+c.message.UID, http.StatusSeeOther)
	case !allowed:
		a.notFound(w, r)
	default:
		return c, true
	}
	return c, false
}

// audienceOf is the audience a composer's address names, where it came
// from, and the fields that carry it.
func audienceOf(ctx context.Context, q db.Querier, vals url.Values) (announce.Audience, string, url.Values, error) {
	switch {
	case vals.Get("group") != "":
		g, err := groups.ByUID(ctx, q, vals.Get("group"))
		if errors.Is(err, groups.ErrNotFound) {
			err = announce.ErrNotFound
		}
		return announce.Audience{Kind: policy.AudienceGroup, GroupID: g.ID}, "/groups/" + g.UID, url.Values{"group": {g.UID}}, err
	case vals.Get("event") != "":
		e, err := events.ByUID(ctx, q, vals.Get("event"))
		if errors.Is(err, events.ErrNotFound) {
			err = announce.ErrNotFound
		}
		return announce.Audience{Kind: policy.AudienceEvent, EventID: e.ID}, "/events/" + e.UID, url.Values{"event": {e.UID}}, err
	case vals.Get("date") != "":
		d, e, err := events.DateByUID(ctx, q, vals.Get("date"))
		if errors.Is(err, events.ErrNotFound) {
			err = announce.ErrNotFound
		}
		return announce.Audience{Kind: policy.AudienceDate, EventID: e.ID, DateID: d.ID}, "/dates/" + d.UID, url.Values{"date": {d.UID}}, err
	case vals.Get("to") == "church":
		return announce.Audience{Kind: policy.AudienceChurch}, "/announcements", url.Values{"to": {"church"}}, nil
	}
	return announce.Audience{}, "", nil, announce.ErrNotFound
}

// composer is the composer's page: the form, and after Preview, the email
// as it will look and who it will reach.
type composer struct {
	Title, To, Action string
	Hidden            []Hidden
	Subject, Body     Field
	Answers           []Choice
	Day, Time         Field
	ZoneLine          string
	Errors            []FieldError
	Status, Problem   string
	Preview           *preview
	Editing           bool
	Back              string
}

type preview struct {
	Subject, From  string
	Body           []mail.Paragraph
	Reach          []announce.Reached
	More           int
	Count, OffLine string
}

// draft is what the composer's form holds.
type draft struct {
	subject, body, day, clock string
	answers                   []string
	version                   int64
}

func (a *App) composerView(r *http.Request, c composeFacts, d draft, errs map[string]string) composer {
	loc := churchZone(c.pageFacts)
	v := composer{Title: "Write to " + c.name, To: c.name, Action: "/announcements/new", Back: c.back, Editing: c.message.UID != "",
		ZoneLine: "Times are in " + events.ZoneCity(loc.String()) + " time.",
		Subject:  Field{ID: "subject", Name: "subject", Label: "Subject", Value: d.subject, MaxLength: announce.MaxSubject, Required: true, Error: errs["subject"]},
		Body: Field{ID: "body", Name: "body", Label: "Message", Value: d.body, MaxLength: announce.MaxBody, Required: true, Error: errs["body"],
			Hint: "Plain text. Blank lines start new paragraphs, and web addresses become links."},
		Day:  Field{ID: "day", Name: "day", Label: "Date", Type: "date", Value: d.day, Error: errs["day"]},
		Time: Field{ID: "time", Name: "time", Label: "Time", Type: "time", Value: d.clock, Error: errs["time"]},
	}
	if v.Editing {
		v.Title, v.Action = "Change your announcement", "/announcements/"+c.message.UID+"/edit"
		v.Hidden = append(v.Hidden, Hidden{Name: "version", Value: strconv.FormatInt(d.version, 10)})
	}
	for k, vs := range c.from {
		v.Hidden = append(v.Hidden, Hidden{Name: k, Value: vs[0]})
	}
	if c.audience.Kind == policy.AudienceEvent || c.audience.Kind == policy.AudienceDate {
		for _, x := range []struct{ value, label string }{{policy.AnswerGoing, "Going"}, {policy.AnswerMaybe, "Maybe"}, {policy.AnswerWaiting, "On the waitlist"}} {
			v.Answers = append(v.Answers, Choice{ID: "answer-" + x.value, Name: "answer", Type: "checkbox", Value: x.value, Label: x.label,
				Checked: slices.Contains(d.answers, x.value), Error: map[bool]string{true: errs["answer"]}[x.value == policy.AnswerGoing]})
		}
	}
	focusFirstError(&v.Subject, &v.Body, &v.Day, &v.Time)
	v.Errors = errorSummary(v.Subject, v.Body)
	if errs["answer"] != "" {
		v.Errors = append(v.Errors, FieldError{ID: "answer-going", Message: errs["answer"]})
	}
	v.Errors = append(v.Errors, errorSummary(v.Day, v.Time)...)
	return v
}

// readDraft reads and checks the form's words, before any list is built
// (docs/HAZARDS.md section 4).
func readDraft(r *http.Request) (draft, map[string]string) {
	d := draft{subject: strings.TrimSpace(r.PostFormValue("subject")), body: trimLines(r.PostFormValue("body")),
		day: strings.TrimSpace(r.PostFormValue("day")), clock: strings.TrimSpace(r.PostFormValue("time")), answers: r.PostForm["answer"]}
	d.version, _ = strconv.ParseInt(r.PostFormValue("version"), 10, 64)
	errs := map[string]string{}
	switch {
	case d.subject == "":
		errs["subject"] = "Write a subject."
	case !oneLine(d.subject, announce.MaxSubject):
		errs["subject"] = "Keep the subject to one line of 150 characters or fewer."
	}
	switch {
	case d.body == "":
		errs["body"] = "Write your message."
	case len(errs) == 0 && !announce.ValidText(d.subject, d.body):
		errs["body"] = "That message is too long. Keep it under 10,000 characters."
	}
	return d, errs
}

// sendAt reads the date and time to send at, in the church's zone, as an
// event's time is read (R34).
func sendAt(d draft, loc *time.Location, now time.Time, errs map[string]string) time.Time {
	day, err := time.Parse(events.DayLayout, d.day)
	if err != nil {
		errs["day"] = "Choose the date to send it."
		return time.Time{}
	}
	hm, err := time.Parse("15:04", d.clock)
	if err != nil {
		errs["time"] = "Choose the time to send it."
		return time.Time{}
	}
	at, _, _ := events.Resolve(day.Year(), day.Month(), day.Day(), hm.Hour(), hm.Minute(), loc)
	switch {
	case !at.After(now):
		errs["day"] = "Choose a time that's still to come."
	case at.After(now.Add(announce.Ahead)):
		errs["day"] = "Choose a time within a year."
	}
	return at
}

func (a *App) getCompose(w http.ResponseWriter, r *http.Request) {
	c, ok := a.loadCompose(w, r, false, false, nil)
	if !ok {
		return
	}
	c.Data = a.composerView(r, c, draft{answers: announce.DefaultAnswers}, nil)
	a.render(w, r, http.StatusOK, "compose", "", c.page)
}

func (a *App) getEditCompose(w http.ResponseWriter, r *http.Request) {
	c, ok := a.loadCompose(w, r, true, false, nil)
	if !ok {
		return
	}
	m := c.message
	at := m.SendAt.In(churchZone(c.pageFacts))
	c.Data = a.composerView(r, c, draft{subject: m.Subject, body: m.Body, answers: m.Answers, version: m.Version,
		day: at.Format(events.DayLayout), clock: at.Format("15:04")}, nil)
	a.render(w, r, http.StatusOK, "compose", "", c.page)
}

func (a *App) postCompose(w http.ResponseWriter, r *http.Request)     { a.compose(w, r, false) }
func (a *App) postEditCompose(w http.ResponseWriter, r *http.Request) { a.compose(w, r, true) }

// compose is the composer's buttons: Preview, Send a test to me, Send now,
// and Schedule it.
func (a *App) compose(w http.ResponseWriter, r *http.Request, editing bool) {
	r.ParseForm()
	action := r.PostFormValue("action")
	d, errs := readDraft(r)
	c, ok := a.loadCompose(w, r, editing, action == "preview" && len(errs) == 0, d.answers)
	if !ok {
		return
	}
	if !(announce.Audience{Kind: c.audience.Kind, Answers: d.answers}).ValidAnswers() {
		errs["answer"] = "Choose who to write to: Going, Maybe or the waitlist."
		d.answers = nil
	}
	now := a.clock.Now()
	loc := churchZone(c.pageFacts)
	var at time.Time // zero sends it now
	switch action {
	case "schedule":
		at = sendAt(d, loc, now, errs)
	}
	show := func(code int, v composer) {
		c.Data = v
		a.render(w, r, code, "compose", "", c.page)
	}
	if len(errs) > 0 {
		show(http.StatusUnprocessableEntity, a.composerView(r, c, d, errs))
		return
	}
	v := a.composerView(r, c, d, nil)
	if c.tooMany || (action != "preview" && !a.limits.announce.Allow(c.session.Person.UID)) {
		v.Problem = tooMany
		show(http.StatusUnprocessableEntity, v)
		return
	}
	limited := "You've sent five announcements to these people today, so you can send this one tomorrow, or schedule it for then."
	switch action {
	case "preview":
		if !policy.WithinAnnounceLimit(c.session.Person.Policy(), c.sentDay) {
			v.Problem = limited
			show(http.StatusOK, v)
			return
		}
		v.Preview = a.previewOf(c, d)
		show(http.StatusOK, v)
		return
	case "test":
		err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), announce.Test{Audience: c.audience, Subject: d.subject, Body: d.body})
		if !a.composeDone(w, r, err) {
			return
		}
		v.Status = "A test is on its way to " + c.session.Person.Email + "."
		show(http.StatusOK, v)
		return
	case "send", "schedule":
	default:
		show(http.StatusUnprocessableEntity, v)
		return
	}
	cmd := &announce.Save{UID: c.message.UID, Version: d.version, Audience: c.audience, Subject: d.subject, Body: d.body, SendAt: at}
	cmd.Audience.Answers = d.answers
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), cmd)
	switch {
	case errors.Is(err, announce.ErrLimit):
		v.Problem = limited
		show(http.StatusUnprocessableEntity, v)
		return
	case errors.Is(err, announce.ErrPast), errors.Is(err, announce.ErrDateOver):
		problem := map[bool]string{true: "Choose a time that's still to come.", false: "The date is over by then. Choose a time before it ends."}[errors.Is(err, announce.ErrPast)]
		show(http.StatusUnprocessableEntity, a.composerView(r, c, d, map[string]string{"day": problem}))
		return
	case errors.Is(err, write.ErrConflict):
		v.Problem = "This announcement changed in another window while you were editing, so your change could not be saved. Open it again to see it as it is now."
		show(http.StatusConflict, v)
		return
	case !a.composeDone(w, r, err):
		return
	}
	http.Redirect(w, r, "/announcements/"+cmd.NewUID+"?done="+action, http.StatusSeeOther)
}

// composeDone answers a command that failed, or reports it succeeded. A
// refusal reads as missing: the author's right went in between.
func (a *App) composeDone(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
	case errors.Is(err, write.ErrNotAllowed):
		a.notFound(w, r)
	case err != nil:
		a.serverError(w, r, err)
	default:
		return true
	}
	return false
}

// previewOf is the email as its people will see it, and who it will reach:
// everyone by name, and a count of those who won't get it, the reason only
// to an admin.
func (a *App) previewOf(c composeFacts, d draft) *preview {
	p := &preview{Subject: d.subject, From: c.session.Person.Name + " via " + c.Church, Body: mail.Paragraphs(d.body), Reach: c.reach,
		Count: "Nobody, right now."}
	if len(c.reach) > 0 {
		p.Count = plural(len(c.reach), "person.", "people.")
	}
	why := map[policy.NoMail]int{}
	off := 0
	for _, x := range c.reach {
		if !x.Gets {
			why[x.Why]++
			off++
		}
	}
	if off > 0 {
		p.OffLine = plural(off, "of them won't get this email.", "of them won't get this email.")
		if policy.IsAdmin(c.session.Person.Policy()) {
			p.OffLine = offReasons(off, why)
		}
	}
	if len(p.Reach) > 100 {
		p.More, p.Reach = len(p.Reach)-100, p.Reach[:100]
	}
	return p
}

// offReasons says to an admin why people won't get an announcement: one
// reason for them all, or each with its count.
func offReasons(off int, why map[policy.NoMail]int) string {
	line := plural(off, "of them won't get this email", "of them won't get this email")
	var parts []string
	for _, r := range []struct {
		why            policy.NoMail
		all, one, many string
	}{
		{policy.SwitchedOff, "They turned off messages from leaders.", "turned off messages from leaders", "turned off messages from leaders"},
		{policy.Bouncing, "Their email bounces.", "has an address that bounces", "have addresses that bounce"},
		{policy.Complained, "They marked our email as spam.", "marked our email as spam", "marked our email as spam"},
		{policy.BroadcastStopped, "They unsubscribed from announcements and reminders through their email app.",
			"unsubscribed from announcements and reminders through their email app", "unsubscribed from announcements and reminders through their email app"},
		{policy.BroadcastBlocked, "They're blocked from announcements and reminders in Postmark.",
			"is blocked from announcements and reminders in Postmark", "are blocked from announcements and reminders in Postmark"},
	} {
		switch n := why[r.why]; {
		case n == off:
			return line + ". " + r.all
		case n > 0:
			parts = append(parts, plural(n, r.one, r.many))
		}
	}
	last := len(parts) - 1
	return line + ": " + strings.Join(parts[:last], ", ") + " and " + parts[last] + "."
}

// announcementPage is one announcement: its words to anyone who may read
// it, and to its author and admins, what became of it.
type announcementPage struct {
	Subject, From, To, When string
	Body                    []mail.Paragraph
	Status, Problem         string
	Manage                  bool
	State, Outcome          string
	CanEdit, CanCancel      bool
	CanRetry                bool
	UID                     string
	Cancel                  Dialog
}

var announceStatuses = map[string]string{
	"send": "Your announcement is going out now.", "schedule": "Your announcement is scheduled.",
	"cancelled": "That announcement is cancelled; it won't be sent.", "retried": "Trying again for the people it failed for.",
}

func (a *App) getAnnouncement(w http.ResponseWriter, r *http.Request) {
	var f pageFacts
	var m announce.Message
	var readable bool
	var author, to string
	var counts announce.Counts
	err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
		ctx := r.Context()
		var err error
		if f, err = a.load(ctx, r, q); err != nil {
			return err
		}
		if m, err = announce.ByUID(ctx, q, r.PathValue("uid")); errors.Is(err, announce.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if who := f.someone(); who != nil {
			if readable, err = announce.Readable(ctx, q, m, &who.Person, a.clock.Now()); err != nil || !readable {
				return err
			}
		}
		if !readable {
			return nil
		}
		if err := q.QueryRowContext(ctx, `SELECT `+people.ShownSQL("name")+` FROM people WHERE id = ?`, m.AuthorID).Scan(&author); err != nil {
			return err
		}
		if to, err = announce.Name(ctx, q, m.Audience, f.Church); err != nil {
			return err
		}
		counts, err = announce.CountsOf(ctx, q, m.ID)
		return err
	})
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if !readable {
		a.notFound(w, r)
		return
	}
	loc := viewerZone(f)
	mine := f.session != nil && f.session.Person.ID == m.AuthorID
	manage := mine || (f.session != nil && policy.IsAdmin(f.session.Person.Policy()))
	v := announcementPage{Subject: m.Subject, From: author, To: to, Body: mail.Paragraphs(m.Body), Manage: manage, State: m.State, UID: m.UID,
		Outcome:   outcome(m.State, counts, true),
		Status:    announceStatuses[r.URL.Query().Get("done")],
		Problem:   map[bool]string{true: tooMany}[r.URL.Query().Get("done") == "many" && manage],
		CanEdit:   mine && m.State == "scheduled",
		CanCancel: manage && m.State == "scheduled",
		CanRetry:  manage && m.State == "sent" && counts.Failed > 0,
		Cancel: Dialog{ID: "cancel-announcement", OpenLabel: "Cancel it", OpenKind: "danger-outline", Title: "Cancel this announcement?",
			Text: "It won't be sent. You can write a new one any time.", CancelLabel: "Keep it", ConfirmLabel: "Cancel it", ConfirmKind: "danger",
			Action: "/announcements/" + m.UID + "/cancel", CSRF: a.csrfToken(r)}}
	switch m.State {
	case "sent":
		v.When = "Sent " + stamp(m.SentAt, loc)
	case "scheduled":
		v.When = "Scheduled for " + stamp(m.SendAt, loc)
		if !m.SendAt.After(a.clock.Now()) {
			v.When = "Going out now"
		}
	case "cancelled":
		v.When = "Cancelled; it wasn't sent"
	case "refused":
		v.When = "It wasn't sent, because its author could no longer write to those people"
		if m.Refused == "limit" {
			v.When = "It wasn't sent, because five had already gone to those people that day"
		}
	}
	f.Data = v
	a.render(w, r, http.StatusOK, "announcement", "", f.page)
}

// announcementList is the author's announcements, or every one to admins.
type announcementRow struct {
	UID, Subject, To, When, Outcome string
}

func (a *App) getAnnouncements(w http.ResponseWriter, r *http.Request) {
	var rows []announcementRow
	f, ok := a.signedIn(w, r, func(q *sql.Tx, f *pageFacts) error {
		author := f.session.Person.ID
		if policy.IsAdmin(f.session.Person.Policy()) {
			author = 0
		}
		list, err := announce.List(r.Context(), q, author, 100)
		if err != nil {
			return err
		}
		loc := viewerZone(*f)
		for _, m := range list {
			to, err := announce.Name(r.Context(), q, m.Audience, f.Church)
			if err != nil {
				return err
			}
			row := announcementRow{UID: m.UID, Subject: m.Subject, To: to, Outcome: outcome(m.State, m.Counts, false)}
			switch m.State {
			case "sent":
				row.When = "Sent " + stamp(m.SentAt, loc)
			case "scheduled":
				row.When = "Scheduled for " + stamp(m.SendAt, loc)
			case "cancelled":
				row.When = "Cancelled"
			default:
				row.When = "Not sent"
			}
			rows = append(rows, row)
		}
		return nil
	})
	if !ok {
		return
	}
	f.Data = struct {
		Rows  []announcementRow
		Admin bool
	}{rows, policy.IsAdmin(f.session.Person.Policy())}
	a.render(w, r, http.StatusOK, "announcements", "", f.page)
}

// outcome says what became of an announcement's emails; in full, it also
// says so when there is nothing to count.
func outcome(state string, c announce.Counts, full bool) string {
	if state != "sent" {
		return map[bool]string{true: "Nothing has been sent."}[full]
	}
	parts := []string{plural(c.Sent, "sent", "sent")}
	if c.Sending > 0 {
		parts = append(parts, plural(c.Sending, "still going out", "still going out"))
	}
	if c.Failed > 0 {
		parts = append(parts, plural(c.Failed, "failed", "failed"))
	}
	if c.Off > 0 {
		parts = append(parts, plural(c.Off, "didn't get it by email", "didn't get it by email"))
	}
	s := strings.Join(parts, ", ")
	if full {
		s += "."
	}
	return s
}

func (a *App) postCancelAnnouncement(w http.ResponseWriter, r *http.Request) {
	uid := r.PathValue("uid")
	if _, ok := a.signedIn(w, r, nil); !ok {
		return
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), announce.Cancel{UID: uid})
	if a.composeDone(w, r, err) {
		http.Redirect(w, r, "/announcements/"+uid+"?done=cancelled", http.StatusSeeOther)
	}
}

func (a *App) postRetryAnnouncement(w http.ResponseWriter, r *http.Request) {
	uid := r.PathValue("uid")
	f, ok := a.signedIn(w, r, nil)
	if !ok {
		return
	}
	if !a.limits.announce.Allow(f.session.Person.UID) {
		http.Redirect(w, r, "/announcements/"+uid+"?done=many", http.StatusSeeOther)
		return
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), &announce.Retry{UID: uid})
	if a.composeDone(w, r, err) {
		http.Redirect(w, r, "/announcements/"+uid+"?done=retried", http.StatusSeeOther)
	}
}
