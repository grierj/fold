package server

import (
	"context"
	"database/sql"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"fold/internal/accounts"
	"fold/internal/backup"
	"fold/internal/db"
	"fold/internal/testenv"
	"fold/internal/write"
)

type queuedRequest struct{ started, release chan struct{} }

func (queuedRequest) Action() string { return "test.request" }
func (c queuedRequest) Apply(tx *write.Tx) error {
	close(c.started)
	select {
	case <-c.release:
		return nil
	case <-tx.Context().Done():
		return tx.Context().Err()
	}
}

func TestRestoreDrainsRequestsAndJobsBeforeTakingSafetyCopy(t *testing.T) {
	env := testenv.New(t)
	exec := func(query string) {
		t.Helper()
		if _, err := env.Writer.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO settings VALUES ('setup.done','1',0)")
	exec("INSERT INTO people(uid,name,email,status,created_at,updated_at) VALUES ('abcdefghijklmnopqrstuvwxyz','Sam Member','sam@example.org','active',0,0)")
	source, err := backup.Take(t.Context(), env.Exec, env.Dir)
	if err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO jobs(kind,run_at,created_at) VALUES('test.sending',0,0)")
	sending, delivered := make(chan struct{}), make(chan struct{})
	runner := write.NewRunner(env.Exec, env.Log)
	runner.Handle("test.sending", func(ctx context.Context, _ write.Job) error {
		close(sending)
		select {
		case <-delivered:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	resumed := make(chan struct{})
	runner.Handle("test.after", func(context.Context, write.Job) error { close(resumed); return nil })
	q := accounts.NewQueue(env.Exec, env.Log)
	c := &control{env: Env{DataDir: env.Dir}, reader: env.Reader, exec: env.Exec, log: env.Log}
	m := &maintenance{ctrl: c, queue: q, runner: runner}
	m.run()
	defer m.shutdown(context.Background())
	c.maintenance = m
	releaseJob := sync.OnceFunc(func() { close(delivered) })
	defer releaseJob()
	req := queuedRequest{make(chan struct{}), make(chan struct{})}
	releaseQueue := sync.OnceFunc(func() { close(req.release) })
	defer releaseQueue()
	wait := func(ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for worker")
		}
	}
	wait(sending)
	releaseRequest := sync.OnceFunc(m.Enter())
	defer releaseRequest()
	stop := m.Stopping()
	result := m.start(source.Name, nil)
	wait(stop)
	if release := m.Enter(); release != nil {
		release()
		t.Fatal("admitted a request during restore")
	}
	if m.start(source.Name, nil) != nil {
		t.Fatal("admitted work during restore")
	}
	// An erasure recorded by an already-admitted request must be replayed
	// even if it reaches the external list after maintenance begins.
	if err := accounts.ErasedListIn(env.Dir).Add("abcdefghijklmnopqrstuvwxyz"); err != nil {
		t.Fatal(err)
	}
	// The last accepted request adds work as it finishes.
	q.Add(req)
	releaseRequest()
	wait(req.started)
	releaseQueue()
	releaseJob()
	out := <-result
	if out.err != nil || out.meta.Name != source.Name {
		t.Fatalf("restore: %+v", out)
	}
	if env.Count(t, "SELECT count(*) FROM people WHERE status='erased' AND email <> 'sam@example.org'") != 1 {
		t.Fatal("a deleted account came back")
	}
	if env.Count(t, "SELECT count(*) FROM jobs WHERE kind='test.sending'") != 0 || env.Count(t, "SELECT count(*) FROM audit_log WHERE action='test.request'") != 0 {
		t.Fatal("pre-restore work crossed into the restored database")
	}
	list, err := backup.List(env.Dir)
	if err != nil || len(list) != 2 {
		t.Fatalf("backups %v %v", list, err)
	}
	copyDB, err := db.OpenReader(filepath.Join(backup.Dir(env.Dir), list[0].Name+".db"))
	if err != nil {
		t.Fatal(err)
	}
	defer copyDB.Close()
	err = copyDB.Read(t.Context(), func(tx *sql.Tx) error {
		var done, queued int
		err := tx.QueryRow("SELECT (SELECT count(*) FROM jobs WHERE state='done'),(SELECT count(*) FROM audit_log WHERE action='test.request')").Scan(&done, &queued)
		if err == nil && (done != 1 || queued != 1) {
			t.Errorf("safety copy missed committed work: done=%d, queued=%d", done, queued)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	release := m.Enter()
	if release == nil {
		t.Fatal("site did not resume")
	}
	defer release()
	exec("INSERT INTO jobs(kind,run_at,created_at) VALUES('test.after',0,0)")
	env.Exec.Wake()
	wait(resumed)
}

func TestControlRestoreBlocksOtherCommandsAndRecoversOnFailure(t *testing.T) {
	env := testenv.New(t)
	c := &control{env: Env{DataDir: shortSocketDir(t)}, reader: env.Reader, exec: env.Exec, log: env.Log}
	m := &maintenance{ctrl: c, queue: accounts.NewQueue(env.Exec, env.Log), runner: write.NewRunner(env.Exec, env.Log)}
	m.run()
	defer m.shutdown(context.Background())
	c.maintenance = m
	ln, err := c.listen()
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go c.serve(ln)
	release := sync.OnceFunc(m.Enter())
	defer release()
	stop := m.Stopping()
	const path = "/restore?name=20010101-010101"
	done := make(chan error, 1)
	go func() { _, err := Call(c.env.DataDir, http.MethodPost, path, nil, nil); done <- err }()
	select {
	case <-stop:
	case <-time.After(5 * time.Second):
		t.Fatal("control restore never started")
	}
	for _, p := range []string{path, "/backup", "/make-admin"} {
		ok, err := Call(c.env.DataDir, http.MethodPost, p, nil, nil)
		if !ok || err == nil || !strings.Contains(err.Error(), "maintenance") {
			t.Errorf("control %s: %v", p, err)
		}
	}
	release()
	if err := <-done; err == nil || !strings.Contains(err.Error(), "no backup") {
		t.Fatalf("restore error: %v", err)
	}
	var meta backup.Meta
	if ok, err := Call(c.env.DataDir, http.MethodPost, "/backup", nil, &meta); !ok || err != nil || meta.Name == "" {
		t.Fatalf("control never resumed: %v", err)
	}
}
