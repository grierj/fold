package events

import (
	"errors"
	"strconv"

	"fold/internal/answers"
	"fold/internal/groups"
	"fold/internal/notices"
	"fold/internal/policy"
	"fold/internal/write"
)

const (
	WaitlistRule     = "We fill open seats in waitlist order until two hours before the start. After that, the first to claim a seat gets it."
	LateWaitlistRule = "We stop assigning seats automatically two hours before the start. Now the first to claim an open seat gets it."
)

// Answer is a person's Going, Maybe or Can't go to a date, or, on a series date,
// to it and the dates after it, or to every date still to come. Every date it
// writes is one the person may answer; dates added later are not answered. All
// of them go in one statement.
type Answer struct {
	DateUID string
	Status  string
	Scope   string
	// Confirmed: the person saw how many dates a Can't go for more than one would
	// answer.
	Confirmed bool
	Dates     int // how many dates it answers
	Waiting   int // of those it wrote, how many were full, so the Going waits
}

// ErrConfirmCantGo is a Can't go for several dates not yet confirmed.
// Nothing is written; Answer.Dates says how many.
var ErrConfirmCantGo = errors.New("events: confirm can't go for several dates")

func (*Answer) Action() string { return "answer.set" }

func (c *Answer) Apply(tx *write.Tx) error {
	if !policy.IsAnswer(c.Status) || !policy.ValidScope(c.Scope) {
		return write.ErrNotAllowed
	}
	d, e, err := DateByUID(tx.Context(), tx, c.DateUID)
	if errors.Is(err, ErrNotFound) {
		return write.ErrNotAllowed
	}
	if err != nil {
		return err
	}
	g, rel, err := groupOf(tx, e.GroupID)
	if err != nil {
		return err
	}
	if who := tx.Actor.Person; who != nil && who.Guest() {
		return c.asGuest(tx, d, e, g)
	}
	p := actor(tx)
	host := false
	if e.ChurchWide() && p != nil {
		if host, err = IsHost(tx.Context(), tx, e.ID, p.ID); err != nil {
			return err
		}
	}
	ev := e.Policy(host)
	if !policy.CanSeeDate(p, ev, d.Visibility, g.Policy(), rel) || rel == policy.RemovedFromGroup {
		return write.ErrNotAllowed
	}
	if !policy.CanAnswer(p, ev, d.Visibility, g.Policy(), rel, d.Cancelled(), !d.EndsAt.After(tx.Now)) {
		return ErrDateGone
	}
	if d.NeedsRoom {
		mine, err := answers.Mine(tx.Context(), tx, d.ID, p.ID)
		if err != nil {
			return err
		}
		if c.Status != policy.AnswerCant || c.Scope != policy.ScopeDate || !policy.WithdrawWhileWaiting(mine) {
			return ErrDateGone
		}
	}
	ids := []int64{d.ID}
	if c.Scope != policy.ScopeDate {
		if !policy.CanAnswerSeries(p, ev, g.Policy(), rel, e.Repeat != Once) {
			return write.ErrNotAllowed
		}
		// Only dates on now are answered. One cancelled now and brought back later comes
		// back unanswered, like a date added later.
		from := d.StartsAt
		if c.Scope == policy.ScopeAll {
			from = tx.Now
		}
		rows, err := tx.Query(`SELECT `+dateColumns+` FROM dates d WHERE d.event_id = ? AND d.status = 'scheduled' AND d.needs_room=0
			AND d.ends_at > ? AND d.starts_at >= ? AND d.id <> ? ORDER BY d.starts_at`, e.ID, tx.Now.Unix(), from.Unix(), d.ID)
		if err != nil {
			return err
		}
		for rows.Next() {
			x, err := scanDate(rows)
			if err != nil {
				rows.Close()
				return err
			}
			if policy.CanAnswer(p, ev, x.Visibility, g.Policy(), rel, false, false) {
				ids = append(ids, x.ID)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	c.Dates = len(ids)
	if c.Status == policy.AnswerCant && len(ids) > 1 && !c.Confirmed {
		return ErrConfirmCantGo
	}
	tx.Subject(d.UID)
	tx.Subject(e.UID)
	n, err := answers.Set(tx, p.ID, ids, c.Status)
	if err != nil {
		return err
	}
	c.Waiting = n.Waiting
	tx.Detail("answer", c.Status)
	tx.Detail("scope", c.Scope)
	tx.Detail("dates", strconv.Itoa(n.Written))
	if n.Waiting > 0 {
		tx.Detail("waiting", strconv.Itoa(n.Waiting))
	}
	return nil
}

// asGuest is a signed-in guest's answer: Going, for this date alone, on a date a
// signed-out visitor may answer.
func (c *Answer) asGuest(tx *write.Tx, d Row, e Event, g groups.Group) error {
	if !policy.CanSeeDate(nil, e.Policy(false), d.Visibility, g.Policy(), policy.NoMembership) || c.Status != policy.AnswerGoing || c.Scope != policy.ScopeDate {
		return write.ErrNotAllowed
	}
	if d.NeedsRoom || !policy.GuestCanAnswer(e.Policy(false), d.Visibility, g.Policy(), d.Cancelled(), !d.EndsAt.After(tx.Now)) {
		return ErrDateGone
	}
	tx.Subject(d.UID)
	tx.Subject(e.UID)
	was, err := answers.Mine(tx.Context(), tx, d.ID, tx.Actor.Person.ID)
	if err != nil {
		return err
	}
	n, err := answers.Set(tx, tx.Actor.Person.ID, []int64{d.ID}, policy.AnswerGoing)
	if err != nil {
		return err
	}
	c.Dates, c.Waiting = 1, n.Waiting
	tx.Detail("answer", c.Status)
	tx.Detail("guest", "1")
	if was == policy.AnswerGoing || was == policy.AnswerWaiting {
		return nil
	}
	// A guest has no pages of their own: a new answer comes with its manage link.
	return notices.SendManage(tx, tx.Actor.Person.ID, d.ID)
}
