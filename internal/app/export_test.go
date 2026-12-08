package app_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"fold/internal/accounts"
	"fold/internal/backup"
	"fold/internal/export"
	"fold/internal/policy"
	"fold/internal/write"
)

// unzip is a downloaded zip's files, by name, each checked to be UTF-8
// with a byte-order mark and CRLF line ends.
func unzip(t *testing.T, r resp) map[string]string {
	t.Helper()
	if r.status != http.StatusOK || r.header.Get("Content-Type") != "application/zip" {
		t.Fatalf("not a zip: %d %s", r.status, r.body)
	}
	z, err := zip.NewReader(strings.NewReader(r.body), int64(len(r.body)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range z.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		if !bytes.HasPrefix(b, []byte("\ufeff")) || bytes.Contains(bytes.ReplaceAll(b, []byte("\r\n"), nil), []byte("\n")) {
			t.Fatalf("%s is not UTF-8 with a BOM and CRLF lines: %q", f.Name, b)
		}
		out[f.Name] = string(b)
	}
	return out
}

// cells is every cell of a zip's files, each checked to be neutralised.
func cells(t *testing.T, files map[string]string) []string {
	t.Helper()
	var all []string
	for name, body := range files {
		rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(body, "\ufeff"))).ReadAll()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, row := range rows {
			for _, c := range row {
				if c != "" && strings.ContainsAny(c[:1], "=+-@\t\r") {
					t.Errorf("%s: a cell a spreadsheet would run: %q", name, c)
				}
				all = append(all, c)
			}
		}
	}
	return all
}

func names(files map[string]string) []string {
	var out []string
	for n := range files {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// R80: a person's own zip holds only their rows. Mia went to the supper and
// was marked present, as was Max; Lee made her a leader once. Nobody
// else's name or address is anywhere in it. Once she has left the group
// and it is invite only, she reads it as anyone outside it would, as any
// page does (docs/HAZARDS.md section 2).
func TestMyDataHoldsOnlyTheirRows(t *testing.T) {
	s, _, lee, date := attendanceSite(t)
	page := "/dates/" + date + "/attendance"
	for _, who := range []string{"mia@example.org", "max@example.org"} {
		lee.post(page, page, url.Values{"person": {s.uidOf(who)}, "present": {"1"}})
	}
	s.Writer.Exec(`INSERT INTO notices (person_id, kind, actor_id, group_id, created_at)
		SELECT mia.id, 'member.leader', lee.id, (SELECT id FROM groups WHERE name = 'Supper Club'), 0
		FROM people mia, people lee WHERE mia.email = 'mia@example.org' AND lee.email = 'lee@example.org'`)
	s.Writer.Exec(`UPDATE people SET name = '=Mia Member', zone = 'America/New_York' WHERE email = 'mia@example.org'`)
	s.Writer.Exec(`INSERT INTO mail_off (person_id, kind) SELECT id, 'leaders' FROM people WHERE email IN ('mia@example.org', 'max@example.org')`)
	mia := s.sessionFor("mia@example.org")
	r := mia.post("/profile", "/profile/data", nil)
	if r.header.Get("Content-Disposition") != `attachment; filename="fold-my-data.zip"` {
		t.Fatalf("the zip's name: %q", r.header.Get("Content-Disposition"))
	}
	files := unzip(t, r)
	all := strings.Join(cells(t, files), "\n")
	if got := names(files); !slices.Equal(got, []string{"answers.csv", "attendance.csv", "email.csv", "memberships.csv", "notices.csv", "people.csv"}) {
		t.Fatalf("files: %v", got)
	}
	for _, want := range []string{"'=Mia Member", "mia@example.org", "Supper Club", "Supper", "Going", "member.leader", "Messages from leaders"} {
		if !strings.Contains(all, want) {
			t.Errorf("lacks %q", want)
		}
	}
	for _, who := range []string{"Lee Leader", "lee@", "Max Maybe", "max@", "Cal Cant", "cal@", "Gina Guest", "gina@", "Nell", "nell@", "Olga", "olga@", "Pat Admin", "pat@"} {
		if strings.Contains(r.body, who) || strings.Contains(all, who) {
			t.Errorf("holds someone else: %q", who)
		}
	}
	// On her own clock: 11 in Boise is 1 in New York.
	if !strings.Contains(files["attendance.csv"], "Supper,2026-11-25 13:00,'=Mia Member,mia@example.org\r\n") || strings.Count(files["attendance.csv"], "\r\n") != 2 {
		t.Fatalf("attendance: %q", files["attendance.csv"])
	}

	var group string
	s.Writer.QueryRow(`SELECT uid FROM groups WHERE name = 'Supper Club'`).Scan(&group)
	mia.post("/groups/"+group, "/groups/"+group+"/leave", nil)
	s.Writer.Exec(`UPDATE groups SET visibility = 'invite_only'`)
	s.Writer.Exec(`UPDATE events SET visibility = 'invite_only'`)
	all = strings.Join(cells(t, unzip(t, mia.post("/profile", "/profile/data", nil))), "\n")
	if strings.Contains(all, "Supper") || !strings.Contains(all, "A group you can no longer see") || !strings.Contains(all, "An event you can no longer see") {
		t.Fatalf("an invite-only group she left: %s", all)
	}

	// Removed by its leader, Max keeps his rows, named as for leaving.
	lee.post("/groups/"+group+"/members", "/groups/"+group+"/members/"+s.uidOf("max@example.org")+"/remove", nil)
	max := unzip(t, s.sessionFor("max@example.org").post("/profile", "/profile/data", nil))
	if !strings.Contains(max["memberships.csv"], "A group you can no longer see,Max Maybe,max@example.org,Member,Removed,") ||
		!strings.Contains(max["answers.csv"], "An event you can no longer see,,Max Maybe,max@example.org,") ||
		!strings.Contains(max["attendance.csv"], "An event you can no longer see,,Max Maybe,max@example.org") ||
		strings.Contains(strings.Join(cells(t, max), "\n"), "Supper") {
		t.Fatalf("a removed member's: %v", max)
	}
}

// At most three a day; the fourth press goes back to the profile, which
// says so, and the day after works again. A guest downloads theirs from
// their email settings.
func TestMyDataLimit(t *testing.T) {
	s, _, _, _ := attendanceSite(t)
	nell := s.sessionFor("nell@example.org")
	for i := 0; i < policy.OwnExportsPerDay; i++ {
		unzip(t, nell.post("/profile", "/profile/data", nil))
	}
	r := nell.post("/profile", "/profile/data", nil)
	if r.status != http.StatusSeeOther || r.header.Get("Location") != "/profile?data=limit#data" {
		t.Fatalf("the fourth: %d %s", r.status, r.header.Get("Location"))
	}
	if p := nell.get("/profile?data=limit"); !strings.Contains(p.body, "You can download your data 3 times a day") {
		t.Fatal("the profile does not say why")
	}
	s.Clock.Advance(24 * time.Hour)
	unzip(t, nell.post("/profile", "/profile/data", nil))

	gina := s.sessionFor("gina@example.org")
	if p := gina.get("/email"); !strings.Contains(p.body, "Download my data") {
		t.Fatal("a guest's email settings offer no download")
	}
	files := unzip(t, gina.post("/email", "/profile/data", nil))
	if !strings.Contains(files["people.csv"], "Gina Guest,gina@example.org,Guest,No") || !strings.Contains(files["answers.csv"], "Supper,2026-11-25 11:00,Gina Guest") {
		t.Fatalf("a guest's: %v", files)
	}
}

// R80, R83: the church's data. Only an admin who has just given their code
// asks, once an hour for the church; a job builds it, sealed outside the
// backups; it waits for that admin alone, by POST; downloading takes it off
// the disk and emails every admin; nothing secret is in it; and the audit
// rows hold counts and ids, never what it holds.
func TestChurchExport(t *testing.T) {
	s, pat, _, date := attendanceSite(t)
	s.Writer.Exec(`UPDATE people SET name = '-Max Maybe' WHERE email = 'max@example.org'`)
	s.Writer.Exec(`UPDATE groups SET about = '@SUM(1)' WHERE name = 'Supper Club'`)
	s.Writer.Exec(`UPDATE events SET place = '+Hall', about = ?`, "\tcmd")
	s.Writer.Exec(`UPDATE people SET email = '+cal@example.org' WHERE email = 'cal@example.org'`)
	s.Writer.Exec(`UPDATE groups SET name = ? WHERE name = 'Other Club'`, "\rOther Club")
	s.Writer.Exec(`UPDATE dates SET visitors = 2 WHERE uid = ?`, date)
	s.Writer.Exec(`UPDATE people SET name = 'Nell "Nan" Newcomer, Jr.' WHERE email = 'nell@example.org'`)
	s.member("Ann Admin", "ann@example.org")
	pat.giveCode("pat@cloverdale.example")
	pat.post("/admin/people/"+personUID(s, "ann@example.org"), "/admin/people/"+personUID(s, "ann@example.org")+"/admin/make", nil)
	ann := s.sessionFor("ann@example.org")
	ann.setUpSecondFactor("ann@example.org")
	s.work()
	mia := s.sessionFor("mia@example.org")
	if r := mia.get("/admin/export"); r.status != http.StatusNotFound {
		t.Fatalf("a member sees the page: %d", r.status)
	}
	if r := mia.post("/profile", "/admin/export", nil); r.status != http.StatusNotFound {
		t.Fatalf("a member asks: %d", r.status)
	}

	// A code given a while ago is asked for again first, by the page and
	// by the command itself.
	s.Clock.Advance(policy.FreshCodeFor)
	if r := pat.post("/admin/export", "/admin/export", nil); r.status != http.StatusSeeOther || !strings.HasPrefix(r.header.Get("Location"), "/second-factor?next=") {
		t.Fatalf("a stale code: %d %s", r.status, r.header.Get("Location"))
	}
	if err := s.Exec.Run(context.Background(), sessionOf(pat), export.AskChurch{Spend: func() bool { return true }}); !errors.Is(err, write.ErrStaleCode) {
		t.Fatalf("the ask with a stale code: %v", err)
	}
	pat.giveCode("pat@cloverdale.example")
	if r := pat.post("/admin/export", "/admin/export", nil); r.status != http.StatusSeeOther {
		t.Fatalf("ask: %d %s", r.status, r.body)
	}
	if p := pat.get("/admin/export"); !strings.Contains(p.body, "Putting it together") || !strings.Contains(p.body, `data-live="/live/export"`) || !strings.Contains(p.body, `hx-trigger="live"`) {
		t.Fatalf("while it waits: %s", between(p.body, "<main", "</main>"))
	}
	if r := pat.post("/admin/export", "/admin/export", nil); r.status != http.StatusSeeOther || r.header.Get("Location") != "/admin/export" {
		t.Fatalf("a second press while it waits: %d %s", r.status, r.header.Get("Location"))
	}
	ann.giveCode("ann@example.org")
	if r := ann.post("/admin/export", "/admin/export", nil); r.status != http.StatusTooManyRequests || !strings.Contains(r.body, "less than an hour ago") {
		t.Fatalf("a second ask within the hour: %d", r.status)
	}

	s.work()
	exports := filepath.Join(s.Dir, "exports")
	files, _ := os.ReadDir(exports)
	if len(files) != 1 {
		t.Fatalf("the job made %v", files)
	}
	raw, _ := os.ReadFile(filepath.Join(exports, files[0].Name()))
	if bytes.Contains(raw, []byte("people.csv")) || bytes.Contains(raw, []byte("PK\x03\x04")) {
		t.Fatal("the file on disk is not sealed")
	}
	if _, err := backup.Take(context.Background(), s.Exec, s.Dir); err != nil {
		t.Fatal(err)
	}
	backups, _ := os.ReadDir(backup.Dir(s.Dir))
	for _, b := range backups {
		if !strings.HasSuffix(b.Name(), ".db") && !strings.HasSuffix(b.Name(), ".json") {
			t.Fatalf("a backup holds %s", b.Name())
		}
	}
	if n := s.Count(t, `SELECT count(*) FROM notices n JOIN people p ON p.id = n.person_id WHERE n.kind = 'admin.export_ready' AND p.email = 'pat@cloverdale.example'`); n != 1 {
		t.Fatal("Pat is not told at the bell")
	}
	if p := pat.get("/notices"); !strings.Contains(p.body, "data you asked for is ready to download.") {
		t.Fatal("the bell does not word it")
	}
	p := pat.get("/admin/export")
	if !strings.Contains(p.body, "Ready to download") || !strings.Contains(p.body, `action="/admin/export/download"`) {
		t.Fatalf("ready: %s", between(p.body, "<main", "</main>"))
	}
	if r := pat.postRaw("/admin/export", url.Values{"csrf": {csrfPattern.FindStringSubmatch(p.body)[1]}}, nil); r.status != http.StatusSeeOther {
		t.Fatalf("a press of the asking page left open, once it's ready: %d", r.status)
	}
	if p := ann.get("/admin/export"); strings.Contains(p.body, "Ready to download") {
		t.Fatal("another admin is offered it")
	}
	if r := ann.post("/admin/export", "/admin/export/download", nil); r.status != http.StatusGone {
		t.Fatalf("another admin downloads: %d", r.status)
	}
	if r := pat.get("/admin/export/download"); r.status != http.StatusNotFound {
		t.Fatalf("a GET downloads: %d", r.status)
	}

	s.Clock.Advance(policy.FreshCodeFor)
	if err := s.Exec.Run(context.Background(), sessionOf(pat), &export.Download{Store: export.NewStore(s.Dir, s.Keys)}); !errors.Is(err, write.ErrStaleCode) {
		t.Fatalf("the download with a stale code: %v", err)
	}
	pat.giveCode("pat@cloverdale.example")
	before := len(s.outbox.All())
	r := pat.post("/admin/export", "/admin/export/download", nil)
	if r.header.Get("Content-Disposition") != `attachment; filename="fold-church-data.zip"` {
		t.Fatalf("the zip's name: %q", r.header.Get("Content-Disposition"))
	}
	zipped := unzip(t, r)
	parsed := cells(t, zipped)
	all := strings.Join(parsed, "\n")
	if !slices.Contains(parsed, `Nell "Nan" Newcomer, Jr.`) || !strings.Contains(zipped["people.csv"], `"Nell ""Nan"" Newcomer, Jr.",nell@example.org,`) {
		t.Fatalf("a name with a comma and quotes: %q", zipped["people.csv"])
	}
	var rows strings.Builder
	for _, f := range zipped {
		rows.WriteString(f)
	}
	if got := names(zipped); !slices.Equal(got, []string{"answers.csv", "attendance.csv", "dates.csv", "events.csv", "groups.csv", "memberships.csv", "people.csv"}) {
		t.Fatalf("files: %v", got)
	}
	// With CRLF line ends the CSV writer drops a lone carriage return, after
	// Safe has seen it.
	for _, want := range []string{"'-Max Maybe", "'@SUM(1)", "'+Hall", "'\tcmd", "'+cal@example.org", "'Other Club", "Gina Guest,gina@example.org,Guest,No",
		"Pat Admin,pat@cloverdale.example,Member,Yes", "Lee Leader", "Can't go", "Supper,2026-11-25 11:00,2026-11-25 12:30,On,2"} {
		if !strings.Contains(all, want) && !strings.Contains(rows.String(), want) {
			t.Errorf("lacks %q", want)
		}
	}
	var secrets []string
	for _, b := range []*browser{pat, ann, mia} {
		secrets = append(secrets, b.sessionToken(), hex.EncodeToString(accounts.Hash(b.sessionToken())))
	}
	secrets = append(secrets, s.recovery["pat@cloverdale.example"]...)
	for _, k := range s.secrets {
		secrets = append(secrets, hex.EncodeToString(k))
	}
	for _, m := range s.outbox.All() {
		if l := linkPattern.FindStringSubmatch(m.Text); l != nil {
			secrets = append(secrets, l[1])
		}
	}
	for _, secret := range secrets {
		if strings.Contains(r.body, secret) || strings.Contains(all, secret) {
			t.Errorf("holds a secret: %s", secret)
		}
	}
	if files, _ := os.ReadDir(exports); len(files) != 0 {
		t.Fatalf("still on disk after its download: %v", files)
	}
	if again := pat.post("/admin/export", "/admin/export/download", nil); again.status != http.StatusGone || !strings.Contains(again.body, "no longer here") {
		t.Fatalf("a second press: %d", again.status)
	}
	s.work()
	if s.mailsTo("pat@cloverdale.example", "The church's data was downloaded") != 1 || s.mailsTo("ann@example.org", "The church's data was downloaded") != 1 || len(s.outbox.All()) != before+2 {
		t.Fatal("every admin is not emailed, once each")
	}
	if p := ann.get("/notices"); !strings.Contains(p.body, "Pat Admin downloaded the church&#39;s data") {
		t.Fatal("the bell does not say who")
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action IN ('export.church_asked', 'export.church_ready', 'export.church_downloaded')`); n != 3 {
		t.Fatalf("%d audit rows", n)
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'export.church_downloaded' AND details LIKE '%"people":"' || (SELECT count(*) FROM people) || '"%'`); n != 1 {
		t.Fatalf("the download's counts: %s", s.dump("audit_log"))
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action LIKE 'export.%' AND (details || subjects || text) GLOB '*[@ ]*'`); n != 0 {
		t.Fatalf("an audit row holds data: %s", s.dump("audit_log"))
	}
}

// Its 24 hours up, nobody downloads it, and the hourly cleanup deletes it.
// An admin who asked and is then removed gets nothing built.
func TestChurchExportExpires(t *testing.T) {
	s := newSite(t)
	pat := s.finishSetup()
	pat.post("/admin/export", "/admin/export", nil)
	s.work()
	exports := filepath.Join(s.Dir, "exports")
	if files, _ := os.ReadDir(exports); len(files) != 1 {
		t.Fatalf("made %v", files)
	}
	s.Clock.Advance(policy.ExportKept)
	pat.giveCode("pat@cloverdale.example")
	if p := pat.get("/admin/export"); strings.Contains(p.body, "Ready to download") {
		t.Fatal("offered past its day")
	}
	if r := pat.post("/admin/export", "/admin/export/download", nil); r.status != http.StatusGone {
		t.Fatalf("downloaded past its day: %d", r.status)
	}
	s.work()
	if files, _ := os.ReadDir(exports); len(files) != 0 {
		t.Fatalf("the cleanup left %v", files)
	}

	pat.post("/admin/export", "/admin/export", nil)
	s.Writer.Exec(`UPDATE people SET is_admin = 0`)
	s.work()
	if files, _ := os.ReadDir(exports); len(files) != 0 {
		t.Fatalf("built for someone no longer an admin: %v", files)
	}
}

// The job builds only for the session that asked, still signed in as an
// admin, its code given within policy.ExportBuildWithin; otherwise the
// asker is told at the bell to ask again.
func TestChurchExportStops(t *testing.T) {
	s := newSite(t)
	pat := s.finishSetup()
	stopped := func() int {
		return s.Count(t, `SELECT count(*) FROM notices WHERE kind = 'admin.export_stopped'`)
	}
	exports := filepath.Join(s.Dir, "exports")
	pat.post("/admin/export", "/admin/export", nil)
	pat.post("/profile", "/signout", nil)
	s.work()
	if files, _ := os.ReadDir(exports); len(files) != 0 || stopped() != 1 {
		t.Fatalf("signed out before the job: %v, %d told", files, stopped())
	}

	s.Clock.Advance(policy.ChurchExportEvery)
	pat = s.sessionFor("pat@cloverdale.example")
	pat.giveCode("pat@cloverdale.example")
	if r := pat.post("/admin/export", "/admin/export", nil); r.status != http.StatusSeeOther {
		t.Fatalf("ask: %d", r.status)
	}
	s.Clock.Advance(policy.ExportBuildWithin)
	s.work()
	if files, _ := os.ReadDir(exports); len(files) != 0 || stopped() != 2 {
		t.Fatalf("a code too old by the job: %v, %d told", files, stopped())
	}
	pat.giveCode("pat@cloverdale.example")
	if p := pat.get("/notices"); !strings.Contains(p.body, "could not be put together") {
		t.Fatal("the bell does not say so")
	}
}

// Removing an admin deletes the church's data waiting for them.
func TestRemovingAnAdminDeletesTheirExport(t *testing.T) {
	s := newSite(t)
	pat := s.finishSetup()
	s.member("Ann Admin", "ann@example.org")
	ann := personUID(s, "ann@example.org")
	pat.post("/admin/people/"+ann, "/admin/people/"+ann+"/admin/make", nil)
	b := s.sessionFor("ann@example.org")
	b.setUpSecondFactor("ann@example.org")
	b.post("/admin/export", "/admin/export", nil)
	s.work()
	exports := filepath.Join(s.Dir, "exports")
	if files, _ := os.ReadDir(exports); len(files) != 1 {
		t.Fatalf("made %v", files)
	}
	pat.post("/admin/people/"+ann, "/admin/people/"+ann+"/admin/remove", nil)
	if files, _ := os.ReadDir(exports); len(files) != 0 {
		t.Fatalf("still waiting for a removed admin: %v", files)
	}
}
