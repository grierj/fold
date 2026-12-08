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
	"fold/internal/settings"
	"fold/internal/write"
)

// JobChurch builds the church's data after the ask commits; its ref is the
// asking session's row, never its token.
const JobChurch = accounts.JobChurchExport

// ErrTooSoon is an ask within policy.ChurchExportEvery of any admin's last.
var ErrTooSoon = errors.New("export: the church's data was asked for within the hour")

// AskChurch is an admin, having given their code just now, asking for the
// church's data. Spend takes the church's one an hour last, so an ask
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
	tx.Notify("export")
	if err := tx.Enqueue(write.NewJob{Kind: JobChurch, Ref: tx.Actor.SessionID}); err != nil {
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
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM jobs j JOIN sessions s ON s.id = j.ref
		WHERE j.kind = ? AND j.state = 'pending' AND s.person_id = ?)`, JobChurch, personID).Scan(&n)
	return n, err
}

func counted(tx *write.Tx, counts map[string]int) {
	for k, n := range counts {
		tx.Detail(k, strconv.Itoa(n))
	}
}

// ready tells the admin who asked, at the bell, and queues the cleanup for
// when its day is up.
type ready struct {
	admin people.Person
	z     Zip
}

func (ready) Action() string { return "export.church_ready" }

func (c ready) Apply(tx *write.Tx) error {
	tx.Subject(c.admin.UID)
	tx.Notify("export")
	counted(tx, c.z.Counts)
	if err := tx.Enqueue(write.NewJob{Kind: accounts.JobLinkCleanup, RunAt: tx.Now.Add(policy.ExportKept)}); err != nil {
		return err
	}
	return notices.Add(tx, notices.New{PersonID: c.admin.ID, Kind: notices.ExportReady})
}

// stopped tells the admin who asked, at the bell, that it was not built.
type stopped struct{ personID int64 }

func (stopped) Action() string { return "export.church_stopped" }

func (c stopped) Apply(tx *write.Tx) error {
	var uid string
	if err := tx.QueryRow(`SELECT uid FROM people WHERE id = ?`, c.personID).Scan(&uid); err != nil {
		return err
	}
	tx.Subject(uid)
	tx.Notify("export")
	return notices.Add(tx, notices.New{PersonID: c.personID, Kind: notices.ExportStopped})
}

// Download is the admin who asked, having given their code just now,
// downloading the church's data, which every admin is told of by email
// (R83). The file is taken off the disk last, so a refusal keeps it; a
// commit failing after loses it, and the admin asks again.
type Download struct {
	Store Store
	Zip   Zip // set on success
}

func (*Download) Action() string { return "export.church_downloaded" }

func (c *Download) Apply(tx *write.Tx) error {
	p := tx.Actor.Person
	if p == nil {
		return write.ErrNotAllowed
	}
	at, mine := c.Store.Ready(p.UID)
	// One left over from before an erasure, while deleting it is owed, is
	// never handed out.
	if _, due, err := owed(tx); err != nil || due || !policy.CanDownloadExport(p.Policy(), mine, at, tx.Now) {
		return cmp.Or(err, write.ErrNotAllowed)
	}
	if err := tx.NeedFreshCode(); err != nil {
		return err
	}
	tx.Subject(p.UID)
	tx.Notify("export")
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

// generation is how many people have been erased (settings.ErasureGeneration).
func generation(ctx context.Context, q db.Querier) (int64, error) {
	var g int64
	err := q.QueryRowContext(ctx, `SELECT coalesce((SELECT CAST(value AS INTEGER) FROM settings WHERE key = ?), 0)`, settings.ErasureGeneration).Scan(&g)
	return g, err
}

// Jobs builds the church's data in the background.
type Jobs struct {
	Exec   *write.Executor
	Reader *db.Reader
	Store  Store
}

func (j Jobs) Register(r *write.Runner) { r.Handle(JobChurch, j.church) }

var errStopped = errors.New("export: the asking session no longer may")

// church builds it read as the asking session's admin, while that session
// is still signed in as one with its code given just now
// (policy.CanBuildChurchExport); otherwise it tells them. Run twice, it
// builds it again in its place, as it does when someone is erased while
// it is built.
func (j Jobs) church(ctx context.Context, job write.Job) error {
	var s people.Session
	var personID, gen int64
	var z Zip
	now := j.Exec.Clock().Now()
	err := j.Reader.Read(ctx, func(q *sql.Tx) error {
		var hash []byte
		if err := q.QueryRowContext(ctx, `SELECT token_hash, person_id FROM sessions WHERE id = ?`, job.Ref).Scan(&hash, &personID); err != nil {
			return err
		}
		var err error
		if s, err = people.BySession(ctx, q, hash, now); err != nil || !policy.CanBuildChurchExport(s.Person.Policy(), s.CodeAt, now) {
			return cmp.Or(err, errStopped)
		}
		if gen, err = generation(ctx, q); err != nil {
			return err
		}
		z, err = Church(ctx, q, s.Person, now)
		return err
	})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case errors.Is(err, errStopped) || errors.Is(err, people.ErrNotFound):
		return j.Exec.Run(ctx, write.System(), stopped{personID})
	case err == nil:
		err = j.Store.put(s.Person.UID, now, z, func() bool {
			var g int64
			err := j.Reader.Read(ctx, func(q *sql.Tx) error {
				var err error
				g, err = generation(ctx, q)
				return err
			})
			return err == nil && g == gen
		})
	}
	if err != nil {
		return err
	}
	return j.Exec.Run(ctx, write.System(), ready{admin: s.Person, z: z})
}
