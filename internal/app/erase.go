package app

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"fold/internal/accounts"
	"fold/internal/backup"
	"fold/internal/groups"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/write"
)

// Deleting an account erases the person (R76, DEC-144): from the profile
// for their own, typing their name, or by an admin from the person's page.

const deletePath = "/profile/delete"

type deleteView struct {
	Done     bool
	KeptDays int         // how long a nightly backup still holds them (R97)
	Blocked  *Notice     // what must happen first
	Code     *LinkButton // an admin gives their code again first
	SignIn   string      // a member signs in again first, by a link to this address
	Name     Field
}

func (a *App) getDeleteAccount(w http.ResponseWriter, r *http.Request) {
	a.showDeleteAccount(w, r, http.StatusOK, "", "")
}

// showDeleteAccount is the page explaining what deleting goes and stays,
// with what must happen first or the form that does it.
func (a *App) showDeleteAccount(w http.ResponseWriter, r *http.Request, status int, typed, problem string) {
	var sole []groups.Group
	var others int
	f, ok := a.signedIn(w, r, func(q *sql.Tx, f *pageFacts) error {
		var err error
		if sole, err = accounts.SoleLed(r.Context(), q, f.session.Person.ID); err != nil {
			return err
		}
		return q.QueryRowContext(r.Context(), `SELECT count(*) FROM people WHERE is_admin = 1 AND status = 'active' AND id <> ?`, f.session.Person.ID).Scan(&others)
	})
	if !ok {
		return
	}
	s, now := f.session, a.clock.Now()
	v := deleteView{KeptDays: backup.Keep, Name: Field{ID: "confirm-name", Name: "name", Label: "Type your name to confirm", Value: typed, Error: problem,
		Hint: "As it shows on your profile: " + s.Person.Name + ".", MaxLength: maxName, Autocomplete: "off", Autofocus: problem != ""}}
	switch {
	case len(sole) > 0:
		v.Blocked = &Notice{Tone: "info", Title: "First, someone else needs to lead your groups",
			Text: "You're the only leader of these. Make another member a leader of each from its members page, or archive one that has finished, and then your account can be deleted."}
		for _, g := range sole {
			v.Blocked.Links = append(v.Blocked.Links, LinkButton{Label: g.Name, Href: "/groups/" + g.UID + "/members"})
		}
	case s.HasAdminRole() && others == 0:
		v.Blocked = &Notice{Tone: "info", Title: "First, the church needs another administrator",
			Text: "You're the only administrator, so your account can't be deleted yet. Make someone else an administrator from their page under Admin, People."}
	case s.HasAdminRole() && !policy.FreshCode(s.CodeAt, now):
		v.Code = &LinkButton{Kind: "primary", Label: "Enter your code", Href: "/second-factor?next=" + url.QueryEscape(deletePath)}
	case !s.HasAdminRole() && !policy.FreshCode(s.SignedInAt, now):
		v.SignIn = s.Person.Email
	}
	f.Data = v
	a.render(w, r, status, "profile_delete", "", f.page)
}

func (a *App) postDeleteAccount(w http.ResponseWriter, r *http.Request) {
	f, ok := a.signedIn(w, r, nil)
	if !ok {
		return
	}
	typed, _ := text(r, "name", maxName)
	switch {
	case !a.limits.profile.Allow(f.session.Person.UID):
		a.showDeleteAccount(w, r, http.StatusUnprocessableEntity, typed, tooMany)
		return
	case !policy.NameConfirms(typed, f.session.Person.Name):
		a.showDeleteAccount(w, r, http.StatusUnprocessableEntity, typed, "Type your name as it shows on your profile.")
		return
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), accounts.Erase{Name: typed, List: a.erased})
	switch {
	case errors.Is(err, write.ErrStaleCode):
		a.askAgain(w, r, deletePath)
	case errors.Is(err, accounts.ErrStaleSignIn), errors.Is(err, write.ErrNotAllowed):
		a.showDeleteAccount(w, r, http.StatusUnprocessableEntity, "", "") // the page says what is needed now
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
	case err != nil:
		a.serverError(w, r, err)
	default:
		a.clearExports(r)
		a.setCookie(w, "session", "", -1)
		a.setCookie(w, "remember", "", -1)
		a.renderPlain(w, r, http.StatusOK, "profile_delete", deleteView{Done: true})
	}
}

// eraseRole is the person page's Delete this person, for an admin looking
// at someone else.
type eraseRole struct {
	Text   string
	Dialog *Dialog
	Ask    *LinkButton // the code first, when it was given too long ago
}

func (a *App) eraseRole(r *http.Request, f pageFacts, p people.Person, soleLeader bool) eraseRole {
	const label = "Delete this person"
	text := "Deleting them erases their name, email, groups, RSVPs, attendance and sign-ins from the site, and can't be undone."
	switch {
	case p.IsAdmin:
		return eraseRole{Text: "They're an administrator. Remove them as one first, which tells them; then they can be deleted."} // R94
	case soleLeader:
		return eraseRole{Text: "They're the only leader of a group, so they can't be deleted yet. Choose who leads it next as you turn their account off, or make someone else a leader on the group's members page."}
	case !policy.FreshCode(f.session.CodeAt, a.clock.Now()):
		return eraseRole{Text: text, Ask: &LinkButton{Kind: "danger-outline", Label: label, Href: "/second-factor?next=" + url.QueryEscape("/admin/people/"+p.UID+"#account")}}
	}
	return eraseRole{Text: text, Dialog: &Dialog{ID: "erase", OpenLabel: label, OpenKind: "danger-outline", Title: "Delete " + p.Name + "?",
		Text: "Their name, email, groups, RSVPs, attendance and sign-ins are erased, and this can't be undone. Announcements they wrote stay, from “a former member”, " +
			"and what they sent stays in the church's sealed record. They get one last email saying so, unless their address can't receive mail, and every administrator is told. Copies kept for recovery hold their details for up to " +
			strconv.Itoa(backup.Keep) + " days, and are never used to bring their account back. Only putting the whole server back from a copy of its disk made before now would.",
		CancelLabel: "Keep them", ConfirmLabel: label, ConfirmKind: "danger", Action: "/admin/people/" + p.UID + "/delete", CSRF: a.csrfToken(r)}}
}

func (a *App) postErasePerson(w http.ResponseWriter, r *http.Request) {
	uid := r.PathValue("uid")
	back := "/admin/people/" + uid + "#account"
	f, ok := a.adminPage(w, r, nil)
	if !ok || !a.needFreshCode(w, r, f, back) {
		return
	}
	if !a.limits.admins.Allow(f.session.Person.UID) {
		a.showAdminPerson(w, r, http.StatusUnprocessableEntity, tooMany, nil)
		return
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), accounts.Erase{PersonUID: uid, List: a.erased})
	switch {
	case errors.Is(err, write.ErrStaleCode):
		a.askAgain(w, r, back)
	case errors.Is(err, write.ErrNotAllowed):
		a.showAdminPerson(w, r, http.StatusUnprocessableEntity, "That could not be done. The page shows how things stand now.", nil)
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
	case err != nil:
		a.serverError(w, r, err)
	default:
		a.clearExports(r)
		http.Redirect(w, r, "/admin/people?done=erased", http.StatusSeeOther)
	}
}

// clearExports deletes the church's data waiting, which may hold the person
// just erased. The erasure owes it in its write, so one that fails here is
// made good by the hourly sweep or the next start.
func (a *App) clearExports(r *http.Request) {
	if err := a.exports.ClearOwed(r.Context(), a.exec); err != nil {
		a.log.Warn("could not delete the church's data waiting after an erasure; the hourly cleanup tries again", "err", err)
	}
}

// afterSignIn is where a sign-in link or code lands: the validated local
// destination saved before signing in (R111), or Home.
func (a *App) afterSignIn(w http.ResponseWriter, r *http.Request) string {
	next := localNextSignIn(a.cookie(r, "next"))
	if a.cookie(r, "next") != "" {
		a.setCookie(w, "next", "", -1)
	}
	if next != "" {
		return next
	}
	return "/?welcome=1"
}
