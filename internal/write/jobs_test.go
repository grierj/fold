package write_test

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"fold/internal/testenv"
	"fold/internal/write"
)

func queue(t *testing.T, env *testenv.Env, j write.NewJob) {
	t.Helper()
	err := env.Exec.Run(context.Background(), write.System(), fn{"test.queue", func(tx *write.Tx) error { return tx.Enqueue(j) }})
	if err != nil {
		t.Fatal(err)
	}
}

func TestJobSecretIsSealedThenErased(t *testing.T) {
	env := testenv.New(t)
	queue(t, env, write.NewJob{Kind: "mail.test", Ref: 7, Secret: []byte("raw-token")})
	var stored []byte
	env.Writer.QueryRow(`SELECT secret FROM jobs`).Scan(&stored)
	if stored == nil || bytes.Contains(stored, []byte("raw-token")) {
		t.Fatalf("secret stored as %q", stored)
	}
	r := write.NewRunner(env.Exec, env.Log)
	var got []byte
	r.Handle("mail.test", func(_ context.Context, j write.Job) error { got = j.Secret; return nil })
	if n, err := r.RunDue(context.Background()); n != 1 || err != nil {
		t.Fatalf("RunDue = %d, %v", n, err)
	}
	if string(got) != "raw-token" {
		t.Fatalf("handler got %q", got)
	}
	if n := env.Count(t, `SELECT count(*) FROM jobs WHERE state = 'done' AND secret IS NULL`); n != 1 {
		t.Fatal("secret not erased when the job ended")
	}
}

func TestJobRetriesThenFails(t *testing.T) {
	env := testenv.New(t)
	queue(t, env, write.NewJob{Kind: "flaky"})
	r := write.NewRunner(env.Exec, env.Log)
	calls, last := 0, 0
	r.Handle("flaky", func(_ context.Context, j write.Job) error {
		calls++
		if j.Last() {
			last = calls
		}
		return errors.New("timeout to smtp for pat@example.org")
	})
	ctx := context.Background()
	for range 10 {
		r.RunDue(ctx)
		env.Clock.Advance(time.Hour)
	}
	if calls != 6 || last != 6 {
		t.Fatalf("%d attempts, want 6, the last %d", calls, last)
	}
	var state, lastError string
	env.Writer.QueryRow(`SELECT state, last_error FROM jobs`).Scan(&state, &lastError)
	if state != "failed" || bytes.Contains([]byte(lastError), []byte("@")) {
		t.Fatalf("state %q, last_error %q", state, lastError)
	}
}

func TestPermanentErrorStopsAtOnce(t *testing.T) {
	env := testenv.New(t)
	queue(t, env, write.NewJob{Kind: "bad"})
	r := write.NewRunner(env.Exec, env.Log)
	calls := 0
	r.Handle("bad", func(context.Context, write.Job) error { calls++; return write.Permanent(errors.New("no")) })
	r.RunDue(context.Background())
	env.Clock.Advance(time.Hour)
	r.RunDue(context.Background())
	if calls != 1 {
		t.Fatalf("%d calls", calls)
	}
}

func TestJobWithUnreadableSecretFailsBeforeNextJobRuns(t *testing.T) {
	env := testenv.New(t)
	ctx := context.Background()
	queue(t, env, write.NewJob{Kind: "mail.test", Ref: 1, Secret: []byte("old-token")})
	queue(t, env, write.NewJob{Kind: "mail.test", Ref: 2, Secret: []byte("new-token")})
	if _, err := env.Writer.Exec(`UPDATE jobs SET secret = x'00' WHERE ref = 1`); err != nil {
		t.Fatal(err)
	}
	r := write.NewRunner(env.Exec, env.Log)
	var got string
	r.Handle("mail.test", func(_ context.Context, j write.Job) error {
		got = string(j.Secret)
		return nil
	})
	if n, err := r.RunDue(ctx); n != 1 || err != nil || got != "new-token" {
		t.Fatalf("RunDue = %d, %v, token = %q", n, err, got)
	}
	if n := env.Count(t, `SELECT count(*) FROM jobs WHERE ref = 1 AND state = 'failed' AND attempts = 1 AND secret IS NULL`); n != 1 {
		t.Fatal("unreadable job did not fail permanently")
	}
}

func TestRecurringSchedulesItsNextRun(t *testing.T) {
	env := testenv.New(t)
	r := write.NewRunner(env.Exec, env.Log)
	runs := 0
	r.Handle("nightly", func(context.Context, write.Job) error { runs++; return nil })
	r.Every(write.Recurring{Kind: "nightly", Next: func(now time.Time) time.Time {
		return now.Truncate(24 * time.Hour).Add(24*time.Hour + 3*time.Hour)
	}})
	ctx := context.Background()
	r.Schedule(ctx)
	r.Schedule(ctx) // twice is still one job
	if n := env.Count(t, `SELECT count(*) FROM jobs WHERE state = 'pending'`); n != 1 {
		t.Fatalf("%d pending", n)
	}
	for range 3 {
		env.Clock.Advance(24 * time.Hour)
		r.RunDue(ctx)
	}
	if runs != 3 {
		t.Fatalf("%d runs", runs)
	}
	if n := env.Count(t, `SELECT count(*) FROM jobs WHERE state = 'pending'`); n != 1 {
		t.Fatalf("%d pending after runs", n)
	}
}

func TestRecurringReplacesStaleFutureSchedule(t *testing.T) {
	env := testenv.New(t)
	r := write.NewRunner(env.Exec, env.Log)
	runs := 0
	offset := 2 * time.Hour
	r.Handle("monthly", func(context.Context, write.Job) error { runs++; return nil })
	r.Every(write.Recurring{Kind: "monthly", Next: func(now time.Time) time.Time {
		return now.Truncate(24 * time.Hour).Add(24*time.Hour + offset)
	}})
	ctx := t.Context()
	if err := r.Schedule(ctx); err != nil {
		t.Fatal(err)
	}
	// Moving the schedule forward replaces the unstarted future run instead of
	// leaving two pending rows.
	offset = 9 * time.Hour
	if err := r.Schedule(ctx); err != nil {
		t.Fatal(err)
	}
	if n := env.Count(t, `SELECT count(*) FROM jobs WHERE kind = 'monthly' AND state = 'pending'`); n != 1 {
		t.Fatalf("%d pending after schedule change, want 1", n)
	}
	// Moving back to the original time still schedules the job (no unique_key collision).
	offset = 2 * time.Hour
	if err := r.Reschedule(ctx, "monthly"); err != nil {
		t.Fatal(err)
	}
	if n := env.Count(t, `SELECT count(*) FROM jobs WHERE kind = 'monthly' AND state = 'pending'`); n != 1 {
		t.Fatalf("%d pending after moving back, want 1", n)
	}
	env.Clock.Advance(24*time.Hour + 3*time.Hour)
	if _, err := r.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	if runs != 1 {
		t.Fatalf("%d runs, want 1", runs)
	}
}

func TestRecurringScheduleKeepsDueRetryingAndAdHocJobs(t *testing.T) {
	env := testenv.New(t)
	r := write.NewRunner(env.Exec, env.Log)
	runs := 0
	offset := time.Hour
	r.Handle("often", func(context.Context, write.Job) error {
		runs++
		return nil
	})
	r.Every(write.Recurring{Kind: "often", Next: func(now time.Time) time.Time {
		return now.Add(offset)
	}})
	ctx := t.Context()
	queue(t, env, write.NewJob{Kind: "often", RunAt: env.Clock.Now().Add(30 * time.Minute)})
	if err := r.Schedule(ctx); err != nil {
		t.Fatal(err)
	}
	// Rescheduling replaces only the recurring slot, never an ad-hoc job.
	offset = 2 * time.Hour
	if err := r.Schedule(ctx); err != nil {
		t.Fatal(err)
	}
	if n := env.Count(t, `SELECT count(*) FROM jobs WHERE kind = 'often' AND state = 'pending'`); n != 2 {
		t.Fatalf("%d pending (want 1 ad-hoc + 1 recurring)", n)
	}
	// An overdue recurring job (run_at <= now) survives a startup Schedule.
	env.Clock.Advance(2 * time.Hour)
	offset = 5 * time.Hour
	if err := r.Schedule(ctx); err != nil {
		t.Fatal(err)
	}
	// Run the ad-hoc job first (succeeds), then fail the overdue recurring job
	// so it enters retry backoff (attempts = 1, run_at > now).
	var calls int
	r.Handle("often", func(context.Context, write.Job) error {
		calls++
		runs++
		if calls == 2 {
			return errors.New("temporary error")
		}
		return nil
	})
	if _, err := r.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	// Another Schedule must not remove the retrying recurring job.
	offset = 7 * time.Hour
	if err := r.Schedule(ctx); err != nil {
		t.Fatal(err)
	}
	if n := env.Count(t, `SELECT count(*) FROM jobs WHERE kind = 'often' AND state = 'pending' AND attempts = 1 AND unique_key LIKE 'often@%'`); n != 1 {
		t.Fatalf("retrying recurring job was lost: %d", n)
	}
	if runs != 2 {
		t.Fatalf("%d runs (want ad-hoc run + overdue recurring failure)", runs)
	}
}

// A recurring job's finished runs are pruned after a week, and only that
// kind's: other jobs' rows stay, since announcements read them.
func TestRecurringPrunesItsOldRuns(t *testing.T) {
	env := testenv.New(t)
	r := write.NewRunner(env.Exec, env.Log)
	r.Handle("often", func(context.Context, write.Job) error { return nil })
	r.Handle("once", func(context.Context, write.Job) error { return nil })
	r.Every(write.Recurring{Kind: "often", Next: func(now time.Time) time.Time { return now.Truncate(time.Hour).Add(time.Hour) }})
	ctx := context.Background()
	queue(t, env, write.NewJob{Kind: "once"})
	r.Schedule(ctx)
	for range 10 * 24 {
		env.Clock.Advance(time.Hour)
		r.RunDue(ctx)
	}
	if n := env.Count(t, `SELECT count(*) FROM jobs WHERE kind = 'often' AND state = 'done'`); n < 7*24-1 || n > 7*24+1 {
		t.Fatalf("%d finished runs kept", n)
	}
	if n := env.Count(t, `SELECT count(*) FROM jobs WHERE kind = 'once' AND state = 'done'`); n != 1 {
		t.Fatalf("another kind's row was pruned: %d", n)
	}
}

func TestJobPriorityLanes(t *testing.T) {
	env := testenv.New(t)
	r := write.NewRunner(env.Exec, env.Log)
	var order []string
	record := func(_ context.Context, j write.Job) error {
		order = append(order, j.Kind)
		return nil
	}
	for _, k := range []string{"announce.mail", "mail.notice", "mail.link"} {
		r.Handle(k, record)
	}
	// Enqueue bulk announcements first, then notice, then sign-in link last.
	queue(t, env, write.NewJob{Kind: "announce.mail", Ref: 1})
	queue(t, env, write.NewJob{Kind: "announce.mail", Ref: 2})
	queue(t, env, write.NewJob{Kind: "mail.notice", Ref: 3})
	queue(t, env, write.NewJob{Kind: "mail.link", Ref: 4})
	if n, err := r.RunDue(context.Background()); err != nil || n != 4 {
		t.Fatalf("RunDue = %d, %v", n, err)
	}
	want := []string{"mail.link", "mail.notice", "announce.mail", "announce.mail"}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("order = %v, want %v", order, want)
		}
	}
}

func TestConcurrentWorkerPoolDoesNotStallAuth(t *testing.T) {
	env := testenv.New(t)
	r := write.NewRunner(env.Exec, env.Log)
	bulkStarted := make(chan int64, 4)
	releaseBulk := make(chan struct{})
	authDone := make(chan struct{})
	r.Handle("announce.mail", func(_ context.Context, j write.Job) error {
		bulkStarted <- j.Ref
		<-releaseBulk
		return nil
	})
	r.Handle("mail.link", func(context.Context, write.Job) error {
		close(authDone)
		return nil
	})
	// Queue 4 slow bulk jobs (equal to the total worker pool size): at most 3
	// may run concurrently so 1 worker always stays free for auth mail.
	for i := int64(1); i <= 4; i++ {
		queue(t, env, write.NewJob{Kind: "announce.mail", Ref: i})
	}
	ctx, cancel := context.WithCancel(context.Background())
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		r.Loop(ctx, nil)
	}()
	// Wait until 3 bulk workers are occupied.
	for range 3 {
		select {
		case <-bulkStarted:
		case <-time.After(3 * time.Second):
			close(releaseBulk)
			cancel()
			t.Fatal("expected 3 bulk workers to start")
		}
	}
	// Enqueue an auth email while bulk workers are saturated; the reserved auth
	// worker must finish it immediately without waiting on any bulk job.
	queue(t, env, write.NewJob{Kind: "mail.link", Ref: 99})
	select {
	case <-authDone:
	case <-time.After(3 * time.Second):
		close(releaseBulk)
		cancel()
		t.Fatal("sign-in link was stalled behind saturated bulk workers")
	}
	close(releaseBulk)
	// Confirm the 4th bulk job also starts once the first 3 release.
	select {
	case <-bulkStarted:
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatal("4th bulk job never started after bulk slots freed")
	}
	cancel()
	<-loopDone
}

func TestFollowUpJobWaitsForInFlightAuthJobOnSameRef(t *testing.T) {
	env := testenv.New(t)
	r := write.NewRunner(env.Exec, env.Log)
	authStarted := make(chan struct{})
	releaseAuth := make(chan struct{})
	followRan := make(chan struct{})
	r.Handle("mail.audit", func(context.Context, write.Job) error {
		close(authStarted)
		<-releaseAuth
		return nil
	})
	r.Handle("audit.advance", func(context.Context, write.Job) error {
		close(followRan)
		return nil
	})
	queue(t, env, write.NewJob{Kind: "mail.audit", Ref: 7})
	queue(t, env, write.NewJob{Kind: "audit.advance", Ref: 7})
	ctx, cancel := context.WithCancel(context.Background())
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		r.Loop(ctx, nil)
	}()
	<-authStarted
	// audit.advance must NOT start while mail.audit for ref 7 is still in-flight.
	select {
	case <-followRan:
		close(releaseAuth)
		cancel()
		t.Fatal("audit.advance raced ahead of in-flight mail.audit for the same ref")
	case <-time.After(150 * time.Millisecond):
	}
	close(releaseAuth)
	select {
	case <-followRan:
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatal("audit.advance never ran after mail.audit finished")
	}
	cancel()
	<-loopDone
}
