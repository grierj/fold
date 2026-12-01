package app

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"fold/internal/accounts"
	"fold/internal/policy"
	"fold/internal/write"
)

func (a *App) getTeenAccounts(w http.ResponseWriter, r *http.Request) {
	var list []accounts.TeenReview
	f, ok := a.signedIn(w, r, func(q *sql.Tx, f *pageFacts) error {
		var err error
		list, err = accounts.TeenReviews(r.Context(), q, f.session.Person.Policy())
		return err
	})
	if !ok {
		return
	}
	if !policy.AdultMember(f.session.Person.Policy()) {
		a.notFound(w, r)
		return
	}
	type row struct {
		accounts.TeenReview
		Decline *Dialog
	}
	var rows []row
	for _, v := range list {
		item := row{TeenReview: v}
		if v.CanDecline {
			d := a.declineApplicationDialog(r, v.Name, v.UID, "/teen-accounts/"+v.UID+"/decline")
			d.Hidden = []Hidden{{Name: "version", Value: strconv.FormatInt(v.Version, 10)}}
			item.Decline = &d
		}
		rows = append(rows, item)
	}
	f.Data = struct {
		List   []row
		Status string
	}{rows, map[string]string{
		"verify":   "Relationship confirmed. The guardian can now review the request.",
		"decline":  "Declined. Their application was deleted.",
		"grant":    "Consent saved.",
		"withdraw": "Consent withdrawn. The teen needs fresh approval to sign in.",
		"changed":  "The request changed. Review the current details before deciding.",
	}[r.URL.Query().Get("done")]}
	a.render(w, r, http.StatusOK, "teen_accounts", "", f.page)
}

func (a *App) postTeenDecision(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.signedIn(w, r, nil); !ok {
		return
	}
	version, _ := strconv.ParseInt(r.PostFormValue("version"), 10, 64)
	cmd := accounts.DecideTeen{UID: r.PathValue("uid"), Decision: r.PathValue("decision"), Version: version}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), cmd)
	done := cmd.Decision
	switch {
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
		return
	case errors.Is(err, write.ErrNotAllowed):
		a.notFound(w, r)
		return
	case errors.Is(err, write.ErrConflict):
		done = "changed"
	case err != nil:
		a.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/teen-accounts?done="+done, http.StatusSeeOther)
}
