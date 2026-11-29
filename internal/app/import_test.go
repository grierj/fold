package app_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"fold/internal/accounts"
	"fold/internal/write"
)

const importPage = "/admin/people/import"

// upload sends a spreadsheet to the import form, as a browser would.
func (b *browser) upload(file string) resp {
	b.s.t.Helper()
	m := csrfPattern.FindStringSubmatch(b.get(importPage).body)
	if m == nil {
		b.s.t.Fatal("no CSRF token on the import form")
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	w.WriteField("csrf", m[1])
	fw, _ := w.CreateFormFile("file", "people.csv")
	fw.Write([]byte(file))
	w.Close()
	req, _ := http.NewRequest("POST", b.s.srv.URL+importPage, &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	r, err := b.c.Do(req)
	if err != nil {
		b.s.t.Fatal(err)
	}
	defer r.Body.Close()
	out, _ := io.ReadAll(r.Body)
	return resp{r.StatusCode, string(out), r.Header}
}

var previewPath = regexp.MustCompile(`^/admin/people/import/([a-z0-9]+)$`)

// preview uploads a file that reads, and returns its preview page and uid.
func (b *browser) preview(file string) (resp, string) {
	b.s.t.Helper()
	r := b.upload(file)
	m := previewPath.FindStringSubmatch(r.header.Get("Location"))
	if r.status != http.StatusSeeOther || m == nil {
		b.s.t.Fatalf("upload: %d %s %s", r.status, r.header.Get("Location"), r.body)
	}
	return b.get(m[0]), m[1]
}

func (b *browser) confirmImport(uid string, adult bool) resp {
	b.s.t.Helper()
	form := url.Values{}
	if adult {
		form.Set("adult", "yes")
	}
	return b.post(importPage+"/"+uid, importPage+"/"+uid+"/confirm", form)
}

// person is someone put straight into the database, in any state.
func (s *site) person(name, email, status string) {
	s.t.Helper()
	if _, err := s.Writer.Exec(`INSERT INTO people (uid, name, email, status, created_at, updated_at) VALUES (lower(hex(randomblob(16))), ?, ?, ?, 0, 0)`, name, email, status); err != nil {
		s.t.Fatal(err)
	}
}

func (s *site) inGroup(email, group string) bool {
	return s.Count(s.t, `SELECT count(*) FROM memberships m JOIN people p ON p.id = m.person_id JOIN groups g ON g.id = m.group_id
		WHERE p.email = ? AND g.name = ? AND m.state = 'active'`, email, group) == 1
}

// counts is what an import must not touch before it is confirmed.
func (s *site) counts() string {
	s.t.Helper()
	var out []string
	for _, table := range []string{"people", "groups", "memberships", "notices", "links", "invitations", "sessions"} {
		out = append(out, fmt.Sprintf("%s=%d", table, s.Count(s.t, `SELECT count(*) FROM `+table)))
	}
	var people string
	s.Writer.QueryRow(`SELECT group_concat(name || ' ' || email || ' ' || status || ' ' || version, ', ') FROM people`).Scan(&people)
	return strings.Join(out, " ") + " " + people
}

// importChurch is a site with groups and people in every state an import
// meets: Choir and Youth are open, Prayer Team is invite-only, two groups
// are called Twins, Old Choir is archived and Board Games waits for
// approval; Mia is an active member in Choir, Bea is active but her email
// bounces, Pete waits for approval, Pam does too and her email bounces,
// Dee is turned off, Gus is a guest.
func importChurch(t *testing.T) (*site, *browser) {
	s := newSite(t)
	pat := s.finishSetup()
	for _, g := range []string{"Choir", "Youth", "Twins", "Twins ", "Old Choir"} {
		s.start(pat, g, "church")
	}
	s.Writer.Exec(`INSERT INTO groups (uid, name, about, visibility, status, created_at, updated_at) VALUES
		(lower(hex(randomblob(16))), 'Prayer Team', '', 'invite_only', 'active', 0, 0), (lower(hex(randomblob(16))), 'Board Games', '', 'church', 'pending', 0, 0)`)
	s.Writer.Exec(`UPDATE groups SET status = 'archived' WHERE name = 'Old Choir'`)
	s.Writer.Exec(`UPDATE groups SET name = 'Twins' WHERE name = 'Twins '`)
	s.person("Mia Member", "mia@example.org", "active")
	s.Writer.Exec(`INSERT INTO memberships (group_id, person_id, role, state, created_at, updated_at)
		SELECT g.id, p.id, 'member', 'active', 0, 0 FROM groups g, people p WHERE g.name = 'Choir' AND p.email = 'mia@example.org'`)
	s.person("Bea Bounce", "bea@example.org", "active")
	s.Writer.Exec(`INSERT INTO mail_stops (person_id, kind, stream, address, since) SELECT id, 'bounce', 'transactional', email, 0 FROM people WHERE email = 'bea@example.org'`)
	s.person("Pete Pending", "pete@example.org", "pending")
	s.person("Dee Disabled", "dee@example.org", "disabled")
	s.person("Gus Guest", "gus@example.org", "guest")
	s.person("Pam Pending", "pam@example.org", "pending")
	s.Writer.Exec(`INSERT INTO mail_stops (person_id, kind, stream, address, since) SELECT id, 'bounce', 'transactional', email, 0 FROM people WHERE email = 'pam@example.org'`)
	return s, pat
}

const mixedFile = "name,email,groups\r\n" +
	"Ann New,ann@example.org,choir; YOUTH;prayer  team\r\n" +
	"Zed New,zed@example.org,\r\n" +
	"Mia Renamed,mia@example.org,Choir;Youth\r\n" +
	"Mia Again,mia+choir@example.org,Choir\r\n" +
	"Bea Bounce,bea@example.org,Youth\r\n" +
	"Pete Pending,pete@example.org,Youth\r\n" +
	"Dee Disabled,dee@example.org,\r\n" +
	"Gus Guest,gus@example.org,Choir\r\n" +
	"Pat Admin,pat@cloverdale.example,Choir\r\n" +
	"Bad Address,not-an-address,\r\n" +
	"Twin A,twin@example.org,\r\n" +
	"Twin B,twin@example.org,\r\n" +
	"Unknown Group,unknown@example.org,Bowling\r\n" +
	"Ambiguous,ambiguous@example.org,Twins\r\n" +
	"Archived,archived@example.org,Old Choir\r\n" +
	"\"Eve\r\nBcc: victim@example.org\",eve@example.org,\r\n" +
	"Wes Waiting,wes@example.org,Board Games\r\n" +
	"Pam Pending,pam@example.org,\r\n"

// R74, docs/PLAN.md slice 4: the preview lists who will be created, who
// already has an account and what happens to them, which groups each
// joins, and every row that cannot be used and why; and it writes nothing
// to people, groups or memberships.
func TestImportPreviewListsAndWritesNothing(t *testing.T) {
	s, pat := importChurch(t)
	s.work()
	before := s.counts()
	page, uid := pat.preview(mixedFile)
	if page.status != http.StatusOK {
		t.Fatalf("preview: %d", page.status)
	}
	for _, want := range []string{
		"3 new people get an account and a welcome email",
		"2 account requests are approved",
		"1 guest becomes a member",
		"1 person who already has an account joins groups",
		"3 people who already have an account are left as they are",
		"8 rows can&#39;t be used",
		"Ann New", "Joins Choir, Youth and Prayer Team.",
		"Mia Renamed", "Joins Youth.",
		"Mia Again", "mia&#43;choir@example.org",
		"Their account request will be approved. Joins Youth.",
		"Their account request will be approved. Email to them bounces, so the welcome email won&#39;t reach them.",
		"Becomes a member, keeping their RSVPs. Joins Choir.",
		"Left as they are: email to them bounces.",
		"Left as they are: their account is turned off.",
		"Nothing to change.",
		"Their names and addresses stay as they are.",
		"Row 11: Bad Address", "Could not be used: the email address doesn&#39;t look right.",
		"Could not be used: the address is in the file twice.",
		"Could not be used: no active group is called “Bowling”.",
		"Could not be used: more than one active group is called “Twins”.",
		"Could not be used: no active group is called “Old Choir”.",
		"Could not be used: the name must be on one line, with no special characters.",
		"Could not be used: no active group is called “Board Games”.",
		"Everyone here is 18 or older",
	} {
		if !strings.Contains(page.body, want) {
			t.Errorf("the preview lacks %q", want)
		}
	}
	if strings.Contains(page.body, "Eve\r\n") || strings.Contains(page.body, "Eve\n") {
		t.Error("a name's line break reached the page")
	}
	if after := s.counts(); after != before {
		t.Fatalf("the preview changed something:\n%s\n%s", before, after)
	}
	if n := s.Count(t, `SELECT count(*) FROM imports WHERE uid = ? AND confirmed_at IS NULL AND instr(sealed, 'ann@example.org') = 0`, uid); n != 1 {
		t.Fatal("the preview is not kept, or not sealed")
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'people.import_preview' AND details LIKE '%"create":"3"%' AND details NOT LIKE '%@%' AND subjects NOT LIKE '%@%'`); n != 1 {
		t.Fatalf("the preview's audit row: %s", s.dump("audit_log"))
	}
	// A newer preview replaces the older.
	_, second := pat.preview(mixedFile)
	if pat.get(importPage+"/"+uid).status != http.StatusNotFound || s.Count(t, `SELECT count(*) FROM imports`) != 1 || second == uid {
		t.Fatal("an older preview outlived a newer one")
	}
}

// Confirming rechecks every row against the database as it is then: an
// address taken since the preview is skipped, not joined to groups; an
// existing account is never changed; and what is created is exactly what the
// preview listed. Group adds are an admin's direct add (R32): the person is
// told.
func TestImportConfirmDoesWhatThePreviewListed(t *testing.T) {
	s, pat := importChurch(t)
	_, uid := pat.preview(mixedFile)
	s.person("Zed Elsewhere", "zed@example.org", "active") // took the address since
	r := pat.confirmImport(uid, true)
	if r.status != http.StatusSeeOther || !strings.HasPrefix(r.header.Get("Location"), importPage+"/done?") {
		t.Fatalf("confirm: %d %s", r.status, r.header.Get("Location"))
	}
	done, _ := url.Parse(r.header.Get("Location"))
	if q := done.Query(); q.Get("created") != "2" || q.Get("approved") != "2" || q.Get("admitted") != "1" || q.Get("joined") != "1" || q.Get("skipped") != "4" || q.Get("refused") != "8" {
		t.Fatalf("the counts: %s", done.RawQuery)
	}
	page := pat.get(r.header.Get("Location"))
	for _, want := range []string{"2 new people are getting accounts now.", "2 account requests are being approved.", "1 guest is becoming a member.",
		"1 person who already had an account is joining their groups.", "4 people are left as they are.", "8 rows could not be used.",
		"Each new member is sent a welcome email with a link to sign in.", "Import more"} {
		if !strings.Contains(page.body, want) {
			t.Errorf("the result lacks %q", want)
		}
	}
	s.work()
	if s.Count(t, `SELECT count(*) FROM people WHERE email = 'ann@example.org' AND name = 'Ann New' AND status = 'active' AND is_admin = 0`) != 1 ||
		!s.inGroup("ann@example.org", "Choir") || !s.inGroup("ann@example.org", "Youth") || !s.inGroup("ann@example.org", "Prayer Team") {
		t.Fatal("Ann isn't an active member of her groups, the invite-only one too")
	}
	// R93: the waiting requests are approved and the guest is a member,
	// each in their groups; Pam's welcome cannot go, her email bouncing.
	if s.Count(t, `SELECT count(*) FROM people WHERE email IN ('pete@example.org', 'gus@example.org', 'pam@example.org') AND status = 'active' AND requested_at IS NULL`) != 3 ||
		!s.inGroup("pete@example.org", "Youth") || !s.inGroup("gus@example.org", "Choir") {
		t.Fatal("a waiting request or a guest isn't an active member of their groups")
	}
	// R92: one email each, the welcome, and no other.
	for email, want := range map[string]int{"ann@example.org": 1, "mia+choir@example.org": 1, "pete@example.org": 1, "gus@example.org": 1, "pam@example.org": 0, "mia@example.org": 0} {
		if got := s.mailsTo(email, ""); got != want || s.mailsTo(email, "Welcome to Cloverdale Church of God") != want {
			t.Errorf("%s got %d emails, want %d welcome", email, got, want)
		}
	}
	if s.Count(t, `SELECT count(*) FROM people WHERE email = 'zed@example.org' AND name = 'Zed Elsewhere' AND version = 1`) != 1 || s.mailsTo("zed@example.org", "Welcome") != 0 {
		t.Fatal("an address taken since the preview was changed or welcomed")
	}
	if s.Count(t, `SELECT count(*) FROM people WHERE email = 'mia@example.org' AND name = 'Mia Member' AND version = 1`) != 1 || !s.inGroup("mia@example.org", "Youth") {
		t.Fatal("Mia was changed, or did not join Youth")
	}
	if r := s.sessionFor("mia@example.org").get("/notices"); !strings.Contains(r.body, "Pat Admin added you to “Youth”. If it isn&#39;t for you, you can leave it from its page.") {
		t.Fatal("Mia isn't told she was added")
	}
	if s.inGroup("bea@example.org", "Youth") || s.Count(t, `SELECT count(*) FROM people WHERE email IN ('bea@example.org', 'dee@example.org') AND version = 1`) != 2 {
		t.Fatal("an account left alone was changed")
	}
	for _, email := range []string{"twin@example.org", "unknown@example.org", "ambiguous@example.org", "archived@example.org", "eve@example.org", "wes@example.org"} {
		if s.Count(t, `SELECT count(*) FROM people WHERE email = ?`, email) != 0 {
			t.Errorf("%s was created", email)
		}
	}
	if !s.inGroup("mia+choir@example.org", "Choir") {
		t.Fatal("a new address that is one member's with a plus was not created")
	}
	if s.Count(t, `SELECT count(*) FROM imports`) != 0 {
		t.Fatal("the import outlived its batches")
	}
	pat2 := s.Count(t, `SELECT count(*) FROM audit_log a JOIN people p ON p.email = 'pat@cloverdale.example'
		WHERE a.action = 'people.import' AND a.actor = p.uid AND a.details LIKE '%"created":"2"%' AND a.details LIKE '%"approved":"2"%' AND a.details LIKE '%"admitted":"1"%'
		AND a.details LIKE '%"joined":"1"%' AND a.details LIKE '%"skipped":"4"%' AND a.details LIKE '%"refused":"8"%'`)
	if pat2 != 1 {
		t.Fatalf("the import's audit row: %s", s.dump("audit_log"))
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log a, people ann, people mia WHERE ann.email = 'ann@example.org' AND mia.email = 'mia@example.org'
		AND a.action = 'people.import_batch' AND a.actor = 'system' AND a.subjects LIKE '%' || ann.uid || '%' AND a.subjects LIKE '%' || mia.uid || '%'`); n != 1 {
		t.Fatalf("the batch's audit row: %s", s.dump("audit_log"))
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action LIKE 'people.import%' AND (details LIKE '%@%' OR subjects LIKE '%@%' OR text <> '')`); n != 0 {
		t.Fatal("an import's audit row holds an address or text")
	}
}

// With nothing changed since the preview, its three new addresses are
// exactly the people created.
func TestImportCreatesThePreviewsNewPeople(t *testing.T) {
	s, pat := importChurch(t)
	_, uid := pat.preview(mixedFile)
	pat.confirmImport(uid, true)
	s.work()
	if n := s.Count(t, `SELECT count(*) FROM people WHERE email IN ('ann@example.org', 'zed@example.org', 'mia+choir@example.org')`); n != 3 {
		t.Fatalf("%d of the new addresses were created", n)
	}
	if n := s.Count(t, `SELECT count(*) FROM people`); n != 10 {
		t.Fatalf("%d people, want the 7 there were and 3 new", n)
	}
}

// The admin must say everyone in the file is 18 or older.
func TestImportNeedsTheAdultTick(t *testing.T) {
	s, pat := importChurch(t)
	_, uid := pat.preview(mixedFile)
	before := s.counts()
	r := pat.confirmImport(uid, false)
	if r.status != http.StatusUnprocessableEntity || !strings.Contains(r.body, "Confirm everyone here is 18 or older to import them.") {
		t.Fatalf("no tick: %d", r.status)
	}
	s.work()
	if s.counts() != before || s.Count(t, `SELECT count(*) FROM imports WHERE confirmed_at IS NULL`) != 1 {
		t.Fatal("an import without the tick changed something")
	}
}

// Only the admin who made a preview sees or confirms it; to anyone else it
// is not there.
func TestImportPreviewIsItsAdminsAlone(t *testing.T) {
	s, pat := importChurch(t)
	_, uid := pat.preview(mixedFile)
	s.person("Ruth Admin", "ruth@example.org", "active")
	s.Writer.Exec(`UPDATE people SET is_admin = 1 WHERE email = 'ruth@example.org'`)
	ruth := s.sessionFor("ruth@example.org")
	ruth.setUpSecondFactor("ruth@example.org")
	mia := s.sessionFor("mia@example.org")
	if r := ruth.get(importPage + "/" + uid); r.status != http.StatusNotFound {
		t.Fatalf("another admin saw the preview: %d", r.status)
	}
	if r := mia.get(importPage + "/" + uid); r.status != http.StatusNotFound {
		t.Fatalf("a member saw the preview: %d", r.status)
	}
	ruthsForm := ruth.get(importPage)
	tok := csrfPattern.FindStringSubmatch(ruthsForm.body)[1]
	if r := ruth.postRaw(importPage+"/"+uid+"/confirm", url.Values{"csrf": {tok}, "adult": {"yes"}}, nil); r.status != http.StatusNotFound {
		t.Fatalf("another admin confirmed the preview: %d", r.status)
	}
	if r := mia.get(importPage); r.status != http.StatusNotFound {
		t.Fatalf("a member reached the import form: %d", r.status)
	}
	if s.Count(t, `SELECT count(*) FROM imports WHERE confirmed_at IS NULL`) != 1 {
		t.Fatal("someone else's confirm did something")
	}
	if r := pat.confirmImport(uid, true); r.status != http.StatusSeeOther {
		t.Fatalf("its admin could not confirm: %d", r.status)
	}
	if r := pat.get(importPage + "/" + uid); r.status != http.StatusNotFound {
		t.Fatal("a confirmed preview still shows")
	}
	if r := pat.confirmImport(uid, true); r.status != http.StatusNotFound {
		t.Fatalf("a preview confirmed twice: %d", r.status)
	}
}

// A preview lasts an hour: then it is not there, and the cleanup deletes
// it with the rows sealed in it.
func TestImportPreviewExpires(t *testing.T) {
	s, pat := importChurch(t)
	_, uid := pat.preview(mixedFile)
	s.Clock.Advance(accounts.ImportLife)
	if r := pat.get(importPage + "/" + uid); r.status != http.StatusNotFound {
		t.Fatalf("an expired preview shows: %d", r.status)
	}
	pat.giveCode("pat@cloverdale.example")
	if r := pat.confirmImport(uid, true); r.status != http.StatusNotFound {
		t.Fatalf("an expired preview was confirmed: %d", r.status)
	}
	s.work()
	if s.Count(t, `SELECT count(*) FROM imports`) != 0 || s.Count(t, `SELECT count(*) FROM people WHERE email = 'ann@example.org'`) != 0 {
		t.Fatal("an expired preview was kept, or imported")
	}
}

// Confirming needs the code given within ten minutes (policy.FreshCode).
func TestImportConfirmNeedsAFreshCode(t *testing.T) {
	s, pat := importChurch(t)
	_, uid := pat.preview(mixedFile)
	s.Clock.Advance(11 * time.Minute)
	r := pat.confirmImport(uid, true)
	if r.status != http.StatusSeeOther || r.header.Get("Location") != "/second-factor?next="+url.QueryEscape(importPage+"/"+uid) {
		t.Fatalf("a stale code: %d %s", r.status, r.header.Get("Location"))
	}
	if s.Count(t, `SELECT count(*) FROM imports WHERE confirmed_at IS NULL`) != 1 {
		t.Fatal("a stale code confirmed")
	}
	pat.giveCode("pat@cloverdale.example")
	if r := pat.confirmImport(uid, true); r.status != http.StatusSeeOther || !strings.Contains(r.header.Get("Location"), "/done?") {
		t.Fatalf("after the code: %d %s", r.status, r.header.Get("Location"))
	}
}

func manyPeople(from, n int, group string) string {
	var b strings.Builder
	b.WriteString("name,email,groups\n")
	for i := from; i < from+n; i++ {
		g := ""
		if i < from+5 {
			g = group
		}
		fmt.Fprintf(&b, "Person %d,p%d@example.org,%s\n", i, i, g)
	}
	return b.String()
}

// The batches write ImportBatch rows each, all in one job, so every person
// exists before the first welcome goes; and they are safe to repeat: run
// again from the start, or twice over, they make nobody twice, and no
// second welcome or notice.
func TestImportBatchesAreSafeToRepeat(t *testing.T) {
	s, pat := importChurch(t)
	s.work()
	_, uid := pat.preview(manyPeople(0, 120, "Choir"))
	pat.confirmImport(uid, true)
	var id, done int64
	var sealed []byte
	var rows int
	s.Writer.QueryRow(`SELECT id, sealed, rows, done FROM imports WHERE uid = ?`, uid).Scan(&id, &sealed, &rows, &done)
	// The same batch job, queued twice, as after a crash before its job
	// was marked done.
	now := s.Clock.Now().Unix()
	s.Writer.Exec(`INSERT INTO jobs (kind, ref, run_at, created_at) VALUES (?, ?, ?, ?)`, accounts.JobImportBatch, id, now, now)
	s.work()
	state := func() string {
		return fmt.Sprintf("people=%d links=%d notices=%d mails=%d", s.Count(t, `SELECT count(*) FROM people WHERE email GLOB 'p[0-9]*@example.org'`),
			s.Count(t, `SELECT count(*) FROM links WHERE purpose = 'welcome'`), s.Count(t, `SELECT count(*) FROM notices WHERE kind = 'member.imported'`),
			s.Count(t, `SELECT count(*) FROM jobs WHERE kind = 'mail.welcome' AND state = 'done'`))
	}
	if got := state(); got != "people=120 links=120 notices=5 mails=120" {
		t.Fatalf("after the import: %s", got)
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'people.import_batch'`); n != 3 {
		t.Fatalf("%d batches for 120 rows", n)
	}
	if n := s.Count(t, `SELECT count(*) FROM jobs WHERE kind = ?`, accounts.JobImportBatch); n != 2 {
		t.Fatalf("%d batch jobs, want the confirm's and the repeat", n)
	}
	// Every batch again, from the first row.
	s.Writer.Exec(`INSERT INTO imports (id, uid, person_id, sealed, rows, done, created_at, expires_at, confirmed_at)
		SELECT ?, ?, id, ?, ?, 0, ?, ?, ? FROM people WHERE email = 'pat@cloverdale.example'`, id, uid, sealed, rows, now, now+3600, now)
	s.Writer.Exec(`INSERT INTO jobs (kind, ref, run_at, created_at) VALUES (?, ?, ?, ?)`, accounts.JobImportBatch, id, now, now)
	s.work()
	if got := state(); got != "people=120 links=120 notices=5 mails=120" {
		t.Fatalf("after running again: %s", got)
	}
	if s.Count(t, `SELECT count(*) FROM imports`) != 0 {
		t.Fatal("the import outlived its batches run again")
	}
}

// The batches stop when the admin who confirmed is no longer one.
func TestImportStopsWithItsAdmin(t *testing.T) {
	s, pat := importChurch(t)
	_, uid := pat.preview(manyPeople(0, 60, ""))
	pat.confirmImport(uid, true)
	s.Writer.Exec(`UPDATE people SET is_admin = 0 WHERE email = 'pat@cloverdale.example'`)
	s.work()
	if n := s.Count(t, `SELECT count(*) FROM people WHERE email GLOB 'p[0-9]*@example.org'`); n != 0 || s.Count(t, `SELECT count(*) FROM imports`) != 0 {
		t.Fatalf("%d were imported for an admin no longer one", n)
	}
}

// Each new person gets one welcome email: account mail with a sign-in link
// of its own purpose, which opens on a page with a button even in a
// browser that asked to sign in with that address, works once within 24
// hours, and says how to ask for a new one. No name typed into the file is
// in its headers.
func TestImportWelcomeEmail(t *testing.T) {
	s, pat := importChurch(t)
	asked := s.browser()
	asked.post("/signin", "/signin", url.Values{"email": {"ann@example.org"}}) // before she had an account
	s.work()
	_, uid := pat.preview("name,email\nAnn New,ann@example.org\nBo New,bo@example.org\n")
	pat.confirmImport(uid, true)
	s.work()
	if s.mailsTo("ann@example.org", "Welcome to Cloverdale Church of God") != 1 || s.mailsTo("bo@example.org", "Welcome") != 1 {
		t.Fatal("not one welcome each")
	}
	m, _ := s.outbox.LatestTo("ann@example.org")
	if !strings.Contains(m.Text, "An administrator at Cloverdale Church of God made you a member") || !strings.Contains(m.Text, "/signin") ||
		!strings.Contains(m.Text, "within 24 hours") || strings.Contains(m.Text, "You're in") || m.Unsubscribe != "" {
		t.Fatalf("the welcome: %q", m.Text)
	}
	for _, sent := range s.outbox.All() {
		if strings.Contains(sent.Subject+sent.FromName, "Ann") || strings.Contains(sent.Subject+sent.FromName, "Bo New") {
			t.Fatalf("a name in a header: %q %q", sent.Subject, sent.FromName)
		}
	}
	token := s.linkIn("ann@example.org")
	open := asked.get("/l/" + token)
	if open.status != http.StatusOK || !strings.Contains(open.body, "Welcome to Cloverdale Church of God") || !strings.Contains(open.body, `action="/l/`+token+`"`) {
		t.Fatalf("the welcome link acted when opened: %d", open.status)
	}
	if r := asked.post("/l/"+token, "/l/"+token, nil); r.status != http.StatusSeeOther || !greeted(asked.get("/").body, "Ann") {
		t.Fatalf("the welcome's button: %d", r.status)
	}
	if r := s.browser().get("/l/" + token); !strings.Contains(r.body, "This link no longer works") {
		t.Fatal("a welcome link worked twice")
	}
	// Bo's lasts 24 hours.
	bo := s.linkIn("bo@example.org")
	s.Clock.Advance(accounts.LinkLife)
	if r := s.browser().get("/l/" + bo); !strings.Contains(r.body, "This link no longer works") {
		t.Fatal("a welcome link outlived 24 hours")
	}
}

// Making someone an admin ends their welcome link with their other ways in.
func TestMakingAnAdminEndsTheWelcome(t *testing.T) {
	s, pat := importChurch(t)
	_, uid := pat.preview("name,email\nAnn New,ann@example.org\n")
	pat.confirmImport(uid, true)
	s.work()
	token := s.linkIn("ann@example.org")
	ann := personUID(s, "ann@example.org")
	pat.post("/admin/people/"+ann, "/admin/people/"+ann+"/admin/make", nil)
	if r := s.browser().get("/l/" + token); !strings.Contains(r.body, "This link no longer works") {
		t.Fatal("a welcome link outlived being made an admin")
	}
}

// The welcome is account mail, under mail stops: one whose address bounced
// before it went is not sent.
func TestImportWelcomeUnderMailStops(t *testing.T) {
	s, pat := importChurch(t)
	m := &accounts.Mailer{Exec: s.Exec, Reader: s.Reader, Keys: s.Keys, SiteURL: s.srv.URL, Outbox: s.outbox, Dev: true, Clock: s.Clock}
	s.runner.Handle(accounts.JobWelcomeMail, func(ctx context.Context, j write.Job) error {
		s.Writer.Exec(`INSERT OR IGNORE INTO mail_stops (person_id, kind, stream, address, since) SELECT id, 'bounce', 'transactional', email, 0 FROM people WHERE email = 'ann@example.org'`)
		return m.SendWelcome(ctx, j)
	})
	_, uid := pat.preview("name,email\nAnn New,ann@example.org\n")
	pat.confirmImport(uid, true)
	s.work()
	if s.Count(t, `SELECT count(*) FROM people WHERE email = 'ann@example.org'`) != 1 || s.mailsTo("ann@example.org", "Welcome") != 0 {
		t.Fatal("a welcome went to an address that bounced")
	}
}

// At most 2,000 people a day for one admin, spent inside the confirm on
// its rechecked count: a confirm refused for its tick or a stale code
// spends nothing, and addresses taken since the preview are not counted.
func TestImportDailyCap(t *testing.T) {
	s, pat := importChurch(t)
	_, first := pat.preview(manyPeople(0, 1500, ""))
	for i := range 100 {
		s.person("Taken", fmt.Sprintf("p%d@example.org", i), "active")
	}
	if r := pat.confirmImport(first, false); r.status != http.StatusUnprocessableEntity {
		t.Fatalf("no tick: %d", r.status)
	}
	s.Clock.Advance(11 * time.Minute)
	if r := pat.confirmImport(first, true); !strings.HasPrefix(r.header.Get("Location"), "/second-factor") {
		t.Fatalf("a stale code: %d %s", r.status, r.header.Get("Location"))
	}
	pat.giveCode("pat@cloverdale.example")
	if r := pat.confirmImport(first, true); r.status != http.StatusSeeOther || !strings.Contains(r.header.Get("Location"), "created=1400") {
		t.Fatalf("1,400 after the recheck: %d %s", r.status, r.header.Get("Location"))
	}
	_, second := pat.preview(manyPeople(1500, 601, ""))
	r := pat.confirmImport(second, true)
	if r.status != http.StatusTooManyRequests || !strings.Contains(r.body, "You can import up to 2,000 new people a day") {
		t.Fatalf("past 2,000 in a day: %d", r.status)
	}
	if s.Count(t, `SELECT count(*) FROM imports WHERE uid = ? AND confirmed_at IS NULL`, second) != 1 {
		t.Fatal("a refused import was confirmed")
	}
	_, third := pat.preview(manyPeople(1500, 600, ""))
	if r := pat.confirmImport(third, true); r.status != http.StatusSeeOther {
		t.Fatalf("the last 600: %d", r.status)
	}
}

// R92: someone imported into three groups gets exactly one email, the
// welcome, naming all three; each group's notice is at the bell.
func TestImportWelcomeNamesTheGroups(t *testing.T) {
	s, pat := importChurch(t)
	_, uid := pat.preview("name,email,groups\nAnn New,ann@example.org,Choir;Youth;Prayer Team\n")
	pat.confirmImport(uid, true)
	s.work()
	var mails []string
	for _, m := range s.outbox.All() {
		if m.To == "ann@example.org" {
			mails = append(mails, m.Subject)
		}
	}
	if len(mails) != 1 || mails[0] != "Welcome to Cloverdale Church of God" {
		t.Fatalf("Ann's emails: %q", mails)
	}
	m, _ := s.outbox.LatestTo("ann@example.org")
	if !strings.Contains(m.Text, "You're in “Choir”, “Youth” and “Prayer Team”. If a group isn't for you, you can leave it from its page.") {
		t.Fatalf("the welcome doesn't name her groups: %q", m.Text)
	}
	bell := s.sessionFor("ann@example.org").get("/notices")
	for _, g := range []string{"Choir", "Youth", "Prayer Team"} {
		if !strings.Contains(bell.body, "Pat Admin added you to “"+g+"”.") {
			t.Errorf("the bell lacks %s", g)
		}
	}
}

// R93: an import makes a guest a member, keeping their answers; their
// manage links end, and the welcome is their one email, not an approval.
func TestImportMakesAGuestAMember(t *testing.T) {
	s, admin, _, date := publicDate(t, "")
	s.guestGoing(date, "Gina Guest", "gina@example.org")
	before := len(s.outbox.All())
	if s.Count(t, `SELECT count(*) FROM links l JOIN people p ON p.id = l.person_id WHERE p.email = 'gina@example.org' AND l.purpose = 'manage' AND l.cancelled_at IS NULL`) == 0 {
		t.Fatal("the guest has no manage link to begin with")
	}
	page, uid := admin.preview("name,email,groups\nGina Guest,gina@example.org,Supper Club\n")
	if !strings.Contains(page.body, "Becomes a member, keeping their RSVPs. Joins Supper Club.") {
		t.Fatal("the preview doesn't say the guest becomes a member")
	}
	admin.confirmImport(uid, true)
	s.work()
	if s.Count(t, `SELECT count(*) FROM people p JOIN answers a ON a.person_id = p.id WHERE p.email = 'gina@example.org' AND p.status = 'active' AND a.status = 'going'`) != 1 ||
		!s.inGroup("gina@example.org", "Supper Club") {
		t.Fatal("the guest isn't a member with their answer")
	}
	if s.Count(t, `SELECT count(*) FROM links l JOIN people p ON p.id = l.person_id WHERE p.email = 'gina@example.org' AND l.purpose = 'manage' AND l.cancelled_at IS NULL`) != 0 {
		t.Fatal("a member kept a guest's manage link")
	}
	var mails []string
	for _, m := range s.outbox.All()[:len(s.outbox.All())-before] {
		if m.To == "gina@example.org" {
			mails = append(mails, m.Subject)
		}
	}
	if len(mails) != 1 || !strings.HasPrefix(mails[0], "Welcome to") {
		t.Fatalf("the former guest's emails: %q", mails)
	}
}

// sendUnread posts a body of size bytes to the import as the session
// token, and reports the answer and whether any of the body was read.
func (s *site) sendUnread(size int64, session string) (*httptest.ResponseRecorder, bool) {
	read := false
	req := httptest.NewRequest("POST", importPage, readSpy{&read})
	req.ContentLength = size
	req.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	if session != "" {
		req.AddCookie(&http.Cookie{Name: "session", Value: session})
	}
	w := httptest.NewRecorder()
	s.app.Handler().ServeHTTP(w, req)
	return w, read
}

// The file is refused before any of it is read when it is over 1 MB, and
// with a plain answer when it is not a spreadsheet the import reads. Only
// an admin who may import may send a body that large: anyone else's is
// held to the usual 64 KB, unread.
func TestImportFileLimits(t *testing.T) {
	s, pat := importChurch(t)
	if w, read := s.sendUnread(accounts.MaxImportBytes+1, pat.sessionToken()); w.Code != http.StatusSeeOther || w.Header().Get("Location") != importPage+"?too=large" || read {
		t.Fatalf("over 1 MB: %d %s, read %v", w.Code, w.Header().Get("Location"), read)
	}
	mia := s.sessionFor("mia@example.org")
	for who, session := range map[string]string{"a stranger": "", "a member": mia.sessionToken(), "an admin without the code": s.sessionFor("pat@cloverdale.example").sessionToken()} {
		if w, read := s.sendUnread(100<<10, session); w.Code != http.StatusRequestEntityTooLarge || read {
			t.Errorf("100 KB from %s: %d, read %v", who, w.Code, read)
		}
	}
	if r := pat.get(importPage + "?too=large"); !strings.Contains(r.body, "That file is larger than 1 MB.") {
		t.Fatal("the form doesn't say why")
	}
	for file, want := range map[string]string{
		"name,email\nJos\xe9,jose@example.org\n":    "saved as UTF-8",
		"email,phone\na@example.org,1\n":            "The first row must name the columns",
		manyPeople(0, accounts.MaxImportRows+1, ""): "more than 2,000 people",
	} {
		if r := pat.upload(file); r.status != http.StatusUnprocessableEntity || !strings.Contains(r.body, want) {
			t.Errorf("%q: %d", want, r.status)
		}
	}
	if s.Count(t, `SELECT count(*) FROM imports`) != 0 {
		t.Fatal("a file that could not be read was kept")
	}
}

type readSpy struct{ read *bool }

func (r readSpy) Read(p []byte) (int, error) {
	*r.read = true
	return 0, io.EOF
}
