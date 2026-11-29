package accounts

import (
	"fold/internal/notices"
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
	// Every session and sign-in link they had ends, so setting up the
	// authenticator app needs a fresh sign-in by email: an old or copied
	// session cannot race them to it.
	for _, q := range []string{
		`UPDATE people SET is_admin = 1, updated_at = ?1, version = version + 1 WHERE id = ?2`,
		`UPDATE sessions SET ended_at = ?1 WHERE person_id = ?2 AND ended_at IS NULL`,
		`UPDATE links SET cancelled_at = ?1 WHERE person_id = ?2 AND purpose IN ('signin', 'welcome') AND used_at IS NULL AND cancelled_at IS NULL`,
	} {
		if _, err := tx.Exec(q, tx.Now.Unix(), target.ID); err != nil {
			return err
		}
	}
	// A change of email waiting for them may be one an admin started (R85),
	// which must not finish on an admin account (R86). They can ask again.
	if _, err := dropPending(tx, target.ID); err != nil {
		return err
	}
	tx.Subject(target.UID)
	// After the change, so the new admin is one of those told.
	return notices.ToAdmins(tx, notices.New{Kind: notices.AdminMade, ActorID: tx.Actor.Person.ID, SubjectID: target.ID})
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
	if _, err := tx.Exec(`UPDATE people SET is_admin = 0, updated_at = ?, version = version + 1 WHERE id = ?`, tx.Now.Unix(), personID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM second_factors WHERE person_id = ?`, personID); err != nil {
		return err
	}
	return forgetBrowsers(tx, personID)
}
