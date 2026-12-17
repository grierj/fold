package signups

import (
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"fold/internal/answers"
	"fold/internal/events"
	"fold/internal/notices"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/write"
)

func (*Claim) Action() string { return "signup.claim" }

func (c *Claim) Apply(tx *write.Tx) error {
	a, err := forActor(tx, c.DateUID)
	if err != nil {
		return err
	}
	if !a.canClaim() {
		return write.ErrNotAllowed
	}
	slot, err := slotByUID(tx, a.date.ID, c.SlotUID)
	if err != nil {
		return err
	}
	c.RSVPWritten, c.RSVPWaiting = false, false
	c.ClaimUID, err = insertClaim(tx, a.date, slot, a.person.ID, "", 0, c.Quantity, c.Note)
	if err != nil || !c.AlsoGoing {
		return err
	}
	n, err := AlsoGoing(tx, a.person.ID, a.date.ID)
	c.RSVPWritten, c.RSVPWaiting = n.Written > 0, n.Waiting > 0
	return err
}

// AlsoGoing applies the optional RSVP on a date the person may answer.
func AlsoGoing(tx *write.Tx, personID, dateID int64) (answers.Result, error) {
	was, err := answers.Mine(tx.Context(), tx, dateID, personID)
	if err != nil || was == policy.AnswerGoing {
		return answers.Result{}, err
	}
	n, err := answers.Set(tx, personID, []int64{dateID}, policy.AnswerGoing)
	if err != nil {
		return n, err
	}
	tx.Detail("answer", policy.AnswerGoing)
	if n.Waiting > 0 {
		tx.Detail("waiting", "1")
	}
	return n, nil
}

// eligible checks the target's own access, independent of the organizer or
// link that brought them here.
func eligible(tx *write.Tx, d events.Row, p people.Person) error {
	e, err := events.ByID(tx.Context(), tx, d.EventID)
	if err != nil {
		return err
	}
	a, err := forPerson(tx, d, e, p)
	if err != nil {
		return err
	}
	if !a.canClaim() {
		return write.ErrNotAllowed
	}
	return nil
}

// ClaimForPerson is for a confirmation that has already verified the person.
// Losing the slot while the link was in transit needn't roll back sign-in.
func ClaimForPerson(tx *write.Tx, personID int64, isGuest bool, dateID int64, slotUID string, qty int, note string) (string, bool, error) {
	p, err := people.ByID(tx.Context(), tx, personID)
	if errors.Is(err, people.ErrNotFound) {
		return "", false, write.ErrNotAllowed
	}
	if err != nil {
		return "", false, err
	}
	if !p.SignsIn() || p.Guest() != isGuest {
		return "", false, write.ErrNotAllowed
	}
	d, err := events.DateByID(tx.Context(), tx, dateID)
	if errors.Is(err, events.ErrNotFound) {
		return "", false, write.ErrNotAllowed
	}
	if err != nil {
		return "", false, err
	}
	if err := eligible(tx, d, p); err != nil {
		return "", false, err
	}
	slot, err := slotByUID(tx, d.ID, slotUID)
	if errors.Is(err, write.ErrNotAllowed) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	uid, err := insertClaim(tx, d, slot, p.ID, "", 0, qty, note)
	if errors.Is(err, ErrSlotFull) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	tx.Subject(p.UID)
	return uid, true, nil
}

type LeaderAddClaim struct {
	DateUID, SlotUID, PersonUID, OfflineName string
	Quantity                                 int
	Note                                     string
	ClaimUID                                 string
	TargetPersonID                           int64
}

func (*LeaderAddClaim) Action() string { return "signup.leader_add" }

func (c *LeaderAddClaim) Apply(tx *write.Tx) error {
	d, err := managedDate(tx, c.DateUID)
	if err != nil {
		return err
	}
	if d.NeedsRoom {
		return write.ErrNotAllowed
	}
	name := strings.TrimSpace(c.OfflineName)
	if (c.PersonUID == "") == (name == "") || !fits(name, policy.MaxOfflineName) {
		return ErrInvalid
	}
	var target people.Person
	if c.PersonUID != "" {
		target, err = people.ByUID(tx.Context(), tx, c.PersonUID)
		if errors.Is(err, people.ErrNotFound) {
			return write.ErrNotAllowed
		}
		if err != nil {
			return err
		}
		if target.Status != people.StatusActive {
			return write.ErrNotAllowed
		}
		if err := eligible(tx, d, target); err != nil {
			return err
		}
		tx.Subject(target.UID)
	}
	slot, err := slotByUID(tx, d.ID, c.SlotUID)
	if err != nil {
		return err
	}
	c.TargetPersonID = target.ID
	c.ClaimUID, err = insertClaim(tx, d, slot, target.ID, name, tx.Actor.Person.ID, c.Quantity, c.Note)
	if err != nil || target.ID == 0 || target.ID == tx.Actor.Person.ID {
		return err
	}
	return notices.Add(tx, notices.New{PersonID: target.ID, Kind: notices.SignupAddedByLeader, ActorID: tx.Actor.Person.ID, EventID: d.EventID, DateID: d.ID})
}

func insertClaim(tx *write.Tx, d events.Row, s Slot, personID int64, name string, addedBy int64, qty int, note string) (string, error) {
	note = strings.TrimSpace(note)
	if err := checkRoom(tx, s, 0, qty, note); err != nil {
		return "", err
	}
	uid := people.NewUID()
	_, err := tx.Exec(`INSERT INTO signup_claims (uid,slot_id,date_id,person_id,guest_name,quantity,note,added_by,created_at,updated_at)
		VALUES (?1,?2,?3,nullif(?4,0),?5,?6,?7,nullif(?8,0),?9,?9)`,
		uid, s.ID, d.ID, personID, name, qty, note, addedBy, tx.Now.Unix())
	if err != nil {
		return "", err
	}
	changed(tx, d, s.UID, uid)
	tx.Detail("quantity", strconv.Itoa(qty))
	return uid, nil
}

func checkRoom(tx *write.Tx, s Slot, except int64, qty int, note string) error {
	if !policy.ValidClaimQuantity(qty) || !fits(note, policy.MaxClaimNote) {
		return ErrInvalid
	}
	var claimed int
	if err := tx.QueryRow(`SELECT coalesce(sum(quantity),0) FROM counted_signup_claims
		WHERE slot_id = ? AND id <> ?`, s.ID, except).Scan(&claimed); err != nil {
		return err
	}
	if !policy.SlotHasRoom(s.Needed, claimed, qty) {
		return ErrSlotFull
	}
	return nil
}

// A claim must belong to the named date, including its slot. Only its owner
// may edit it, even when an organizer added it on their behalf.
type entry struct {
	id, personID int64
	quantity     int
	slot         Slot
}

func claimByUID(tx *write.Tx, dateID int64, uid string) (entry, error) {
	var x entry
	err := tx.QueryRow(`SELECT c.id,coalesce(c.person_id,0),c.quantity,s.id,s.uid,s.title,coalesce(s.needed,0)
		FROM signup_claims c JOIN signup_slots s ON s.id = c.slot_id AND s.date_id = c.date_id
		WHERE c.date_id = ? AND c.uid = ?`, dateID, uid).Scan(&x.id, &x.personID, &x.quantity, &x.slot.ID, &x.slot.UID, &x.slot.Title, &x.slot.Needed)
	if errors.Is(err, sql.ErrNoRows) {
		return entry{}, write.ErrNotAllowed
	}
	return x, err
}

func ownClaim(tx *write.Tx, dateUID, claimUID string) (events.Row, entry, error) {
	a, err := forActor(tx, dateUID)
	if err != nil {
		return events.Row{}, entry{}, err
	}
	x, err := claimByUID(tx, a.date.ID, claimUID)
	if err != nil {
		return events.Row{}, entry{}, err
	}
	if !policy.CanEditOwnClaim(a.person.Policy(), a.person.Guest(), x.personID == a.person.ID,
		a.event, a.date.Visibility, a.group, a.rel, a.date.Cancelled(), a.ended) {
		return events.Row{}, entry{}, write.ErrNotAllowed
	}
	return a.date, x, nil
}

type UpdateClaim struct {
	DateUID, ClaimUID string
	Quantity          int
	Note              string
}

func (UpdateClaim) Action() string { return "signup.claim_edit" }

func (c UpdateClaim) Apply(tx *write.Tx) error {
	d, x, err := ownClaim(tx, c.DateUID, c.ClaimUID)
	if err != nil {
		return err
	}
	if d.NeedsRoom && c.Quantity > x.quantity {
		return write.ErrNotAllowed
	}
	note := strings.TrimSpace(c.Note)
	if err := checkRoom(tx, x.slot, x.id, c.Quantity, note); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE signup_claims SET quantity = ?, note = ?, updated_at = ? WHERE id = ?`,
		c.Quantity, note, tx.Now.Unix(), x.id); err != nil {
		return err
	}
	changed(tx, d, x.slot.UID, c.ClaimUID)
	tx.Detail("quantity", strconv.Itoa(c.Quantity))
	return nil
}

type CancelClaim struct{ DateUID, ClaimUID string }

func (CancelClaim) Action() string { return "signup.claim_cancel" }

func (c CancelClaim) Apply(tx *write.Tx) error {
	d, x, err := ownClaim(tx, c.DateUID, c.ClaimUID)
	if err != nil {
		return err
	}
	return deleteClaim(tx, d, x, c.ClaimUID)
}

type RemoveClaim struct {
	DateUID, ClaimUID string
	RemovedPersonID   int64
	SlotTitle         string
}

func (*RemoveClaim) Action() string { return "signup.claim_remove" }

func (c *RemoveClaim) Apply(tx *write.Tx) error {
	a, err := forActor(tx, c.DateUID)
	if err != nil {
		return err
	}
	if !policy.CanRemoveSignupClaim(a.manages(), a.date.State(tx.Now).Started) {
		return write.ErrNotAllowed
	}
	x, err := claimByUID(tx, a.date.ID, c.ClaimUID)
	if err != nil {
		return err
	}
	c.RemovedPersonID, c.SlotTitle = x.personID, x.slot.Title
	if err := deleteClaim(tx, a.date, x, c.ClaimUID); err != nil {
		return err
	}
	if x.personID == 0 || x.personID == a.person.ID {
		return nil
	}
	return notices.Add(tx, notices.New{PersonID: x.personID, Kind: notices.SignupClaimRemoved, ActorID: a.person.ID, EventID: a.date.EventID, DateID: a.date.ID})
}

func deleteClaim(tx *write.Tx, d events.Row, x entry, uid string) error {
	if _, err := tx.Exec(`DELETE FROM signup_claims WHERE id = ?`, x.id); err != nil {
		return err
	}
	changed(tx, d, x.slot.UID, uid)
	return nil
}
