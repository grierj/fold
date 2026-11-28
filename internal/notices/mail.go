package notices

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"fold/internal/db"
	"fold/internal/keys"
	"fold/internal/policy"
	"fold/internal/write"
)

// Every notice also emails (R56), under its kind's switch, and each person
// chooses which kinds of optional email they get (DEC-115).

// dateGone is a date going away: always emailed to someone who said Going
// or Maybe to it (R59), and under event updates to someone waiting on it.
const dateGone policy.Switch = "date-gone"

// mailing is every notice kind and the switch its email follows
// (docs/PLAN.md, slice 3). Add refuses a kind that is not here, so no kind
// can be added without one.
var mailing = map[string]policy.Switch{
	AccountRequested: policy.AdminNotices,
	GroupRequested:   policy.AdminNotices,
	GroupApproved:    policy.GroupUpdates,
	GroupRejected:    policy.GroupUpdates,
	GroupDeleted:     policy.GroupUpdates,
	MemberAdded:      policy.GroupUpdates,
	MadeLeader:       policy.GroupUpdates,
	Invited:          policy.GroupUpdates,
	EventOpened:      policy.EventUpdates,
	HostNamed:        policy.EventUpdates,
	NoRoom:           policy.EventUpdates,
	DatesRestored:    policy.EventUpdates,
	DatesRetimed:     policy.EventUpdates,
	Promoted:         policy.Always,
	AnswerRemoved:    policy.Always, // R62
	AnswerRemovedAll: policy.Always,
	DateCancelled:    dateGone,
	EventDeleted:     dateGone,
	DatesDropped:     dateGone,
	DatesMoved:       dateGone,
}

// MailSwitch is the switch a notice's email follows.
func MailSwitch(n New) (policy.Switch, error) {
	s, ok := mailing[n.Kind]
	switch {
	case !ok:
		return "", fmt.Errorf("notices: %q has no email switch", n.Kind)
	case s != dateGone:
		return s, nil
	case policy.Urgent(n.Answer):
		return policy.Always, nil
	}
	return policy.EventUpdates, nil
}

const (
	// JobMail emails a notice that is always sent; JobOptionalMail one under
	// a switch, whose secret is its unsubscribe link's token. The ref of
	// each is the notice.
	JobMail         = "mail.notice"
	JobOptionalMail = "mail.notice_optional"

	// MailsPerDay is how many emails of one notice kind a person gets in a
	// day.
	MailsPerDay = 10
	// UrgentPerDay is how many always-sent notice emails a person gets in a
	// day, so nobody running an event can fill an inbox by cancelling and
	// restoring (R59). Past it the bell still tells them (R64).
	UrgentPerDay = 5
	// OptionalPerDay is how many optional notice emails a person gets in a
	// day, every switch together.
	OptionalPerDay = 20
)

// queueMail queues a notice's email under switch s, unless the person turned
// it off or a day's cap is spent; the bell has the notice either way.
func queueMail(tx *write.Tx, id, person int64, kind string, s policy.Switch) error {
	day := tx.Now.Add(-24 * time.Hour).Unix()
	var today int
	if err := tx.QueryRow(`SELECT count(*) FROM notices WHERE person_id = ? AND kind = ? AND created_at > ? AND id <= ?`,
		person, kind, day, id).Scan(&today); err != nil {
		return err
	}
	if today > MailsPerDay {
		return nil
	}
	m, err := MaileeOf(tx.Context(), tx, person)
	if err != nil || !policy.MailOn(s, m) {
		return err
	}
	job, limit := write.NewJob{Kind: JobOptionalMail, Ref: id}, OptionalPerDay
	if s == policy.Always {
		job.Kind, limit = JobMail, UrgentPerDay
	}
	// Counted from the jobs already queued, inside the one write, so the cap
	// is spent as each email is queued.
	var sent int
	if err := tx.QueryRow(`SELECT count(*) FROM jobs j JOIN notices n ON n.id = j.ref WHERE j.kind = ? AND j.created_at > ? AND n.person_id = ?`,
		job.Kind, day, person).Scan(&sent); err != nil {
		return err
	}
	if sent >= limit {
		return nil
	}
	switch {
	case s != policy.Always:
		token, err := UnsubscribeLink(tx, person, s)
		if err != nil {
			return err
		}
		job.Secret = []byte(token)
	case kind == Promoted:
		// A guest has no pages to sign in to: their mail carries a new
		// manage link to the date they moved up on (DEC-55).
		if job.Secret, err = guestManageLink(tx, id); err != nil {
			return err
		}
	}
	return tx.Enqueue(job)
}

// MaileeOf is a person as their email choices see them.
func MaileeOf(ctx context.Context, q db.Querier, personID int64) (policy.Mailee, error) {
	var m policy.Mailee
	var off string
	err := q.QueryRowContext(ctx, `SELECT p.status = 'guest', p.is_admin, coalesce((SELECT group_concat(kind) FROM mail_off WHERE person_id = p.id), '')
		FROM people p WHERE p.id = ?`, personID).Scan(&m.Guest, &m.Admin, &off)
	if err != nil {
		return m, err
	}
	m.Off = map[policy.Switch]bool{}
	for k := range strings.SplitSeq(off, ",") {
		if k != "" {
			m.Off[policy.Switch(k)] = true
		}
	}
	return m, nil
}

// UnsubscribeLink makes the link an optional email under s carries to its
// person, and returns its token for the job that sends it (DEC-114): one
// per email, random, and stored only as its hash.
func UnsubscribeLink(tx *write.Tx, personID int64, s policy.Switch) (string, error) {
	token := keys.Token()
	_, err := tx.Exec(`INSERT INTO unsubscribes (person_id, kind, token_hash, created_at) VALUES (?, ?, ?, ?)`,
		personID, string(s), keys.TokenHash(token), tx.Now.Unix())
	return token, err
}

// OptOut is an unsubscribe link that works: whose it is and what it turns
// off. Every other link reads as the zero OptOut, alike.
type OptOut struct {
	Works    bool
	PersonID int64
	Switch   policy.Switch
}

// LookUpOptOut reads an unsubscribe link without using it.
func LookUpOptOut(ctx context.Context, q db.Querier, token string, now time.Time) (OptOut, error) {
	if !keys.TokenShape(token) {
		return OptOut{}, nil
	}
	var o OptOut
	u := policy.Unsubscribe{Found: true}
	err := q.QueryRowContext(ctx, `SELECT u.person_id, u.kind, p.status, p.is_admin,
		EXISTS (SELECT 1 FROM answers a JOIN dates d ON d.id = a.date_id
			WHERE a.person_id = u.person_id AND a.status IN ('going', 'maybe', 'waiting') AND d.ends_at > ?)
		FROM unsubscribes u JOIN people p ON p.id = u.person_id WHERE u.token_hash = ?`, now.Unix(), keys.TokenHash(token)).
		Scan(&o.PersonID, &u.Switch, &u.Status, &u.Admin, &u.Upcoming)
	if errors.Is(err, sql.ErrNoRows) {
		return OptOut{}, nil
	}
	if err != nil || !policy.UnsubscribeWorks(u) {
		return OptOut{}, err
	}
	o.Works, o.Switch = true, u.Switch
	return o, nil
}

// OptionalFor is the switch an optional email's link turns off, read when
// the email is sent, and whether it should still go: not once its person
// turned that switch off since, or the link is gone with their account.
func OptionalFor(ctx context.Context, q db.Querier, token string) (policy.Switch, bool, error) {
	var s policy.Switch
	var person int64
	err := q.QueryRowContext(ctx, `SELECT kind, person_id FROM unsubscribes WHERE token_hash = ?`, keys.TokenHash(token)).Scan(&s, &person)
	if errors.Is(err, sql.ErrNoRows) {
		return s, false, nil
	}
	if err != nil {
		return s, false, err
	}
	m, err := MaileeOf(ctx, q, person)
	return s, err == nil && policy.MailOn(s, m), err
}

func setOff(tx *write.Tx, personID int64, s policy.Switch, off bool) (bool, error) {
	query := `DELETE FROM mail_off WHERE person_id = ? AND kind = ?`
	if off {
		query = `INSERT INTO mail_off (person_id, kind) VALUES (?, ?) ON CONFLICT DO NOTHING`
	}
	res, err := tx.Exec(query, personID, string(s))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func onOff(off bool) string { return map[bool]string{true: "off", false: "on"}[off] }

// SetMail is a person's own choice on the email settings page: one of their
// switches, or all optional email, on or off. It saves when changed
// (DEC-98); the last change wins.
type SetMail struct {
	Switch policy.Switch
	Off    bool
}

func (SetMail) Action() string { return "email.choice" }

func (c SetMail) Apply(tx *write.Tx) error {
	p := tx.Actor.Person
	if p == nil {
		return write.ErrNotAllowed
	}
	m, err := MaileeOf(tx.Context(), tx, p.ID)
	if err != nil {
		return err
	}
	if !policy.MayChoose(m, c.Switch) {
		return write.ErrNotAllowed
	}
	if changed, err := setOff(tx, p.ID, c.Switch, c.Off); err != nil || !changed {
		if err == nil {
			err = write.ErrNothing
		}
		return err
	}
	tx.Subject(p.UID)
	tx.Detail("switch", string(c.Switch))
	tx.Detail("now", onOff(c.Off))
	return nil
}

// Unsubscribe is an unsubscribe link's button, or the inbox's one-click
// (RFC 8058): it turns off the link's own kind and can do nothing else. A
// link that does not work changes nothing, the same as one that is already
// off. It acts for whoever holds the link, so the audit row names the
// person as its subject, as a manage link's cancel does.
type Unsubscribe struct{ Token string }

func (Unsubscribe) Action() string { return "email.unsubscribe" }

func (c Unsubscribe) Apply(tx *write.Tx) error {
	o, err := LookUpOptOut(tx.Context(), tx, c.Token, tx.Now)
	if err != nil || !o.Works {
		if err == nil {
			err = write.ErrNothing
		}
		return err
	}
	if changed, err := setOff(tx, o.PersonID, o.Switch, true); err != nil || !changed {
		if err == nil {
			err = write.ErrNothing
		}
		return err
	}
	var uid string
	if err := tx.QueryRow(`SELECT uid FROM people WHERE id = ?`, o.PersonID).Scan(&uid); err != nil {
		return err
	}
	tx.Subject(uid)
	tx.Detail("switch", string(o.Switch))
	tx.Detail("now", "off")
	return nil
}
