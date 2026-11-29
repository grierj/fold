package export

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fold/internal/accounts"
	"fold/internal/backup"
	"fold/internal/keys"
	"fold/internal/policy"
	"fold/internal/testenv"
	"fold/internal/write"
)

// docs/HAZARDS.md section 6: a cell beginning with any of the six is
// neutralised, and nothing else changes.
func TestSafe(t *testing.T) {
	for in, want := range map[string]string{
		"=HYPERLINK(\"x\")": "'=HYPERLINK(\"x\")",
		"+1+1":              "'+1+1",
		"-2+3":              "'-2+3",
		"@SUM(A1)":          "'@SUM(A1)",
		"\tcmd":             "'\tcmd",
		"\rcmd":             "'\rcmd",
		"":                  "",
		"Ann":               "Ann",
		"a=b":               "a=b",
		"2026-11-29 10:00":  "2026-11-29 10:00",
		"Émile":             "Émile",
	} {
		if got := Safe(in); got != want {
			t.Errorf("Safe(%q) = %q, want %q", in, got, want)
		}
	}
}

// A sheet is UTF-8 with a byte-order mark, a header row, CRLF line ends,
// and every cell, the header's too, through Safe.
func TestSheet(t *testing.T) {
	s := newSheet("people", "Name", "Email")
	s.add("Émile", "=1+1")
	s.add("+Ann", "line\none")
	s.w.Flush()
	want := "\ufeffName,Email\r\nÉmile,'=1+1\r\n'+Ann,\"line\r\none\"\r\n"
	if got := s.buf.String(); got != want || s.rows != 2 {
		t.Fatalf("%q, %d rows", got, s.rows)
	}
}

func current() bool { return true }

func TestStore(t *testing.T) {
	dir := t.TempDir()
	k := keys.FromBytes(bytes.Repeat([]byte{7}, 32))
	s := NewStore(dir, k)
	now := time.Date(2026, 11, 29, 17, 0, 0, 0, time.UTC)
	z, err := (&build{}).zip(now, newSheet("people", "Name"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.put("owner", now.Add(-time.Hour), z, current); err != nil {
		t.Fatal(err)
	}
	if err := s.put("owner", now, z, current); err != nil {
		t.Fatal(err)
	}
	if rel, err := filepath.Rel(backup.Dir(dir), s.Dir); err == nil && !strings.HasPrefix(rel, "..") {
		t.Fatalf("exports are kept inside the backups: %s", s.Dir)
	}
	files, _ := os.ReadDir(s.Dir)
	if len(files) != 1 {
		t.Fatalf("a newer export did not replace the older: %v", files)
	}
	raw, _ := os.ReadFile(filepath.Join(s.Dir, files[0].Name()))
	if bytes.Contains(raw, []byte("people.csv")) || bytes.Contains(raw, []byte("PK\x03\x04")) {
		t.Fatal("the file on disk can be read without the key")
	}
	if _, ok := s.Ready("someone else"); ok {
		t.Fatal("another admin's export is ready for them")
	}
	at, ok := s.Ready("owner")
	if !ok || !at.Equal(now) {
		t.Fatalf("ready: %v %v", at, ok)
	}
	got, err := s.take("owner", at)
	if err != nil || !bytes.Equal(got.Bytes, z.Bytes) || got.Counts["people"] != 0 {
		t.Fatalf("take: %v %v", err, got.Counts)
	}
	if _, ok := s.Ready("owner"); ok {
		t.Fatal("still there after its download")
	}

	// The sweep deletes one whose day is up, and a write left half done,
	// and keeps the rest.
	s.put("old", now.Add(-policy.ExportKept), z, current)
	s.put("new", now.Add(-policy.ExportKept+time.Minute), z, current)
	os.WriteFile(filepath.Join(s.Dir, "x-1.sealed.partial"), nil, 0o600)
	if err := s.Sweep(now); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Ready("old"); ok {
		t.Fatal("kept past its day")
	}
	if _, ok := s.Ready("new"); !ok {
		t.Fatal("swept within its day")
	}
	if files, _ := os.ReadDir(s.Dir); len(files) != 1 {
		t.Fatalf("left behind: %v", files)
	}
	if err := NewStore(t.TempDir(), k).Sweep(now); err != nil {
		t.Fatalf("a sweep with nothing kept yet: %v", err)
	}
}

// The church's data put together before someone is erased is never kept
// after it: the erasure counts itself in its write, and the store checks
// the count before and after it puts the file in place.
func TestAnExportBuiltAcrossAnErasureIsNotKept(t *testing.T) {
	env := testenv.New(t)
	ctx := context.Background()
	now := env.Clock.Now().Unix()
	env.Writer.Exec(`INSERT INTO people (id, uid, name, email, status, is_admin, created_at, updated_at) VALUES
		(1, 'p', 'Pat Admin', 'pat@example.org', 'active', 1, 0, 0), (2, 's', 'Sam Member', 'sam@example.org', 'active', 0, 0, 0)`)
	env.Writer.Exec(`INSERT INTO sessions (token_hash, person_id, created_at, renewed_at, expires_at, code_at) VALUES (x'01', 1, ?1, ?1, ?2, ?1)`, now, now+3600)
	env.Writer.Exec(`INSERT INTO second_factors (person_id, sealed, session_id, live_at, recovery, created_at) VALUES (1, x'00', 1, ?, ?, 0)`, now-60, bytes.Repeat([]byte{1}, 320))
	s := NewStore(env.Dir, env.Keys)
	z, _ := (&build{}).zip(env.Clock.Now(), newSheet("people", "Name"))
	gen, err := generation(ctx, env.Writer)
	if err != nil {
		t.Fatal(err)
	}
	stillGen := func() bool { g, err := generation(ctx, env.Writer); return err == nil && g == gen }
	if err := env.Exec.Run(ctx, write.Session([]byte{1}), accounts.Erase{PersonUID: "s", List: accounts.ErasedListIn(env.Dir)}); err != nil {
		t.Fatal(err)
	}
	if err := s.put("p", env.Clock.Now(), z, stillGen); !errors.Is(err, errErased) {
		t.Fatalf("put across an erasure: %v", err)
	}
	// An erasure that commits while the file is renamed into place.
	calls := 0
	if err := s.put("p", env.Clock.Now(), z, func() bool { calls++; return calls == 1 }); !errors.Is(err, errErased) {
		t.Fatalf("put across a rename: %v", err)
	}
	if files, _ := os.ReadDir(s.Dir); len(files) != 0 {
		t.Fatalf("kept: %v", files)
	}
	// One left over while deleting it is owed is never handed out.
	s.put("p", env.Clock.Now(), z, current)
	if err := env.Exec.Run(ctx, write.Session([]byte{1}), &Download{Store: s}); !errors.Is(err, write.ErrNotAllowed) {
		t.Fatalf("a leftover was downloaded: %v", err)
	}
	if err := s.ClearOwed(ctx, env.Exec); err != nil {
		t.Fatal(err)
	}
	if files, _ := os.ReadDir(s.Dir); len(files) != 0 {
		t.Fatalf("the owed delete kept: %v", files)
	}
}
