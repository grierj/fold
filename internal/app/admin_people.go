package app

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"fold/internal/accounts"
	"fold/internal/db"
	"fold/internal/groups"
	"fold/internal/mail"
	"fold/internal/notices"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/write"
)

// Admin people pages: find a person, disable or enable their account, and choose
// a successor for any group they alone lead.

// peopleAlertFrom is the single predicate shared by the People nav badge and
// the Needs attention section on /admin/people so the badge count always
// matches the people shown. Pending accounts belong on Account requests or
// Teen accounts, and disabled accounts receive no email.
const peopleAlertFrom = `FROM live_mail_stops s JOIN people p ON p.id = s.person_id WHERE s.kind = 'bounce' AND p.status IN ('active', 'guest')`

type personRow struct {
	UID, Name, Email, Status string
	Admin, Guest, Bouncing   bool
}

func findPeople(ctx context.Context, q db.Querier, search string, limit int) ([]personRow, error) {
	query := `SELECT uid, name, email, status, is_admin, 'guest' IN (status, coalesce(disabled_from, '')),
		EXISTS (SELECT 1 FROM live_mail_stops s WHERE s.person_id = people.id AND s.kind = 'bounce')
		FROM people WHERE status IN ('active', 'disabled', 'guest')`
	var args []any
	if search != "" {
		query += ` AND (name LIKE ? ESCAPE '\' OR email LIKE ? ESCAPE '\')`
		like := "%" + groups.EscapeLike(search) + "%"
		args = append(args, like, like)
	}
	query += ` ORDER BY name COLLATE NOCASE LIMIT ?`
	args = append(args, limit)
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []personRow
	for rows.Next() {
		var p personRow
		if err := rows.Scan(&p.UID, &p.Name, &p.Email, &p.Status, &p.Admin, &p.Guest, &p.Bouncing); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

type personAlert struct {
	UID, Name, Email string
	Admin, Guest     bool
	Summary          string
}

func findPeopleAlerts(ctx context.Context, q db.Querier, zone *time.Location, limit int) ([]personAlert, error) {
	rows, err := q.QueryContext(ctx, `SELECT p.uid, p.name, p.email, p.is_admin, p.status = 'guest',
		coalesce(min(CASE WHEN s.stream = 'transactional' THEN s.since END), min(s.since)),
		min(s.stream = 'broadcast') `+peopleAlertFrom+`
		GROUP BY p.id
		ORDER BY min(s.stream = 'broadcast'), p.name COLLATE NOCASE
		LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []personAlert
	for rows.Next() {
		var p personAlert
		var since int64
		var broadcastOnly bool
		if err := rows.Scan(&p.UID, &p.Name, &p.Email, &p.Admin, &p.Guest, &since, &broadcastOnly); err != nil {
			return nil, err
		}
		day := time.Unix(since, 0).In(zone).Format("Mon, Jan 2, 2006")
		if broadcastOnly {
			p.Summary = "Announcements and reminders bouncing since " + day + ". Sign-in links and notices still go."
		} else {
			p.Summary = "Email bouncing since " + day + ". The site has stopped emailing them, sign-in links included."
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (a *App) getAdminPeople(w http.ResponseWriter, r *http.Request) {
	search := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(search) > 100 {
		search = search[:100]
	}
	var alerts []personAlert
	var moreAlerts int
	var list []personRow
	f, ok := a.adminPage(w, r, func(q *sql.Tx, f *pageFacts) error {
		var err error
		if search == "" && f.Viewer.Admin.Bouncing > 0 {
			if alerts, err = findPeopleAlerts(r.Context(), q, viewerZone(*f), 50); err != nil {
				return err
			}
			if f.Viewer.Admin.Bouncing > len(alerts) {
				moreAlerts = f.Viewer.Admin.Bouncing - len(alerts)
			}
		}
		list, err = findPeople(r.Context(), q, search, 200)
		return err
	})
	if !ok {
		return
	}
	f.Data = struct {
		Alerts     []personAlert
		MoreAlerts int
		People     []personRow
		Search     Field
		Query      string
		Status     string
	}{alerts, moreAlerts, list, Field{ID: "q", Name: "q", Label: "Find a person", Hint: "By name or email.", Type: "search", Value: search, MaxLength: 100}, search,
		map[string]string{"erased": "Deleted. They're erased from the site, and every administrator has been told."}[r.URL.Query().Get("done")]}
	a.render(w, r, http.StatusOK, "admin_people", "", f.page)
}

type successorChoice struct {
	Group   groups.Group
	Choices []Choice
	Error   string
}

func (a *App) getAdminPerson(w http.ResponseWriter, r *http.Request) {
	a.showAdminPerson(w, r, http.StatusOK, "", nil)
}

func (a *App) showAdminPerson(w http.ResponseWriter, r *http.Request, status int, msg string, missing map[string]bool) {
	a.showAdminPersonWith(w, r, status, msg, missing, "", "")
}

// showAdminPersonWith is the person page with the new address an admin
// typed to start their change of email, and what is wrong with it.
func (a *App) showAdminPersonWith(w http.ResponseWriter, r *http.Request, status int, msg string, missing map[string]bool, newEmail, emailErr string) {
	var p people.Person
	var mine []groups.Listed
	var succession []successorChoice
	var stops notices.Stops
	var otherAdmins int
	found, guest, live := false, false, false
	f, ok := a.adminPage(w, r, func(q *sql.Tx, f *pageFacts) error {
		var id int64
		err := q.QueryRowContext(r.Context(), `SELECT id, 'guest' IN (status, coalesce(disabled_from, '')) FROM people WHERE uid = ? AND (status IN ('active', 'disabled', 'guest') OR (status='pending' AND teen_birth_date IS NOT NULL))`,
			r.PathValue("uid")).Scan(&id, &guest)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		if p, err = people.ByID(r.Context(), q, id); err != nil {
			return err
		}
		if mine, err = groups.Mine(r.Context(), q, groups.Viewer{ID: p.ID, Admin: p.IsAdmin}, a.clock.Now()); err != nil {
			return err
		}
		if stops, err = notices.StopsOf(r.Context(), q, p.ID); err != nil {
			return err
		}
		if err := q.QueryRowContext(r.Context(), `SELECT count(*) FROM people WHERE is_admin = 1 AND status = 'active' AND id <> ?`, p.ID).Scan(&otherAdmins); err != nil {
			return err
		}
		if live, err = accounts.HasSecondFactor(r.Context(), q, p.ID); err != nil {
			return err
		}
		sole, err := accounts.SoleLed(r.Context(), q, p.ID)
		if err != nil {
			return err
		}
		for _, g := range sole {
			sc := successorChoice{Group: g}
			if missing[g.UID] {
				sc.Error = "Choose who leads " + g.Name + " next."
			}
			rows, err := q.QueryContext(r.Context(), `SELECT p.uid, p.name, p.is_admin, EXISTS (SELECT 1 FROM active_memberships am WHERE am.group_id = ? AND am.person_id = p.id)
				FROM people p WHERE p.status = 'active' AND p.teen_birth_date IS NULL AND p.id <> ?
				AND (p.is_admin = 1 OR EXISTS (SELECT 1 FROM active_memberships am WHERE am.group_id = ? AND am.person_id = p.id))
				ORDER BY p.name COLLATE NOCASE`, g.ID, p.ID, g.ID)
			if err != nil {
				return err
			}
			for rows.Next() {
				var uid, name string
				var admin, member bool
				if err := rows.Scan(&uid, &name, &admin, &member); err != nil {
					rows.Close()
					return err
				}
				hint := "A member of the group"
				if !member {
					hint = "An administrator"
				}
				sc.Choices = append(sc.Choices, Choice{ID: "succ-" + g.UID + "-" + uid, Name: "successor-" + g.UID, Type: "radio", Value: uid, Label: name, Hint: hint})
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			succession = append(succession, sc)
		}
		return nil
	})
	if !ok {
		return
	}
	if !found {
		a.notFound(w, r)
		return
	}
	self := f.session.Person.ID == p.ID
	f.Data = struct {
		Person       people.Person
		Groups       []groupItem
		Succession   []successorChoice
		Stops        []stopView // a bounce or a spam complaint, or their own unsubscribe
		Admin        adminRole
		SecondFactor *secondFactorRole // another admin's
		EmailStart   *Field            // an admin starting their change of email
		Erase        eraseRole
		Self         bool
		Guest        bool // a guest, or one turned off
		Message      string
		Status       string
	}{p, groupItems(mine, viewerZone(f), a.clock.Now()), succession, a.stopViews(r, f, p.UID, stops), a.adminRole(r, f, p, guest, otherAdmins), a.secondFactorRole(r, f, p, live), emailStartField(f, p, newEmail, emailErr), a.eraseRole(r, f, p, len(succession) > 0), self, guest, msg, map[string]string{
		"waiting":                          "Their account is ready for consent review. They can sign in once their guardian and an administrator have agreed.",
		"disabled":                         "Disabled. They've been signed out and can't sign in until you turn their account on again. Any seats they held went to the next people waiting.",
		"enabled":                          "Turned on again. Their groups are back as they were, and their answers too where there's room. If a date they said Going to is full now, they've been told to ask a leader.",
		"cleared-" + notices.StopBounce:    "Cleared. The site emails them again.",
		"cleared-" + notices.StopComplaint: "Cleared. They get the email their settings allow again.",
		"made-admin":                       "Saved. They're an administrator now, and every administrator has been told.",
		"removed-admin":                    "Saved. They're no longer an administrator, and every administrator has been told.",
		"email-started":                    "Sent. Nothing changes until they open the link we emailed to the new address. Every administrator has been told.",
		"second-factor-reset":              "Reset. They've been signed out everywhere and set up their authenticator app again the next time they open an admin page. They and every administrator have been told.",
	}[r.URL.Query().Get("done")]}
	a.render(w, r, status, "admin_person", "", f.page)
}

func (a *App) postDisable(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.adminPage(w, r, nil); !ok {
		return
	}
	uid := r.PathValue("uid")
	succ := map[string]string{}
	for k, v := range r.PostForm {
		if g, ok := strings.CutPrefix(k, "successor-"); ok && len(v) == 1 && v[0] != "" {
			succ[g] = v[0]
		}
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), accounts.Disable{PersonUID: uid, Successors: succ})
	switch {
	case errors.Is(err, write.ErrNotAllowed):
		// Say what is missing: a successor for each group they alone lead,
		// or why it can't be done at all.
		missing := map[string]bool{}
		var msg string
		if err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
			var id int64
			var admin bool
			if err := q.QueryRowContext(r.Context(), `SELECT id, is_admin FROM people WHERE uid = ?`, uid).Scan(&id, &admin); err != nil {
				return err
			}
			sole, err := accounts.SoleLed(r.Context(), q, id)
			if err != nil {
				return err
			}
			for _, g := range sole {
				if succ[g.UID] == "" {
					missing[g.UID] = true
				}
			}
			switch {
			case len(missing) > 0:
				msg = "Choose who leads each group they alone lead, then disable."
			case admin:
				msg = "They're the only active administrator, or it's your own account, so it can't be disabled. Make someone else an administrator first."
			default:
				msg = "That could not be done. The page shows how things stand now."
			}
			return nil
		}); err != nil && !errors.Is(err, sql.ErrNoRows) {
			a.serverError(w, r, err)
			return
		}
		a.showAdminPerson(w, r, http.StatusUnprocessableEntity, msg, missing)
		return
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
		return
	case err != nil:
		a.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/admin/people/"+uid+"?done=disabled", http.StatusSeeOther)
}

func (a *App) postEnable(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.adminPage(w, r, nil); !ok {
		return
	}
	uid := r.PathValue("uid")
	c := &accounts.Enable{PersonUID: uid}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), c)
	done := "?done=enabled"
	switch {
	case errors.Is(err, write.ErrNotAllowed):
		done = "" // already on: the page shows how it stands
	case c.Waiting:
		done = "?done=waiting"
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
		return
	case err != nil:
		a.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/admin/people/"+uid+done, http.StatusSeeOther)
}

// adminRole is the person page's Administrator section: Make an admin, or Remove
// as admin, each behind a dialog, as policy allows.
type adminRole struct {
	Show         bool
	Text         string
	Make, Remove *Dialog
}

func (a *App) adminRole(r *http.Request, f pageFacts, p people.Person, guest bool, otherAdmins int) adminRole {
	viewer, self := f.session.Person.Policy(), f.session.Person.ID == p.ID
	action := "/admin/people/" + p.UID + "/admin/"
	switch {
	case guest:
		return adminRole{}
	case policy.CanMakeAdmin(viewer, p.Policy()):
		return adminRole{Show: true, Text: "Administrators approve accounts and groups, see everyone's email and every group, and change the site's settings.",
			Make: &Dialog{ID: "admin-make", OpenLabel: "Make an admin", OpenKind: "secondary", Title: "Make " + p.Name + " an administrator?",
				Text:        "They'll approve accounts and groups, see everyone's email and every group, and change the site's settings. Every administrator is told, and so are they.",
				CancelLabel: "Not now", ConfirmLabel: "Make an admin", ConfirmKind: "primary", Action: action + "make", CSRF: a.csrfToken(r)}}
	case policy.CanRemoveAdmin(viewer, &policy.Person{ID: p.ID, Admin: p.IsAdmin}, otherAdmins):
		d := &Dialog{ID: "admin-remove", OpenLabel: "Remove as admin", OpenKind: "danger-outline", Title: "Remove " + p.Name + " as an administrator?",
			Text:        "They keep their account and their groups, and can no longer open the admin pages. Every administrator is told, and so are they.",
			CancelLabel: "Keep them", ConfirmLabel: "Remove as admin", ConfirmKind: "danger", Action: action + "remove", CSRF: a.csrfToken(r)}
		text := "They're an administrator."
		if self {
			d.Title, d.CancelLabel = "Stop being an administrator?", "Stay one"
			d.Text = "You keep your account and your groups, and can no longer open the admin pages. Every administrator is told."
			text = "You're an administrator."
		}
		return adminRole{Show: true, Text: text, Remove: d}
	case self && p.IsAdmin:
		return adminRole{Show: true, Text: "You're the only administrator, so you can't stop being one. Make someone else an administrator first."}
	}
	return adminRole{}
}

func (a *App) postAdminRole(grant bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f, ok := a.adminPage(w, r, nil)
		if !ok {
			return
		}
		uid := r.PathValue("uid")
		if !a.limits.admins.Allow(f.session.Person.UID) {
			a.showAdminPerson(w, r, http.StatusUnprocessableEntity, tooMany, nil)
			return
		}
		var c write.Command = accounts.RemoveAdmin{PersonUID: uid}
		done := "removed-admin"
		if grant {
			c, done = accounts.MakeAdmin{PersonUID: uid}, "made-admin"
		}
		err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), c)
		if err == nil && !grant {
			if err := a.exports.Remove(uid); err != nil {
				a.log.Error("remove former administrator export", "err", err)
			}
		}
		switch {
		case errors.Is(err, write.ErrNotAllowed):
			a.showAdminPerson(w, r, http.StatusUnprocessableEntity, "That could not be done. The page shows how things stand now.", nil)
		case errors.Is(err, write.ErrSignedOut):
			http.Redirect(w, r, "/signin", http.StatusSeeOther)
		case err != nil:
			a.serverError(w, r, err)
		case !grant && uid == f.session.Person.UID:
			// The admin pages are closed to them now.
			http.Redirect(w, r, "/profile?done=not-admin", http.StatusSeeOther)
		default:
			http.Redirect(w, r, "/admin/people/"+uid+"?done="+done, http.StatusSeeOther)
		}
	}
}

// emailStartField is the new address an admin types when someone's old inbox is
// gone, or nil where policy does not offer it.
func emailStartField(f pageFacts, p people.Person, value, problem string) *Field {
	if !policy.CanStartEmailChange(f.session.Person.Policy(), p.Policy()) {
		return nil
	}
	return &Field{ID: "start-email", Name: "email", Label: "Their new email", Type: "email", Value: value, Error: problem,
		Hint: "We'll email a link to it, and nothing changes until they open it there.", MaxLength: maxEmail, Autocomplete: "off", Autofocus: problem != ""}
}

// postStartEmailChange is an admin starting someone's change of email when their
// old inbox is gone. It answers the same whether or not the new address is
// someone's, and shows no link.
func (a *App) postStartEmailChange(w http.ResponseWriter, r *http.Request) {
	f, ok := a.adminPage(w, r, nil)
	if !ok {
		return
	}
	uid := r.PathValue("uid")
	raw, okText := text(r, "email", maxEmail)
	email := people.NormalizeEmail(raw)
	var problem string
	switch {
	case !okText || !mail.ValidAddress(email):
		problem = "Enter an email address like name@example.org."
	case !a.limits.emailStart.Allow(f.session.Person.UID) || !a.limits.emailAddress.Allow(a.inboxKey(email)):
		problem = tooMany
	}
	if problem == "" {
		err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), accounts.StartEmailChange{PersonUID: uid, Email: email})
		switch {
		case errors.Is(err, write.ErrSignedOut):
			http.Redirect(w, r, "/signin", http.StatusSeeOther)
			return
		case errors.Is(err, write.ErrNotAllowed):
			problem = "That could not be saved. Check it isn't the address they have now, and try again."
		case err != nil:
			a.serverError(w, r, err)
			return
		default:
			http.Redirect(w, r, "/admin/people/"+uid+"?done=email-started", http.StatusSeeOther)
			return
		}
	}
	a.showAdminPersonWith(w, r, http.StatusUnprocessableEntity, "", nil, raw, problem)
}
