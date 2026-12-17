package app

import (
	"database/sql"
	"errors"
	"net/http"

	"fold/internal/accounts"
	"fold/internal/events"
	"fold/internal/httpx"
	"fold/internal/mail"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/write"
)

// A stranger on a public date RSVPs as a guest: a short form, one answer for
// every address, a confirm link by email, and a manage link to that one date
// once it is confirmed.

// guestOpen reports whether a date takes guests now: the viewer is signed
// out and a signed-out visitor may answer it.
func (a *App) guestOpen(f eventFacts) bool {
	return !f.date.NeedsRoom && f.someone() == nil && policy.GuestCanAnswer(f.ev(), f.date.Visibility, f.group.Policy(), f.date.Cancelled(), !f.date.EndsAt.After(a.clock.Now()))
}

// Only the public date's details travel through the guest flow. The
// series and group can be private even when this invitation is public.
type guestInvitation struct {
	UID, Title, Day, When, Place, Cover string
	Limited                             bool
}

func (a *App) guestInvitation(f eventFacts) guestInvitation {
	loc := viewerZone(f.pageFacts)
	start, end := f.date.StartsAt.In(loc), f.date.EndsAt.In(loc)
	return guestInvitation{
		UID: f.date.UID, Title: f.event.Title, Cover: coverFor(f.event.Title),
		Day: longDay(start), When: timeSpan(start, end, a.clock.Now().In(loc)) + zoneNote(f.event.Zone, loc),
		Limited: f.date.Seats(f.event) > 0,
		Place:   f.date.EffectivePlace(f.event),
	}
}

type guestForm struct {
	Invitation  guestInvitation
	Name, Email Field
	Adult       Choice
	Errors      []FieldError
}

func (a *App) guestFormView(f eventFacts, name, email string, adult bool, errs map[string]string) guestForm {
	v := guestForm{Invitation: a.guestInvitation(f),
		Name: Field{ID: "name", Name: "name", Label: "Your name", Hint: "So the people running it know who's coming.", Value: name,
			Autocomplete: "name", MaxLength: maxName, Required: true, Error: errs["name"]},
		Email: Field{ID: "email", Name: "email", Label: "Your email", Hint: "We'll email you a link to confirm your RSVP.",
			Type: "email", Value: email, Autocomplete: "email", MaxLength: maxEmail, Required: true, Error: errs["email"]},
		Adult: Choice{ID: "adult", Name: "adult", Type: "checkbox", Value: "yes", Label: "I am 18 or older", Checked: adult, Error: errs["adult"]}}
	if errs == nil {
		v.Name.Autofocus = true
	} else {
		focusFirstError(&v.Name, &v.Email)
	}
	v.Errors = errorSummary(v.Name, v.Email)
	if errs["adult"] != "" {
		v.Errors = append(v.Errors, FieldError{ID: "adult", Message: errs["adult"]})
	}
	return v
}

func (a *App) getGuest(w http.ResponseWriter, r *http.Request) {
	f, ok := a.loadEvent(w, r, true, nil)
	if !ok {
		return
	}
	if !a.guestOpen(f) {
		http.Redirect(w, r, "/dates/"+f.date.UID, http.StatusSeeOther)
		return
	}
	f.Data = a.guestFormView(f, "", "", false, nil)
	a.render(w, r, http.StatusOK, "guest_form", "", f.page)
}

// postGuest answers the same for every address: each field is checked for length
// and characters before anything else, the limits are spent in memory, and the
// request waits in the queue, which looks up no person at all.
func (a *App) postGuest(w http.ResponseWriter, r *http.Request) {
	name, nameOK := text(r, "name", maxName)
	raw, emailOK := text(r, "email", maxEmail)
	email := people.NormalizeEmail(raw)
	adult := r.PostFormValue("adult") == "yes"
	errs := map[string]string{}
	switch {
	case !nameOK:
		errs["name"] = "That name is too long or has characters we can't use."
	case name == "":
		errs["name"] = "Enter your name."
	}
	if !emailOK || !mail.ValidAddress(email) {
		errs["email"] = "Enter an email address like name@example.org."
	}
	if !adult {
		errs["adult"] = "Guests need to be 18 or older. A parent or guardian can RSVP instead."
	}
	f, ok := a.loadEvent(w, r, true, nil)
	if !ok {
		return
	}
	if !a.guestOpen(f) {
		http.Redirect(w, r, "/dates/"+f.date.UID, http.StatusSeeOther)
		return
	}
	if len(errs) > 0 {
		if !nameOK {
			name = ""
		}
		if !emailOK {
			raw = ""
		}
		f.Data = a.guestFormView(f, name, raw, adult, errs)
		a.render(w, r, http.StatusUnprocessableEntity, "guest_form", "", f.page)
		return
	}
	a.markDevice(w, email)
	if a.allowStrangerMail(r, email) && a.limits.guests.Allow("site") {
		a.queue.Add(accounts.RequestGuest{Name: name, Email: email, DateUID: f.date.UID})
	}
	f.Data = struct {
		Email      string
		Invitation guestInvitation
	}{email, a.guestInvitation(f)}
	a.render(w, r, http.StatusOK, "guest_sent", "", f.page)
}

func (a *App) useGuestLink(w http.ResponseWriter, r *http.Request, token string) {
	c := &accounts.UseGuestLink{Token: token}
	err := a.exec.Run(r.Context(), write.Anonymous(), c)
	if errors.Is(err, write.ErrNotAllowed) {
		a.showLink(w, r)
		return
	}
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	a.setCookie(w, "device", "", -1)
	switch c.Outcome {
	case "":
		a.showLink(w, r)
		return
	case policy.ConfirmNew, policy.ConfirmAsThem:
		a.setCookie(w, "session", c.SessionToken, accounts.SessionLife)
		http.Redirect(w, r, "/dates/"+c.DateUID+"?done=guest", http.StatusSeeOther)
		return
	}
	var f pageFacts
	if err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
		var err error
		f, err = a.load(r.Context(), r, q)
		return err
	}); err != nil {
		a.serverError(w, r, err)
		return
	}
	// Only the owner of the address reads this: only they opened the email.
	lp := linkPage{State: linkOutcome, Title: "Your RSVP could not be saved", Text: "Please get in touch with the church to RSVP to this date.",
		Next: &LinkButton{Kind: "primary", Label: "Browse public events", Href: "/calendar"}}
	if c.Outcome == policy.ConfirmDateGone {
		lp.Title, lp.Text = "This date isn't taking RSVPs now", "It changed after you asked, so your RSVP could not be saved. Nothing about you was kept."
	}
	f.Data = lp
	a.render(w, r, http.StatusOK, "link", "", f.page)
}

// A manage link shows just this RSVP and never signs anyone in.
func (a *App) getManage(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	var f pageFacts
	var m accounts.Manage
	err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
		var err error
		if f, err = a.load(r.Context(), r, q); err != nil {
			return err
		}
		m, err = accounts.LookUpManage(r.Context(), q, token, a.clock.Now())
		return err
	})
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if !m.Works {
		a.deadManage(w, r, f, m)
		return
	}
	d, e := m.Date, m.Event
	loc := churchZone(f)
	start, end := d.StartsAt.In(loc), d.EndsAt.In(loc)
	answer := "You're going."
	if m.Answer == policy.AnswerWaiting {
		answer = "You're on the waitlist."
		switch {
		case d.Cancelled():
		case d.NeedsRoom:
			answer += " RSVPs are paused until a room is confirmed."
		case policy.CanPromote(true, false, d.StartsAt, a.clock.Now()):
			answer += " We'll email you if you get a seat. " + events.WaitlistRule
		case m.CanClaim:
			answer += " A seat is available. " + events.LateWaitlistRule
		case m.Full:
			answer += " All seats are taken. " + events.LateWaitlistRule
		default:
			answer += " " + events.LateWaitlistRule
		}
	}
	f.Data = struct {
		Works               bool
		Title, Place, Cover string
		Day, When, ZoneLine string
		Answer              string
		Cancelled, CanClaim bool
		Action, DateUID     string
	}{
		Works: true, Title: e.Title, Place: d.EffectivePlace(e), Cover: coverFor(e.Title),
		Day: longDay(start), When: timeSpan(start, end, a.clock.Now().In(loc)),
		ZoneLine: "Times are in " + events.ZoneCity(loc.String()) + " time.", Answer: answer,
		Cancelled: d.Cancelled(), CanClaim: m.CanClaim, Action: "/g/" + token, DateUID: d.UID,
	}
	a.render(w, r, http.StatusOK, "manage", "", f.page)
}

// deadManage answers a manage link that does not work: the one answer for
// all of them, or for a guest who may RSVP again, the way to.
func (a *App) deadManage(w http.ResponseWriter, r *http.Request, f pageFacts, m accounts.Manage) {
	f.Data = struct {
		Works, AskAgain bool
		DateUID         string
	}{false, m.AskAgain, m.Date.UID}
	a.render(w, r, http.StatusNotFound, "manage", "", f.page)
}

func (a *App) postManage(w http.ResponseWriter, r *http.Request) {
	if !a.limits.manage.Allow(httpx.ClientKey(a.cfg.Proxies.ClientIP(r))) {
		var f pageFacts
		if err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
			var err error
			f, err = a.load(r.Context(), r, q)
			return err
		}); err != nil {
			a.serverError(w, r, err)
			return
		}
		a.deadManage(w, r, f, accounts.Manage{})
		return
	}
	token := r.PathValue("token")
	cancel := &accounts.CancelByManageLink{Token: token}
	var cmd write.Command
	action := r.PostFormValue("action")
	switch action {
	case "claim":
		cmd = accounts.ClaimByManageLink{Token: token}
	case "cancel":
		cmd = cancel
	default:
		a.getManage(w, r)
		return
	}
	err := a.exec.Run(r.Context(), write.Anonymous(), cmd)
	if err != nil && !errors.Is(err, write.ErrNotAllowed) {
		a.serverError(w, r, err)
		return
	}
	if action == "claim" {
		http.Redirect(w, r, r.URL.EscapedPath(), http.StatusSeeOther)
		return
	}
	if err != nil {
		a.getManage(w, r)
		return
	}
	var f pageFacts
	if err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
		var err error
		f, err = a.load(r.Context(), r, q)
		return err
	}); err != nil {
		a.serverError(w, r, err)
		return
	}
	f.Data = linkPage{State: linkOutcome, Title: "Your RSVP is cancelled", Text: "Thanks for letting us know. This link won't work any more; you can RSVP again from the date's page if your plans change.",
		Next: &LinkButton{Kind: "primary", Label: "Back to the date", Href: "/dates/" + cancel.DateUID}}
	a.render(w, r, http.StatusOK, "link", "", f.page)
}

func (a *App) postGuestCancel(w http.ResponseWriter, r *http.Request) {
	f, ok := a.loadEvent(w, r, true, nil)
	if !ok {
		return
	}
	if f.someone() == nil {
		http.Redirect(w, r, f.SignInHref, http.StatusSeeOther)
		return
	}
	if f.guest == nil {
		a.notFound(w, r)
		return
	}
	if !a.limits.answers.Allow(f.guest.Person.UID) {
		http.Redirect(w, r, "/dates/"+f.date.UID+"?done=many", http.StatusSeeOther)
		return
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), accounts.GuestCancel{DateUID: f.date.UID})
	switch {
	case errors.Is(err, write.ErrNotAllowed):
		http.Redirect(w, r, "/dates/"+f.date.UID+"?done=gone", http.StatusSeeOther)
		return
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, f.SignInHref, http.StatusSeeOther)
		return
	case err != nil:
		a.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/dates/"+f.date.UID+"?done=guest-cancelled", http.StatusSeeOther)
}
