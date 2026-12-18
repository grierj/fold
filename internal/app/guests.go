package app

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"fold/internal/accounts"
	"fold/internal/events"
	"fold/internal/httpx"
	"fold/internal/mail"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/signups"
	"fold/internal/write"
)

// A stranger on a public date RSVPs or signs up as a guest: a short form, one answer for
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
	SlotUID     string
	Slot        signupSlot
	Errors      []FieldError
}

func (a *App) guestFormView(f eventFacts, slot signups.Slot, c accounts.RequestGuest, adult bool, errs map[string]string) guestForm {
	v := guestForm{Invitation: a.guestInvitation(f),
		Name: Field{ID: "name", Name: "name", Label: "Your name", Hint: "So the people running it know who's coming.", Value: c.Name,
			Autocomplete: "name", MaxLength: maxName, Required: true, Error: errs["name"]},
		Email: Field{ID: "email", Name: "email", Label: "Your email", Hint: "We'll email you a link to confirm your RSVP.",
			Type: "email", Value: c.Email, Autocomplete: "email", MaxLength: maxEmail, Required: true, Error: errs["email"]},
		Adult: Choice{ID: "adult", Name: "adult", Type: "checkbox", Value: "yes", Label: "I am 18 or older", Checked: adult, Error: errs["adult"]}}
	if slot.UID != "" {
		claim := newClaimForm(f, slot, true)
		claim.Note.Value, claim.Note.Error = c.Note, errs["note"]
		if policy.ValidClaimQuantity(c.Quantity) {
			claim.Quantity.Value = strconv.Itoa(c.Quantity)
		}
		claim.Quantity.Error = errs["quantity"]
		claim.AlsoGoing.Checked = c.AlsoGoing
		v.SlotUID = slot.UID
		v.Slot = signupSlot{Title: slot.Title, Note: slot.Note, Summary: slotSummary(slot), Claim: &claim}
		v.Email.Hint = "We'll email you a link to confirm your sign-up."
	}
	if errs == nil {
		v.Name.Autofocus = true
	} else if claim := v.Slot.Claim; claim != nil {
		focusFirstError(&v.Name, &v.Email, &claim.Note, &claim.Quantity)
	} else {
		focusFirstError(&v.Name, &v.Email)
	}
	v.Errors = errorSummary(v.Name, v.Email)
	if errs["adult"] != "" {
		v.Errors = append(v.Errors, FieldError{ID: "adult", Message: errs["adult"]})
	}
	if claim := v.Slot.Claim; claim != nil {
		v.Errors = append(v.Errors, errorSummary(claim.Note, claim.Quantity)...)
	}
	return v
}

// A missing slot parameter is an RSVP. An empty or stale one must never
// silently turn a sign-up into an RSVP.
func (a *App) guestTarget(w http.ResponseWriter, r *http.Request) (eventFacts, signups.Slot, bool) {
	var slot signups.Slot
	params := r.URL.Query()
	if r.Method == http.MethodPost {
		params = r.Form
	}
	f, ok := a.loadEvent(w, r, true, func(q *sql.Tx, f *eventFacts) error {
		if len(params["slot"]) != 1 || !a.guestOpen(*f) {
			return nil
		}
		var err error
		slot, err = signups.GuestSlot(r.Context(), q, f.date.ID, params.Get("slot"))
		return err
	})
	if !ok {
		return f, slot, false
	}
	if !a.guestOpen(f) {
		http.Redirect(w, r, "/dates/"+f.date.UID, http.StatusSeeOther)
		return f, slot, false
	}
	if params.Has("slot") && (slot.UID == "" || !policy.SlotHasRoom(slot.Needed, slot.Claimed, 1)) {
		http.Redirect(w, r, "/dates/"+f.date.UID+"?signup=full#signup", http.StatusSeeOther)
		return f, slot, false
	}
	return f, slot, true
}

func (a *App) getGuest(w http.ResponseWriter, r *http.Request) {
	f, slot, ok := a.guestTarget(w, r)
	if !ok {
		return
	}
	f.Data = a.guestFormView(f, slot, accounts.RequestGuest{AlsoGoing: true}, false, nil)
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
	f, slot, ok := a.guestTarget(w, r)
	if !ok {
		return
	}
	c := accounts.RequestGuest{Name: name, Email: email, DateUID: f.date.UID, SlotUID: slot.UID}
	if slot.UID != "" {
		c.AlsoGoing = r.PostFormValue("also_going") == "yes"
		c.Note, ok = text(r, "note", policy.MaxClaimNote)
		if !ok {
			c.Note = ""
			errs["note"] = "That note is too long or has characters we can't use."
		}
		c.Quantity = 1
		if r.PostForm.Has("quantity") {
			c.Quantity = signupNumber(r, "quantity")
		}
		if !policy.ValidClaimQuantity(c.Quantity) && slot.Needed-slot.Claimed != 1 {
			errs["quantity"] = signupWarnings["quantity"]
		} else if !policy.SlotHasRoom(slot.Needed, slot.Claimed, c.Quantity) {
			http.Redirect(w, r, "/dates/"+f.date.UID+"?signup=full#signup", http.StatusSeeOther)
			return
		}
	}
	if len(errs) > 0 {
		if !nameOK {
			c.Name = ""
		}
		if !emailOK {
			raw = ""
		}
		c.Email = raw
		f.Data = a.guestFormView(f, slot, c, adult, errs)
		a.render(w, r, http.StatusUnprocessableEntity, "guest_form", "", f.page)
		return
	}
	a.markDevice(w, email)
	if a.allowStrangerMail(r, email) && a.limits.guests.Allow("site") {
		a.queue.Add(c)
	}
	f.Data = struct {
		Email      string
		Invitation guestInvitation
		SlotUID    string
		AlsoGoing  bool
	}{email, a.guestInvitation(f), slot.UID, c.AlsoGoing}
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
		next := "?done=guest"
		if c.Signup {
			done := "signed"
			switch {
			case !c.ClaimOK:
				done = "full"
			case c.RSVPWaiting:
				done = "waiting"
			case c.RSVPWritten:
				done = "going"
			}
			next = "?signup=" + done + "#signup"
		}
		http.Redirect(w, r, "/dates/"+c.DateUID+next, http.StatusSeeOther)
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
	if c.Signup {
		lp.Title, lp.Text = "Your sign-up couldn't be saved", "Please get in touch with the church to sign up."
		if c.Outcome == policy.ConfirmDateGone {
			lp.Text = "This date is no longer taking sign-ups. Nothing about you was kept."
		}
	}
	f.Data = lp
	a.render(w, r, http.StatusOK, "link", "", f.page)
}

// A manage link shows one person’s RSVP and sign-ups on this date only.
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
	answer := ""
	if m.Answer == policy.AnswerGoing {
		answer = "You're going."
	}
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
		Fee                 feeView
		Title, Place, Cover string
		Day, When, ZoneLine string
		Answer              string
		Claims              []signups.Mine
		Cancelled, CanClaim bool
		Action, DateUID     string
	}{
		Fee: feeDescription(e, m.FeeStatus, false), Works: true, Title: e.Title, Place: d.EffectivePlace(e), Cover: coverFor(e.Title),
		Day: longDay(start), When: timeSpan(start, end, a.clock.Now().In(loc)),
		ZoneLine: "Times are in " + events.ZoneCity(loc.String()) + " time.", Answer: answer, Claims: m.Claims,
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
	remove := &accounts.CancelClaimByManageLink{Token: token, ClaimUID: r.PostFormValue("claim")}
	var cmd write.Command
	action := r.PostFormValue("action")
	switch action {
	case "claim":
		cmd = accounts.ClaimByManageLink{Token: token}
	case "cancel_claim":
		cmd = remove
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
	if action == "claim" || (err == nil && (cancel.StillWorks || remove.StillWorks)) {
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
	if action == "cancel_claim" {
		f.Data = linkPage{State: linkOutcome, Title: "Removed from the sign-up list", Text: "Thanks for letting us know. You can sign up again from the date page.",
			Next: &LinkButton{Kind: "primary", Label: "Back to the date", Href: "/dates/" + remove.DateUID}}
	}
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
