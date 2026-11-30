package server

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"fold/internal/accounts"
	"fold/internal/backup"
	"fold/internal/testenv"
	"fold/internal/write"
)

func TestOfflineRestoreCopyExpires(t *testing.T) {
	ctx := t.Context()
	env := testenv.New(t)
	m, err := backup.Take(ctx, env.Exec, env.Dir)
	if err != nil {
		t.Fatal(err)
	}
	env.Reader.Close()
	env.Writer.Close()
	if _, err := backup.RestoreOffline(ctx, env.Dir, env.Path, m.Name, env.Clock, env.Keys); err != nil {
		t.Fatal(err)
	}
	copy := filepath.Join(env.Dir, "before-restore-"+m.Name)
	if _, err := os.Stat(filepath.Join(copy, "app.db")); err != nil {
		t.Fatal("the offline restore did not keep a recovery copy:", err)
	}
	unrelated := filepath.Join(env.Dir, "before-restore-notes")
	if err := os.Mkdir(unrelated, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(env.Dir, "before-restore-20261124-170000")
	if err := os.Symlink(unrelated, link); err != nil {
		t.Fatal(err)
	}
	o, err := Open(ctx, env.Dir, env.Keys, env.Clock)
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	r := write.NewRunner(o.Exec, env.Log)
	RegisterJobs(r, JobDeps{Exec: o.Exec, Reader: o.Reader, Keys: env.Keys, Clock: env.Clock, DataDir: env.Dir, Log: env.Log})
	hourly := func() {
		t.Helper()
		if _, err := o.Writer.ExecContext(ctx, `INSERT INTO jobs (kind, run_at, created_at) VALUES (?, 0, 0)`, accounts.JobLinkCleanup); err != nil {
			t.Fatal(err)
		}
		if _, err := r.RunDue(ctx); err != nil {
			t.Fatal(err)
		}
	}
	env.Clock.Advance(backup.Keep*24*time.Hour - time.Second)
	hourly()
	if _, err := os.Stat(copy); err != nil {
		t.Fatal("the recovery copy was removed early:", err)
	}
	env.Clock.Advance(time.Second)
	hourly()
	if _, err := os.Stat(copy); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the expired recovery copy is still on disk (stat error: %v)", err)
	}
	if _, err := os.Stat(unrelated); err != nil {
		t.Fatal("an unrelated directory was removed:", err)
	}
	if _, err := os.Lstat(link); err != nil {
		t.Fatal("the cleanup should skip symlinks:", err)
	}
}
