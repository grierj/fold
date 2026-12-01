package app

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strconv"

	"fold/internal/accounts"
	"fold/internal/mail"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/write"
)

// The profile: a person's own name, and whether leaders of their groups see
// their email (P5).

func (a *App) profileData(r *http.Request, f pageFacts, name string, version int64, nameErr string, conflict bool) any {
	return a.profileView(r, f, name, version, nameErr, conflict, profileStatuses[r.URL.Query().Get("done")], "", "")
}

// profileStatuses are the profile's status lines, by its done= value.
var profileStatuses = map[string]string{
	"saved":           "Saved.",
	"not-admin":       "Saved. You're no longer an administrator.",
	"email-sent":      "Sent. Check your inbox.",
	"email-cancelled": "Cancelled. Your email stays as it is.",
	"email-changed":   "Saved. You sign in with this address now, and every other device was signed out.",
	"email-changed-feed": "Saved. You sign in with this address now, and every other device was signed out. " +
		accounts.FeedOffLine,
}

// profileFacts is the profile's one read: the person, and any change of
// email they have waiting.
func (a *App) profileFacts(w http.ResponseWriter, r *http.Request) (pageFacts, bool) {
	return a.signedIn(w, r, func(q *sql.Tx, f *pageFacts) error {
		var err error
		f.pending, err = accounts.PendingEmailOf(r.Context(), q, a.keys, f.session.Person.ID, a.clock.Now())
		return err
	})
}

var feedStatuses = map[string]string{"feed-off": "Your calendar feed is off. Its link no longer works."}

// zoneSelect is the one time zone control, in setup, the church's settings
// and a profile: the full list, plus current if a browser gave a name the
// list leaves out. With no current zone it starts on an empty choice, so
// nothing is chosen for the person.
func zoneSelect(id, label, hint, current, problem string) Select {
	s := Select{ID: id, Name: "zone", Label: label, Hint: hint, Error: problem}
	switch {
	case current == "":
		s.Options = append(s.Options, Option{Label: "Choose a time zone", Selected: true})
	case !slices.Contains(zoneNames, current):
		s.Options = append(s.Options, Option{Value: current, Label: current, Selected: true})
	}
	for _, z := range zoneNames {
		s.Options = append(s.Options, Option{Value: z, Label: z, Selected: z == current})
	}
	return s
}

// profileZone is the profile's time zone: the person's, else the church's.
// It saves when changed.
func profileZone(f pageFacts, zoneErr string) Select {
	s := zoneSelect("zone", "Your time zone", "Event times and notices are shown in it.", viewerZone(f).String(), zoneErr)
	s.Trigger = "/profile/zone"
	return s
}

type profilePage struct {
	Teen        bool
	Name        Field
	Version     int64
	Email       string
	EmailChange emailChange
	Contact     *Chip
	ContactErr  string
	ContactDone string // the switch's own "Saved", beside it
	Status      string
	Conflict    bool
	Zone        Select
	ZoneStatus  string
	Feed        feedView
	MyData      string
}

func (a *App) profileView(r *http.Request, f pageFacts, name string, version int64, nameErr string, conflict bool, status, zoneStatus, zoneErr string) profilePage {
	p := f.session.Person
	nameF := Field{ID: "name", Name: "name", Label: "Your name", Hint: "As people at church know you. It's shown on rosters and notices.",
		Value: name, MaxLength: maxName, Required: true, Error: nameErr, Autocomplete: "name"}
	var contact *Chip
	if policy.AdultMember(p.Policy()) {
		contact = &Chip{ID: "contact-switch", Label: "Show my email to leaders of my groups", Name: "hide", Value: map[bool]string{true: "0", false: "1"}[p.ContactHidden], Type: "submit", Pressed: !p.ContactHidden}
	}
	return profilePage{Teen: p.Teen, Name: nameF, Version: version, Email: p.Email, EmailChange: a.emailChangeView(r, f, "", ""),
		Contact: contact,
		Status:  status, Conflict: conflict, Zone: profileZone(f, zoneErr), ZoneStatus: zoneStatus, Feed: a.feedSection(r, p.FeedPrint, "", "")}
}

// tooMany is what a person sees when their own changes outpace the limit.
const tooMany = "That's a lot of changes in a short time, so this one could not be saved. Try again in a little while."

func (a *App) getProfile(w http.ResponseWriter, r *http.Request) {
	f, ok := a.profileFacts(w, r)
	if !ok {
		return
	}
	d := a.profileView(r, f, f.session.Person.Name, f.session.Person.Version, "", false, profileStatuses[r.URL.Query().Get("done")], "", "")
	d.Feed.Status, d.MyData = feedStatuses[r.URL.Query().Get("done")], myDataProblem(r)
	f.Data = d
	a.render(w, r, http.StatusOK, "profile", "", f.page)
}

func (a *App) postProfileName(w http.ResponseWriter, r *http.Request) {
	f, ok := a.profileFacts(w, r)
	if !ok {
		return
	}
	name, okName := text(r, "name", maxName)
	version, _ := strconv.ParseInt(r.PostFormValue("version"), 10, 64)
	if !okName || name == "" {
		f.Data = a.profileData(r, f, name, version, "Enter your name.", false)
		a.render(w, r, http.StatusUnprocessableEntity, "profile", "", f.page)
		return
	}
	if !a.limits.profile.Allow(f.session.Person.UID) {
		f.Data = a.profileData(r, f, name, version, tooMany, false)
		a.render(w, r, http.StatusUnprocessableEntity, "profile", "", f.page)
		return
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), accounts.EditName{Name: name, Version: version})
	switch {
	case errors.Is(err, write.ErrConflict):
		f.Data = a.profileData(r, f, f.session.Person.Name, f.session.Person.Version, "", true)
		a.render(w, r, http.StatusConflict, "profile", "", f.page)
		return
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
		return
	case err != nil:
		a.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/profile?done=saved", http.StatusSeeOther)
}

// postProfileContact flips the one switch. With htmx it answers with the
// switch and "Saved"; without, it redirects back to the profile.
func (a *App) postProfileContact(w http.ResponseWriter, r *http.Request) {
	f, ok := a.profileFacts(w, r)
	if !ok {
		return
	}
	if !policy.AdultMember(f.session.Person.Policy()) {
		a.notFound(w, r)
		return
	}
	hidden := r.PostFormValue("hide") == "1"
	if !a.limits.profile.Allow(f.session.Person.UID) {
		d := a.profileView(r, f, f.session.Person.Name, f.session.Person.Version, "", false, "", "", "")
		d.ContactErr = tooMany
		f.Data = d
		if r.Header.Get("HX-Request") == "true" {
			a.render(w, r, http.StatusOK, "profile", "contact", f.page) // htmx swaps only a 200
			return
		}
		a.render(w, r, http.StatusUnprocessableEntity, "profile", "", f.page)
		return
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), accounts.SetContactHidden{Hidden: hidden})
	if errors.Is(err, write.ErrSignedOut) {
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
		return
	}
	if errors.Is(err, write.ErrNotAllowed) {
		a.notFound(w, r)
		return
	}
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if r.Header.Get("HX-Request") != "true" {
		http.Redirect(w, r, "/profile?done=saved", http.StatusSeeOther)
		return
	}
	f.session.Person.ContactHidden = hidden
	d := a.profileView(r, f, f.session.Person.Name, f.session.Person.Version, "", false, "", "", "")
	d.ContactDone = "Saved."
	f.Data = d
	a.render(w, r, http.StatusOK, "profile", "contact", f.page)
}

// postProfileZone saves the person's time zone. From the profile's select
// it answers with the select and "Saved" (htmx) or back to the profile. The
// browser's first-visit guess (first=1, static/zone.js) answers 204 whatever
// happened: it saves only while the person has no zone.
func (a *App) postProfileZone(w http.ResponseWriter, r *http.Request) {
	f, ok := a.profileFacts(w, r)
	if !ok {
		return
	}
	first := r.PostFormValue("first") == "1"
	zone := r.PostFormValue("zone")
	if first && f.session.Person.Zone != "" {
		w.WriteHeader(http.StatusNoContent) // a guess never replaces a zone, so skip the write
		return
	}
	if !a.limits.profile.Allow(f.session.Person.UID) {
		if first {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		f.Data = a.profileView(r, f, f.session.Person.Name, f.session.Person.Version, "", false, "", "", tooMany)
		if r.Header.Get("HX-Request") == "true" {
			a.render(w, r, http.StatusOK, "profile", "zone", f.page) // htmx swaps only a 200
			return
		}
		a.render(w, r, http.StatusUnprocessableEntity, "profile", "", f.page)
		return
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), accounts.SetZone{Zone: zone, First: first})
	if first {
		if err != nil && !errors.Is(err, write.ErrNotAllowed) && !errors.Is(err, write.ErrSignedOut) {
			a.log.Warn("browser zone", "err", err)
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	htmx := r.Header.Get("HX-Request") == "true"
	switch {
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
		return
	case errors.Is(err, write.ErrNotAllowed):
		f.Data = a.profileView(r, f, f.session.Person.Name, f.session.Person.Version, "", false, "", "", "Choose a time zone from the list.")
		block := ""
		if htmx {
			block = "zone"
		}
		a.render(w, r, http.StatusUnprocessableEntity, "profile", block, f.page)
		return
	case err != nil:
		a.serverError(w, r, err)
		return
	}
	if !htmx {
		http.Redirect(w, r, "/profile?done=saved", http.StatusSeeOther)
		return
	}
	f.session.Person.Zone = zone
	f.Data = a.profileView(r, f, f.session.Person.Name, f.session.Person.Version, "", false, "", "Saved.", "")
	a.render(w, r, http.StatusOK, "profile", "zone", f.page)
}

// emailChange is the profile's change of address (R81): the form for a new
// one, or the change waiting and its Cancel. A change to an address that is
// already someone's reads exactly like any other (docs/HAZARDS.md section 3).
type emailChange struct {
	New     Field
	Waiting *Notice
	Cancel  Dialog
}

func (a *App) emailChangeView(r *http.Request, f pageFacts, value, problem string) emailChange {
	v := emailChange{New: Field{ID: "new-email", Name: "email", Label: "New email", Type: "email", Value: value, Error: problem,
		Hint: "We'll email a link to the address you have now first, to make sure it's you.", Autocomplete: "email", MaxLength: maxEmail, Autofocus: problem != ""}}
	if pending := f.pending; pending.Address != "" {
		v.New.Label, v.New.Hint = "Or a different new email", "Asking again cancels the change waiting."
		v.Waiting = &Notice{Tone: "info", Title: "Waiting for you to confirm",
			Text: "To change your email to " + pending.Address + ", open the link we emailed to " + f.session.Person.Email + ". It works for 24 hours."}
		if pending.Proved {
			v.Waiting.Title = "Waiting for you to confirm " + pending.Address
			v.Waiting.Text = "Open the link we emailed to " + pending.Address + " to finish. It works for 24 hours."
		}
		v.Cancel = Dialog{ID: "email-cancel", OpenLabel: "Cancel the change", OpenKind: "secondary", Title: "Cancel the change to your email?",
			Text: "The links we emailed stop working, and your email stays as it is.", CancelLabel: "Keep waiting", ConfirmLabel: "Cancel the change",
			ConfirmKind: "primary", Action: "/profile/email/cancel", CSRF: a.csrfToken(r)}
	}
	return v
}

// postProfileEmail is step 1 of changing one's email: it checks the new
// address, then emails a link to the current one, and marks this browser
// so that link acts at once here (R26). It never looks the new address up.
func (a *App) postProfileEmail(w http.ResponseWriter, r *http.Request) {
	f, ok := a.profileFacts(w, r)
	if !ok {
		return
	}
	raw, okText := text(r, "email", maxEmail)
	email := people.NormalizeEmail(raw)
	var problem string
	switch {
	case !okText || !mail.ValidAddress(email):
		problem = "Enter an email address like name@example.org."
	case email == f.session.Person.Email:
		problem = "That's the address you have now."
	case !a.limits.emailPerson.Allow(f.session.Person.UID) || !a.limits.emailAddress.Allow(a.inboxKey(email)):
		problem = tooMany
	}
	if problem == "" {
		err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), accounts.AskEmailChange{Email: email})
		switch {
		case errors.Is(err, write.ErrSignedOut):
			http.Redirect(w, r, "/signin", http.StatusSeeOther)
			return
		case errors.Is(err, write.ErrNotAllowed):
			problem = "That could not be saved. Check the address and try again."
		case err != nil:
			a.serverError(w, r, err)
			return
		default:
			a.markDevice(w, f.session.Person.Email)
			http.Redirect(w, r, "/profile?done=email-sent", http.StatusSeeOther)
			return
		}
	}
	d := a.profileView(r, f, f.session.Person.Name, f.session.Person.Version, "", false, "", "", "")
	d.EmailChange = a.emailChangeView(r, f, raw, problem)
	f.Data = d
	a.render(w, r, http.StatusUnprocessableEntity, "profile", "", f.page)
}

func (a *App) postProfileEmailCancel(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.profileFacts(w, r); !ok {
		return
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), accounts.CancelEmailChange{})
	switch {
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
	case err != nil && !errors.Is(err, write.ErrNotAllowed):
		a.serverError(w, r, err)
	default:
		http.Redirect(w, r, "/profile?done=email-cancelled", http.StatusSeeOther)
	}
}

// useEmailLink runs a step of an email change from its link: the button's
// POST, or for the current address's link, opening it in the browser that
// asked (R26). Each answers with a page of its own and never sets the
// session cookie: the browser may be anyone's, and a session the command
// ended is refused on the next request anyway.
func (a *App) useEmailLink(w http.ResponseWriter, r *http.Request, token, purpose string) {
	lp := linkPage{Message: true, Next: &LinkButton{Kind: "primary", Label: "Go to your profile", Href: "/profile"}}
	var err error
	switch purpose {
	case policy.LinkEmailCurrent:
		err = a.exec.Run(r.Context(), write.Anonymous(), &accounts.UseEmailCurrentLink{Token: token})
		// The same page whether or not the new address is someone's
		// already (docs/HAZARDS.md section 3).
		lp.Title, lp.Text = "Check your new inbox", "We emailed a link to your new address. Open it there to finish changing your email. It works once, within 24 hours."
		if err == nil {
			a.setCookie(w, "device", "", -1)
		}
	case policy.LinkEmailNew:
		var keep []byte
		if t := a.sessionToken(r); t != "" {
			keep = accounts.Hash(t)
		}
		c := &accounts.UseEmailNewLink{Token: token, Keep: keep}
		err = a.exec.Run(r.Context(), write.Anonymous(), c)
		switch {
		case err != nil:
		case c.Taken:
			lp.Title, lp.Text = "Your email could not be changed", "That address belongs to another account now, so your email stays as it was."
		case c.Kept && c.FeedOff:
			http.Redirect(w, r, "/profile?done=email-changed-feed", http.StatusSeeOther)
			return
		case c.Kept:
			http.Redirect(w, r, "/profile?done=email-changed", http.StatusSeeOther)
			return
		default:
			lp.Title, lp.Text = "Your email is changed", "Sign in with your new address from now on. Every device that was signed in to your account has been signed out."
			lp.Next = &LinkButton{Kind: "primary", Label: "Sign in", Href: "/signin"}
			if c.FeedOff {
				lp.Text += " " + accounts.FeedOffLine
			}
		}
	case policy.LinkEmailUndo:
		c := &accounts.UndoEmailChange{Token: token}
		err = a.exec.Run(r.Context(), write.Anonymous(), c)
		lp.Next = &LinkButton{Kind: "primary", Label: "Sign in", Href: "/signin"}
		switch {
		case errors.Is(err, accounts.ErrEmailTaken):
			err = nil
			lp.Title, lp.Text = "Your email could not be changed back", "That address belongs to another account now. Ask one of the church's administrators for help."
			lp.Next = nil
		case err == nil:
			lp.Title, lp.Text = "Your email is back as it was", "Everyone who was signed in to your account has been signed out. If you didn't make the change, sign in again and check your profile."
			if c.FeedOff {
				lp.Text += " " + accounts.FeedOffLine
			}
		}
	}
	if errors.Is(err, write.ErrNotAllowed) {
		a.showLink(w, r, false) // used, cancelled or expired since the page was drawn
		return
	}
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	a.renderPlain(w, r, http.StatusOK, "link", lp)
}
