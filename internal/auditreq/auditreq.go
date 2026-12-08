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

	"fold/internal/auditreq/internal/sqlc"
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

func requestFromRow(row sqlc.GetByUIDRow) Request {
	return Request{
		AuditRequest: policy.AuditRequest{
			State:     row.State,
			Lone:      row.Lone != 0,
			AskerID:   row.AskerID,
			AskedAt:   unix(row.CreatedAt),
			DecidedAt: unix(row.DecidedAt),
			ReadyAt:   unix(row.ReadyAt),
		},
		ID:         row.ID,
		UID:        row.Uid,
		AskerUID:   row.AskerUid,
		PersonUID:  row.PersonUid,
		Scope:      row.Scope,
		DeciderUID: row.DeciderUid,
		Purpose:    row.Purpose,
		Zone:       row.Zone,
		From:       unix(row.FromAt),
		To:         unix(row.ToAt),
	}
}

func loadByID(ctx context.Context, q db.Querier, id int64) (Request, error) {
	row, err := sqlc.New(db.ReadDBTX(q)).GetByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Request{}, ErrGone
	}
	if err != nil {
		return Request{}, err
	}
	return requestFromRow(sqlc.GetByUIDRow(row)), nil
}

// ByUID is the request a page names.
func ByUID(ctx context.Context, q db.Querier, uid string) (Request, error) {
	row, err := sqlc.New(db.ReadDBTX(q)).GetByUID(ctx, uid)
	if errors.Is(err, sql.ErrNoRows) {
		return Request{}, ErrGone
	}
	if err != nil {
		return Request{}, err
	}
	return requestFromRow(row), nil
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
	queries := sqlc.New(db.ReadDBTX(q))
	summary, err := queries.GetAskSummary(ctx, sqlc.GetAskSummaryParams{
		OfficeKey:     settings.OfficeEmail,
		StateOpen:     policy.AuditOpen,
		StateApproved: policy.AuditApproved,
		StateReleased: policy.AuditReleased,
		AskerID:       personID,
	})
	if err != nil {
		return a, err
	}
	a.Office = summary.HasOffice != 0
	a.Current = summary.CurrentUid
	a.Unfinished, a.LastAsked = a.Current != "", unix(summary.LastAsked)

	adminRows, err := queries.ListActiveAdmins(ctx)
	if err != nil {
		return a, err
	}
	admins := make([]*policy.Person, 0, len(adminRows))
	for _, row := range adminRows {
		admins = append(admins, &policy.Person{
			ID:         row.ID,
			Admin:      true,
			AdminSince: unix(row.AdminSince),
		})
	}
	a.Approvers = policy.AuditApprovers(admins, personID, now)

	a.Leaders, err = queries.ListOtherLeaders(ctx, personID)
	if err != nil {
		return a, err
	}
	a.OtherLeaders = len(a.Leaders)
	return a, nil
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
	queries := sqlc.New(tx)
	var person, from, to sql.NullInt64
	zone, err := queries.GetSettingValue(tx.Context(), settings.ChurchZone)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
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
		pid, err := queries.GetActivePersonIDByUID(tx.Context(), c.PersonUID)
		if err != nil {
			return errors.Join(ErrChoice, err)
		}
		person = sql.NullInt64{Int64: pid, Valid: true}
		tx.Subject(c.PersonUID)
	case c.Scope == policy.AuditDates && ferr == nil && lerr == nil && !last.Before(first):
		from = sql.NullInt64{Int64: first.Unix(), Valid: true}
		to = sql.NullInt64{Int64: last.AddDate(0, 0, 1).Unix(), Valid: true}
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
	var loneInt int64
	if lone {
		loneInt = 1
	} else {
		leaders = nil
	}
	c.UID = people.NewUID()
	id, err := queries.CreateRequest(tx.Context(), sqlc.CreateRequestParams{
		Uid:       c.UID,
		AskerID:   p.ID,
		Purpose:   c.Purpose,
		Scope:     c.Scope,
		PersonID:  person,
		FromAt:    from,
		ToAt:      to,
		Zone:      zone,
		Lone:      loneInt,
		CreatedAt: tx.Now.Unix(),
	})
	if err != nil {
		return err
	}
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
	r, err := ByUID(tx.Context(), tx, uid)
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
	var by sql.NullInt64
	if decider != 0 {
		by = sql.NullInt64{Int64: decider, Valid: true}
	}
	err := sqlc.New(tx).MoveRequest(tx.Context(), sqlc.MoveRequestParams{
		NowUnix:   sql.NullInt64{Int64: tx.Now.Unix(), Valid: true},
		State:     state,
		DeciderID: by,
		ID:        r.ID,
	})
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
	uid, err := sqlc.New(tx).FindUIDByStates(tx.Context(), sqlc.FindUIDByStatesParams{
		State1: policy.AuditOpen,
		State2: policy.AuditApproved,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return write.ErrNothing
	}
	if err != nil {
		return err
	}
	r, err := ByUID(tx.Context(), tx, uid)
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
	uid, err := sqlc.New(tx).FindAskerUIDByStates(tx.Context(), sqlc.FindAskerUIDByStatesParams{
		AskerID: personID,
		State1:  policy.AuditOpen,
		State2:  policy.AuditApproved,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	r, err := ByUID(tx.Context(), tx, uid)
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
	if err := sqlc.New(tx).MarkReleased(tx.Context(), sqlc.MarkReleasedParams{
		State:   policy.AuditReleased,
		ReadyAt: sql.NullInt64{Int64: c.ready.Unix(), Valid: true},
		ID:      r.ID,
	}); err != nil {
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
	r, err := loadByID(ctx, q, id)
	if err != nil {
		return r, policy.AuditMails{}, err
	}
	m, err := Mails(ctx, q, id)
	return r, m, err
}

// Mails is how the emails telling of a request stand.
func Mails(ctx context.Context, q db.Querier, id int64) (policy.AuditMails, error) {
	row, err := sqlc.New(db.ReadDBTX(q)).CountRequestMails(ctx, sqlc.CountRequestMailsParams{
		Kind: notices.JobAuditMail,
		Ref:  id,
	})
	return policy.AuditMails{Pending: int(row.Pending), Failed: int(row.Failed)}, err
}

// Asked is a request admin pages still mention (policy.AuditBanner).
type Asked struct {
	UID, Asker, Purpose string
	At                  time.Time
}

// Recent is every request made within policy.AuditBanner, newest first.
func Recent(ctx context.Context, q db.Querier, now time.Time) ([]Asked, error) {
	rows, err := sqlc.New(db.ReadDBTX(q)).ListRecent(ctx, now.Add(-policy.AuditBanner).Unix())
	if err != nil {
		return nil, err
	}
	out := make([]Asked, 0, len(rows))
	for _, r := range rows {
		out = append(out, Asked{
			UID:     r.Uid,
			Asker:   people.Shown(r.Name),
			Purpose: policy.AuditPurposes[r.Purpose],
			At:      time.Unix(r.CreatedAt, 0),
		})
	}
	return out, nil
}
