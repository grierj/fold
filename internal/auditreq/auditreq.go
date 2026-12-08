// Package auditreq is asking to open the sealed audit log (P17, R6, R7, R16,
// R17, R79): the request, another admin's decision or a lone admin's
// leaders being told, and the one release, downloaded once by its asker.
// Every step tells every admin and the church office. Nothing here is a
// link that acts or a GET that changes anything, and only the release job
// reads the log.
package auditreq

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"fold/internal/db"
	"fold/internal/notices"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/settings"
	"fold/internal/write"
)

// JobAdvance does whatever is due for a request (policy.AuditNext). It is
// queued at each step and for when it would lapse or expire, and the hourly
// cleanup runs it for every request unfinished, so none stays stuck holding
// the church's one request. Its ref is the request.
const JobAdvance = "audit.advance"

var (
	// ErrRefused is an ask policy refuses now; the page says why.
	ErrRefused = errors.New("auditreq: the log cannot be asked for now")
	// ErrChoice is an ask without a purpose or scope the page offers.
	ErrChoice = errors.New("auditreq: choose why and what")
	ErrGone   = errors.New("auditreq: no such request")
	// ErrUnopened is a release sealed under a key the server no longer
	// has; Unopened then ends it.
	ErrUnopened = errors.New("auditreq: the release does not open")
)

// Request is one request, as its page and its steps read it.
type Request struct {
	policy.AuditRequest
	ID                              int64
	UID, AskerUID, PersonUID, Scope string
	DeciderUID, Purpose, Zone       string
	From, To                        time.Time
}

func unix(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(n, 0)
}

func load(ctx context.Context, q db.Querier, where string, arg any) (Request, error) {
	var r Request
	var from, to, asked, decided, ready int64
	err := q.QueryRowContext(ctx, `SELECT r.id, r.uid, r.state, r.lone, r.asker_id, a.uid, coalesce(s.uid, ''),
		coalesce(d.uid, ''), r.purpose, r.zone, r.scope, coalesce(r.from_at, 0), coalesce(r.to_at, 0), r.created_at, coalesce(r.decided_at, 0), coalesce(r.ready_at, 0)
		FROM audit_requests r JOIN people a ON a.id = r.asker_id LEFT JOIN people s ON s.id = r.person_id LEFT JOIN people d ON d.id = r.decider_id
		WHERE r.`+where+` = ?`, arg).Scan(&r.ID, &r.UID, &r.State, &r.Lone, &r.AskerID, &r.AskerUID, &r.PersonUID,
		&r.DeciderUID, &r.Purpose, &r.Zone, &r.Scope, &from, &to, &asked, &decided, &ready)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrGone
	}
	r.From, r.To, r.AskedAt, r.DecidedAt, r.ReadyAt = unix(from), unix(to), unix(asked), unix(decided), unix(ready)
	return r, err
}

// ByUID is the request a page names.
func ByUID(ctx context.Context, q db.Querier, uid string) (Request, error) {
	return load(ctx, q, "uid", uid)
}

// Asking is what asking depends on for an admin: policy's facts, the
// church's unfinished request if there is one, and the leaders a request
// with nobody to approve it also tells, of approved, active groups,
// besides the asker, whom the site may email (R16, R17, R99).
type Asking struct {
	policy.AuditAsk
	Current string
	Leaders []int64
}

func Facts(ctx context.Context, q db.Querier, personID int64, now time.Time) (Asking, error) {
	var a Asking
	var last sql.NullInt64
	err := q.QueryRowContext(ctx, `SELECT coalesce((SELECT value FROM settings WHERE key = ?1), '') <> '',
		coalesce((SELECT uid FROM audit_requests WHERE state IN (?3, ?4, ?5)), ''),
		(SELECT max(created_at) FROM audit_requests WHERE asker_id = ?2)`,
		settings.OfficeEmail, personID, policy.AuditOpen, policy.AuditApproved, policy.AuditReleased).Scan(&a.Office, &a.Current, &last)
	if err != nil {
		return a, err
	}
	a.Unfinished, a.LastAsked = a.Current != "", unix(last.Int64)
	var admins []*policy.Person
	rows, err := q.QueryContext(ctx, `SELECT id, coalesce(admin_since, 0) FROM people WHERE is_admin = 1 AND status = 'active'`)
	if err != nil {
		return a, err
	}
	for rows.Next() {
		var p policy.Person
		var since int64
		rows.Scan(&p.ID, &since)
		p.Admin, p.AdminSince = true, unix(since)
		admins = append(admins, &p)
	}
	rows.Close()
	a.Approvers = policy.AuditApprovers(admins, personID, now)
	rows, err = q.QueryContext(ctx, `SELECT DISTINCT m.person_id FROM active_memberships m JOIN groups g ON g.id = m.group_id
		WHERE m.role = 'leader' AND g.status = 'active' AND m.person_id <> ?
		AND NOT EXISTS (SELECT 1 FROM live_mail_stops s WHERE s.person_id = m.person_id AND s.kind = 'bounce' AND s.stream = 'transactional') ORDER BY m.person_id`, personID)
	if err != nil {
		return a, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		a.Leaders = append(a.Leaders, id)
	}
	a.OtherLeaders = len(a.Leaders)
	return a, rows.Err()
}

// Ask is an admin, their code given just now, asking to open the log. For
// one person it names them; for dates, the first and last days, as
// YYYY-MM-DD on the church's clock, which the request keeps.
type Ask struct {
	Purpose, Scope, PersonUID string
	FromDay, ToDay            string
	UID                       string // the request, once made
}

func (*Ask) Action() string { return "audit.asked" }

func (c *Ask) Apply(tx *write.Tx) error {
	p := tx.Actor.Person
	if p == nil || !policy.IsAdmin(p.Policy()) {
		return write.ErrNotAllowed
	}
	if err := tx.NeedFreshCode(); err != nil {
		return err
	}
	var person sql.NullInt64
	var from, to any
	var zone string
	tx.QueryRow(`SELECT value FROM settings WHERE key = ?`, settings.ChurchZone).Scan(&zone)
	loc, err := time.LoadLocation(zone)
	if err != nil || zone == "" || zone == "Local" {
		zone, loc = "UTC", time.UTC
	}
	first, ferr := time.ParseInLocation("2006-01-02", c.FromDay, loc)
	last, lerr := time.ParseInLocation("2006-01-02", c.ToDay, loc)
	switch _, known := policy.AuditPurposes[c.Purpose]; {
	case !known:
		return ErrChoice
	case c.Scope == policy.AuditPerson:
		if err := tx.QueryRow(`SELECT id FROM people WHERE uid = ? AND status <> 'erased'`, c.PersonUID).Scan(&person); err != nil {
			return errors.Join(ErrChoice, err)
		}
		tx.Subject(c.PersonUID)
	case c.Scope == policy.AuditDates && ferr == nil && lerr == nil && !last.Before(first):
		from, to = first.Unix(), last.AddDate(0, 0, 1).Unix()
		tx.Detail("from", c.FromDay)
		tx.Detail("to", c.ToDay)
	case c.Scope != policy.AuditAll:
		return ErrChoice
	}
	facts, err := Facts(tx.Context(), tx, p.ID, tx.Now)
	if err != nil {
		return err
	}
	if policy.AuditRefusal(facts.AuditAsk, tx.Now) != "" {
		return ErrRefused
	}
	lone, leaders := facts.Approvers == 0, facts.Leaders
	if !lone {
		leaders = nil
	}
	c.UID = people.NewUID()
	res, err := tx.Exec(`INSERT INTO audit_requests (uid, asker_id, purpose, scope, person_id, from_at, to_at, zone, lone, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.UID, p.ID, c.Purpose, c.Scope, person, from, to, zone, lone, tx.Now.Unix())
	if err != nil {
		return err
	}
	id, _ := res.LastInsertId()
	tx.Subject(c.UID)
	tx.Notify("audit:" + c.UID)
	tx.Detail("purpose", c.Purpose)
	tx.Detail("scope", c.Scope)
	tx.Detail("leaders", strconv.Itoa(len(leaders)))
	if err := notices.AuditTold(tx, notices.AuditAsked, id, p.ID, leaders); err != nil {
		return err
	}
	// After its emails, so the job finds them queued (policy.AuditNext).
	return advance(tx, id, tx.Now, tx.Now.Add(policy.AuditLapse))
}

func advance(tx *write.Tx, id int64, at ...time.Time) error {
	for _, t := range at {
		if err := tx.Enqueue(write.NewJob{Kind: JobAdvance, Ref: id, RunAt: t}); err != nil {
			return err
		}
	}
	return nil
}

// act loads the request a command names, inside its write, when policy
// lets the actor take this step.
func act(tx *write.Tx, uid string, may func(*policy.Person, policy.AuditRequest, time.Time) bool) (Request, *people.Person, error) {
	r, err := load(tx.Context(), tx, "uid", uid)
	p := tx.Actor.Person
	if errors.Is(err, ErrGone) || (err == nil && (p == nil || !may(p.Policy(), r.AuditRequest, tx.Now))) {
		return r, p, write.ErrNotAllowed
	}
	tx.Subject(r.UID)
	return r, p, err
}

// move sets the request's state; leaving open, it notes when, and who
// decided when someone did.
func (r Request) move(tx *write.Tx, state string, decider int64) error {
	var by any
	if decider != 0 {
		by = decider
	}
	_, err := tx.Exec(`UPDATE audit_requests SET decided_at = CASE state WHEN 'open' THEN ?1 ELSE decided_at END, state = ?2,
		decider_id = coalesce(?3, decider_id) WHERE id = ?4`, tx.Now.Unix(), state, by, r.ID)
	if err == nil {
		tx.Notify("audit:" + r.UID)
	}
	return err
}

// Move takes an open request on: another admin, their code given just
// now, approving or refusing it, or its asker withdrawing it.
type Move struct{ UID, To string } // policy.AuditApproved, AuditRefused or AuditWithdrawn

func (c Move) Action() string { return "audit." + c.To }

func (c Move) Apply(tx *write.Tx) error {
	may := policy.CanDecideAudit
	switch c.To {
	case policy.AuditWithdrawn:
		may = policy.CanWithdrawAudit
	case policy.AuditApproved, policy.AuditRefused:
	default:
		return write.ErrNotAllowed
	}
	r, p, err := act(tx, c.UID, may)
	if err != nil {
		return err
	}
	var decider int64
	if c.To != policy.AuditWithdrawn {
		if err := tx.NeedFreshCode(); err != nil {
			return err
		}
		decider = p.ID
	}
	if err := r.move(tx, c.To, decider); err != nil {
		return err
	}
	if err := notices.AuditTold(tx, "audit."+c.To, r.ID, p.ID, nil); err != nil || c.To != policy.AuditApproved {
		return err
	}
	return advance(tx, r.ID, tx.Now, tx.Now.Add(policy.AuditLapse))
}

// Download is the asker, their code given just now, taking the release:
// it is deleted from the disk as it is read, and every admin and the
// office are told. A commit failing after loses it; nothing else could.
type Download struct {
	Store Store
	UID   string
	File  []byte // set on success
}

func (*Download) Action() string { return "audit.downloaded" }

func (c *Download) Apply(tx *write.Tx) error {
	r, p, err := act(tx, c.UID, policy.CanDownloadAudit)
	if err != nil {
		return err
	}
	if err := tx.NeedFreshCode(); err != nil {
		return err
	}
	if err := r.move(tx, policy.AuditDownloaded, 0); err != nil {
		return err
	}
	if err := notices.AuditTold(tx, notices.AuditDownloaded, r.ID, p.ID, nil); err != nil {
		return err
	}
	if c.File, err = c.Store.take(r.UID, r.ReadyAt); errors.Is(err, ErrUnopened) {
		return err
	} else if err != nil {
		return write.ErrNotAllowed // deleted already
	}
	tx.Detail("bytes", strconv.Itoa(len(c.File)))
	return nil
}

// Unopened ends a release its asker went to download that no longer
// opens, a secret key having been replaced since it was made: it expires,
// and is deleted.
type Unopened struct {
	Store Store
	UID   string
}

func (Unopened) Action() string { return "audit.expired" }

func (c Unopened) Apply(tx *write.Tx) error {
	r, _, err := act(tx, c.UID, policy.CanDownloadAudit)
	if err != nil {
		return err
	}
	tx.Detail("why", "unopened")
	c.Store.Remove(r.UID)
	return r.move(tx, policy.AuditExpired, 0)
}

// StopForRestore ends the request open or approved in a database being
// restored: the restore cancelled the emails telling of it, which may
// never have gone, so it fails closed. Every admin and the office are
// told afresh. It runs on the staged copy, before it goes live.
type StopForRestore struct{}

func (StopForRestore) Action() string { return "audit.stopped" }

func (StopForRestore) Apply(tx *write.Tx) error {
	var uid string
	err := tx.QueryRow(`SELECT uid FROM audit_requests WHERE state IN (?, ?)`, policy.AuditOpen, policy.AuditApproved).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		return write.ErrNothing
	}
	r, err := load(tx.Context(), tx, "uid", uid)
	if err != nil {
		return err
	}
	tx.Subject(r.UID)
	if err := r.move(tx, policy.AuditStopped, 0); err != nil {
		return err
	}
	return notices.AuditTold(tx, notices.AuditStopped, r.ID, 0, nil)
}

// AskerGone withdraws the open or approved request of an admin whose role
// ends, inside the write that ends it, and tells every admin, the office
// and them. Whoever ended it is the request's decider.
func AskerGone(tx *write.Tx, personID int64) error {
	var uid string
	err := tx.QueryRow(`SELECT uid FROM audit_requests WHERE asker_id = ? AND state IN (?, ?)`, personID, policy.AuditOpen, policy.AuditApproved).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	r, err := load(tx.Context(), tx, "uid", uid)
	if err != nil {
		return err
	}
	tx.Subject(r.UID)
	tx.Detail("audit_request", policy.AuditWithdrawn)
	if err := r.move(tx, policy.AuditWithdrawn, tx.Actor.Person.ID); err != nil {
		return err
	}
	return notices.AuditTold(tx, notices.AuditWithdrawn, r.ID, tx.Actor.Person.ID, nil)
}

// wait checks again in a minute for a lone admin's request whose emails
// are still trying. It is upkeep (R19).
type wait struct{ id int64 }

func (wait) Action() string { return "audit.wait" }
func (wait) Upkeep()        {}

func (c wait) Apply(tx *write.Tx) error { return advance(tx, c.id, tx.Now.Add(time.Minute)) }

// step is the job's lapse, expiry or release, made only while policy,
// asked again inside the write, still says it is due.
type step struct {
	id      int64
	next    string
	ready   time.Time         // a release: when its file was written
	details map[string]string // a release: what it holds
	done    bool
}

var stepActions = map[string]string{policy.AuditLapses: "audit.lapsed", policy.AuditExpires: "audit.expired", policy.AuditRelease: "audit.released"}

func (c *step) Action() string { return stepActions[c.next] }

func (c *step) Apply(tx *write.Tx) error {
	r, m, err := facts(tx.Context(), tx, c.id)
	if err != nil || policy.AuditNext(r.AuditRequest, m, tx.Now) != c.next {
		if err == nil {
			err = write.ErrNothing
		}
		return err
	}
	tx.Subject(r.UID)
	switch c.next {
	case policy.AuditLapses:
		if err := r.move(tx, policy.AuditLapsed, 0); err != nil {
			return err
		}
		return notices.AuditTold(tx, notices.AuditLapsed, r.ID, 0, nil)
	case policy.AuditExpires:
		return r.move(tx, policy.AuditExpired, 0)
	}
	for k, v := range c.details {
		tx.Detail(k, v)
	}
	if _, err := tx.Exec(`UPDATE audit_requests SET state = ?, ready_at = ? WHERE id = ?`, policy.AuditReleased, c.ready.Unix(), r.ID); err != nil {
		return err
	}
	tx.Notify("audit:" + r.UID)
	c.done = true
	if err := notices.Add(tx, notices.New{PersonID: r.AskerID, Kind: notices.AuditReady, RequestID: r.ID}); err != nil {
		return err
	}
	return advance(tx, r.ID, c.ready.Add(policy.AuditKept))
}

// facts is a request and how the emails telling of it stand.
func facts(ctx context.Context, q db.Querier, id int64) (Request, policy.AuditMails, error) {
	r, err := load(ctx, q, "id", id)
	if err != nil {
		return r, policy.AuditMails{}, err
	}
	m, err := Mails(ctx, q, id)
	return r, m, err
}

// Mails is how the emails telling of a request stand.
func Mails(ctx context.Context, q db.Querier, id int64) (policy.AuditMails, error) {
	var m policy.AuditMails
	err := q.QueryRowContext(ctx, `SELECT coalesce(sum(state = 'pending'), 0), coalesce(sum(state IN ('failed', 'cancelled')), 0) FROM jobs WHERE kind = ? AND ref = ?`,
		notices.JobAuditMail, id).Scan(&m.Pending, &m.Failed)
	return m, err
}

// Asked is a request admin pages still mention (policy.AuditBanner).
type Asked struct {
	UID, Asker, Purpose string
	At                  time.Time
}

// Recent is every request made within policy.AuditBanner, newest first.
func Recent(ctx context.Context, q db.Querier, now time.Time) ([]Asked, error) {
	rows, err := q.QueryContext(ctx, `SELECT r.uid, a.name, r.purpose, r.created_at FROM audit_requests r JOIN people a ON a.id = r.asker_id
		WHERE r.created_at > ? ORDER BY r.id DESC`, now.Add(-policy.AuditBanner).Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Asked
	for rows.Next() {
		var x Asked
		var at int64
		if err := rows.Scan(&x.UID, &x.Asker, &x.Purpose, &at); err != nil {
			return nil, err
		}
		x.Asker, x.Purpose, x.At = people.Shown(x.Asker), policy.AuditPurposes[x.Purpose], time.Unix(at, 0)
		out = append(out, x)
	}
	return out, rows.Err()
}
