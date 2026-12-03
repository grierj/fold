// Package testenv builds a migrated database, an executor and a fake clock
// for tests. Each test gets its own file under t.TempDir; no containers.
package testenv

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"fold/internal/clock"
	"fold/internal/db"
	"fold/internal/keys"
	"fold/internal/write"
)

// Start is the fake clock's first reading: a Wednesday in Boise.
var Start = time.Date(2026, 11, 25, 17, 0, 0, 0, time.UTC)

var (
	snapshotOnce sync.Once
	snapshotDB   []byte
	snapshotErr  error
)

func migratedBytes() ([]byte, error) {
	snapshotOnce.Do(func() {
		dir, err := os.MkdirTemp("", "fold-testenv-")
		if err != nil {
			snapshotErr = err
			return
		}
		defer os.RemoveAll(dir)
		src := filepath.Join(dir, "src.db")
		dst := filepath.Join(dir, "clean.db")
		w, err := db.OpenWriter(src)
		if err != nil {
			snapshotErr = err
			return
		}
		defer w.Close()
		if err := db.Migrate(context.Background(), w); err != nil {
			snapshotErr = err
			return
		}
		if _, err := w.ExecContext(context.Background(), "VACUUM INTO ?", dst); err != nil {
			snapshotErr = err
			return
		}
		snapshotDB, snapshotErr = os.ReadFile(dst)
	})
	return snapshotDB, snapshotErr
}

type Env struct {
	Dir    string
	Path   string
	Writer *sql.DB
	Reader *db.Reader
	Exec   *write.Executor
	Clock  *clock.Fake
	Keys   *keys.Keys
	Log    *slog.Logger
}

func New(t testing.TB) *Env {
	t.Helper()
	b, err := migratedBytes()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "app.db")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := db.OpenWriter(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	r, err := db.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	c := clock.NewFake(Start)
	k := keys.FromBytes(bytes.Repeat([]byte{42}, 32))
	return &Env{Dir: dir, Path: path, Writer: w, Reader: r, Exec: write.New(w, c, k), Clock: c, Keys: k,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

// Count runs a COUNT(*) style query on the writer.
func (e *Env) Count(t testing.TB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := e.Writer.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
