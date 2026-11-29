package notices

import (
	"context"
	"database/sql"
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
// about until an admin clears it.

// Stop kinds, as mail_stops keeps them.
const (
	StopBounce    = "bounce"
	StopComplaint = "complaint"
)

// ReportLife is how long a webhook record's key is kept: far longer than
// the mail service goes on sending one again.
const ReportLife = 30 * 24 * time.Hour

// MayEmail asks policy whether Fold may email an address now, under s: as
// the person whose address it is, their choices and stops; or, for an
// address that is nobody's, as anyone new. Every sender asks it as the
// email goes.
func MayEmail(ctx context.Context, q db.Querier, address string, s policy.Switch) (bool, error) {
	var id int64
	err := q.QueryRowContext(ctx, `SELECT id FROM people WHERE email = ?`, strings.ToLower(address)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return policy.MailOn(s, policy.Mailee{}), nil
	}
	if err != nil {
		return false, err
	}
	m, err := MaileeOf(ctx, q, id)
	return err == nil && policy.MailOn(s, m), err
}

// Stops is when each stop in force on a person began; zero is none.
type Stops struct{ Bouncing, Complained time.Time }

func StopsOf(ctx context.Context, q db.Querier, personID int64) (Stops, error) {
	rows, err := q.QueryContext(ctx, `SELECT kind, since FROM live_mail_stops WHERE person_id = ?`, personID)
	if err != nil {
		return Stops{}, err
	}
	defer rows.Close()
	var s Stops
	for rows.Next() {
		var kind string
		var since int64
		if err := rows.Scan(&kind, &since); err != nil {
			return s, err
		}
		if kind == StopBounce {
			s.Bouncing = time.Unix(since, 0)
		} else {
			s.Complained = time.Unix(since, 0)
		}
	}
	return s, rows.Err()
}

// Report is the mail service telling Fold about an address: a hard bounce
// or a spam complaint stops email to it, the service sending to it again
// clears those stops (R70), and an unsubscribe through the service's own
// link turns off that email's kind. It is the system acting,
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
	case mail.HardBounce, mail.Complaint:
		kind := map[mail.ReportKind]string{mail.HardBounce: StopBounce, mail.Complaint: StopComplaint}[c.Kind]
		// A stop already in force keeps the day it began; one left from an
		// address since changed starts again.
		res, err := tx.Exec(`INSERT INTO mail_stops (person_id, kind, address, since) VALUES (?, ?, ?, ?)
			ON CONFLICT (person_id, kind) DO UPDATE SET address = excluded.address, since = excluded.since WHERE address <> excluded.address`,
			id, kind, strings.ToLower(c.Address), tx.Now.Unix())
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		changed = n > 0
	case mail.Resubscribed:
		if changed, err = clearStops(tx, id, c.Address); err != nil {
			return err
		}
	case mail.Unsubscribed:
		m, err := MaileeOf(tx.Context(), tx, id)
		if err != nil {
			return err
		}
		s := policy.ProviderUnsubscribe(m, policy.Switch(c.Tag))
		if changed, err = setOff(tx, id, s, true); err != nil {
			return err
		}
		tx.Detail("switch", string(s))
	}
	if !changed {
		return write.ErrNothing
	}
	tx.Subject(uid)
	tx.Detail("report", string(c.Kind))
	return nil
}

// clearStops deletes the stops on a person's address, bounce and complaint
// alike, and says whether there were any.
func clearStops(tx *write.Tx, personID int64, address string) (bool, error) {
	res, err := tx.Exec(`DELETE FROM mail_stops WHERE person_id = ? AND address = ?`, personID, strings.ToLower(address))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ClearAddress is `fold clear-bounce`, run at the server (R69): it clears
// the stops on whoever's address it is, so a church whose only admin's
// address bounced is never locked out. It is the system acting, audited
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
	if c.Cleared, err = clearStops(tx, id, c.Address); err != nil || !c.Cleared {
		if err == nil {
			err = write.ErrNothing
		}
		return err
	}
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
