package export

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"strconv"

	"fold/internal/accounts"
	"fold/internal/db"
	"fold/internal/notices"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/write"
)

// JobChurch builds the church's data after the ask commits; its ref is the
// admin who asked.
const JobChurch = "export.church"

// ErrTooSoon is an ask within policy.ChurchExportEvery of the last one, by
// any admin. Nothing is changed.
var ErrTooSoon = errors.New("export: the church's data was asked for within the hour")

// AskChurch is an admin, having given their code just now, asking for the
// church's data. Spend takes the church's one an hour, last, so an ask
// refused for any other reason spends nothing.
type AskChurch struct{ Spend func() bool }

func (AskChurch) Action() string { return "export.church_asked" }

func (c AskChurch) Apply(tx *write.Tx) error {
	p := tx.Actor.Person
	if p == nil || !policy.CanExportChurch(p.Policy()) {
		return write.ErrNotAllowed
	}
	if err := tx.NeedFreshCode(); err != nil {
		return err
	}
	tx.Subject(p.UID)
	if err := tx.Enqueue(write.NewJob{Kind: JobChurch, Ref: p.ID}); err != nil {
		return err
	}
	if c.Spend == nil || !c.Spend() {
		return ErrTooSoon
	}
	return nil
}

// Pending reports whether the admin's ask waits for its job.
func Pending(ctx context.Context, q db.Querier, personID int64) (bool, error) {
	var n bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM jobs WHERE kind = ? AND ref = ? AND state = 'pending')`, JobChurch, personID).Scan(&n)
	return n, err
}

func counted(tx *write.Tx, counts map[string]int) {
	for k, n := range counts {
		tx.Detail(k, strconv.Itoa(n))
	}
}

// ready tells the admin who asked, at the bell, that the church's data
// waits for them, and queues the cleanup for when its day is up.
type ready struct {
	admin people.Person
	z     Zip
}

func (ready) Action() string { return "export.church_ready" }

func (c ready) Apply(tx *write.Tx) error {
	tx.Subject(c.admin.UID)
	counted(tx, c.z.Counts)
	if err := tx.Enqueue(write.NewJob{Kind: accounts.JobLinkCleanup, RunAt: tx.Now.Add(policy.ExportKept)}); err != nil {
		return err
	}
	return notices.Add(tx, notices.New{PersonID: c.admin.ID, Kind: notices.ExportReady})
}

// Download is the admin who asked, having given their code just now,
// downloading the church's data: every admin is told by email (R83), and
// the file is taken off the disk, last, so a refusal keeps it. A commit
// that fails after loses it, and the admin asks again. Zip is set on
// success.
type Download struct {
	Store Store
	Zip   Zip
}

func (*Download) Action() string { return "export.church_downloaded" }

func (c *Download) Apply(tx *write.Tx) error {
	p := tx.Actor.Person
	if p == nil {
		return write.ErrNotAllowed
	}
	at, mine := c.Store.Ready(p.UID)
	if !policy.CanDownloadExport(p.Policy(), mine, at, tx.Now) {
		return write.ErrNotAllowed
	}
	if err := tx.NeedFreshCode(); err != nil {
		return err
	}
	tx.Subject(p.UID)
	tx.Detail("ready", strconv.FormatInt(at.Unix(), 10))
	if err := notices.ToAdmins(tx, notices.New{Kind: notices.ExportDownloaded, ActorID: p.ID}); err != nil {
		return err
	}
	z, err := c.Store.take(p.UID, at)
	if errors.Is(err, errUnopened) {
		return write.ErrNotAllowed
	}
	c.Zip = z
	counted(tx, z.Counts)
	return err
}

// Jobs builds the church's data in the background.
type Jobs struct {
	Exec   *write.Executor
	Reader *db.Reader
	Store  Store
}

func (j Jobs) Register(r *write.Runner) { r.Handle(JobChurch, j.church) }

var errStopped = errors.New("export: the admin who asked no longer is one")

// church builds what an admin asked for, read as them, while they still
// are one. Run twice, it builds it again in its place.
func (j Jobs) church(ctx context.Context, job write.Job) error {
	var admin people.Person
	var z Zip
	now := j.Exec.Clock().Now()
	err := j.Reader.Read(ctx, func(q *sql.Tx) error {
		var err error
		if admin, err = people.ByID(ctx, q, job.Ref); err != nil || !policy.CanExportChurch(admin.Policy()) {
			return cmp.Or(err, errStopped)
		}
		z, err = Church(ctx, q, admin, now)
		return err
	})
	if errors.Is(err, errStopped) || errors.Is(err, people.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := j.Store.put(admin.UID, now, z); err != nil {
		return err
	}
	return j.Exec.Run(ctx, write.System(), ready{admin: admin, z: z})
}
