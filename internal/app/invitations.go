package app

import (
	"database/sql"
	"errors"
	"net/http"

	"fold/internal/accounts"
	"fold/internal/policy"
	"fold/internal/write"
)

func (a *App) getGroupInvitations(w http.ResponseWriter, r *http.Request) {
	var list []accounts.SentInvitation
	var allowed bool
	f, ok := a.loadGroup(w, r, func(q *sql.Tx, f *groupFacts) error {
		g := f.group.Policy()
		allowed = policy.CanInvite(f.viewer(), &g, f.rel.Leader(), false)
		if !allowed {
			return nil
		}
		var err error
		list, err = accounts.SentInvitations(r.Context(), q, f.session.Person.ID, f.group.ID, a.clock.Now())
		return err
	})
	if !ok {
		return
	}
	if !allowed {
		a.hidden(w, r, f.pageFacts)
		return
	}
	a.showSentInvitations(w, r, f.pageFacts, list, f.group.Name, LinkButton{
		Kind: "secondary", Label: "Back to members", Href: "/groups/" + f.group.UID + "/members",
	})
}

func (a *App) getAccountInvitations(w http.ResponseWriter, r *http.Request) {
	var list []accounts.SentInvitation
	f, ok := a.adminPage(w, r, func(q *sql.Tx, f *pageFacts) error {
		var err error
		list, err = accounts.SentInvitations(r.Context(), q, f.session.Person.ID, 0, a.clock.Now())
		return err
	})
	if ok {
		a.showSentInvitations(w, r, f, list, "", LinkButton{
			Kind: "secondary", Label: "Back to account requests", Href: "/admin/requests",
		})
	}
}

func (a *App) showSentInvitations(w http.ResponseWriter, r *http.Request, f pageFacts, list []accounts.SentInvitation, group string, back LinkButton) {
	type row struct{ Name, Status, Sent, Expires string }
	var rows []row
	loc := viewerZone(f)
	for _, i := range list {
		item := row{Name: i.Name, Sent: stamp(i.Sent, loc)}
		switch i.State {
		case "open":
			item.Status, item.Expires = "Waiting", stamp(i.Expires, loc)
		case "accepted":
			item.Status = "Accepted"
		case "expired":
			item.Status = "Expired"
		case "cancelled":
			item.Status = "Replaced"
		default:
			item.Status = "Closed"
		}
		rows = append(rows, item)
	}
	f.Data = struct {
		Group string
		Back  LinkButton
		Rows  []row
	}{group, back, rows}
	a.render(w, r, http.StatusOK, "sent_invitations", "", f.page)
}

// The invited person's side of an invitation: by name, from their notice; by
// email, from the emailed link.

func (a *App) getInvitation(w http.ResponseWriter, r *http.Request) {
	var v accounts.Invitation
	var mine bool
	f, ok := a.signedIn(w, r, func(q *sql.Tx, f *pageFacts) error {
		var err error
		v, mine, err = accounts.InvitationForPerson(r.Context(), q, r.PathValue("uid"), f.session.Person.ID, a.clock.Now())
		return err
	})
	if !ok {
		return
	}
	if !mine {
		a.notFound(w, r)
		return
	}
	f.Data = v
	a.render(w, r, http.StatusOK, "invitation", "", f.page)
}

func (a *App) postAnswerInvitation(accept bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := a.signedIn(w, r, nil); !ok {
			return
		}
		c := &accounts.AnswerInvitation{UID: r.PathValue("uid"), Accept: accept}
		err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), c)
		switch {
		case errors.Is(err, write.ErrNotAllowed):
			// Answered, expired, or the inviter may no longer invite: the
			// page says how it stands.
			http.Redirect(w, r, "/invitations/"+r.PathValue("uid"), http.StatusSeeOther)
			return
		case errors.Is(err, write.ErrSignedOut):
			http.Redirect(w, r, "/signin", http.StatusSeeOther)
			return
		case err != nil:
			a.serverError(w, r, err)
			return
		}
		if accept && c.Group == "" {
			http.Redirect(w, r, "/invitations/"+r.PathValue("uid"), http.StatusSeeOther)
			return
		}
		if accept {
			http.Redirect(w, r, "/groups/"+c.Group+"?done=joined", http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, "/notices", http.StatusSeeOther)
	}
}

type redeemPage struct {
	accounts.Invitation
	Name   Field
	Ages   []Choice
	Errors []FieldError
	Action string
}

func (a *App) redeemForm(v accounts.Invitation, token, name, age string, errs map[string]string) redeemPage {
	p := redeemPage{Invitation: v, Action: "/invite/" + token,
		Name: Field{ID: "name", Name: "name", Label: "Your name", Hint: "As people at church know you.", Value: name,
			MaxLength: maxName, Required: true, Autocomplete: "name", Error: errs["name"]},
		Ages: []Choice{
			{ID: "age-adult", Name: "age", Type: "radio", Value: "adult", Label: "I am 18 or older", Checked: age == "adult", Error: errs["age"]},
			{ID: "age-young", Name: "age", Type: "radio", Value: "young", Label: "I am under 18", Checked: age == "young"},
		}}
	p.Errors = errorSummary(p.Name)
	if errs["age"] != "" {
		p.Errors = append(p.Errors, FieldError{ID: "age-adult", Message: errs["age"]})
	}
	return p
}

func (a *App) getRedeem(w http.ResponseWriter, r *http.Request) {
	a.showRedeem(w, r, "", "", nil)
}

func (a *App) showRedeem(w http.ResponseWriter, r *http.Request, name, age string, errs map[string]string) {
	token := r.PathValue("token")
	var v accounts.Invitation
	var found bool
	var f pageFacts
	err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
		var err error
		if f, err = a.load(r.Context(), r, q); err != nil {
			return err
		}
		v, found, err = accounts.InvitationForToken(r.Context(), q, token, a.clock.Now())
		return err
	})
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if !found {
		v = accounts.Invitation{}
	}
	status := http.StatusOK
	if len(errs) > 0 {
		status = http.StatusUnprocessableEntity
	} else {
		name = v.Name
	}
	f.Data = a.redeemForm(v, token, name, age, errs)
	a.render(w, r, status, "redeem", "", f.page)
}

func (a *App) postRedeem(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	name, okName := text(r, "name", maxName)
	age := r.PostFormValue("age")
	errs := map[string]string{}
	if !okName || name == "" {
		errs["name"] = "Enter your name."
	}
	if age != "adult" && age != "young" {
		errs["age"] = "Choose whether you are 18 or older."
	}
	if age == "young" {
		delete(errs, "name") // nothing will be kept, so no name is needed
	}
	if len(errs) > 0 {
		a.showRedeem(w, r, name, age, errs)
		return
	}
	c := &accounts.RedeemInvitation{Token: token, Name: name, Adult: age == "adult"}
	err := a.exec.Run(r.Context(), write.Anonymous(), c)
	switch {
	case errors.Is(err, write.ErrNotAllowed):
		a.getRedeem(w, r) // used, replaced, expired, or the inviter may no longer invite
		return
	case err != nil:
		a.serverError(w, r, err)
		return
	}
	if !c.Adult {
		http.Redirect(w, r, "/request", http.StatusSeeOther)
		return
	}
	a.setCookie(w, "session", c.SessionToken, accounts.SessionLife)
	if c.Group != "" {
		http.Redirect(w, r, "/groups/"+c.Group+"?done=joined", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/?welcome=1", http.StatusSeeOther)
}

func (a *App) postDecideInvitation(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.adminPage(w, r, nil); !ok {
		return
	}
	decision := r.PostFormValue("decision")
	if decision != "approve" && decision != "decline" {
		a.notFound(w, r)
		return
	}
	approve := decision == "approve"
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), accounts.DecideTeenInvitation{UID: r.PathValue("uid"), Approve: approve})
	done := "rejected"
	switch {
	case errors.Is(err, write.ErrNotAllowed), errors.Is(err, write.ErrSignedOut):
		done = "gone"
	case err != nil:
		a.serverError(w, r, err)
		return
	case approve:
		done = "joined"
	}
	http.Redirect(w, r, "/admin/requests?done="+done, http.StatusSeeOther)
}
