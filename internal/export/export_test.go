package export

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fold/internal/backup"
	"fold/internal/keys"
	"fold/internal/policy"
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

func TestStore(t *testing.T) {
	dir := t.TempDir()
	k := keys.FromBytes(bytes.Repeat([]byte{7}, 32))
	s := NewStore(dir, k)
	now := time.Date(2026, 11, 29, 17, 0, 0, 0, time.UTC)
	z, err := (&build{}).zip(now, newSheet("people", "Name"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.put("owner", now.Add(-time.Hour), z); err != nil {
		t.Fatal(err)
	}
	if err := s.put("owner", now, z); err != nil {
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
	s.put("old", now.Add(-policy.ExportKept), z)
	s.put("new", now.Add(-policy.ExportKept+time.Minute), z)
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
