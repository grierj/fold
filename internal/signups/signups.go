// Package signups reads and changes a date's list of things people can bring or do.
package signups

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"fold/internal/answers"
	"fold/internal/db"
	"fold/internal/events"
	"fold/internal/groups"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/signups/lifecycle"
	"fold/internal/write"
)

var (
	ErrNotFound  = errors.New("signups: not found")
	ErrSlotFull  = errors.New("signups: not enough room")
	ErrUnchanged = errors.New("signups: nothing changed")
	ErrLimit     = errors.New("signups: too many slots")
	ErrInvalid   = errors.New("signups: invalid entry")
)

type List struct {
	Title, Note string
	Slots       []Slot
}

type Slot struct {
	ID                int64
	UID, Title, Note  string
	Needed            int // zero for no limit
	Position, Claimed int
	Claims            []Entry
}

// Entry is one stored sign-up claim read for display.
type Entry struct {
	ID                   int64
	UID                  string
	SlotID               int64
	SlotUID              string
	PersonID             int64
	PersonUID, Name      string
	Teen, Guest, Offline bool
	Quantity             int
	Note                 string
	AddedByID            int64
}

// Claim records a signed-in person's (or guest's) own sign-up on a slot.
// The session always determines who claims.
type Claim struct {
	DateUID, SlotUID string
	Quantity         int
	Note             string
	AlsoGoing        bool

	// Results of a successful command.
	ClaimUID                 string
	RSVPWritten, RSVPWaiting bool
}

// ListForDate is for a date the caller may see. Ask CanSeeClaimNames before
// showing identities and CanSeeAnonymousClaimNotes before showing dish notes.
func ListForDate(ctx context.Context, q db.Querier, dateID int64) (List, error) {
	var l List
	err := q.QueryRowContext(ctx, `SELECT signup_title, signup_note FROM dates WHERE id = ?`, dateID).Scan(&l.Title, &l.Note)
	if errors.Is(err, sql.ErrNoRows) {
		return List{}, ErrNotFound
	}
	if err != nil {
		return List{}, err
	}
	rows, err := q.QueryContext(ctx, `SELECT s.id, s.uid, s.title, s.note, coalesce(s.needed,0), s.position,
		coalesce(c.id,0), coalesce(c.uid,''), coalesce(c.person_id,0), coalesce(p.uid,''), coalesce(p.name,c.guest_name,''),
		p.teen_birth_date IS NOT NULL, p.status IS 'guest', coalesce(c.quantity,0), coalesce(c.note,''), coalesce(c.added_by,0)
		FROM signup_slots s LEFT JOIN counted_signup_claims c ON c.slot_id = s.id AND c.date_id = s.date_id
		LEFT JOIN people p ON p.id = c.person_id
		WHERE s.date_id = ? ORDER BY s.position, s.id, c.created_at, c.id`, dateID)
	if err != nil {
		return List{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var s Slot
		var c Entry
		if err := rows.Scan(&s.ID, &s.UID, &s.Title, &s.Note, &s.Needed, &s.Position,
			&c.ID, &c.UID, &c.PersonID, &c.PersonUID, &c.Name, &c.Teen, &c.Guest, &c.Quantity, &c.Note, &c.AddedByID); err != nil {
			return List{}, err
		}
		if len(l.Slots) == 0 || l.Slots[len(l.Slots)-1].ID != s.ID {
			l.Slots = append(l.Slots, s)
		}
		if c.ID != 0 {
			c.SlotID, c.SlotUID, c.Offline = s.ID, s.UID, c.PersonID == 0
			slot := &l.Slots[len(l.Slots)-1]
			slot.Claimed += c.Quantity
			slot.Claims = append(slot.Claims, c)
		}
	}
	return l, rows.Err()
}

// GuestSlot reads just the item and its count for a public invitation.
func GuestSlot(ctx context.Context, q db.Querier, dateID int64, uid string) (Slot, error) {
	var s Slot
	err := q.QueryRowContext(ctx, `SELECT s.uid, s.title, s.note, coalesce(s.needed,0), coalesce(sum(c.quantity),0)
		FROM signup_slots s LEFT JOIN counted_signup_claims c ON c.slot_id=s.id AND c.date_id=s.date_id
		WHERE s.date_id=? AND s.uid=? GROUP BY s.id`, dateID, uid).Scan(&s.UID, &s.Title, &s.Note, &s.Needed, &s.Claimed)
	if errors.Is(err, sql.ErrNoRows) {
		return Slot{}, nil
	}
	return s, err
}

type Mine struct {
	ClaimUID, SlotUID, SlotTitle string
	Quantity                     int
	Note                         string
}

func MineOnDate(ctx context.Context, q db.Querier, dateID, personID int64) ([]Mine, error) {
	rows, err := q.QueryContext(ctx, `SELECT c.uid, s.uid, s.title, c.quantity, c.note
		FROM counted_signup_claims c JOIN signup_slots s ON s.id = c.slot_id AND s.date_id = c.date_id
		WHERE c.date_id = ? AND c.person_id = ? ORDER BY s.position, s.id, c.created_at, c.id`, dateID, personID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Mine
	for rows.Next() {
		var m Mine
		if err := rows.Scan(&m.ClaimUID, &m.SlotUID, &m.SlotTitle, &m.Quantity, &m.Note); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// FindPeople is for an organizer allowed by CanFindSignupPeople. Apply the
// date's policy to each name before limiting the results.
func FindPeople(ctx context.Context, q db.Querier, e events.Event, g groups.Group, dateVisibility, find string, limit int) ([]people.Named, error) {
	rows, err := q.QueryContext(ctx, `SELECT p.uid, p.name, p.teen_birth_date IS NOT NULL, p.id, p.is_admin,
		coalesce(m.state,''), coalesce(m.role,''), h.person_id IS NOT NULL
		FROM people p LEFT JOIN memberships m ON m.person_id = p.id AND m.group_id = ?
		LEFT JOIN event_hosts h ON h.person_id = p.id AND h.event_id = ?
		WHERE p.status = 'active' AND p.name LIKE ? ESCAPE '\' ORDER BY p.name COLLATE NOCASE, p.id`,
		e.GroupID, e.ID, "%"+groups.EscapeLike(find)+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []people.Named
	for len(out) < limit && rows.Next() {
		var n people.Named
		var p policy.Person
		var state, role string
		var host bool
		if err := rows.Scan(&n.UID, &n.Name, &p.Teen, &p.ID, &p.Admin, &state, &role, &host); err != nil {
			return nil, err
		}
		n.Teen = p.Teen
		rel := policy.MembershipRel(state, role, g.Status != policy.GroupDeleted)
		if policy.CanClaimSignup(&p, e.Policy(host), dateVisibility, g.Policy(), rel, false, false) {
			out = append(out, n)
		}
	}
	return out, rows.Err()
}

// ClaimantIDs returns the people with counted entries who can still see the date.
func ClaimantIDs(ctx context.Context, q db.Querier, dateID int64) ([]int64, error) {
	d, err := events.DateByID(ctx, q, dateID)
	if err != nil {
		return nil, err
	}
	e, err := answers.EventOf(ctx, q, d.EventID)
	if err != nil {
		return nil, err
	}
	return answers.VisibleClaimants(ctx, q, e, dateID)
}

func StandingOnGroup(ctx context.Context, q db.Querier, groupID, personID int64, now time.Time) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM signup_claims c JOIN dates d ON d.id = c.date_id
		JOIN events e ON e.id = d.event_id WHERE e.group_id = ? AND c.person_id = ?
		AND d.starts_at > ? AND d.status = 'scheduled' AND e.status = 'active'`, groupID, personID, now.Unix()).Scan(&n)
	return n, err
}

func Withdraw(tx *write.Tx, groupID, personID int64) (int, error) {
	return lifecycle.Withdraw(tx, groupID, personID)
}

// NotifyForPerson reads the underlying rows because a disabled person's claims
// have already disappeared from counted_signup_claims.
func NotifyForPerson(tx *write.Tx, personID int64) error {
	uids, err := db.Column[string](tx.Query(`SELECT DISTINCT d.uid FROM signup_claims c JOIN dates d ON d.id = c.date_id
		WHERE c.person_id = ? AND d.starts_at > ?`, personID, tx.Now.Unix()))
	if err != nil {
		return err
	}
	for _, uid := range uids {
		tx.Notify("date:" + uid)
	}
	return nil
}
