package events

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"fold/internal/db"
	"fold/internal/groups"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/write"
)

func (e Event) HasFee() bool { return e.FeeCents > 0 }

func (in Input) validFee() bool {
	return policy.ValidFeeCents(in.FeeCents) && (in.FeeCents > 0 || in.FeeNote == "") && len([]rune(in.FeeNote)) <= policy.MaxFeeNote
}

func (in Input) auditFee(tx *write.Tx, old Event) {
	if in.FeeCents != old.FeeCents {
		tx.Detail("fee_cents", strconv.Itoa(in.FeeCents))
	}
	if in.FeeNote != old.FeeNote {
		tx.Detail("fee_note", "changed")
	}
}

// FormatFee also formats totals, including zero.
func FormatFee(cents int) string {
	if cents%100 == 0 {
		return "$" + strconv.Itoa(cents/100)
	}
	return fmt.Sprintf("$%d.%02d", cents/100, cents%100)
}

var feeAmount = regexp.MustCompile(`^\$?([0-9]*)(?:\.([0-9]{1,2}))?$`)

// ParseFee accepts a blank for a free event. Parse digits directly so a
// fractional cent can never be rounded into a different amount.
func ParseFee(raw string) (int, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, true
	}
	m := feeAmount.FindStringSubmatch(raw)
	if m == nil {
		return 0, false
	}
	cents, err := strconv.Atoi(m[1] + (m[2] + "00")[:2])
	if err != nil || cents == 0 || !policy.ValidFeeCents(cents) {
		return 0, false
	}
	return cents, true
}

type SetFeeStatus struct {
	EventUID, PersonUID string
	Status, Note        string
	KeepNote            bool // one-tap Mark paid leaves the current note intact
}

func (SetFeeStatus) Action() string { return "fee.set" }

func (c SetFeeStatus) Apply(tx *write.Tx) error {
	e, err := ByUID(tx.Context(), tx, c.EventUID)
	if errors.Is(err, ErrNotFound) {
		return write.ErrNotAllowed
	}
	if err != nil {
		return err
	}
	g, rel, host, err := factsOf(tx, e)
	if err != nil {
		return err
	}
	if !policy.CanManageFees(actor(tx), e.Policy(host), g.Policy(), rel) || !policy.ValidFeeStatus(c.Status) {
		return write.ErrNotAllowed
	}
	var id int64
	var personStatus, status, note string
	err = tx.QueryRow(`SELECT p.id, p.status, coalesce(f.status, ''), coalesce(f.note, '')
		FROM people p LEFT JOIN event_fees f ON f.person_id = p.id AND f.event_id = ?
		WHERE p.uid = ?`, e.ID, c.PersonUID).Scan(&id, &personStatus, &status, &note)
	if errors.Is(err, sql.ErrNoRows) {
		return write.ErrNotAllowed
	}
	if err != nil {
		return err
	}
	if !policy.CanMarkFee(personStatus) || !e.HasFee() && status == "" {
		return write.ErrNotAllowed
	}
	if c.KeepNote {
		c.Note = note
	}
	if len([]rune(c.Note)) > policy.MaxFeeEntryNote {
		return write.ErrNotAllowed
	}
	if status == "" {
		status = policy.FeeUnpaid
	}
	if c.Status == status && c.Note == note {
		return write.ErrNothing
	}
	_, err = tx.Exec(`INSERT INTO event_fees (event_id, person_id, status, note, marked_by, marked_at)
		VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT(event_id, person_id) DO UPDATE SET
		status = excluded.status, note = excluded.note, marked_by = excluded.marked_by, marked_at = excluded.marked_at`,
		e.ID, id, c.Status, c.Note, tx.Actor.Person.ID, tx.Now.Unix())
	if err != nil {
		return err
	}
	tx.Subject(e.UID)
	tx.Subject(c.PersonUID)
	tx.Detail("status", c.Status)
	return nil
}

func HasFeeRecords(ctx context.Context, q db.Querier, eventID int64) (bool, error) {
	var has bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM event_fees WHERE event_id = ? AND (status <> 'unpaid' OR note <> ''))`, eventID).Scan(&has)
	return has, err
}

// MyFee reads only the viewer's status, never the leader's note or identity.
// A Going RSVP defaults to unpaid even without a stored row. The boolean
// distinguishes a recorded status from that default.
func MyFee(ctx context.Context, q db.Querier, eventID, personID int64) (string, bool, error) {
	var status string
	var going bool
	err := q.QueryRowContext(ctx, `SELECT coalesce((SELECT status FROM event_fees WHERE event_id = ?1 AND person_id = ?2), ''),
		EXISTS(SELECT 1 FROM counted_answers a JOIN dates d ON d.id = a.date_id
			WHERE d.event_id = ?1 AND d.status = 'scheduled' AND a.person_id = ?2 AND a.status = 'going')`, eventID, personID).Scan(&status, &going)
	if err != nil || !policy.CanSeeOwnFee(going, status) {
		return "", false, err
	}
	if status == "" {
		return policy.FeeUnpaid, false, nil
	}
	return status, true, nil
}

type FeeEntry struct {
	UID, Name, Status, Note, MarkedBy string
	Guest, Teen, NoRSVP               bool
	MarkedAt                          time.Time
}

type FeeSummary struct {
	Unpaid, Paid, Waived, NoLongerGoing []FeeEntry
	Collected, Expected, FormerPaid     int
}

// Keep cancelled answers in the join: a removed person has an answer but
// a walk-in has none. A scheduled Going on any date wins over all others.
const feePeople = ` FROM people p JOIN events e ON e.id = ?1
	LEFT JOIN event_fees f ON f.event_id = e.id AND f.person_id = p.id
	LEFT JOIN (
		SELECT a.person_id, max(d.status = 'scheduled' AND a.status = 'going') AS going,
			max(d.status = 'scheduled' AND a.status IN ('going','maybe','waiting')) AS current
		FROM dates d JOIN answers a ON a.date_id = d.id
		WHERE d.event_id = ?1 GROUP BY a.person_id
	) r ON r.person_id = p.id`

const onFeeList = `p.status IN ('active','guest') AND
	((e.fee_cents IS NOT NULL AND r.going = 1) OR f.person_id IS NOT NULL)`

// FeeRoster is for policy.CanManageFees only. Clearing a fee leaves the
// recorded rows available for corrections but creates no new unpaid entries.
func FeeRoster(ctx context.Context, q db.Querier, eventID int64) (FeeSummary, error) {
	rows, err := q.QueryContext(ctx, `SELECT p.uid, p.name, p.status = 'guest', p.teen_birth_date IS NOT NULL,
		coalesce(f.status, 'unpaid'), coalesce(f.note, ''), coalesce(m.name, ''), f.marked_at,
		r.person_id IS NULL, coalesce(r.going, 0) = 1, coalesce(r.current, 1), coalesce(e.fee_cents, 0)`+feePeople+`
		LEFT JOIN people m ON m.id = f.marked_by WHERE `+onFeeList+` ORDER BY p.name COLLATE NOCASE, p.id`, eventID)
	var s FeeSummary
	if err != nil {
		return s, err
	}
	defer rows.Close()
	var cents int
	for rows.Next() {
		var p FeeEntry
		var at sql.NullInt64
		var going, current bool
		if err := rows.Scan(&p.UID, &p.Name, &p.Guest, &p.Teen, &p.Status, &p.Note, &p.MarkedBy, &at, &p.NoRSVP, &going, &current, &cents); err != nil {
			return s, err
		}
		if at.Valid {
			p.MarkedAt = time.Unix(at.Int64, 0)
		}
		recorded := p.Status != policy.FeeUnpaid || p.Note != ""
		if (!going || cents == 0) && !recorded {
			continue
		}
		switch {
		case !current:
			s.NoLongerGoing = append(s.NoLongerGoing, p)
			if p.Status == policy.FeePaid {
				s.FormerPaid++
			}
		case p.Status == policy.FeePaid:
			s.Paid = append(s.Paid, p)
		case p.Status == policy.FeeWaived:
			s.Waived = append(s.Waived, p)
		default:
			s.Unpaid = append(s.Unpaid, p)
		}
	}
	s.Collected = cents * len(s.Paid)
	s.Expected = s.Collected + cents*len(s.Unpaid)
	return s, rows.Err()
}

// FindFeePeople searches active members outside the active fee list.
// A former attendee can be found again to correct their existing record.
func FindFeePeople(ctx context.Context, q db.Querier, eventID int64, name string, limit int) ([]people.Named, error) {
	return people.Names(ctx, q, feePeople+` WHERE p.status = 'active' AND p.name LIKE ?2 ESCAPE '\'
		AND coalesce(r.going, 0) = 0 AND (f.person_id IS NULL OR r.current = 0 OR (f.status = 'unpaid' AND f.note = ''))
		ORDER BY p.name COLLATE NOCASE, p.id LIMIT ?3`, eventID, "%"+groups.EscapeLike(name)+"%", limit)
}
