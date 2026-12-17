package app

import (
	"database/sql"
	"errors"
	"net/http"

	"fold/internal/accounts"
	"fold/internal/announce"
	"fold/internal/groups"
	"fold/internal/write"
)

func (a *App) memberMessage(w http.ResponseWriter, r *http.Request) {
	var to groups.RosterRow
	f, ok := a.loadGroup(w, r, func(q *sql.Tx, f *groupFacts) error {
		var err error
		to, err = groups.MessageRecipient(r.Context(), q, f.viewer(), f.group, f.rel, r.PathValue("person"))
		if errors.Is(err, write.ErrNotAllowed) {
			return nil
		}
		return err
	})
	if !ok {
		return
	}
	if to.ID == 0 {
		a.hidden(w, r, f.pageFacts)
		return
	}
	back := "/groups/" + f.group.UID + "/members"
	show := func(code int, d draft, errs map[string]string, problem string) {
		subject, body := messageFields(d, errs)
		focusFirstError(&subject, &body)
		f.Data = struct {
			Name, Group, Action, Back, Problem string
			Teen                               bool
			Subject, Body                      Field
			Errors                             []FieldError
		}{
			Name: to.Name, Group: f.group.Name, Teen: to.Teen, Back: back, Action: back + "/" + to.UID + "/message",
			Subject: subject, Body: body, Errors: errorSummary(subject, body), Problem: problem,
		}
		a.render(w, r, code, "member_message", "", f.page)
	}
	if r.Method != http.MethodPost {
		show(http.StatusOK, draft{}, nil, "")
		return
	}
	d, errs := readDraft(r)
	if len(errs) > 0 {
		show(http.StatusUnprocessableEntity, d, errs, "")
		return
	}
	if !a.limits.announce.Allow(f.session.Person.UID) {
		show(http.StatusUnprocessableEntity, d, nil, tooMany)
		return
	}
	cmd := announce.MemberMessage{GroupID: f.group.ID, PersonUID: to.UID, Subject: d.subject, Body: d.body}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), cmd)
	switch {
	case errors.Is(err, announce.ErrLimit):
		show(http.StatusUnprocessableEntity, d, nil, "You've sent five messages or announcements to this group in the past day. Please try again later.")
	case errors.Is(err, announce.ErrUnavailable):
		show(http.StatusUnprocessableEntity, d, nil, "This message can’t be delivered right now. Please check with the church office.")
	case a.composeDone(w, r, err):
		http.Redirect(w, r, back+"?done=messaged", http.StatusSeeOther)
	}
}
