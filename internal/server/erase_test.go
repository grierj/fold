package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fold/internal/accounts"
	"fold/internal/testenv"
	"fold/internal/write"
)

// notAboutOnePerson are the jobs erasing someone leaves: each is about the
// church, a date, an announcement going to many, or an import, and reads
// who it is for when it runs.
var notAboutOnePerson = map[string]bool{
	"backup.nightly": true, "audit.check": true, "audit.monthly": true, "notices.cleanup": true, "invitations.cleanup": true,
	"guests.cleanup": true, "announce.batch": true, "import.batch": true, "remind.sweep": true, "remind.batch": true, "events.extend": true, "teens.birthdays": true,
	// R95: the erasure itself queues this one, after cancelling the rest.
	accounts.JobErasedMail: true,
	// About a request for the audit log, which the log's uids outlive
	// (R30); its emails read who they are for when they go.
	"audit.advance": true, "mail.audit": true,
}

// Every kind of job is either cancelled when the person it is for is
// erased, or is about no one person: a kind added later fails here until
// it says which.
func TestEveryJobHasAnErasureDecision(t *testing.T) {
	env := testenv.New(t)
	r := write.NewRunner(env.Exec, slog.New(slog.NewTextHandler(io.Discard, nil)))
	RegisterJobs(r, JobDeps{Exec: env.Exec, Reader: env.Reader, Keys: env.Keys, Clock: env.Clock, DataDir: env.Dir, Log: env.Log})
	for _, kind := range r.Kinds() {
		if accounts.ErasesJobs(kind) == notAboutOnePerson[kind] {
			t.Errorf("%s: say whether erasing someone cancels it (accounts.erasedJobs) or it is about no one person", kind)
		}
	}
	if len(r.Kinds()) < 25 {
		t.Fatalf("only %d kinds registered", len(r.Kinds()))
	}
}

// P10: on every start, anyone on the erased list whom the database still
// holds, put back by hand from a backup, is erased again before anything
// reads it.
func TestStartErasesTheList(t *testing.T) {
	env := testenv.New(t)
	uid := "s" + "aaaaaaaaaaaaaaaaaaaaaaaaa"
	env.Writer.Exec(`INSERT INTO people (uid, name, email, status, created_at, updated_at) VALUES (?, 'Sam Member', 'sam@example.org', 'active', 0, 0)`, uid)
	if err := accounts.ErasedListIn(env.Dir).Add(uid); err != nil {
		t.Fatal(err)
	}
	o, err := Open(context.Background(), env.Dir, env.Keys, env.Clock)
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	if n := env.Count(t, `SELECT count(*) FROM people WHERE uid = ? AND status = 'erased' AND name = ''`, uid); n != 1 {
		t.Fatal("not erased at start")
	}
	if n := env.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'person.erase_again'`); n != 1 {
		t.Fatalf("%d rows", n)
	}
}

// An erasure owes deleting the church's data waiting, in its own write. A
// delete that fails at start is logged and left owed, with every admin told
// once, and the server starts; the hourly cleanup then makes it good.
func TestStartLeavesExportsOwed(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can delete from a read-only folder")
	}
	env := testenv.New(t)
	ctx := context.Background()
	dir := filepath.Join(env.Dir, "exports")
	os.MkdirAll(dir, 0o700)
	file := filepath.Join(dir, "p-1.sealed")
	os.WriteFile(file, []byte("x"), 0o600)
	env.Writer.Exec(`INSERT INTO people (uid, name, email, status, is_admin, created_at, updated_at) VALUES ('p', 'Pat Admin', 'pat@example.org', 'active', 1, 0, 0)`)
	env.Writer.Exec(`INSERT INTO settings (key, value, updated_at) VALUES ('erasure.generation', '3', 0), ('erasure.cleared', '2', 0)`)
	os.Chmod(dir, 0o500)
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	for range 2 {
		o, err := Open(ctx, env.Dir, env.Keys, env.Clock)
		if err != nil {
			t.Fatalf("did not start: %v", err)
		}
		clearExportsOwed(ctx, o.Exec, env.Dir, env.Keys, log)
		o.Close()
	}
	if !strings.Contains(buf.String(), dir) || strings.Contains(buf.String(), "@") {
		t.Fatalf("the log:\n%s", buf.String())
	}
	if env.Count(t, `SELECT count(*) FROM settings WHERE key = 'erasure.cleared' AND value = '2'`) != 1 {
		t.Fatal("the delete was marked done")
	}
	if n := env.Count(t, `SELECT count(*) FROM notices WHERE kind = 'admin.export_cleanup_failed'`); n != 1 {
		t.Fatalf("admins were told %d times", n)
	}
	os.Chmod(dir, 0o700)
	r := write.NewRunner(env.Exec, env.Log)
	RegisterJobs(r, JobDeps{Exec: env.Exec, Reader: env.Reader, Keys: env.Keys, Clock: env.Clock, DataDir: env.Dir, Log: env.Log})
	env.Writer.Exec(`INSERT INTO jobs (kind, run_at, created_at) VALUES (?, 0, 0)`, accounts.JobLinkCleanup)
	if _, err := r.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the hourly cleanup kept the church's data waiting")
	}
	if env.Count(t, `SELECT count(*) FROM settings WHERE key = 'erasure.cleared' AND value = '3'`) != 1 {
		t.Fatal("the delete was not recorded as done")
	}
}
