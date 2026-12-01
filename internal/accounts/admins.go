package accounts

import (
	"errors"

	"fold/internal/auditreq"
	"fold/internal/notices"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/write"
)

// Making and removing admins (R77). Each tells every admin, and the person
// it is about, at the bell and by email.

// MakeAdmin makes an active adult member an admin.
type MakeAdmin struct{ PersonUID string }

func (MakeAdmin) Action() string { return "admin.make" }

func (c MakeAdmin) Apply(tx *write.Tx) error {
	if tx.Actor.Person == nil {
		return write.ErrNotAllowed
	}
	target, err := byUID(tx, c.PersonUID)
	if err != nil {
		return err
	}
	if !policy.CanMakeAdmin(tx.Actor.Person.Policy(), target.Policy()) {
		return write.ErrNotAllowed
	}
	if err := makeAdmin(tx, target.ID); err != nil {
		return err
	}
	tx.Subject(target.UID)
	// After the change, so the new admin is one of those told.
	return notices.ToAdmins(tx, notices.New{Kind: notices.AdminMade, ActorID: tx.Actor.Person.ID, SubjectID: target.ID})
}

// ServerMakeAdmin is fold make-admin, for a church left with no admin
// (a restore that erased the last one again). It makes an active adult
// member an admin as MakeAdmin does, and changes nothing for an address
// nobody such has, which the server's answer does not reveal.
type ServerMakeAdmin struct{ Email string }

func (ServerMakeAdmin) Action() string { return "admin.make" }

func (c ServerMakeAdmin) Apply(tx *write.Tx) error {
	if !tx.Actor.IsSystem() {
		return write.ErrNotAllowed
	}
	p, err := people.ByEmail(tx.Context(), tx, people.NormalizeEmail(c.Email))
	if t := p.Policy(); errors.Is(err, people.ErrNotFound) || (err == nil && (t == nil || t.Inactive || t.Teen || t.Admin)) {
		return write.ErrNothing
	}
	if err != nil {
		return err
	}
	if err := makeAdmin(tx, p.ID); err != nil {
		return err
	}
	tx.Subject(p.UID)
	tx.Detail("from", "server")
	return notices.ToAdmins(tx, notices.New{Kind: notices.AdminMadeFromServer, SubjectID: p.ID})
}

// makeAdmin gives the role. Every session and sign-in link they had ends,
// so setting up the authenticator app needs a fresh sign-in by email: an
// old or copied session cannot race them to it.
func makeAdmin(tx *write.Tx, personID int64) error {
	for _, q := range []string{
		`UPDATE people SET is_admin = 1, admin_since = ?1, updated_at = ?1, version = version + 1 WHERE id = ?2`,
		`UPDATE sessions SET ended_at = ?1 WHERE person_id = ?2 AND ended_at IS NULL`,
		`UPDATE links SET cancelled_at = ?1 WHERE person_id = ?2 AND purpose IN ('signin', 'welcome') AND used_at IS NULL AND cancelled_at IS NULL`,
	} {
		if _, err := tx.Exec(q, tx.Now.Unix(), personID); err != nil {
			return err
		}
	}
	// A change of email waiting for them may be one an admin started (R85),
	// which must not finish on an admin account (R86). They can ask again.
	_, err := dropPending(tx, personID)
	return err
}

// RemoveAdmin takes an admin's role away, never from the last one. They
// stay a member; their next request reaches no admin page, since every
// page and command loads them fresh.
type RemoveAdmin struct{ PersonUID string }

func (RemoveAdmin) Action() string { return "admin.remove" }

func (c RemoveAdmin) Apply(tx *write.Tx) error {
	if tx.Actor.Person == nil {
		return write.ErrNotAllowed
	}
	target, err := byUID(tx, c.PersonUID)
	if err != nil {
		return err
	}
	var others int
	if err := tx.QueryRow(`SELECT count(*) FROM people WHERE is_admin = 1 AND status = 'active' AND id <> ?`, target.ID).Scan(&others); err != nil {
		return err
	}
	// The target as an account: a turned-off admin's role can be removed
	// too, though policy sees them as inactive everywhere else.
	whom := &policy.Person{ID: target.ID, Admin: target.IsAdmin}
	if target.Guest() || !policy.CanRemoveAdmin(tx.Actor.Person.Policy(), whom, others) {
		return write.ErrNotAllowed
	}
	if err := endAdmin(tx, target.ID); err != nil {
		return err
	}
	tx.Subject(target.UID)
	n := notices.New{Kind: notices.AdminRemoved, ActorID: tx.Actor.Person.ID, SubjectID: target.ID}
	if err := notices.ToAdmins(tx, n); err != nil {
		return err
	}
	n.PersonID = target.ID
	return notices.Add(tx, n)
}

// endAdmin is everything that ends with being an admin: the role, the
// authenticator app's secret and recovery codes, and the browsers
// remembered for its code. Made an admin again, they set it up again, and
// no earlier code counts for the new one.
func endAdmin(tx *write.Tx, personID int64) error {
	if err := auditreq.AskerGone(tx, personID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE people SET is_admin = 0, admin_since = NULL, updated_at = ?, version = version + 1 WHERE id = ?`, tx.Now.Unix(), personID); err != nil {
		return err
	}
	// An open invitation can still be a leader's invitation. The teen
	// needs a current administrator's agreement before joining from it.
	if _, err := tx.Exec(`UPDATE invitations SET teen_agreement=NULL WHERE inviter_id=? AND state='open' AND teen_agreement='admin'`, personID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM second_factors WHERE person_id = ?`, personID); err != nil {
		return err
	}
	return forgetBrowsers(tx, personID)
}
