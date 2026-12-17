package remind

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"fold/internal/clock"
	"fold/internal/events"
	"fold/internal/notices"
	"fold/internal/policy"
	"fold/internal/remind/internal/sqlc"
	"fold/internal/testenv"
	"fold/internal/write"
)

// church is a public group with one weekly event, and a date of it that
// starts at starts; it returns the date's id. Its first n people are
// members going to it.
func church(t *testing.T, env *testenv.Env, starts time.Time, n int) int64 {
	t.Helper()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := env.Writer.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	boise, _ := clock.LoadZone("America/Boise")
	exec(`INSERT INTO groups (id, uid, name, visibility, status, created_at, updated_at) VALUES (1, 'g1', 'Choir', 'public', 'active', 0, 0)`)
	exec(`INSERT INTO events (id, uid, group_id, title, visibility, zone, starts_local, minutes, repeat, created_at, updated_at)
		VALUES (1, 'e1', 1, 'Rehearsal', 'public', 'America/Boise', ?, 90, 'weekly', 0, 0)`, starts.In(boise).Format(events.WallLayout))
	exec(`INSERT INTO dates (id, uid, event_id, day, starts_at, ends_at, starts_local) VALUES (1, 'd1', 1, ?, ?, ?, ?)`,
		starts.In(boise).Format(events.DayLayout), starts.Unix(), starts.Add(90*time.Minute).Unix(), starts.In(boise).Format(events.WallLayout))
	for i := 1; i <= n; i++ {
		exec(`INSERT INTO people (id, uid, name, email, status, created_at, updated_at) VALUES (?, ?, 'M', ?, 'active', 0, 0)`, i, fmt.Sprintf("p%d", i), fmt.Sprintf("p%d@example.org", i))
		exec(`INSERT INTO memberships (group_id, person_id, role, state, created_at, updated_at) VALUES (1, ?, 'member', 'active', 0, 0)`, i)
		exec(`INSERT INTO answers (date_id, person_id, status, created_at, updated_at) VALUES (1, ?, 'going', 0, 0)`, i)
	}
	return 1
}

func sweepNow(t *testing.T, env *testenv.Env) {
	t.Helper()
	if err := Sweep(context.Background(), env.Exec); err != nil {
		t.Fatal(err)
	}
}

// A reminder to many is a few writes. The sweep keeps the list in one statement
// per 200; each batch makes at most BatchSize email jobs, each with its own
// unsubscribe link, and queues the next while more wait.
func TestADateOfManyIsRemindedInBatches(t *testing.T) {
	env := testenv.New(t)
	const many = 2*BatchSize + 20
	church(t, env, env.Clock.Now().Add(20*time.Hour), many)
	env.Writer.Exec(`INSERT INTO mail_off (person_id, kind) VALUES (1, 'event')`)
	sweepNow(t, env)
	if n := env.Count(t, `SELECT count(*) FROM reminders WHERE state = 'waiting'`); n != many {
		t.Fatalf("%d waiting after the sweep", n)
	}
	if env.Count(t, `SELECT count(*) FROM jobs WHERE kind = ?`, JobMail) != 0 || env.Count(t, `SELECT count(*) FROM jobs WHERE kind = ? AND state = 'pending'`, JobBatch) != 1 {
		t.Fatal("the sweep made email jobs itself, or no batch")
	}
	ctx := context.Background()
	for i := 1; ; i++ {
		before := env.Count(t, `SELECT count(*) FROM jobs WHERE kind = ?`, JobMail)
		if err := env.Exec.Run(ctx, write.System(), batch{1}); err != nil {
			t.Fatal(err)
		}
		made := env.Count(t, `SELECT count(*) FROM jobs WHERE kind = ?`, JobMail) - before
		if made > BatchSize {
			t.Fatalf("batch %d made %d jobs", i, made)
		}
		if made == 0 {
			break
		}
	}
	if n := env.Count(t, `SELECT count(*) FROM jobs WHERE kind = ?`, JobMail); n != many-1 || env.Count(t, `SELECT count(*) FROM unsubscribes WHERE kind = ?`, string(policy.EventUpdates)) != many-1 {
		t.Fatalf("%d email jobs for %d people", n, many-1)
	}
	if env.Count(t, `SELECT count(*) FROM jobs WHERE kind = ?`, JobBatch) != 3 || env.Count(t, `SELECT count(*) FROM reminders WHERE state = 'off'`) != 1 {
		t.Fatalf("%d batches queued", env.Count(t, `SELECT count(*) FROM jobs WHERE kind = ?`, JobBatch))
	}
}

// Once per person per date: a second sweep finds nothing, and taking the
// list again, as a retried write would, adds nobody.
func TestADateIsRemindedOnce(t *testing.T) {
	env := testenv.New(t)
	church(t, env, env.Clock.Now().Add(20*time.Hour), 3)
	sweepNow(t, env)
	env.Clock.Advance(Every)
	sweepNow(t, env)
	if n := env.Count(t, `SELECT count(*) FROM reminders`); n != 3 || env.Count(t, `SELECT count(*) FROM jobs WHERE kind = ?`, JobBatch) != 1 {
		t.Fatalf("%d reminders after two sweeps", n)
	}
	if err := env.Exec.Run(context.Background(), write.System(), retake{1}); err != nil {
		t.Fatal(err)
	}
	if n := env.Count(t, `SELECT count(*) FROM reminders`); n != 3 {
		t.Fatalf("%d reminders after taking the list again", n)
	}
}

// A reminder is optional email: past the day's OptionalPerDay, notices
// and reminders together, it is not sent.
func TestAReminderIsUnderTheOptionalCap(t *testing.T) {
	env := testenv.New(t)
	church(t, env, env.Clock.Now().Add(20*time.Hour), 2)
	for i := range notices.OptionalPerDay {
		env.Writer.Exec(`INSERT INTO notices (id, person_id, kind, created_at) VALUES (?, 1, 'dates.retimed', ?)`, i+1, env.Clock.Now().Unix())
		env.Writer.Exec(`INSERT INTO jobs (kind, ref, run_at, created_at) VALUES (?, ?, 0, ?)`, notices.JobOptionalMail, i+1, env.Clock.Now().Unix())
	}
	sweepNow(t, env)
	if err := env.Exec.Run(context.Background(), write.System(), batch{1}); err != nil {
		t.Fatal(err)
	}
	if env.Count(t, `SELECT count(*) FROM reminders WHERE person_id = 1 AND state = 'off'`) != 1 || env.Count(t, `SELECT count(*) FROM reminders WHERE person_id = 2 AND state = 'queued'`) != 1 {
		t.Fatal("the cap on optional email")
	}
}

type retake struct{ id int64 }

func (retake) Action() string { return "test.retake" }
func (retake) Upkeep()        {}
func (c retake) Apply(tx *write.Tx) error {
	return take(tx, 1, c.id)
}

func TestASweepTakesAFewDatesAtATime(t *testing.T) {
	env := testenv.New(t)
	church(t, env, env.Clock.Now().Add(20*time.Hour), 1)
	boise, _ := clock.LoadZone("America/Boise")
	for i := 2; i <= SweepDates+5; i++ {
		starts := env.Clock.Now().Add(time.Duration(i) * 30 * time.Minute)
		env.Writer.Exec(`INSERT INTO dates (id, uid, event_id, day, starts_at, ends_at, starts_local) VALUES (?, ?, 1, ?, ?, ?, ?)`,
			i, fmt.Sprintf("d%d", i), fmt.Sprintf("x%d", i), starts.Unix(), starts.Add(time.Hour).Unix(), starts.In(boise).Format(events.WallLayout))
	}
	sweepNow(t, env)
	if n := env.Count(t, `SELECT count(*) FROM dates WHERE reminded_at IS NOT NULL`); n != SweepDates || env.Count(t, `SELECT count(*) FROM jobs WHERE kind = ? AND state = 'pending'`, JobSweep) != 1 {
		t.Fatalf("%d dates taken by one sweep", n)
	}
	sweepNow(t, env)
	if n := env.Count(t, `SELECT count(*) FROM dates WHERE reminded_at IS NOT NULL`); n != SweepDates+5 {
		t.Fatalf("%d dates taken by two sweeps", n)
	}
}

// A window holding many more dates than a chunk, none of them due, with a
// due date at its end: each write reads one chunk and queues the next, and
// the same sweep reaches the due date.
func TestALongWindowIsReadAChunkAtATime(t *testing.T) {
	env := testenv.New(t)
	now := env.Clock.Now()
	church(t, env, now.Add(20*time.Hour), 1)
	env.Writer.Exec(`INSERT INTO events (id, uid, group_id, title, visibility, zone, starts_local, minutes, repeat, remind, created_at, updated_at)
		VALUES (2, 'e2', 1, 'Prayer', 'public', 'America/Boise', '2026-11-25T11:00', 30, 'weekly', '2h', 0, 0)`)
	const many = 2*SweepChunk + 50
	for i := range many {
		starts := now.Add(3*time.Hour + time.Duration(i)*time.Minute) // a 2-hour reminder not yet due
		env.Writer.Exec(`INSERT INTO dates (id, uid, event_id, day, starts_at, ends_at, starts_local) VALUES (?, ?, 2, ?, ?, ?, '2026-11-25T13:00')`,
			100+i, fmt.Sprintf("n%d", i), fmt.Sprintf("x%d", i), starts.Unix(), starts.Add(30*time.Minute).Unix())
	}
	r := write.NewRunner(env.Exec, env.Log)
	Handlers(env.Exec, r)
	sweepNow(t, env)
	if env.Count(t, `SELECT count(*) FROM dates WHERE reminded_at IS NOT NULL`) != 0 || env.Count(t, `SELECT count(*) FROM jobs WHERE kind = ? AND state = 'pending'`, JobSweep) != 1 {
		t.Fatal("the first write read past its chunk, or queued no next one")
	}
	if _, err := r.RunDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if env.Count(t, `SELECT count(*) FROM dates WHERE id = 1 AND reminded_at IS NOT NULL`) != 1 || env.Count(t, `SELECT count(*) FROM reminders WHERE date_id = 1`) != 1 {
		t.Fatal("the due date at the window's end wasn't reached")
	}
	if n := env.Count(t, `SELECT count(*) FROM jobs WHERE kind = ?`, JobSweep); n != many/SweepChunk {
		t.Fatalf("%d continuing writes for %d dates", n, many)
	}
	if env.Count(t, `SELECT count(*) FROM dates WHERE reminded_at IS NOT NULL`) != 1 {
		t.Fatal("a date not yet due was taken")
	}
}

// The sweep reads only the dates still to remind, a chunk at a time,
// through their index.
func TestTheSweepIsIndexed(t *testing.T) {
	env := testenv.New(t)
	now := env.Clock.Now()
	rows, err := env.Writer.Query(`EXPLAIN QUERY PLAN `+sqlc.ListDueDates, now.Unix(), 7, now.Add(events.RemindLead).Unix(), SweepChunk)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		rows.Scan(&id, &parent, &unused, &detail)
		plan = append(plan, detail)
	}
	// In the index's order, so the limit bounds what is read: no sort of
	// the whole window first.
	if p := strings.Join(plan, "\n"); !strings.Contains(p, "USING INDEX dates_to_remind (starts_at>? AND starts_at<?)") || strings.Contains(p, "TEMP B-TREE") {
		t.Fatalf("the sweep's plan:\n%s", strings.Join(plan, "\n"))
	}
}

func TestSignupReminderChecksVisibilityAndClaimsAgain(t *testing.T) {
	env := testenv.New(t)
	date := church(t, env, env.Clock.Now().Add(20*time.Hour), 4)
	for _, stmt := range []string{
		"DELETE FROM answers",
		"UPDATE events SET visibility='invite_only'",
		"DELETE FROM memberships WHERE person_id=4",
		"INSERT INTO signup_slots(id,uid,date_id,title,position,created_at,updated_at) VALUES (1,'s',1,'Bread',1,0,0)",
		"INSERT INTO signup_claims(uid,slot_id,date_id,person_id,note,created_at,updated_at) SELECT uid,1,1,id,'Rolls',0,0 FROM people",
	} {
		if _, err := env.Writer.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	sweepNow(t, env)
	if n := env.Count(t, "SELECT count(*) FROM reminders"); n != 3 {
		t.Fatalf("queued %d reminders, want only visible claimants", n)
	}
	if err := env.Exec.Run(t.Context(), write.System(), batch{date}); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		"DELETE FROM signup_claims WHERE person_id=1",
		"DELETE FROM memberships WHERE person_id=2",
		"UPDATE signup_claims SET note='Rye' WHERE person_id=3",
	} {
		if _, err := env.Writer.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 3; i++ {
		var id int64
		if err := env.Writer.QueryRow("SELECT id FROM reminders WHERE person_id=?", i).Scan(&id); err != nil {
			t.Fatal(err)
		}
		m, ok, err := ForMail(t.Context(), env.Writer, id, env.Clock.Now())
		if err != nil || ok != (i == 3) {
			t.Fatalf("person %d: deliver %v, %v", i, ok, err)
		}
		if ok && (m.Kind != policy.ReminderSignup || len(m.Claims) != 1 || m.Claims[0].Note != "Rye") {
			t.Errorf("stale reminder: %+v", m)
		}
	}
}
