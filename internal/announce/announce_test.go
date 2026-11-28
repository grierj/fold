package announce

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"fold/internal/policy"
	"fold/internal/testenv"
	"fold/internal/write"
)

// A send of many is a few writes: the send keeps the list in one statement
// per 200, and each batch makes at most BatchSize email jobs, each with its
// own unsubscribe link, queueing the next batch while more wait (HAZARDS 7).
func TestASendOfManyIsMadeInBatches(t *testing.T) {
	env := testenv.New(t)
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := env.Writer.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO people (id, uid, name, email, status, is_admin, created_at, updated_at) VALUES (1, 'admin', 'Pat', 'pat@example.org', 'active', 1, 0, 0)`)
	exec(`INSERT INTO groups (id, uid, name, visibility, status, created_at, updated_at) VALUES (1, 'g1', 'Choir', 'church', 'active', 0, 0)`)
	const many = 2*BatchSize + 20
	for i := 2; i < 2+many; i++ {
		exec(`INSERT INTO people (id, uid, name, email, status, created_at, updated_at) VALUES (?, ?, 'M', ?, 'active', 0, 0)`, i, fmt.Sprintf("m%d", i), fmt.Sprintf("m%d@example.org", i))
		exec(`INSERT INTO memberships (group_id, person_id, role, state, created_at, updated_at) VALUES (1, ?, 'member', 'active', 0, 0)`, i)
	}
	exec(`INSERT INTO mail_off (person_id, kind) VALUES (2, 'leaders')`)
	exec(`INSERT INTO messages (id, uid, author_id, audience, group_id, subject, body, send_at, created_at, updated_at) VALUES (1, 'msg', 1, 'group', 1, 'Hi', 'Hello', ?, 0, 0)`,
		env.Clock.Now().Unix())
	if err := env.Exec.Run(ctx, write.System(), send{1}); err != nil {
		t.Fatal(err)
	}
	if n := env.Count(t, `SELECT count(*) FROM recipients WHERE state = 'waiting'`); n != many-1 || env.Count(t, `SELECT count(*) FROM recipients WHERE state = 'off'`) != 1 {
		t.Fatalf("%d waiting after the send", n)
	}
	if env.Count(t, `SELECT count(*) FROM jobs WHERE kind = ?`, JobMail) != 0 || env.Count(t, `SELECT count(*) FROM jobs WHERE kind = ? AND state = 'pending'`, JobBatch) != 1 {
		t.Fatal("the send made email jobs itself, or no batch")
	}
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
	if n := env.Count(t, `SELECT count(*) FROM jobs WHERE kind = ?`, JobMail); n != many-1 || env.Count(t, `SELECT count(*) FROM unsubscribes WHERE kind = ?`, string(policy.LeaderMessages)) != many-1 {
		t.Fatalf("%d email jobs for %d people", n, many-1)
	}
	if env.Count(t, `SELECT count(*) FROM jobs WHERE kind = ?`, JobBatch) != 3 {
		t.Fatalf("%d batches queued", env.Count(t, `SELECT count(*) FROM jobs WHERE kind = ?`, JobBatch))
	}
}

func TestValidText(t *testing.T) {
	for _, c := range []struct {
		subject, body string
		want          bool
	}{
		{"Hi", "Hello", true},
		{"", "Hello", false},
		{"Hi", "", false},
		{"Hi\r\nBcc: x@evil.test", "Hello", false},
		{"Hi there", "Hello", false},
		{"Hi", "Line one\nLine two\ttab", true},
		{"Hi", "bell\x07", false},
		{string(make([]rune, MaxSubject+1)), "Hello", false},
	} {
		if got := ValidText(c.subject, c.body); got != c.want {
			t.Errorf("%q %q: got %v", c.subject, c.body, got)
		}
	}
	long := make([]rune, 7000)
	for i := range long {
		long[i] = '한'
	}
	if ValidText("Hi", string(long)) {
		t.Error("a body too long for the audit row in bytes")
	}
}

// A time to send at that passed before the save is its own refusal, so the
// form can say so.
func TestATimeThatPassedIsRefused(t *testing.T) {
	env := testenv.New(t)
	if _, err := env.Writer.Exec(`INSERT INTO people (id, uid, name, email, status, is_admin, created_at, updated_at) VALUES (1, 'admin', 'Pat', 'pat@example.org', 'active', 1, 0, 0)`); err != nil {
		t.Fatal(err)
	}
	env.Writer.Exec(`INSERT INTO sessions (token_hash, person_id, created_at, renewed_at, expires_at) VALUES (x'01', 1, 0, 0, ?)`, env.Clock.Now().Add(time.Hour).Unix())
	c := &Save{Audience: Audience{Kind: policy.AudienceChurch}, Subject: "Hi", Body: "Hello", SendAt: env.Clock.Now().Add(-time.Minute)}
	if err := env.Exec.Run(context.Background(), write.Session([]byte{1}), c); !errors.Is(err, ErrPast) {
		t.Fatalf("got %v", err)
	}
}
