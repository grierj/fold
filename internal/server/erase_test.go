package server

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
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
	"guests.cleanup": true, "announce.batch": true, "import.batch": true, "remind.sweep": true, "remind.batch": true, "events.extend": true,
	// R95: the erasure itself queues this one, after cancelling the rest.
	accounts.JobErasedMail: true,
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

// An erasure owes deleting the church's data waiting, in its own write, so
// a delete that failed is made good at the next start; a start that still
// cannot delete it refuses to go on.
func TestStartClearsExportsOwed(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can delete from a read-only folder")
	}
	env := testenv.New(t)
	dir := filepath.Join(env.Dir, "exports")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "p-1.sealed"), []byte("x"), 0o600)
	env.Writer.Exec(`INSERT INTO settings (key, value, updated_at) VALUES ('erasure.generation', '3', 0), ('erasure.cleared', '2', 0)`)
	os.Chmod(dir, 0o500)
	if o, err := Open(context.Background(), env.Dir, env.Keys, env.Clock); err == nil {
		o.Close()
		t.Fatal("started with the church's data owed and still there")
	}
	os.Chmod(dir, 0o700)
	o, err := Open(context.Background(), env.Dir, env.Keys, env.Clock)
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	if _, err := os.Stat(filepath.Join(dir, "p-1.sealed")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the church's data waiting was kept")
	}
	if env.Count(t, `SELECT count(*) FROM settings WHERE key = 'erasure.cleared' AND value = '3'`) != 1 {
		t.Fatal("the delete was not recorded as done")
	}
}
