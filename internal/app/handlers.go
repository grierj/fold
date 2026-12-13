package app

import (
	"database/sql"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"fold/internal/accounts"
	"fold/internal/events"
	"fold/internal/groups"
	"fold/internal/httpx"
	"fold/internal/mail"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/write"
	"fold/web"
)

// home greets a signed-in person and leads with what is coming up for them:
// their next dates from the calendar's Just mine, and their groups, or a few
// groups meeting soon when they are in none. A visitor sees the church's public
// events and groups; a guest, their RSVPs. Before setup it sends the visitor to
// setup.
func (a *App) home(w http.ResponseWriter, r *http.Request) {
	now := a.clock.Now()
	var f pageFacts
	var list []groups.Listed
	var rsvps []events.Listed
	var coming []events.CalDate
	var soon []events.SoonGroup
	err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
		var err error
		if f, err = a.load(r.Context(), r, q); err != nil {
			return err
		}
		if f.guest != nil {
			// Read as a signed-out viewer: a date since made private drops out of a guest's
			// list.
			if rsvps, err = events.Upcoming(r.Context(), q, events.Viewer{}, events.Filter{Answerer: f.guest.Person.ID}, now, 50); err != nil {
				return err
			}
		}
		if f.guest == nil {
			s := events.Scope{Viewer: listViewer(f), JustMine: f.session != nil}
			if f.session != nil {
				s.Answerer = f.session.Person.ID
			}
			// A date lasts at most a week, so one that began a week ago may
			// still be on.
			if coming, err = events.Calendar(r.Context(), q, s, now.Add(-events.MaxMinutes*time.Minute), now.AddDate(1, 0, 0), now, now, 4); err != nil {
				return err
			}
		}
		if f.session == nil {
			list, err = groups.Directory(r.Context(), q, groups.Viewer{}, groups.Find{}, now, 12)
			return err
		}
		if list, err = groups.Mine(r.Context(), q, groups.Viewer(listViewer(f)), now); err != nil || len(list) > 0 {
			return err
		}
		soon, err = events.JoinableSoon(r.Context(), q, listViewer(f), now, 3)
		return err
	})
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if !f.setup.Done() {
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
		return
	}
	status := ""
	if r.URL.Query().Get("welcome") == "1" && f.Viewer != nil {
		status = "You're signed in."
	}
	if r.URL.Query().Get("done") == "event-deleted" && f.Viewer != nil {
		status = "The event is deleted."
	}
	loc := viewerZone(f)
	kind := policy.ViewerSignedOut
	if f.session != nil {
		kind = policy.ViewerMember
	}
	rows := make([]calRow, 0, len(coming))
	for _, c := range coming {
		_, own := policy.InScope(f.session != nil, c.Facts(kind), now)
		row := calendarRow(c, own, loc, now)
		row.When = span(c.StartsAt, c.EndsAt, loc, now) + zoneNote(c.Zone, loc)
		rows = append(rows, row)
	}
	var meeting []soonGroup
	for _, g := range soon {
		meeting = append(meeting, soonGroup{UID: g.UID, Name: g.Name, Next: meetingWords(g.Next, g.Zone, loc, now), Banner: bannerFor(g.UID)})
	}
	f.Data = struct {
		Status   string
		Greeting string
		Groups   []groupItem
		Guest    bool
		RSVPs    []dateItem
		Coming   []calRow
		Soon     []soonGroup
	}{status, greeting(now.In(loc)), groupItems(list, loc, now), f.guest != nil, dateItems(rsvps, churchZone(f), now, true), rows, meeting}
	a.render(w, r, http.StatusOK, "home", "", f.page)
}

type soonGroup struct {
	UID, Name, Next string
	Banner          Banner
}

func greeting(t time.Time) string {
	switch {
	case t.Hour() < 12:
		return "Good morning"
	case t.Hour() < 17:
		return "Good afternoon"
	}
	return "Good evening"
}

// Sign-in can start on a shared invitation. Only offer a direct back
// link for a canonical date URL, without looking up whether it exists.
var invitationPath = regexp.MustCompile(`^/dates/[a-z2-7]{26}$`)

type signInReturn struct {
	Next, Retry, Invitation string
}

func signInReturnTo(next string) signInReturn {
	dest := signInReturn{Next: next, Retry: "/signin"}
	if next != "" {
		dest.Retry += "?next=" + url.QueryEscape(next)
		if invitationPath.MatchString(next) {
			dest.Invitation = next
		}
	}
	return dest
}

func (a *App) signinForm(email, next, problem, status string) any {
	f := Field{ID: "email", Name: "email", Label: "Email", Type: "email", Value: email, Error: problem,
		Autocomplete: "email", MaxLength: maxEmail, Required: true, Autofocus: true}
	ce := Field{ID: "code-email", Name: "email", Label: "Account address", Hint: "The address your sign-in code was sent to.", Type: "email", Value: email,
		Autocomplete: "email", MaxLength: maxEmail, Required: true}
	cf := Field{ID: "code", Name: "code", Label: "6-digit code",
		Inputmode: "numeric", Autocomplete: "one-time-code", MaxLength: 10, Required: true}
	return struct {
		Email     Field
		CodeEmail Field
		Code      Field
		signInReturn
		Errors []FieldError
		Status string
	}{f, ce, cf, signInReturnTo(next), errorSummary(f), status}
}

func (a *App) signinSentView(email, next, codeErr string) any {
	cf := Field{ID: "code", Name: "code", Label: "6-digit code", Hint: "Optional: use this if you're reading the email on another device.",
		Inputmode: "numeric", Autocomplete: "one-time-code", MaxLength: 10, Error: codeErr}
	if codeErr != "" {
		cf.Autofocus = true
	}
	return struct {
		Email  string
		Code   Field
		Errors []FieldError
		signInReturn
	}{email, cf, errorSummary(cf), signInReturnTo(next)}
}

// localNextSignIn validates a post-sign-in destination on this site. Secret
// paths, auth/setup routes, external URLs and backslashes are refused.
func localNextSignIn(s string) string {
	if s == "delete" {
		return deletePath
	}
	if s == "" || len(s) > 500 || strings.ContainsRune(s, '\\') {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || u.Opaque != "" {
		return ""
	}
	out := u.String()
	if !strings.HasPrefix(out, "/") || strings.HasPrefix(out, "//") {
		return ""
	}
	p := u.Path
	for _, blocked := range []string{"/signin", "/signout", "/setup", "/l/", "/invite/", "/g/", "/u/", "/feed/", "/second-factor", "/hooks/", "/static/", "/healthz", "/dev/"} {
		if p == blocked || strings.HasPrefix(p, blocked) {
			return ""
		}
	}
	return out
}

func (a *App) getSignin(w http.ResponseWriter, r *http.Request) {
	status := ""
	if r.URL.Query().Get("out") == "1" {
		status = "You're signed out."
	}
	next := localNextSignIn(r.URL.Query().Get("next"))
	a.renderPlain(w, r, http.StatusOK, "signin", a.signinForm("", next, "", status))
}

// postSignin gives one answer for every address. The address is checked for
// shape before anything else, the limits are spent in memory, and the lookup
// happens later in the queue, so neither the answer nor its timing depends on
// whether the address has an account.
func (a *App) postSignin(w http.ResponseWriter, r *http.Request) {
	raw, ok := text(r, "email", maxEmail)
	email := people.NormalizeEmail(raw)
	next := localNextSignIn(r.PostFormValue("next"))
	if !ok || !mail.ValidAddress(email) {
		a.renderPlain(w, r, http.StatusUnprocessableEntity, "signin",
			a.signinForm(raw, next, "Enter an email address like name@example.org.", ""))
		return
	}
	a.markDevice(w, email)
	if next != "" {
		a.setCookie(w, "next", next, accounts.LinkLife)
	} else if a.cookie(r, "next") != "" {
		a.setCookie(w, "next", "", -1)
	}
	if a.allowStrangerMail(r, email) {
		a.queue.Add(accounts.RequestSignIn{Email: email})
	}
	a.renderPlain(w, r, http.StatusOK, "signin_sent", a.signinSentView(email, next, ""))
}

// postSigninCode verifies the 6-digit one-time code emailed alongside a sign-in
// link. Every refusal returns the same message so it never reveals whether an
// address has an account.
func (a *App) postSigninCode(w http.ResponseWriter, r *http.Request) {
	formNext := localNextSignIn(r.PostFormValue("next"))
	rawEmail, okEmail := text(r, "email", maxEmail)
	email := people.NormalizeEmail(rawEmail)
	if !okEmail || !mail.ValidAddress(email) {
		http.Redirect(w, r, signInReturnTo(formNext).Retry, http.StatusSeeOther)
		return
	}
	const badCode = "That code didn't work or has expired. Check the email or ask for a new link."
	rawCode, okCode := text(r, "code", 20)
	if !okCode {
		a.renderPlain(w, r, http.StatusUnprocessableEntity, "signin_sent", a.signinSentView(email, formNext, badCode))
		return
	}
	clientKey := httpx.ClientKey(a.cfg.Proxies.ClientIP(r))
	inboxKey := a.inboxKey(email)
	okInbox, _ := a.limits.signinCodeEmail.Spend(inboxKey)
	if !a.limits.signinCodeClient.Allow(clientKey) || !okInbox {
		a.renderPlain(w, r, http.StatusUnprocessableEntity, "signin_sent", a.signinSentView(email, formNext, badCode))
		return
	}
	c := &accounts.UseSignInCode{Email: email, Code: rawCode, Remember: a.remembered(r)}
	err := a.exec.Run(r.Context(), write.Anonymous(), c)
	if errors.Is(err, write.ErrNotAllowed) {
		a.renderPlain(w, r, http.StatusUnprocessableEntity, "signin_sent", a.signinSentView(email, formNext, badCode))
		return
	}
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	a.limits.signinCodeEmail.Clear(inboxKey)
	a.setCookie(w, "device", "", -1)
	a.setCookie(w, "session", c.SessionToken, accounts.SessionLife)
	dest := a.afterSignIn(w, r)
	// A code belongs to this form. A second tab may have changed the link cookie.
	if formNext != "" {
		dest = formNext
	}
	http.Redirect(w, r, dest, http.StatusSeeOther)
}

type linkPageState string

const (
	linkConfirm linkPageState = "confirm"
	linkExpired linkPageState = "expired"
	linkOutcome linkPageState = "outcome"
)

type linkPage struct {
	State                       linkPageState
	Title, Text, Button, Action string
	Next                        *LinkButton
}

func (a *App) getLink(w http.ResponseWriter, r *http.Request) {
	f, info, ok := a.loadLinkPage(w, r)
	if !ok {
		return
	}
	// Only a navigation in the requesting browser can act on open.
	if r.Method == http.MethodGet && personOpened(r) && policy.LinkActsWhenOpened(info.Purpose, info.Usable, a.sameDevice(r, info.Email)) {
		a.useLink(w, r, r.PathValue("token"), info.Purpose)
		return
	}
	a.renderLink(w, r, f, info)
}

func (a *App) loadLinkPage(w http.ResponseWriter, r *http.Request) (pageFacts, accounts.LinkInfo, bool) {
	var f pageFacts
	var info accounts.LinkInfo
	err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
		var err error
		if f, err = a.load(r.Context(), r, q); err != nil {
			return err
		}
		info, err = accounts.LookUpLink(r.Context(), q, a.keys, r.PathValue("token"), a.clock.Now())
		return err
	})
	if err != nil {
		a.serverError(w, r, err)
		return f, info, false
	}
	return f, info, true
}

func (a *App) showLink(w http.ResponseWriter, r *http.Request) {
	if f, info, ok := a.loadLinkPage(w, r); ok {
		a.renderLink(w, r, f, info)
	}
}

func (a *App) renderLink(w http.ResponseWriter, r *http.Request, f pageFacts, info accounts.LinkInfo) {
	token := r.PathValue("token")
	if info.Purpose == policy.LinkTeenRequest && info.Usable {
		f.Data = newTeenRequestForm(token, "", "", "", "")
		a.render(w, r, http.StatusOK, "request_teen", "", f.page)
		return
	}
	lp := linkPage{State: linkExpired,
		Next: &LinkButton{Kind: "primary", Label: "Get a new sign-in link", Href: "/signin"}}
	if info.Usable {
		lp.State = linkConfirm
		lp.Action = "/l/" + token
	}
	switch info.Purpose {
	case "setup":
		lp.Title, lp.Text, lp.Button = "Finish setting up", "Your mail settings work. Press the button to finish setup and sign in as the first administrator.", "Finish setup"
		// Before setup is done there is no account to sign in to: the way on
		// is another test message.
		if !f.setup.Done() {
			lp.Next = &LinkButton{Kind: "primary", Label: "Back to setup", Href: "/setup"}
		}
	case "guest":
		lp.Title, lp.Text, lp.Button = "Confirm your RSVP", "After you confirm, we'll take you back to the invitation to see your RSVP.", "Confirm my RSVP"
		lp.Next = &LinkButton{Kind: "primary", Label: "Browse public events", Href: "/calendar"}
	case policy.LinkTeenRequest:
		lp.Next = &LinkButton{Kind: "primary", Label: "Ask for an account", Href: "/request"}
	case policy.LinkEmailCurrent:
		lp.Title, lp.Text, lp.Button = "Confirm you want to change your email", "Press the button to go on. Then we'll email a link to your new address, to make sure it's yours.", "Yes, change my email"
	case policy.LinkEmailNew:
		lp.Title, lp.Text, lp.Button = "Confirm your new email", "Press the button to make this the address you sign in with at "+f.Church+".", "Confirm my new email"
	case policy.LinkEmailUndo:
		lp.Title, lp.Text, lp.Button = "Undo the change to your email?", "Press the button to put this address back as the one you sign in with. Everyone signed in to the account is signed out, on every device.", "Undo the change"
	case policy.LinkWelcome:
		lp.Title, lp.Text, lp.Button = "Welcome to "+f.Church, "An administrator made you an account. Press the button to sign in here, in this browser.", "Sign in"
	default:
		lp.Title, lp.Text, lp.Button = "Sign in to "+f.Church, "Press the button to sign in here, in this browser.", "Sign in"
	}
	f.Data = lp
	a.render(w, r, http.StatusOK, "link", "", f.page)
}

func (a *App) postLink(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	var info accounts.LinkInfo
	err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
		var err error
		info, err = accounts.LookUpLink(r.Context(), q, a.keys, token, a.clock.Now())
		return err
	})
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	a.useLink(w, r, token, info.Purpose)
}

func (a *App) useLink(w http.ResponseWriter, r *http.Request, token, purpose string) {
	var err error
	var session string
	switch purpose {
	case "setup":
		c := &accounts.FinishSetup{Token: token}
		err = a.exec.Run(r.Context(), write.Anonymous(), c)
		session = c.SessionToken
		if err == nil {
			a.setup.mu.Lock()
			a.setup.code = ""
			a.setup.mu.Unlock()
			a.setCookie(w, "setup", "", -1)
		}
	case "guest":
		a.useGuestLink(w, r, token)
		return
	case policy.LinkTeenRequest:
		a.postTeenRequest(w, r, token)
		return
	case policy.LinkEmailCurrent, policy.LinkEmailNew, policy.LinkEmailUndo:
		a.useEmailLink(w, r, token, purpose)
		return
	default:
		c := &accounts.UseSignInLink{Token: token, Remember: a.remembered(r)}
		err = a.exec.Run(r.Context(), write.Anonymous(), c)
		session = c.SessionToken
	}
	if errors.Is(err, write.ErrNotAllowed) {
		a.showLink(w, r)
		return
	}
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	a.setCookie(w, "device", "", -1)
	a.setCookie(w, "session", session, accounts.SessionLife)
	http.Redirect(w, r, a.afterSignIn(w, r), http.StatusSeeOther)
}

func (a *App) postSignout(w http.ResponseWriter, r *http.Request) {
	if t := a.sessionToken(r); t != "" {
		err := a.exec.Run(r.Context(), write.Session(accounts.Hash(t)), accounts.SignOut{})
		if err != nil && !errors.Is(err, write.ErrSignedOut) {
			a.serverError(w, r, err)
			return
		}
	}
	a.setCookie(w, "session", "", -1)
	a.setCookie(w, "remember", "", -1)
	http.Redirect(w, r, "/signin?out=1", http.StatusSeeOther)
}

// static serves the embedded files. A URL carrying the file's hash may be
// cached for a year; the hash changes when the file does.
func (a *App) static() http.Handler {
	sub, _ := fs.Sub(web.Static, "static")
	files := http.FileServerFS(sub)
	return http.StripPrefix("/static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/") || r.URL.Path == "" {
			a.notFound(w, r)
			return
		}
		if h, ok := a.tmpl.assets[r.URL.Path]; ok && r.URL.Query().Get("v") == h {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=300")
		}
		files.ServeHTTP(w, r)
	}))
}

func (a *App) healthz(w http.ResponseWriter, r *http.Request) {
	err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
		var one int
		return q.QueryRowContext(r.Context(), "SELECT 1").Scan(&one)
	})
	if err != nil {
		http.Error(w, "not ready", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	w.Write([]byte("ok\n"))
}

// devOutbox shows the mail kept in development. The route exists only in
// development mode, which refuses to run on a public address.
func (a *App) devOutbox(w http.ResponseWriter, r *http.Request) {
	a.renderPlain(w, r, http.StatusOK, "outbox", struct{ Sent []mail.Sent }{a.outbox.All()})
}

// viewerFacts turns the loaded session into policy's terms; nil is signed
// out.
func viewerFacts(s *people.Session) *policy.Person {
	if s == nil {
		return nil
	}
	return s.Person.Policy()
}
