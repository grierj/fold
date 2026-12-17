package signups

import (
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"fold/internal/db"
	"fold/internal/events"
	"fold/internal/notices"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/write"
)

type UpdateHeader struct{ DateUID, Title, Note string }

func (UpdateHeader) Action() string { return "signup.header" }

func (c UpdateHeader) Apply(tx *write.Tx) error {
	d, err := managedDate(tx, c.DateUID)
	if err != nil {
		return err
	}
	title, note := strings.TrimSpace(c.Title), strings.TrimSpace(c.Note)
	if !fits(title, policy.MaxSignupTitle) || !fits(note, policy.MaxSignupNote) {
		return ErrInvalid
	}
	if _, err := tx.Exec(`UPDATE dates SET signup_title = ?, signup_note = ? WHERE id = ?`, title, note, d.ID); err != nil {
		return err
	}
	changed(tx, d)
	return nil
}

func validSlot(title, note string, needed int) bool {
	return title != "" && fits(title, policy.MaxSlotTitle) && fits(note, policy.MaxSlotNote) && policy.ValidSlotNeeded(needed)
}

type AddSlot struct {
	DateUID, Title, Note string
	Needed               int
	SlotUID              string // set on success
}

func (*AddSlot) Action() string { return "signup.slot_add" }

func (c *AddSlot) Apply(tx *write.Tx) error {
	d, err := managedDate(tx, c.DateUID)
	if err != nil {
		return err
	}
	title, note := strings.TrimSpace(c.Title), strings.TrimSpace(c.Note)
	if !validSlot(title, note, c.Needed) {
		return ErrInvalid
	}
	var count, pos int
	if err := tx.QueryRow(`SELECT count(*), coalesce(max(position),0)+1 FROM signup_slots WHERE date_id = ?`, d.ID).Scan(&count, &pos); err != nil {
		return err
	}
	if count >= policy.MaxSlotsPerDate {
		return ErrLimit
	}
	c.SlotUID, err = insertSlot(tx, d, title, note, c.Needed, pos)
	if err != nil {
		return err
	}
	changed(tx, d, c.SlotUID)
	tx.Detail("needed", strconv.Itoa(c.Needed))
	return nil
}

func insertSlot(tx *write.Tx, d events.Row, title, note string, needed, pos int) (string, error) {
	uid := people.NewUID()
	_, err := tx.Exec(`INSERT INTO signup_slots (uid,date_id,title,note,needed,position,created_at,updated_at)
		VALUES (?1,?2,?3,?4,nullif(?5,0),?6,?7,?7)`, uid, d.ID, title, note, needed, pos, tx.Now.Unix())
	return uid, err
}

type AddPotluckTemplate struct{ DateUID string }

func (AddPotluckTemplate) Action() string { return "signup.template" }

func (c AddPotluckTemplate) Apply(tx *write.Tx) error {
	d, err := managedDate(tx, c.DateUID)
	if err != nil {
		return err
	}
	var anySlots bool
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM signup_slots WHERE date_id = ?)`, d.ID).Scan(&anySlots); err != nil {
		return err
	}
	if anySlots {
		return ErrUnchanged
	}
	for i, s := range []struct {
		title  string
		needed int
	}{
		{"Main dish", 6}, {"Side or salad", 4}, {"Dessert", 4}, {"Drinks", 2},
	} {
		uid, err := insertSlot(tx, d, s.title, "", s.needed, i+1)
		if err != nil {
			return err
		}
		tx.Subject(uid)
	}
	if _, err := tx.Exec(`UPDATE dates SET signup_title = 'Potluck sign-up' WHERE id = ? AND signup_title = ''`, d.ID); err != nil {
		return err
	}
	changed(tx, d)
	return nil
}

type EditSlot struct {
	DateUID, SlotUID, Title, Note string
	Needed                        int
}

func (EditSlot) Action() string { return "signup.slot_edit" }

func (c EditSlot) Apply(tx *write.Tx) error {
	d, err := managedDate(tx, c.DateUID)
	if err != nil {
		return err
	}
	title, note := strings.TrimSpace(c.Title), strings.TrimSpace(c.Note)
	if !validSlot(title, note, c.Needed) {
		return ErrInvalid
	}
	// Lowering the limit never takes existing entries away.
	n, err := tx.ExecCount(`UPDATE signup_slots SET title = ?, note = ?, needed = nullif(?,0), updated_at = ?
		WHERE date_id = ? AND uid = ?`, title, note, c.Needed, tx.Now.Unix(), d.ID, c.SlotUID)
	if err != nil {
		return err
	}
	if n == 0 {
		return write.ErrNotAllowed
	}
	changed(tx, d, c.SlotUID)
	tx.Detail("needed", strconv.Itoa(c.Needed))
	return nil
}

func slotByUID(tx *write.Tx, dateID int64, uid string) (Slot, error) {
	var s Slot
	err := tx.QueryRow(`SELECT id,uid,title,position,coalesce(needed,0) FROM signup_slots WHERE date_id = ? AND uid = ?`,
		dateID, uid).Scan(&s.ID, &s.UID, &s.Title, &s.Position, &s.Needed)
	if errors.Is(err, sql.ErrNoRows) {
		return Slot{}, write.ErrNotAllowed
	}
	return s, err
}

type MoveSlot struct {
	DateUID, SlotUID string
	Up               bool
}

func (MoveSlot) Action() string { return "signup.slot_move" }

func (c MoveSlot) Apply(tx *write.Tx) error {
	d, err := managedDate(tx, c.DateUID)
	if err != nil {
		return err
	}
	s, err := slotByUID(tx, d.ID, c.SlotUID)
	if err != nil {
		return err
	}
	order := "position > ? ORDER BY position"
	if c.Up {
		order = "position < ? ORDER BY position DESC"
	}
	var other Slot
	err = tx.QueryRow(`SELECT id,uid,position FROM signup_slots WHERE date_id = ? AND `+order+` LIMIT 1`,
		d.ID, s.Position).Scan(&other.ID, &other.UID, &other.Position)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrUnchanged
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE signup_slots SET position = CASE id WHEN ?1 THEN ?2 ELSE ?3 END,
		updated_at = ?4 WHERE id IN (?1,?5)`, s.ID, other.Position, s.Position, tx.Now.Unix(), other.ID); err != nil {
		return err
	}
	changed(tx, d, s.UID, other.UID)
	return nil
}

type DeleteSlot struct {
	DateUID, SlotUID string
	RemovedPersonIDs []int64
	SlotTitle        string
}

func (*DeleteSlot) Action() string { return "signup.slot_delete" }

func (c *DeleteSlot) Apply(tx *write.Tx) error {
	d, err := managedDate(tx, c.DateUID)
	if err != nil {
		return err
	}
	s, err := slotByUID(tx, d.ID, c.SlotUID)
	if err != nil {
		return err
	}
	ids, err := db.Column[int64](tx.Query(`SELECT DISTINCT person_id FROM counted_signup_claims
		WHERE slot_id = ? AND person_id IS NOT NULL ORDER BY person_id`, s.ID))
	if err != nil {
		return err
	}
	n, err := tx.ExecCount(`DELETE FROM signup_claims WHERE slot_id = ?`, s.ID)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM signup_slots WHERE id = ?`, s.ID); err != nil {
		return err
	}
	c.RemovedPersonIDs, c.SlotTitle = ids, s.Title
	changed(tx, d, s.UID)
	tx.Detail("claims", strconv.FormatInt(n, 10))
	var ns []notices.New
	for _, pid := range ids {
		if pid != tx.Actor.Person.ID {
			ns = append(ns, notices.New{PersonID: pid, Kind: notices.SignupSlotRemoved, ActorID: tx.Actor.Person.ID, EventID: d.EventID, DateID: d.ID})
		}
	}
	return notices.AddMany(tx, ns)
}
