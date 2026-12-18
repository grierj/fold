package export

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fold/internal/accounts"
	"fold/internal/backup"
	"fold/internal/keys"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/testenv"
	"fold/internal/write"
)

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

func readSheets(t *testing.T, z Zip, err error) map[string]string {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	r, err := zip.NewReader(bytes.NewReader(z.Bytes), int64(len(z.Bytes)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range r.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = string(data)
	}
	return out
}

func TestSignupExports(t *testing.T) {
	env := testenv.New(t)
	ctx, now := t.Context(), env.Clock.Now()
	for _, stmt := range []string{
		`INSERT INTO people (id,uid,name,email,status,is_admin,created_at,updated_at) VALUES
			(1,'pat','Pat','pat@example.org','active',1,0,0),(2,'mia','Mia','mia@example.org','active',0,0,0)`,
		`INSERT INTO groups (id,uid,name,visibility,status,created_at,updated_at) VALUES (1,'g','Quiet group','invite_only','active',0,0)`,
		`INSERT INTO events (id,uid,group_id,title,visibility,zone,starts_local,minutes,repeat,created_at,updated_at)
			VALUES (1,'e',1,'Supper','invite_only','UTC','2026-12-01T18:00',60,'weekly',0,0)`,
		`INSERT INTO dates (id,uid,event_id,day,starts_at,ends_at,starts_local,visibility) VALUES
			(1,'d',1,'2026-12-01',100,200,'2026-12-01T18:00','public'),
			(2,'next',1,'2026-12-08',300,400,'2026-12-08T18:00',NULL)`,
		`INSERT INTO signup_slots (id,uid,date_id,title,position,created_at,updated_at) VALUES
			(1,'s',1,'=Bread',1,0,0),(2,'hidden',2,'Private dish',1,0,0)`,
		`INSERT INTO signup_claims (uid,slot_id,date_id,person_id,guest_name,quantity,note,created_at,updated_at) VALUES
			('mine',1,1,2,'',2,'+Rolls',0,0),('theirs',1,1,1,'',1,'Rye',0,0),
			('offline',1,1,NULL,'@Jo',1,'Pita',0,0),('private',2,2,2,'',1,'Secret',0,0)`,
	} {
		if _, err := env.Writer.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	mia, err := people.ByID(ctx, env.Writer, 2)
	if err != nil {
		t.Fatal(err)
	}
	z, err := Mine(ctx, env.Writer, mia, now)
	mine := readSheets(t, z, err)["signups.csv"]
	if !strings.Contains(mine, "'=Bread,Mia,mia@example.org,2,'+Rolls,") || strings.Count(mine, "\r\n") != 2 {
		t.Fatalf("my sign-ups: %q", mine)
	}
	for _, hidden := range []string{"Pat", "Rye", "Jo", "Private dish", "Secret", "Quiet group"} {
		if strings.Contains(mine, hidden) {
			t.Errorf("my export revealed %q", hidden)
		}
	}
	admin, err := people.ByID(ctx, env.Writer, 1)
	if err != nil {
		t.Fatal(err)
	}
	z, err = Church(ctx, env.Writer, admin, now)
	all := readSheets(t, z, err)["signups.csv"]
	for _, want := range []string{"'=Bread,Pat,pat@example.org,1,Rye,", "'@Jo,,1,Pita,", "Private dish,Mia,mia@example.org,1,Secret,"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in %q", want, all)
		}
	}
}

func current() error { return nil }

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
	if _, ok, err := s.Ready("someone else"); err != nil || ok {
		t.Fatal("another admin's export is ready for them")
	}
	at, ok, err := s.Ready("owner")
	if err != nil || !ok || !at.Equal(now) {
		t.Fatalf("ready: %v %v", at, ok)
	}
	got, err := s.take("owner", at)
	if err != nil || !bytes.Equal(got.Bytes, z.Bytes) || got.Counts["people"] != 0 {
		t.Fatalf("take: %v %v", err, got.Counts)
	}
	if _, ok, err := s.Ready("owner"); err != nil || ok {
		t.Fatal("still there after its download")
	}

	// The sweep deletes one whose day is up, and a write left half done,
	// and keeps the rest.
	if err := s.put("old", now.Add(-policy.ExportKept), z, current); err != nil {
		t.Fatal(err)
	}
	if err := s.put("new", now.Add(-policy.ExportKept+time.Minute), z, current); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(s.Dir, "x-1.sealed.partial"), nil, 0o600)
	if err := s.Sweep(now); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.Ready("old"); err != nil || ok {
		t.Fatal("kept past its day")
	}
	if _, ok, err := s.Ready("new"); err != nil || !ok {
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
	stillGen := func() error {
		g, err := generation(ctx, env.Writer)
		if err != nil {
			return err
		}
		if g != gen {
			return errErased
		}
		return nil
	}
	if err := env.Exec.Run(ctx, write.Session([]byte{1}), accounts.Erase{PersonUID: "s", List: accounts.ErasedListIn(env.Dir)}); err != nil {
		t.Fatal(err)
	}
	if err := s.put("p", env.Clock.Now(), z, stillGen); !errors.Is(err, errErased) {
		t.Fatalf("put across an erasure: %v", err)
	}
	// An erasure that commits while the file is renamed into place.
	calls := 0
	if err := s.put("p", env.Clock.Now(), z, func() error {
		calls++
		if calls == 1 {
			return nil
		}
		return errErased
	}); !errors.Is(err, errErased) {
		t.Fatalf("put across a rename: %v", err)
	}
	if files, _ := os.ReadDir(s.Dir); len(files) != 0 {
		t.Fatalf("kept: %v", files)
	}
	// One left over while deleting it is owed is never handed out.
	if err := s.put("p", env.Clock.Now(), z, current); err != nil {
		t.Fatal(err)
	}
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

func TestFailedExportCheckLeavesNoDownload(t *testing.T) {
	env := testenv.New(t)
	store := NewStore(env.Dir, env.Keys)
	broken := errors.New("cannot check erasures")
	err := store.put("owner", env.Clock.Now(), Zip{}, func() error { return broken })
	if !errors.Is(err, broken) {
		t.Fatalf("lost the read failure: %v", err)
	}
	files, err := os.ReadDir(store.Dir)
	if err != nil || len(files) != 0 {
		t.Fatalf("files after failed check: %v, %v", files, err)
	}
}

func TestFeeExports(t *testing.T) {
	env := testenv.New(t)
	ctx, now := t.Context(), env.Clock.Now()
	for _, stmt := range []string{
		`INSERT INTO people (id,uid,name,email,status,is_admin,created_at,updated_at) VALUES
			(1,'pat','Pat','pat@example.org','active',1,0,0),(2,'mia','Mia','mia@example.org','active',0,0,0)`,
		`INSERT INTO groups (id,uid,name,visibility,status,created_at,updated_at) VALUES (1,'g','Group','invite_only','active',0,0)`,
		`INSERT INTO events (id,uid,group_id,title,visibility,zone,starts_local,minutes,repeat,fee_cents,fee_note,created_at,updated_at) VALUES
			(1,'a',1,'Class','public','UTC','2026-12-01T18:00',60,'weekly',2550,'Workbook',0,0),
			(2,'b',1,'Retreat','invite_only','UTC','2026-12-02T18:00',60,'once',5000,'',0,0)`,
		`INSERT INTO event_fees (event_id,person_id,status,note,marked_by,marked_at) VALUES
			(1,2,'paid','=Cash',1,100),(1,1,'waived','Staff',1,100),(2,2,'unpaid','Deposit',1,100)`,
	} {
		if _, err := env.Writer.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	mia, err := people.ByID(ctx, env.Writer, 2)
	if err != nil {
		t.Fatal(err)
	}
	z, err := Mine(ctx, env.Writer, mia, now)
	mine := readSheets(t, z, err)["fees.csv"]
	if !strings.HasPrefix(mine, "\ufeffEvent,Fee,Status,Updated\r\nClass,$25.50,Paid,") || strings.Count(mine, "\r\n") != 2 || strings.Contains(mine, "Cash") || strings.Contains(mine, "Pat") {
		t.Errorf("my fees: %q", mine)
	}
	pat, err := people.ByID(ctx, env.Writer, 1)
	if err != nil {
		t.Fatal(err)
	}
	z, err = Church(ctx, env.Writer, pat, now)
	all := readSheets(t, z, err)
	for _, want := range []string{"Event,Name,Email,Status,Note,Marked by,Updated", "Class,Mia,mia@example.org,Paid,'=Cash,Pat,", "Retreat,Mia,mia@example.org,Unpaid,Deposit,Pat,"} {
		if !strings.Contains(all["fees.csv"], want) {
			t.Errorf("missing %q in %q", want, all["fees.csv"])
		}
	}
	if !strings.Contains(all["events.csv"], ",$25.50,Workbook,") {
		t.Errorf("events: %s", all["events.csv"])
	}
}
