package notices

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"fold/internal/db"
	"fold/internal/mail"
	"fold/internal/policy"
	"fold/internal/write"
)

// Bounces and spam complaints (R60, DEC-112, DEC-113), as the mail
// service's webhook reports them: each stops email to the address it was
// about until an admin clears it. A person's own unsubscribe on Postmark's
// broadcast stream stops announcements and reminders until they turn them
// back on (R103).

// Stop kinds, as mail_stops keeps them.
const (
	StopBounce    = "bounce"
	StopComplaint = "complaint"
	StopBroadcast = "broadcast" // the person's own, on the broadcast stream (R103)
	StopBlocked   = "blocked"   // the church's, on the broadcast stream (R104)
)

// ReportLife is how long a webhook record's key is kept: far longer than
// the mail service goes on sending one again.
const ReportLife = 30 * 24 * time.Hour

// MayEmail asks policy whether Fold may email an address now, under s on
// the stream on: as the person whose address it is, their choices and
// stops; or, for an address that is nobody's, as anyone new. Every sender
// asks it as the email goes.
func MayEmail(ctx context.Context, q db.Querier, address string, s policy.Switch, on policy.Stream) (bool, error) {
	var id int64
	err := q.QueryRowContext(ctx, `SELECT id FROM people WHERE email = ?`, strings.ToLower(address)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return policy.MailOn(s, on, policy.Mailee{}), nil
	}
	if err != nil {
		return false, err
	}
	m, err := MaileeOf(ctx, q, id)
	return err == nil && policy.MailOn(s, on, m), err
}

// AddStop adds one stop in force, by its kind and the stream it came
// from as live_mail_stops has them, to m, and says whether kind is a
// stop's. A bounce or a complaint from the broadcast stream holds only the
// mail that goes on it (R104).
func AddStop(m *policy.Mailee, kind, stream string) bool {
	b := stream == streamOf(true)
	switch kind {
	case StopBounce:
		m.Bouncing, m.Broadcast.Bouncing = m.Bouncing || !b, m.Broadcast.Bouncing || b
	case StopComplaint:
		m.Complained, m.Broadcast.Complained = m.Complained || !b, m.Broadcast.Complained || b
	case StopBroadcast:
		m.Broadcast.Unsubscribed = true
	case StopBlocked:
		m.Broadcast.Blocked = true
	default:
		return false
	}
	return true
}

// Stop is one kind of stop in force on a person: when it began, zero for
// none, and whether it came from the broadcast stream alone, so holds only
// the mail that goes on it (R104).
type Stop struct {
	Since         time.Time
	BroadcastOnly bool
}

// Stops are a person's stops in force, by kind.
type Stops struct{ Bouncing, Complained, Unsubscribed, Blocked Stop }

func StopsOf(ctx context.Context, q db.Querier, personID int64) (Stops, error) {
	rows, err := q.QueryContext(ctx, `SELECT kind, coalesce(min(CASE WHEN stream = 'transactional' THEN since END), min(since)), min(stream = 'broadcast') FROM live_mail_stops WHERE person_id = ? GROUP BY kind`, personID)
	if err != nil {
		return Stops{}, err
	}
	defer rows.Close()
	var s Stops
	for rows.Next() {
		var kind string
		var st Stop
		var since int64
		if err := rows.Scan(&kind, &since, &st.BroadcastOnly); err != nil {
			return s, err
		}
		st.Since = time.Unix(since, 0)
		switch kind {
		case StopBounce:
			s.Bouncing = st
		case StopComplaint:
			s.Complained = st
		case StopBroadcast:
			s.Unsubscribed = st
		case StopBlocked:
			s.Blocked = st
		}
	}
	return s, rows.Err()
}

// Report is the mail service telling Fold about an address: a hard bounce
// or a spam complaint stops email to it, the person's own unsubscribe on
// the broadcast stream stops announcements and reminders (R103), and the
// service sending to it again on a stream clears the stops that came from
// that stream (R70), as Postmark keeps its own. It is the system acting,
// and explains why someone's email stopped, so it is audited (R20) with
// the person's id alone. An address that is nobody's now, a soft bounce
// or a change already made changes nothing; a record that changed
// something is kept by its key, so the same record sent again never undoes
// an admin's Clear.
type Report struct{ mail.Report }

func (Report) Action() string { return "email.report" }

func (c Report) Apply(tx *write.Tx) error {
	if c.Key == "" {
		return write.ErrNothing
	}
	res, err := tx.Exec(`INSERT INTO mail_reports (key, at) VALUES (?, ?) ON CONFLICT DO NOTHING`, c.Key, tx.Now.Unix())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return write.ErrNothing
	}
	var id int64
	var uid string
	err = tx.QueryRow(`SELECT id, uid FROM people WHERE email = ?`, strings.ToLower(c.Address)).Scan(&id, &uid)
	if errors.Is(err, sql.ErrNoRows) {
		return write.ErrNothing
	}
	if err != nil {
		return err
	}
	var changed bool
	switch c.Kind {
	case mail.HardBounce, mail.Complaint, mail.BroadcastStopped, mail.BroadcastBlocked:
		kind := map[mail.ReportKind]string{mail.HardBounce: StopBounce, mail.Complaint: StopComplaint,
			mail.BroadcastStopped: StopBroadcast, mail.BroadcastBlocked: StopBlocked}[c.Kind]
		// A stop already in force keeps the day it began; one left from an
		// address since changed starts again.
		res, err := tx.Exec(`INSERT INTO mail_stops (person_id, kind, stream, address, since) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (person_id, kind, stream) DO UPDATE SET address = excluded.address, since = excluded.since WHERE address <> excluded.address`,
			id, kind, streamOf(c.Broadcast), strings.ToLower(c.Address), tx.Now.Unix())
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		changed = n > 0
	case mail.Resubscribed:
		if changed, err = clearStops(tx, id, c.Address, c.Broadcast); err != nil {
			return err
		}
	}
	if !changed {
		return write.ErrNothing
	}
	tx.Subject(uid)
	tx.Detail("report", string(c.Kind))
	return nil
}

// streamOf is how mail_stops names the stream a stop came from.
func streamOf(broadcast bool) string {
	if broadcast {
		return "broadcast"
	}
	return "transactional"
}

// clearStops deletes the stops on a person's address that came from one
// stream, the broadcast stream's or the transactional one's, and says
// whether there were any.
func clearStops(tx *write.Tx, personID int64, address string, broadcast bool) (bool, error) {
	res, err := tx.Exec(`DELETE FROM mail_stops WHERE person_id = ? AND address = ? AND stream = ?`,
		personID, strings.ToLower(address), streamOf(broadcast))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ClearAddress is `fold clear-bounce`, run at the server (R69): it clears
// the bounce and complaint on whoever's address it is, so a church whose
// only admin's address bounced is never locked out. It is the system acting, audited
// with the person's id alone. Cleared says whether there was anything to
// clear.
type ClearAddress struct {
	Address string
	Cleared bool
}

func (*ClearAddress) Action() string { return "email.clear" }

func (c *ClearAddress) Apply(tx *write.Tx) error {
	if !tx.Actor.IsSystem() {
		return write.ErrNotAllowed
	}
	var id int64
	var uid string
	err := tx.QueryRow(`SELECT id, uid FROM people WHERE email = ?`, strings.ToLower(c.Address)).Scan(&id, &uid)
	if errors.Is(err, sql.ErrNoRows) {
		return write.ErrNothing
	}
	if err != nil {
		return err
	}
	res, err := tx.Exec(`DELETE FROM mail_stops WHERE person_id = ? AND address = ? AND kind IN (?, ?)`, id, strings.ToLower(c.Address), StopBounce, StopComplaint)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return write.ErrNothing
	}
	c.Cleared = true
	tx.Subject(uid)
	tx.Detail("from", "server")
	return nil
}

// ClearStop is an admin clearing a bounce or a spam complaint on a person,
// so email goes to their address again.
type ClearStop struct{ PersonUID, Kind string }

func (ClearStop) Action() string { return "email.clear" }

func (c ClearStop) Apply(tx *write.Tx) error {
	p := tx.Actor.Person
	if p == nil || !policy.IsAdmin(p.Policy()) || (c.Kind != StopBounce && c.Kind != StopComplaint) {
		return write.ErrNotAllowed
	}
	res, err := tx.Exec(`DELETE FROM mail_stops WHERE kind = ? AND person_id = (SELECT id FROM people WHERE uid = ?)`, c.Kind, c.PersonUID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return write.ErrNothing
	}
	tx.Subject(c.PersonUID)
	tx.Detail("stop", c.Kind)
	return nil
}

// JobBroadcastOn lifts Postmark's own stop on the broadcast stream after a
// person turns announcements and reminders back on (R103). Its ref is the
// person; its secret, sealed while it waits, is a BroadcastOn.
const JobBroadcastOn = "mail.broadcast_on"

// BroadcastOn is the stop a person lifted: the address it was on, kept
// only in the job's sealed secret, and when it began.
type BroadcastOn struct {
	Address string
	Since   int64
}

// TurnBroadcastOn is a person turning announcements and reminders back on
// from their own Email settings page (R103). It is their own choice, so it
// acts on whoever is signed in, names nobody else, and lifts only their
// own unsubscribe (policy.MayTurnBroadcastOn). It lifts the site's stop now
// and queues the job that lifts Postmark's after the commit. On says
// whether there was a stop to lift.
type TurnBroadcastOn struct{ On bool }

func (*TurnBroadcastOn) Action() string { return "email.broadcast_on" }

func (c *TurnBroadcastOn) Apply(tx *write.Tx) error {
	p := tx.Actor.Person
	if p == nil {
		return write.ErrNotAllowed
	}
	m, err := MaileeOf(tx.Context(), tx, p.ID)
	switch {
	case err != nil:
		return err
	case policy.MayTurnBroadcastOn(m):
	case policy.BroadcastHeld(m) == policy.Sends:
		return write.ErrNothing
	default:
		// The church's block, or a bounce or complaint there, which only
		// the church lifts, in Postmark (R104); lifting Postmark's stop
		// would undo it.
		return write.ErrNotAllowed
	}
	on := BroadcastOn{Address: p.Email}
	if err := tx.QueryRow(`SELECT since FROM live_mail_stops WHERE person_id = ? AND kind = ?`, p.ID, StopBroadcast).Scan(&on.Since); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM mail_stops WHERE person_id = ? AND kind = ?`, p.ID, StopBroadcast); err != nil {
		return err
	}
	secret, err := json.Marshal(on)
	if err != nil {
		return err
	}
	tx.Subject(p.UID)
	tx.Detail("stop", StopBroadcast)
	c.On = true
	return tx.Enqueue(write.NewJob{Kind: JobBroadcastOn, Ref: p.ID, Secret: secret})
}

// BroadcastStillOff is the job giving up on lifting Postmark's stop: the
// site's stop goes back on, so the page offers to turn them back on again,
// and the person hears at the bell. It is the system acting, and explains
// why their email stays stopped (R20). An address no longer theirs, or a
// stop already back, changes nothing.
type BroadcastStillOff struct {
	PersonID int64
	BroadcastOn
}

func (BroadcastStillOff) Action() string { return "email.broadcast_still_off" }

func (c BroadcastStillOff) Apply(tx *write.Tx) error {
	var uid string
	err := tx.QueryRow(`SELECT uid FROM people WHERE id = ? AND email = ? AND status IN ('active', 'guest')`, c.PersonID, strings.ToLower(c.Address)).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		return write.ErrNothing
	}
	if err != nil {
		return err
	}
	res, err := tx.Exec(`INSERT INTO mail_stops (person_id, kind, stream, address, since) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (person_id, kind, stream) DO UPDATE SET address = excluded.address, since = excluded.since WHERE address <> excluded.address`,
		c.PersonID, StopBroadcast, streamOf(true), strings.ToLower(c.Address), c.Since)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return write.ErrNothing
	}
	tx.Subject(uid)
	tx.Detail("stop", StopBroadcast)
	return Add(tx, New{PersonID: c.PersonID, Kind: BroadcastNotOn})
}
