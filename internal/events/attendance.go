package events

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"fold/internal/db"
	"fold/internal/groups"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/write"
)

// Attendance (R75): who came to a date, marked one person at a time by
// those policy.CanTakeAttendance allows, and how many visitors came without
// an account. The audit rows name the date and the person by id alone.

// attendanceDate loads a date and refuses anyone who may not take its
// attendance now.
func attendanceDate(tx *write.Tx, uid string) (Row, error) {
	d, e, err := DateByUID(tx.Context(), tx, uid)
	if errors.Is(err, ErrNotFound) {
		return Row{}, write.ErrNotAllowed
	}
	if err != nil {
		return Row{}, err
	}
	g, rel, host, err := factsOf(tx, e)
	if err != nil {
		return Row{}, err
	}
	if !policy.CanTakeAttendance(actor(tx), e.Policy(host), g.Policy(), rel, d.State(tx.Now), d.EndsAt, tx.Now) {
		return Row{}, write.ErrNotAllowed
	}
	tx.Subject(d.UID)
	return d, nil
}

// MarkPresent marks one person present on a date, or takes the mark off.
// Marking the same twice changes nothing and writes no second audit row.
type MarkPresent struct {
	DateUID, PersonUID string
	Present            bool
	Who                Attendee // the person as the page shows them; never audited
	Changed            bool     // true when the mark actually changed
}

func (*MarkPresent) Action() string { return "attendance.mark" }

func (c *MarkPresent) Apply(tx *write.Tx) error {
	d, err := attendanceDate(tx, c.DateUID)
	if err != nil {
		return err
	}
	var id int64
	var status, answer string
	err = tx.QueryRow(`SELECT p.id, p.name, p.teen_birth_date IS NOT NULL, p.status, coalesce((SELECT a.status FROM counted_answers a WHERE a.date_id = ? AND a.person_id = p.id), '')
		FROM people p WHERE p.uid = ?`, d.ID, c.PersonUID).Scan(&id, &c.Who.Name, &c.Who.Teen, &status, &answer)
	if errors.Is(err, sql.ErrNoRows) {
		return write.ErrNotAllowed
	}
	if err != nil {
		return err
	}
	c.Who.UID, c.Who.Present = c.PersonUID, c.Present
	c.Who.Guest = status == string(people.StatusGuest)
	c.Who.Waiting = answer == policy.AnswerWaiting
	markable := policy.CanMarkPresent(status == string(people.StatusActive), answer)
	query := `DELETE FROM attendance WHERE date_id = ? AND person_id = ?`
	if c.Present {
		if !markable {
			return write.ErrNotAllowed
		}
		query = `INSERT INTO attendance (date_id, person_id) VALUES (?, ?) ON CONFLICT DO NOTHING`
	}
	res, err := tx.Exec(query, d.ID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// Someone neither marked nor markable is not on the list: the page
		// shows no name for them.
		if !markable {
			return write.ErrNotAllowed
		}
		return write.ErrNothing
	}
	c.Changed = true
	tx.Subject(c.PersonUID)
	tx.Detail("present", strconv.FormatBool(c.Present))
	tx.Notify("attendance:" + d.UID)
	return nil
}

// SetVisitors sets how many visitors without an account came to a date,
// from 0 to policy.MaxVisitors. When Delta is non-zero it adjusts the stored
// count atomically (clamped to [0, policy.MaxVisitors]) so rapid +/- taps
// never overwrite each other. Nothing else about visitors is kept.
type SetVisitors struct {
	DateUID string
	Count   int
	Delta   int
	Result  int  // committed visitor count after Apply
	Changed bool // true when the visitor count actually changed
}

func (*SetVisitors) Action() string { return "attendance.visitors" }

func (c *SetVisitors) Apply(tx *write.Tx) error {
	d, err := attendanceDate(tx, c.DateUID)
	if err != nil {
		return err
	}
	if c.Delta != 0 {
		if c.Delta < -policy.MaxVisitors || c.Delta > policy.MaxVisitors {
			return write.ErrNotAllowed
		}
		var prev int
		if err := tx.QueryRow(`SELECT visitors FROM dates WHERE id = ?`, d.ID).Scan(&prev); err != nil {
			return err
		}
		next := min(max(prev+c.Delta, 0), policy.MaxVisitors)
		c.Result = next
		if next == prev {
			return write.ErrNothing
		}
		if _, err := tx.Exec(`UPDATE dates SET visitors = ? WHERE id = ?`, next, d.ID); err != nil {
			return err
		}
		c.Changed = true
		tx.Detail("visitors", strconv.Itoa(next))
		tx.Notify("attendance:" + d.UID)
		return nil
	}
	if c.Count < 0 || c.Count > policy.MaxVisitors {
		return write.ErrNotAllowed
	}
	c.Result = c.Count
	res, err := tx.Exec(`UPDATE dates SET visitors = ? WHERE id = ? AND visitors <> ?`, c.Count, d.ID, c.Count)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return write.ErrNothing
	}
	c.Changed = true
	tx.Detail("visitors", strconv.Itoa(c.Count))
	tx.Notify("attendance:" + d.UID)
	return nil
}

// Attendee is one person on a date's attendance list.
type Attendee struct {
	UID, Name                     string
	Guest, Teen, Waiting, Present bool
}

// Attendees are a date's attendance list by name: everyone who said Going
// or Maybe or waits on its list, and everyone marked present. The caller
// has asked policy.CanTakeAttendance.
func Attendees(ctx context.Context, q db.Querier, dateID int64) ([]Attendee, error) {
	rows, err := q.QueryContext(ctx, `SELECT p.uid, p.name, p.status = 'guest', p.teen_birth_date IS NOT NULL,
		EXISTS (SELECT 1 FROM counted_answers a WHERE a.date_id = ?1 AND a.person_id = p.id AND a.status = 'waiting'),
		EXISTS (SELECT 1 FROM attendance t WHERE t.date_id = ?1 AND t.person_id = p.id)
		FROM people p WHERE p.id IN (SELECT person_id FROM counted_answers WHERE date_id = ?1 AND status IN ('going', 'maybe', 'waiting')
		UNION SELECT person_id FROM attendance WHERE date_id = ?1) ORDER BY p.name COLLATE NOCASE, p.id`, dateID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Attendee
	for rows.Next() {
		var a Attendee
		if err := rows.Scan(&a.UID, &a.Name, &a.Guest, &a.Teen, &a.Waiting, &a.Present); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Attended is how many were marked present on a date, and how many
// visitors came. The caller has asked policy.CanSeeAttendance or
// policy.CanTakeAttendance.
func Attended(ctx context.Context, q db.Querier, dateID int64) (came, visitors int, err error) {
	err = q.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM attendance WHERE date_id = ?1), visitors FROM dates WHERE id = ?1`, dateID).Scan(&came, &visitors)
	return came, visitors, err
}

// FindAttendees searches active people by name who are not on a date's
// list yet: names only (DEC-78). The caller has asked
// policy.CanTakeAttendance.
func FindAttendees(ctx context.Context, q db.Querier, dateID int64, name string, limit int) ([]people.Named, error) {
	return people.Names(ctx, q, `FROM people p WHERE p.status = 'active' AND p.name LIKE ?1 ESCAPE '\'
		AND NOT EXISTS (SELECT 1 FROM attendance t WHERE t.date_id = ?2 AND t.person_id = p.id)
		AND NOT EXISTS (SELECT 1 FROM counted_answers a WHERE a.date_id = ?2 AND a.person_id = p.id AND a.status IN ('going', 'maybe', 'waiting'))
		ORDER BY p.name COLLATE NOCASE LIMIT ?3`, "%"+groups.EscapeLike(name)+"%", dateID, limit)
}

// Recent are an event's dates on that ended after since, latest first: the
// way back to them for those policy.RunsAttendance allows.
func Recent(ctx context.Context, q db.Querier, eventID int64, since, now time.Time, limit int) ([]Listed, error) {
	rows, err := q.QueryContext(ctx, `SELECT uid, starts_at, ends_at, moved FROM dates WHERE event_id = ? AND status = 'scheduled'
		AND ends_at > ? AND ends_at <= ? ORDER BY starts_at DESC LIMIT ?`, eventID, since.Unix(), now.Unix(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Listed
	for rows.Next() {
		var l Listed
		var starts, ends int64
		if err := rows.Scan(&l.UID, &starts, &ends, &l.Moved); err != nil {
			return nil, err
		}
		l.StartsAt, l.EndsAt = time.Unix(starts, 0).UTC(), time.Unix(ends, 0).UTC()
		out = append(out, l)
	}
	return out, rows.Err()
}
