package write

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"fold/internal/keys"
)

// Workers claim higher priorities first. A crash after delivery but before
// recording the result can run a job again, so handlers must tolerate retries.
const (
	PriorityBulk   = 0
	PriorityNotice = 5
	PriorityAuth   = 10
)

type NewJob struct {
	Kind string
	Ref  int64 // the id of the row the job is about
	// Secret, when set, is sealed while the job waits and erased when it ends.
	Secret []byte
	RunAt  time.Time // zero means now
	// UniqueKey, when set, makes a second job with the same key a no-op.
	UniqueKey string
	// Priority overrides the default lane for Kind when non-zero.
	Priority int
}

func DefaultPriority(kind string) int {
	switch kind {
	case "mail.link", "mail.approved", "mail.welcome", "mail.invitation",
		"mail.account_exists", "mail.request_received", "mail.teen_request",
		"mail.guest_confirm", "mail.guest_going",
		"mail.email_current", "mail.email_new", "mail.email_changed", "mail.email_changed_feed", "mail.email_taken",
		"mail.erased", "mail.audit":
		return PriorityAuth
	case "mail.notice", "mail.notice_optional":
		return PriorityNotice
	default:
		return PriorityBulk
	}
}

// Enqueue queues j in the command's transaction.
func (t *Tx) Enqueue(j NewJob) error {
	t.queued = true
	return enqueue(t.ctx, t.tx, t.keys, t.Now, j)
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func enqueue(ctx context.Context, x execer, k *keys.Keys, now time.Time, j NewJob) error {
	runAt := j.RunAt
	if runAt.IsZero() {
		runAt = now
	}
	var secret []byte
	if j.Secret != nil {
		secret = k.Seal(keys.Jobs, j.Secret)
	}
	var unique any
	if j.UniqueKey != "" {
		unique = j.UniqueKey
	}
	prio := j.Priority
	if prio == 0 {
		prio = DefaultPriority(j.Kind)
	}
	_, err := x.ExecContext(ctx, `INSERT INTO jobs (kind, ref, secret, unique_key, priority, run_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (unique_key) DO NOTHING`,
		j.Kind, j.Ref, secret, unique, prio, runAt.Unix(), now.Unix())
	if err != nil {
		return fmt.Errorf("write: enqueue %s: %w", j.Kind, err)
	}
	return nil
}

// CancelJobs cancels pending jobs of a kind about one row (a newer link
// replaces an older one, so its email is no longer wanted).
func (t *Tx) CancelJobs(kind string, ref int64) error {
	_, err := t.Exec(`UPDATE jobs SET state = 'cancelled', secret = NULL, finished_at = ?
		WHERE kind = ? AND ref = ? AND state = 'pending'`, t.Now.Unix(), kind, ref)
	return err
}

type Job struct {
	ID       int64
	Kind     string
	Ref      int64
	Secret   []byte // opened; nil if none
	Attempts int
}

// Last is whether this run is the job's last: if it fails, it is not
// tried again.
func (j Job) Last() bool { return j.Attempts+1 >= maxAttempts }

// Handler does one job. Returning Permanent(err) stops retries.
type Handler func(ctx context.Context, j Job) error

type permanent struct{ error }

func (p permanent) Unwrap() error { return p.error }

func Permanent(err error) error { return permanent{err} }

func IsPermanent(err error) bool { return errors.As(err, new(permanent)) }

// Recurring is a job that schedules its next run when it ends.
type Recurring struct {
	Kind string
	Next func(now time.Time) time.Time
}

type inFlightJob struct {
	prio int
	ref  int64
}

// Runner dispatches background jobs from SQLite through a small bounded worker
// pool while all database writes still serialize through the single writer.
type Runner struct {
	e         *Executor
	handlers  map[string]Handler
	recurring []Recurring
	log       *slog.Logger
	poll      time.Duration
	workers   int

	mu        sync.Mutex
	inFlight  map[int64]inFlightJob
	scheduled bool
}

const (
	maxAttempts    = 6
	defaultWorkers = 4
)

func NewRunner(e *Executor, log *slog.Logger) *Runner {
	return &Runner{
		e: e, handlers: map[string]Handler{}, log: log,
		poll: 15 * time.Second, workers: defaultWorkers,
		inFlight: map[int64]inFlightJob{},
	}
}

func (r *Runner) Handle(kind string, h Handler) { r.handlers[kind] = h }

// Kinds is every kind of job the runner handles.
func (r *Runner) Kinds() []string { return slices.Sorted(maps.Keys(r.handlers)) }

func (r *Runner) Every(rec Recurring) { r.recurring = append(r.recurring, rec) }

// Schedule makes sure every recurring job has its next run queued, replacing
// any unstarted future scheduled run whose time has changed.
func (r *Runner) Schedule(ctx context.Context) error {
	now := r.e.clock.Now()
	for _, rec := range r.recurring {
		if err := r.schedule(ctx, rec, now); err != nil {
			return err
		}
	}
	r.mu.Lock()
	r.scheduled = true
	r.mu.Unlock()
	return nil
}

// Reschedule refreshes the pending run for the named recurring kinds when the
// runner has already scheduled them.
func (r *Runner) Reschedule(ctx context.Context, kinds ...string) error {
	r.mu.Lock()
	scheduled := r.scheduled
	r.mu.Unlock()
	if !scheduled {
		return nil
	}
	now := r.e.clock.Now()
	for _, rec := range r.recurring {
		if len(kinds) > 0 && !slices.Contains(kinds, rec.Kind) {
			continue
		}
		if err := r.schedule(ctx, rec, now); err != nil {
			return err
		}
	}
	return nil
}

func (r *Runner) schedule(ctx context.Context, rec Recurring, now time.Time) error {
	at := rec.Next(now)
	key := fmt.Sprintf("%s@%d", rec.Kind, at.Unix())
	tx, err := r.e.w.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("write: schedule %s: %w", rec.Kind, err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM jobs
		WHERE kind = ? AND state = 'pending' AND attempts = 0 AND run_at > ?
		AND instr(unique_key, ?) = 1 AND unique_key <> ?`,
		rec.Kind, now.Unix(), rec.Kind+"@", key); err != nil {
		return fmt.Errorf("write: replace %s: %w", rec.Kind, err)
	}
	if err := enqueue(ctx, tx, r.e.keys, now, NewJob{Kind: rec.Kind, RunAt: at, UniqueKey: key}); err != nil {
		return err
	}
	return tx.Commit()
}

// Loop runs due jobs with a bounded worker pool until ctx ends. When more
// than one worker runs, at most workers-1 non-auth jobs run at once so at
// least one worker stays immediately available for interactive auth mail.
// Closing stop pauses between jobs, allowing each handler and its outcome
// to finish together. Context cancellation interrupts work on shutdown.
func (r *Runner) Loop(ctx context.Context, stop <-chan struct{}) {
	if err := r.Schedule(ctx); err != nil {
		r.log.Error("jobs: schedule", "err", err)
	}
	workers := max(r.workers, 1)
	reserveAuth := workers > 1
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			t := time.NewTicker(r.poll)
			defer t.Stop()
			for {
				if _, err := r.runDue(ctx, reserveAuth, stop); err != nil && ctx.Err() == nil {
					r.log.Error("jobs: run", "err", err)
				}
				select {
				case <-ctx.Done():
					return
				case <-stop:
					return
				case <-t.C:
				case <-r.e.wake:
				}
			}
		}()
	}
	wg.Wait()
}

// RunDue runs every job that is due now, highest priority first, and returns
// how many it ran. Tests call it directly instead of waiting on the loop.
func (r *Runner) RunDue(ctx context.Context) (int, error) {
	return r.runDue(ctx, false, nil)
}

func (r *Runner) runDue(ctx context.Context, reserveAuth bool, stop <-chan struct{}) (int, error) {
	n := 0
	for ctx.Err() == nil {
		select {
		case <-stop:
			return n, nil
		default:
		}
		j, ok, err := r.next(ctx, reserveAuth)
		if err != nil || !ok {
			return n, err
		}
		r.run(ctx, j)
		n++
	}
	return n, ctx.Err()
}

func (r *Runner) next(ctx context.Context, reserveAuth bool) (Job, bool, error) {
	for {
		r.mu.Lock()
		var excluded []string
		var blockedRefs []string
		var blockedRefVals []any
		args := []any{r.e.clock.Now().Unix()}
		nonAuth := 0
		for id, cur := range r.inFlight {
			excluded = append(excluded, "?")
			args = append(args, id)
			if cur.prio < PriorityAuth {
				nonAuth++
			} else if cur.ref > 0 {
				blockedRefs = append(blockedRefs, "?")
				blockedRefVals = append(blockedRefVals, cur.ref)
			}
		}
		query := `SELECT id, kind, ref, secret, attempts, priority FROM jobs WHERE state = 'pending' AND run_at <= ?`
		if len(excluded) > 0 {
			query += ` AND id NOT IN (` + strings.Join(excluded, ",") + `)`
		}
		if reserveAuth && nonAuth >= max(r.workers, 1)-1 {
			query += ` AND priority >= ?`
			args = append(args, PriorityAuth)
		} else if len(blockedRefs) > 0 {
			// Do not race a lower-priority follow-up job (such as audit.advance)
			// against an in-flight auth job for the same ref (such as mail.audit).
			query += ` AND NOT (priority < ? AND ref IN (` + strings.Join(blockedRefs, ",") + `))`
			args = append(args, PriorityAuth)
			args = append(args, blockedRefVals...)
		}
		query += ` ORDER BY priority DESC, run_at, id LIMIT 1`
		var j Job
		var sealed []byte
		var prio int
		err := r.e.w.QueryRowContext(ctx, query, args...).Scan(&j.ID, &j.Kind, &j.Ref, &sealed, &j.Attempts, &prio)
		if errors.Is(err, sql.ErrNoRows) {
			r.mu.Unlock()
			return Job{}, false, nil
		}
		if err != nil {
			r.mu.Unlock()
			return Job{}, false, err
		}
		r.inFlight[j.ID] = inFlightJob{prio: prio, ref: j.Ref}
		r.mu.Unlock()
		r.e.Wake()

		if sealed != nil {
			j.Secret, _, err = r.e.keys.Open(keys.Jobs, sealed)
			if err != nil {
				r.finish(ctx, j, Permanent(err))
				continue
			}
		}
		return j, true, nil
	}
}

func (r *Runner) run(ctx context.Context, j Job) {
	h, ok := r.handlers[j.Kind]
	var err error
	if !ok {
		err = Permanent(fmt.Errorf("no handler for job kind %q", j.Kind))
	} else {
		err = h(ctx, j)
	}
	r.finish(ctx, j, err)
}

type jobState string

const (
	jobPending jobState = "pending"
	jobDone    jobState = "done"
	jobFailed  jobState = "failed"
)

func (r *Runner) finish(ctx context.Context, j Job, jobErr error) {
	defer func() {
		r.mu.Lock()
		delete(r.inFlight, j.ID)
		r.mu.Unlock()
		r.e.Wake()
	}()
	now := r.e.clock.Now()
	attempts := j.Attempts + 1
	state := jobDone
	var lastError string
	if jobErr != nil {
		lastError = scrub(jobErr.Error())
		if j.Last() || IsPermanent(jobErr) {
			state = jobFailed
		} else {
			state = jobPending
		}
	}
	var err error
	if state == jobPending {
		wait := time.Duration(attempts*attempts) * 30 * time.Second
		r.log.Info("jobs: will retry", "kind", j.Kind, "id", j.ID, "attempts", attempts, "in", wait, "err", lastError)
		_, err = r.e.w.ExecContext(ctx, `UPDATE jobs SET attempts = ?, last_error = ?, run_at = ? WHERE id = ?`,
			attempts, lastError, now.Add(wait).Unix(), j.ID)
	} else {
		if state == jobFailed {
			r.log.Warn("jobs: failed", "kind", j.Kind, "id", j.ID, "attempts", attempts, "err", lastError)
		}
		_, err = r.e.w.ExecContext(ctx, `UPDATE jobs SET state = ?, secret = NULL, attempts = ?, last_error = ?, finished_at = ? WHERE id = ?`,
			state, attempts, lastError, now.Unix(), j.ID)
	}
	if err != nil {
		r.log.Error("jobs: record outcome", "id", j.ID, "err", err)
	} else {
		r.notifyJob(ctx, j)
		if state != jobPending {
			r.scheduleNext(ctx, j.Kind)
		}
	}
}

func (r *Runner) notifyJob(ctx context.Context, j Job) {
	switch j.Kind {
	case "mail.link":
		var setup bool
		if err := r.e.w.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM links WHERE id = ? AND purpose = 'setup')`, j.Ref).Scan(&setup); err == nil && setup {
			r.e.Notify("setup")
		}
	case "export.church":
		r.e.Notify("export")
	case "mail.audit", "audit.advance":
		var uid string
		if err := r.e.w.QueryRowContext(ctx, `SELECT uid FROM audit_requests WHERE id = ?`, j.Ref).Scan(&uid); err == nil && uid != "" {
			r.e.Notify("audit:" + uid)
		}
	}
}

func (r *Runner) scheduleNext(ctx context.Context, kind string) {
	for _, rec := range r.recurring {
		if rec.Kind != kind {
			continue
		}
		now := r.e.clock.Now()
		if err := r.schedule(ctx, rec, now); err != nil {
			r.log.Error("jobs: schedule next", "kind", kind, "err", err)
		}
		// Nothing reads a recurring job's finished runs, and one may run
		// every few minutes; a week of them is kept to look into.
		if _, err := r.e.w.ExecContext(ctx, `DELETE FROM jobs WHERE kind = ? AND state <> 'pending' AND finished_at < ?`,
			kind, now.Add(-RecurringKept).Unix()); err != nil {
			r.log.Error("jobs: prune", "kind", kind, "err", err)
		}
	}
}

// RecurringKept is how long a recurring job's finished runs are kept.
const RecurringKept = 7 * 24 * time.Hour

var addressPattern = regexp.MustCompile(`[^\s<>"'@]+@[^\s<>"']+`)

// scrub removes email addresses and caps the length, so a provider's error
// message does not put personal data in the jobs table or the log.
func scrub(s string) string {
	s = addressPattern.ReplaceAllString(s, "(address)")
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}
