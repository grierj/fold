package app

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"fold/internal/accounts"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/ratelimit"
	"fold/internal/totp"
	"fold/internal/write"
)

// The admins' second factor (R73, R84): setting it up, giving its code,
// and the recovery codes. Setup and the code's page need only the sign-in
// link; every admin page sends an admin here until the code is given.

// codeTries lock code entry for an account (docs/HAZARDS.md section 9):
// five wrong codes in fifteen minutes for fifteen minutes, and twenty in a
// day for a day, so someone holding an admin's inbox cannot guess steadily
// at five every quarter hour.
var codeTries = []ratelimit.Rule{{N: 5, Per: 15 * time.Minute}, {N: 20, Per: 24 * time.Hour}}

const maxCode = 40

// askSecondFactor sends an admin whose session has not given the code to
// set it up or give it, and back to where they were going.
func (a *App) askSecondFactor(w http.ResponseWriter, r *http.Request, s people.Session) bool {
	var to string
	switch s.SecondFactor {
	case policy.SecondFactorNeedsSetup:
		to = "/second-factor/setup"
	case policy.SecondFactorNeedsCode:
		to = "/second-factor"
	default:
		return false
	}
	http.Redirect(w, r, to+"?next="+url.QueryEscape(a.cameFrom(r)), http.StatusSeeOther)
	return true
}

// cameFrom is the page to come back to: this one for a GET, and for a POST
// the page on this site it was sent from.
func (a *App) cameFrom(r *http.Request) string {
	if r.Method == http.MethodGet {
		return r.URL.RequestURI()
	}
	if ref, err := url.Parse(r.Referer()); err == nil && ref.Scheme+"://"+ref.Host == a.origin && ref.Path != "" {
		return ref.RequestURI()
	}
	return "/admin/requests"
}

// localNext is where to go once the code is given: a path on this site,
// never another site's, or the admin pages.
func localNext(s string) string {
	const home = "/admin/requests"
	// A browser reads a backslash as a slash, so "/\host" would leave.
	u, err := url.Parse(s)
	if len(s) > 2000 || err != nil || strings.ContainsRune(s, '\\') || u.Scheme != "" || u.Host != "" || u.User != nil || u.Opaque != "" {
		return home
	}
	out := u.String()
	// These pages themselves would send the admin round in a circle.
	if !strings.HasPrefix(out, "/") || strings.HasPrefix(out, "//") || u.Path == "/second-factor" || strings.HasPrefix(u.Path, "/second-factor/") {
		return home
	}
	return out
}

// ClearCodeLock lifts an account's code lock: a reset does (R88).
func (a *App) ClearCodeLock(personUID string) { a.limits.codeTries.Clear(personUID) }

// remembered is the hash of the browser's remembered-browser cookie (R89),
// or nil.
func (a *App) remembered(r *http.Request) []byte {
	if t := a.cookie(r, "remember"); accounts.ValidTokenShape(t) {
		return accounts.Hash(t)
	}
	return nil
}

// remember keeps the browser where the code was just given (R89).
func (a *App) remember(w http.ResponseWriter, token string) {
	a.setCookie(w, "remember", token, accounts.RememberFor)
}

// hidden answers a page the viewer may not see. An admin who has not given
// the code yet, opening it from a notice or an email, may be able to once
// they do, so they are asked for it first, whether the page exists or not.
func (a *App) hidden(w http.ResponseWriter, r *http.Request, f pageFacts) {
	if r.Method == http.MethodGet && f.session != nil && a.askSecondFactor(w, r, *f.session) {
		return
	}
	a.notFound(w, r)
}

// needFreshCode is for a POST whose admin must have given the code within
// policy.FreshCodeFor: one who gave it longer ago gives it again and comes
// back to back.
func (a *App) needFreshCode(w http.ResponseWriter, r *http.Request, f pageFacts, back string) bool {
	if policy.FreshCode(f.session.CodeAt, a.clock.Now()) {
		return true
	}
	a.askAgain(w, r, back)
	return false
}

func (a *App) askAgain(w http.ResponseWriter, r *http.Request, back string) {
	http.Redirect(w, r, "/second-factor?next="+url.QueryEscape(back), http.StatusSeeOther)
}

// codeView is the page that asks for the code.
type codeView struct {
	Again    bool // an admin who gave it before, for an action that needs it fresh
	Recovery bool // asking for a recovery code instead
	Code     Field
	Next     string
	Switch   LinkButton // to the other kind of code
	Locked   string
}

func (a *App) codeView(f pageFacts, next string, recovery bool, problem string) codeView {
	v := codeView{Again: f.session.SecondFactor == policy.SecondFactorVerified, Recovery: recovery, Next: next,
		Code: Field{ID: "code", Name: "code", Label: "Code", Hint: "Enter the 6-digit code from your authenticator app.",
			Autocomplete: "one-time-code", Inputmode: "numeric", MaxLength: maxCode, Required: true, Autofocus: true, Error: problem},
		Switch: LinkButton{Kind: "ghost", Label: "Use a recovery code instead", Href: "/second-factor?recovery=1&next=" + url.QueryEscape(next)}}
	if recovery {
		v.Code.Label, v.Code.Hint, v.Code.Inputmode, v.Code.Autocomplete = "Recovery code", "One of the ten you printed or saved when you set it up, like ABCDE-FGHJK. Each works once.", "", "off"
		v.Switch = LinkButton{Kind: "ghost", Label: "Use your authenticator app instead", Href: "/second-factor?next=" + url.QueryEscape(next)}
	}
	return v
}

func (a *App) showCode(w http.ResponseWriter, r *http.Request, f pageFacts, status int, v codeView) {
	f.Data = v
	a.render(w, r, status, "second_factor", "", f.page)
}

// lockedText is the calm answer while code entry is locked.
func lockedText(until, now time.Time, loc *time.Location) string {
	at := until.In(loc).Format("3:04 pm")
	if y, m, d := until.In(loc).Date(); y != now.In(loc).Year() || m != now.In(loc).Month() || d != now.In(loc).Day() {
		at = until.In(loc).Format("Monday at 3:04 pm")
	}
	return "That's too many codes that didn't work, so code entry is paused to keep the account safe. You can try again after " + at + "."
}

func (a *App) getCode(w http.ResponseWriter, r *http.Request) {
	f, ok := a.signedIn(w, r, nil)
	if !ok {
		return
	}
	next := localNext(r.URL.Query().Get("next"))
	switch f.session.SecondFactor {
	case policy.SecondFactorNeedsSetup:
		http.Redirect(w, r, "/second-factor/setup?next="+url.QueryEscape(next), http.StatusSeeOther)
		return
	case policy.SecondFactorNeedsCode:
	case policy.SecondFactorVerified:
		if policy.FreshCode(f.session.CodeAt, a.clock.Now()) {
			http.Redirect(w, r, next, http.StatusSeeOther)
			return
		}
	default:
		a.notFound(w, r)
		return
	}
	v := a.codeView(f, next, r.URL.Query().Get("recovery") == "1", "")
	if locked, until := a.limits.codeTries.Locked(f.session.Person.UID); locked {
		v.Locked = lockedText(until, a.clock.Now(), viewerZone(f))
	}
	a.showCode(w, r, f, http.StatusOK, v)
}

// postCode checks a code. Each try is spent before the comparison, and
// given back when it was right (docs/HAZARDS.md sections 4 and 9).
func (a *App) postCode(w http.ResponseWriter, r *http.Request) {
	f, ok := a.signedIn(w, r, nil)
	if !ok {
		return
	}
	next := localNext(r.PostFormValue("next"))
	sf := f.session.SecondFactor
	if sf == policy.SecondFactorNeedsSetup {
		http.Redirect(w, r, "/second-factor/setup?next="+url.QueryEscape(next), http.StatusSeeOther)
		return
	}
	if !sf.CanGiveCode() {
		a.notFound(w, r)
		return
	}
	recovery := r.PostFormValue("recovery") == "1"
	raw, okText := text(r, "code", maxCode)
	if !okText || raw == "" {
		problem := "Enter the 6-digit code from your authenticator app."
		if recovery {
			problem = "Enter one of your recovery codes."
		}
		a.showCode(w, r, f, http.StatusUnprocessableEntity, a.codeView(f, next, recovery, problem))
		return
	}
	who := f.session.Person.UID
	if ok, until := a.limits.codeTries.Spend(who); !ok {
		v := a.codeView(f, next, recovery, "")
		v.Locked = lockedText(until, a.clock.Now(), viewerZone(f))
		a.showCode(w, r, f, http.StatusTooManyRequests, v)
		return
	}
	c := &accounts.GiveCode{Code: raw, Replaces: a.remembered(r)}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), c)
	switch {
	case errors.Is(err, accounts.ErrWrongCode):
		v := a.codeView(f, next, recovery, "That code didn't work. Check it's the newest one your authenticator app shows for this site, and try again.")
		if recovery {
			v.Code.Error = "That recovery code didn't work. Check it against the list you saved; each one works once."
		}
		// This try let through, a lock now is one it set.
		if locked, until := a.limits.codeTries.Locked(who); locked {
			a.log.Warn("second factor: code entry locked for an account after codes that didn't work")
			v.Code.Error, v.Locked = "", lockedText(until, a.clock.Now(), viewerZone(f))
			if until.Sub(a.clock.Now()) > codeTries[0].Per {
				// Locked for the day: every admin is told (R88).
				if err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), accounts.NoteCodeLock{}); err != nil {
					a.log.Error("second factor: telling the admins of a day's lock", "err", err)
				}
			}
		}
		a.showCode(w, r, f, http.StatusUnprocessableEntity, v)
		return
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
		return
	case errors.Is(err, write.ErrNotAllowed):
		a.notFound(w, r)
		return
	case err != nil:
		a.serverError(w, r, err)
		return
	}
	a.limits.codeTries.Refund(who)
	a.remember(w, c.Remember)
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// setupView is setting it up: first a page saying what it is, then, once
// started, the QR code and the secret to type, with the first code to give.
type setupView struct {
	Started bool
	QR      qrCode
	Secret  string
	Code    Field
	Next    string
	Problem string
}

func (a *App) setupFacts(w http.ResponseWriter, r *http.Request) (pageFacts, accounts.SecondFactorView, bool) {
	var v accounts.SecondFactorView
	f, ok := a.signedIn(w, r, func(q *sql.Tx, f *pageFacts) error {
		var err error
		v, err = accounts.SecondFactorOf(r.Context(), q, a.keys, f.session.Person.ID, f.session.ID)
		return err
	})
	if !ok {
		return f, v, false
	}
	sf := f.session.SecondFactor
	if sf != policy.SecondFactorNeedsSetup {
		if sf.CanGiveCode() {
			// Set up already: the code's page, or on to where they were going.
			http.Redirect(w, r, "/second-factor?next="+url.QueryEscape(localNext(r.FormValue("next"))), http.StatusSeeOther)
		} else {
			a.notFound(w, r)
		}
		return f, v, false
	}
	return f, v, true
}

func (a *App) showSetup(w http.ResponseWriter, r *http.Request, f pageFacts, sv accounts.SecondFactorView, next string, status int, problem, codeErr string) {
	v := setupView{Started: sv.Pending != nil, Next: next, Problem: problem,
		Code: Field{ID: "code", Name: "code", Label: "Code from the app", Hint: "Once it's added, the app shows a 6-digit code. Enter it here.",
			Autocomplete: "one-time-code", Inputmode: "numeric", MaxLength: maxCode, Required: true, Error: codeErr, Autofocus: codeErr != ""}}
	if v.Started {
		// Shown only while it is being set up: once live, the secret is
		// never read for a page again.
		v.QR, _ = qrOf(totp.URI(f.Church, f.session.Person.Email, sv.Pending))
		v.Secret = totp.Text(sv.Pending)
	}
	f.Data = v
	a.render(w, r, status, "second_factor_setup", "", f.page)
}

func (a *App) getSetupSecondFactor(w http.ResponseWriter, r *http.Request) {
	f, sv, ok := a.setupFacts(w, r)
	if ok {
		a.showSetup(w, r, f, sv, localNext(r.URL.Query().Get("next")), http.StatusOK, "", "")
	}
}

// postStartSecondFactor makes a new secret, not live until its first code.
func (a *App) postStartSecondFactor(w http.ResponseWriter, r *http.Request) {
	f, sv, ok := a.setupFacts(w, r)
	if !ok {
		return
	}
	next := localNext(r.PostFormValue("next"))
	if !a.limits.codeSetup.Allow(f.session.Person.UID) {
		a.showSetup(w, r, f, sv, next, http.StatusTooManyRequests, tooMany, "")
		return
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), accounts.StartSecondFactor{Secret: totp.NewSecret()})
	if !a.setupDone(w, r, err, next) {
		return
	}
	http.Redirect(w, r, "/second-factor/setup?next="+url.QueryEscape(next), http.StatusSeeOther)
}

// setupDone answers a setup command that failed, or reports it succeeded.
// One refused was set up meanwhile, perhaps in another window.
func (a *App) setupDone(w http.ResponseWriter, r *http.Request, err error, next string) bool {
	switch {
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
	case errors.Is(err, write.ErrNotAllowed):
		http.Redirect(w, r, "/second-factor/setup?next="+url.QueryEscape(next), http.StatusSeeOther)
	case err != nil:
		a.serverError(w, r, err)
	default:
		return true
	}
	return false
}

// postConfirmSecondFactor is the first code: it makes the secret live and
// shows the recovery codes, this once. It is not under the code's attempt
// limit: no secret is live yet, so a guess opens nothing.
func (a *App) postConfirmSecondFactor(w http.ResponseWriter, r *http.Request) {
	f, sv, ok := a.setupFacts(w, r)
	if !ok {
		return
	}
	next := localNext(r.PostFormValue("next"))
	if sv.Pending == nil {
		http.Redirect(w, r, "/second-factor/setup?next="+url.QueryEscape(next), http.StatusSeeOther)
		return
	}
	if !a.limits.codeSetup.Allow(f.session.Person.UID) {
		a.showSetup(w, r, f, sv, next, http.StatusTooManyRequests, tooMany, "")
		return
	}
	raw, okText := text(r, "code", maxCode)
	if !okText || raw == "" {
		a.showSetup(w, r, f, sv, next, http.StatusUnprocessableEntity, "", "Enter the 6-digit code the app shows.")
		return
	}
	c := &accounts.ConfirmSecondFactor{Code: raw, Replaces: a.remembered(r)}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), c)
	if errors.Is(err, accounts.ErrWrongCode) {
		a.showSetup(w, r, f, sv, next, http.StatusUnprocessableEntity, "",
			"That code didn't work. Check the app added this site, and enter the code it shows now.")
		return
	}
	if !a.setupDone(w, r, err, next) {
		return
	}
	a.remember(w, c.Remember)
	a.showRecoveryCodes(w, r, c.Codes, true, next)
}

// showRecoveryCodes shows new recovery codes, the only time they are shown.
func (a *App) showRecoveryCodes(w http.ResponseWriter, r *http.Request, codes []string, setUp bool, next string) {
	a.renderPlain(w, r, http.StatusOK, "second_factor_codes", struct {
		SetUp bool
		Codes []string
		Next  string
		Print Button
	}{setUp, codes, next, Button{Kind: "secondary", Label: "Print them", Type: "button", ID: "print"}})
}

// manageView is an admin's own authenticator app page.
type manageView struct {
	Since  string
	Left   int
	Remake *Dialog     // when the code is fresh
	Ask    *LinkButton // when it must be given again first
}

func (a *App) getManageSecondFactor(w http.ResponseWriter, r *http.Request) {
	var sv accounts.SecondFactorView
	f, ok := a.adminPage(w, r, func(q *sql.Tx, f *pageFacts) error {
		var err error
		sv, err = accounts.SecondFactorOf(r.Context(), q, a.keys, f.session.Person.ID, f.session.ID)
		return err
	})
	if !ok {
		return
	}
	v := manageView{Since: sv.LiveAt.In(viewerZone(f)).Format("Monday, January 2, 2006"), Left: sv.Left}
	const label = "Make new recovery codes"
	if policy.FreshCode(f.session.CodeAt, a.clock.Now()) {
		v.Remake = &Dialog{ID: "recovery-new", OpenLabel: label, OpenKind: "secondary", Title: "Make new recovery codes?",
			Text:        "The ones you have now stop working at once. You'll see the new ones on the next page, this once, to print or save.",
			CancelLabel: "Keep the ones I have", ConfirmLabel: label, ConfirmKind: "primary", Action: "/admin/second-factor/recovery", CSRF: a.csrfToken(r)}
	} else {
		v.Ask = &LinkButton{Kind: "secondary", Label: label, Href: "/second-factor?next=" + url.QueryEscape("/admin/second-factor")}
	}
	f.Data = v
	a.render(w, r, http.StatusOK, "admin_second_factor", "", f.page)
}

func (a *App) postNewRecoveryCodes(w http.ResponseWriter, r *http.Request) {
	const back = "/admin/second-factor"
	f, ok := a.adminPage(w, r, nil)
	if !ok || !a.needFreshCode(w, r, f, back) {
		return
	}
	if !a.limits.codeSetup.Allow(f.session.Person.UID) {
		a.renderPlain(w, r, http.StatusTooManyRequests, "problem", problem{Title: "That could not be done yet", Text: tooMany, Next: "Back to your authenticator app", NextHref: back})
		return
	}
	c := &accounts.NewRecoveryCodes{}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), c)
	switch {
	case errors.Is(err, write.ErrStaleCode):
		a.askAgain(w, r, back)
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
	case errors.Is(err, write.ErrNotAllowed):
		a.notFound(w, r)
	case err != nil:
		a.serverError(w, r, err)
	default:
		a.showRecoveryCodes(w, r, c.Codes, false, back)
	}
}

// secondFactorRole is the person page's Authenticator app section, for an
// admin looking at another admin (R84).
type secondFactorRole struct {
	Text  string
	Reset *Dialog
	Ask   *LinkButton // the code first, when it was given too long ago
}

func (a *App) secondFactorRole(r *http.Request, f pageFacts, p people.Person, live bool) *secondFactorRole {
	if !policy.CanResetSecondFactor(f.session.Person.Policy(), p.Policy()) {
		return nil
	}
	if !live {
		return &secondFactorRole{Text: "They haven't set up their authenticator app yet. They're asked to the first time they open an admin page."}
	}
	const label = "Reset their authenticator app"
	s := &secondFactorRole{Text: "They open the admin pages with a code from their authenticator app. If they lose their phone and their recovery codes, reset it, and they set it up again."}
	if !policy.FreshCode(f.session.CodeAt, a.clock.Now()) {
		s.Ask = &LinkButton{Kind: "danger-outline", Label: label, Href: "/second-factor?next=" + url.QueryEscape("/admin/people/"+p.UID+"#second-factor")}
		return s
	}
	s.Reset = &Dialog{ID: "second-factor-reset", OpenLabel: label, OpenKind: "danger-outline", Title: "Reset " + p.Name + "'s authenticator app?",
		Text:        "Check who's asking first. The codes from their authenticator app and their recovery codes stop working, and they're signed out everywhere. They set it up again the next time they open an admin page. They and every administrator are told.",
		CancelLabel: "Keep it", ConfirmLabel: label, ConfirmKind: "danger", Action: "/admin/people/" + p.UID + "/second-factor/reset", CSRF: a.csrfToken(r)}
	return s
}

func (a *App) postResetSecondFactor(w http.ResponseWriter, r *http.Request) {
	uid := r.PathValue("uid")
	back := "/admin/people/" + uid
	f, ok := a.adminPage(w, r, nil)
	if !ok || !a.needFreshCode(w, r, f, back+"#second-factor") {
		return
	}
	if !a.limits.admins.Allow(f.session.Person.UID) {
		a.showAdminPerson(w, r, http.StatusUnprocessableEntity, tooMany, nil)
		return
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), accounts.ResetSecondFactor{PersonUID: uid})
	switch {
	case errors.Is(err, write.ErrStaleCode):
		a.askAgain(w, r, back+"#second-factor")
	case errors.Is(err, accounts.ErrNothingToReset):
		a.showAdminPerson(w, r, http.StatusUnprocessableEntity, "There was nothing to reset: they haven't set up their authenticator app.", nil)
	case errors.Is(err, write.ErrNotAllowed):
		a.showAdminPerson(w, r, http.StatusUnprocessableEntity, "That could not be done. The page shows how things stand now.", nil)
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
	case err != nil:
		a.serverError(w, r, err)
	default:
		a.ClearCodeLock(uid) // a reset lifts the lock (R88)
		http.Redirect(w, r, back+"?done=second-factor-reset", http.StatusSeeOther)
	}
}
