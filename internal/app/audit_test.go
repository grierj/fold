package app_test

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"fold/internal/audit"
	"fold/internal/auditreq"
	"fold/internal/backup"
	"fold/internal/policy"
	"fold/internal/write"
)

const auditPage = "/admin/audit"

func (s *site) office(addr string) {
	s.t.Helper()
	if _, err := s.Writer.Exec(`INSERT INTO settings (key, value, updated_at) VALUES ('church.office_email', ?, 0)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, addr); err != nil {
		s.t.Fatal(err)
	}
}

// twoAdmins is a church with two admins of a month or more (R99), Pat and
// Ann, each having just given their code, an office email, and Mia, a
// member.
func twoAdmins(t *testing.T) (*site, *browser, *browser) {
	s := newSite(t)
	pat := s.finishSetup()
	ann := s.admin(pat, "Ann Admin", "ann@example.org")
	ann.setUpSecondFactor("ann@example.org")
	s.adminFor("ann@example.org", 31*24*time.Hour)
	s.adminFor("pat@cloverdale.example", 31*24*time.Hour)
	s.member("Mia Member", "mia@example.org")
	s.office("office@cloverdale.example")
	s.work()
	return s, pat, ann
}

// adminFor dates when someone became an admin to d ago.
func (s *site) adminFor(email string, d time.Duration) {
	s.t.Helper()
	if _, err := s.Writer.Exec(`UPDATE people SET admin_since = ? WHERE email = ?`, s.Clock.Now().Add(-d).Unix(), email); err != nil {
		s.t.Fatal(err)
	}
}

func (s *site) newestRequest() (uid, state string) {
	s.Writer.QueryRow(`SELECT uid, state FROM audit_requests ORDER BY id DESC LIMIT 1`).Scan(&uid, &state)
	return uid, state
}

func (s *site) releases() []string {
	entries, _ := os.ReadDir(filepath.Join(s.Dir, "audit-releases"))
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// mailed is who was emailed a subject, sorted.
func (s *site) mailed(subject string) []string {
	var out []string
	for _, m := range s.outbox.All() {
		if strings.Contains(m.Subject, subject) {
			out = append(out, m.To)
		}
	}
	slices.Sort(out)
	return out
}

type releaseLine struct {
	Seq      int64  `json:"seq"`
	At       int64  `json:"at"`
	Action   string `json:"action"`
	Actor    string `json:"actor"`
	Subjects string `json:"subjects"`
	Details  string `json:"details"`
	Format   int    `json:"format"`
	Text     string `json:"text"`
	Prev     string `json:"prev_hash"`
	Hash     string `json:"hash"`
}

type releaseHead struct {
	Report struct {
		Request, Purpose, Scope, Person, AskedBy string
		Rows                                     int
		Chain                                    struct {
			Intact     bool
			Checked    int64 `json:"rows_checked"`
			BrokenAt   int64 `json:"broken_at"`
			Problem    string
			Checkpoint audit.Checkpoint
		}
		Hashing string
	} `json:"report"`
}

// hashOf recomputes a row's hash from the words the file gives for it, so
// the test holds those words true.
func hashOf(l releaseLine) string {
	h := sha256.New()
	field := func(b []byte) {
		h.Write(binary.AppendUvarint(nil, uint64(len(b))))
		h.Write(b)
	}
	prev, _ := hex.DecodeString(l.Prev)
	for _, f := range []string{"audit-format-" + strconv.Itoa(l.Format), strconv.FormatInt(l.Seq, 10), strconv.FormatInt(l.At, 10), l.Action, l.Actor, l.Subjects, l.Details} {
		field([]byte(f))
	}
	if l.Format == 2 {
		field([]byte(l.Text))
	}
	field(prev)
	return hex.EncodeToString(h.Sum(nil))
}

// parseRelease reads a downloaded release: its report, then its rows, and
// which of them do not match their own hash.
func parseRelease(t *testing.T, r resp) (releaseHead, []releaseLine, []int64) {
	t.Helper()
	if r.status != http.StatusOK || r.header.Get("Content-Disposition") != `attachment; filename="fold-audit-log.jsonl"` {
		t.Fatalf("not the release: %d %q %s", r.status, r.header.Get("Content-Disposition"), r.body)
	}
	sc := bufio.NewScanner(strings.NewReader(r.body))
	sc.Buffer(nil, 1<<24)
	var head releaseHead
	var rows []releaseLine
	var bad []int64
	for i := 0; sc.Scan(); i++ {
		if i == 0 {
			if err := json.Unmarshal(sc.Bytes(), &head); err != nil {
				t.Fatal(err)
			}
			continue
		}
		var l releaseLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatal(err)
		}
		if hashOf(l) != l.Hash {
			bad = append(bad, l.Seq)
		}
		rows = append(rows, l)
	}
	if head.Report.Rows != len(rows) || !strings.Contains(head.Report.Hashing, "SHA-256") {
		t.Fatalf("the report says %d rows of %d: %+v", head.Report.Rows, len(rows), head.Report)
	}
	return head, rows, bad
}

func seqs(rows []releaseLine) []int64 {
	var out []int64
	for _, l := range rows {
		out = append(out, l.Seq)
	}
	return out
}

func (s *site) seqsWhere(where string, args ...any) []int64 {
	s.t.Helper()
	rows, err := s.Writer.Query(`SELECT seq FROM audit_log WHERE `+where+` ORDER BY seq`, args...)
	if err != nil {
		s.t.Fatal(err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var n int64
		rows.Scan(&n)
		out = append(out, n)
	}
	return out
}

// P17, R6, R79: asking needs the office email and a code given just now,
// checked by the command too; it emails every admin and the office at once
// whatever their switches, is in the log, and puts a notice on every admin
// page for 30 days. One request at a time, one a day for each admin. The
// asker cannot approve their own; another admin does, with their code just
// given; the asker alone downloads the release, once, by POST, and it holds
// exactly the rows about the person asked about.
func TestAskingForTheAuditLog(t *testing.T) {
	s, pat, ann := twoAdmins(t)
	mia := s.sessionFor("mia@example.org")
	if r := mia.get(auditPage); r.status != http.StatusNotFound {
		t.Fatalf("a member sees the ask page: %d", r.status)
	}
	if r := mia.post("/profile", auditPage, url.Values{"purpose": {"legal"}, "scope": {"all"}}); r.status != http.StatusNotFound {
		t.Fatalf("a member asks: %d", r.status)
	}
	if p := pat.get("/admin/settings"); !strings.Contains(p.body, `href="/admin/audit"`) {
		t.Fatal("settings does not lead to it")
	}

	// R79: without the office email it says to set it first.
	s.office("")
	form := url.Values{"purpose": {policy.AuditSafeguarding}, "scope": {policy.AuditPerson}, "person": {s.uidOf("mia@example.org")}}
	if p := pat.get(auditPage); !strings.Contains(p.body, "First, add the church office&#39;s email") || strings.Contains(p.body, `name="purpose"`) {
		t.Fatalf("no office email: %s", between(p.body, "<main", "</main>"))
	}
	if r := pat.post(auditPage, auditPage, form); r.status != http.StatusConflict || s.Count(t, `SELECT count(*) FROM audit_requests`) != 0 {
		t.Fatalf("asked without an office email: %d", r.status)
	}
	s.office("office@cloverdale.example")

	// A code given a while ago is asked for again: by the page, the post,
	// and the command itself.
	s.Clock.Advance(policy.FreshCodeFor)
	if p := pat.get(auditPage); !strings.Contains(p.body, "Enter your code") || strings.Contains(p.body, `name="purpose"`) {
		t.Fatal("a stale code is offered the form")
	}
	if r := pat.post(auditPage, auditPage, form); r.status != http.StatusSeeOther || !strings.HasPrefix(r.header.Get("Location"), "/second-factor?next=") {
		t.Fatalf("a stale code: %d %s", r.status, r.header.Get("Location"))
	}
	if err := s.Exec.Run(context.Background(), sessionOf(pat), &auditreq.Ask{Purpose: policy.AuditLegal, Scope: policy.AuditAll}); !errors.Is(err, write.ErrStaleCode) {
		t.Fatalf("the ask with a stale code: %v", err)
	}
	pat.giveCode("pat@cloverdale.example")
	ann.giveCode("ann@example.org")
	if r := pat.post(auditPage, auditPage, url.Values{"scope": {policy.AuditPerson}}); r.status != http.StatusUnprocessableEntity ||
		!strings.Contains(r.body, "Choose why you&#39;re asking.") || !strings.Contains(r.body, "Choose the person.") {
		t.Fatalf("a form missing its choices: %d", r.status)
	}

	// Every switch off, for both admins: the asking still emails them.
	s.Writer.Exec(`INSERT INTO mail_off (person_id, kind) SELECT p.id, k.kind FROM people p,
		(SELECT 'group' kind UNION SELECT 'event' UNION SELECT 'leaders' UNION SELECT 'admin' UNION SELECT 'all') k WHERE p.is_admin = 1`)
	s.work()
	before := len(s.outbox.All())
	r := pat.post(auditPage, auditPage, form)
	uid, state := s.newestRequest()
	if r.status != http.StatusSeeOther || r.header.Get("Location") != auditPage+"/"+uid || state != policy.AuditOpen {
		t.Fatalf("ask: %d %s, %s", r.status, r.header.Get("Location"), state)
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'audit.asked' AND actor = ? AND subjects LIKE '%' || ? || '%' AND subjects LIKE '%' || ? || '%'
		AND details LIKE '%"purpose":"safeguarding"%' AND details LIKE '%"scope":"person"%'`, s.uidOf("pat@cloverdale.example"), s.uidOf("mia@example.org"), uid); n != 1 {
		t.Fatalf("the ask is not in the log: %s", s.dump("audit_log"))
	}
	s.work()
	if got := s.mailed("Someone asked to open the audit log"); !slices.Equal(got, []string{"ann@example.org", "office@cloverdale.example", "pat@cloverdale.example"}) ||
		len(s.outbox.All()) != before+3 {
		t.Fatalf("emailed %v", got)
	}
	m, _ := s.outbox.LatestTo("office@cloverdale.example")
	for _, want := range []string{"Pat Admin asked to open the church's sealed audit log on ", "for a safeguarding concern", "the entries about Mia Member", "another administrator approves it within 7 days"} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("the email lacks %q: %s", want, m.Text)
		}
	}
	if strings.Contains(m.Text, "/admin/audit/") {
		t.Error("the office's email links to an admin page")
	}
	if p := ann.get("/notices"); !strings.Contains(p.body, "Pat Admin asked to open the church&#39;s sealed audit log") {
		t.Fatal("the bell does not say so")
	}
	banner := regexp.MustCompile(`Pat Admin asked for the audit log on \w{3}, \w{3} \d+ \(a safeguarding concern\)\.`)
	for _, page := range []string{"/admin/requests", "/admin/people", "/admin/settings", auditPage + "/" + uid} {
		if p := ann.get(page); !banner.MatchString(p.body) {
			t.Fatalf("%s carries no notice", page)
		}
	}
	if p := mia.get("/"); strings.Contains(p.body, "asked for the audit log") {
		t.Fatal("a member sees the notice")
	}

	// One request at a time, church-wide.
	if p := ann.get(auditPage); !strings.Contains(p.body, "A request is already under way") || !strings.Contains(p.body, auditPage+"/"+uid) {
		t.Fatal("the page does not say one is under way")
	}
	if r := ann.post(auditPage, auditPage, url.Values{"purpose": {"legal"}, "scope": {"all"}}); r.status != http.StatusConflict || s.Count(t, `SELECT count(*) FROM audit_requests`) != 1 {
		t.Fatalf("a second request while one is open: %d", r.status)
	}

	// The asker cannot approve their own.
	page := auditPage + "/" + uid
	if p := pat.get(page); strings.Contains(p.body, `/approve"`) || !strings.Contains(p.body, "Withdraw the request") {
		t.Fatal("the asker is offered the approval")
	}
	if r := pat.post(page, page+"/approve", nil); r.status != http.StatusConflict || !strings.Contains(r.body, "moved on") {
		t.Fatalf("the asker approves: %d", r.status)
	}
	if err := s.Exec.Run(context.Background(), sessionOf(pat), auditreq.Move{UID: uid, To: policy.AuditApproved}); !errors.Is(err, write.ErrNotAllowed) {
		t.Fatalf("the asker's own approval: %v", err)
	}
	if p := ann.get(page); !strings.Contains(p.body, `action="/admin/audit/`+uid+`/approve"`) || !strings.Contains(p.body, `/refuse"`) {
		t.Fatalf("another admin is not offered the decision: %s", between(p.body, "<main", "</main>"))
	}
	s.Clock.Advance(policy.FreshCodeFor)
	if p := ann.get(page); strings.Contains(p.body, `/approve"`) || !strings.Contains(p.body, "Enter your code") {
		t.Fatal("a stale code is offered the approval")
	}
	if r := ann.post(page, page+"/approve", nil); r.status != http.StatusSeeOther || !strings.HasPrefix(r.header.Get("Location"), "/second-factor?next=") {
		t.Fatalf("an approval with a stale code: %d", r.status)
	}
	if err := s.Exec.Run(context.Background(), sessionOf(ann), auditreq.Move{UID: uid, To: policy.AuditApproved}); !errors.Is(err, write.ErrStaleCode) {
		t.Fatalf("the approval with a stale code: %v", err)
	}
	if _, state := s.newestRequest(); state != policy.AuditOpen || len(s.releases()) != 0 {
		t.Fatalf("released without an approval: %s", state)
	}
	ann.giveCode("ann@example.org")
	if r := ann.post(page, page+"/approve", nil); r.status != http.StatusSeeOther {
		t.Fatalf("approve: %d %s", r.status, r.body)
	}
	cut := s.Count(t, `SELECT max(seq) FROM audit_log`)
	s.work()
	if _, state := s.newestRequest(); state != policy.AuditReleased || len(s.releases()) != 1 {
		t.Fatalf("approved, not released: %s %v", state, s.releases())
	}
	if got := s.mailed("was approved"); !slices.Equal(got, []string{"ann@example.org", "office@cloverdale.example", "pat@cloverdale.example"}) {
		t.Fatalf("the approval emailed %v", got)
	}

	// Sealed on disk, in its own folder, which no backup holds.
	raw, _ := os.ReadFile(filepath.Join(s.Dir, "audit-releases", s.releases()[0]))
	if strings.Contains(string(raw), "report") || strings.Contains(string(raw), "audit.asked") {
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
	if p := pat.get("/notices"); !strings.Contains(p.body, "The audit log entries you asked for are ready.") {
		t.Fatal("the asker is not told it's ready")
	}

	// The asker alone downloads it, by POST, once, with a code just given.
	if p := ann.get(page); strings.Contains(p.body, `/download"`) {
		t.Fatal("another admin is offered the download")
	}
	if r := ann.post(page, page+"/download", nil); r.status != http.StatusConflict {
		t.Fatalf("another admin downloads: %d", r.status)
	}
	if r := pat.get(page + "/download"); r.status != http.StatusNotFound || len(s.releases()) != 1 {
		t.Fatalf("a GET downloads: %d", r.status)
	}
	s.Clock.Advance(policy.FreshCodeFor)
	if err := s.Exec.Run(context.Background(), sessionOf(pat), &auditreq.Download{Store: auditreq.NewStore(s.Dir, s.Keys), UID: uid}); !errors.Is(err, write.ErrStaleCode) {
		t.Fatalf("the download with a stale code: %v", err)
	}
	pat.giveCode("pat@cloverdale.example")
	if p := pat.get(page); !strings.Contains(p.body, `action="/admin/audit/`+uid+`/download"`) {
		t.Fatal("the asker is not offered the download")
	}
	head, rows, bad := parseRelease(t, pat.post(page, page+"/download", nil))
	mine := s.uidOf("mia@example.org")
	want := s.seqsWhere(`seq <= ? AND (actor = ? OR subjects LIKE '%"' || ? || '"%')`, cut, mine, mine)
	if len(want) < 2 || !slices.Equal(seqs(rows), want) || len(bad) != 0 {
		t.Fatalf("rows %v, want %v", seqs(rows), want)
	}
	for _, l := range rows {
		if l.Actor != mine && !strings.Contains(l.Subjects, `"`+mine+`"`) {
			t.Errorf("row %d is not about Mia", l.Seq)
		}
	}
	if !head.Report.Chain.Intact || head.Report.Chain.Checked < int64(cut) || head.Report.Chain.Checkpoint.Seq != head.Report.Chain.Checked ||
		head.Report.Person != mine || head.Report.Request != uid || head.Report.Purpose != policy.AuditSafeguarding {
		t.Fatalf("the report: %+v", head.Report)
	}
	if len(s.releases()) != 0 {
		t.Fatalf("still on disk after its download: %v", s.releases())
	}
	if r := pat.post(page, page+"/download", nil); r.status != http.StatusConflict || !strings.Contains(r.body, "moved on") {
		t.Fatalf("a second download: %d", r.status)
	}
	s.work()
	if got := s.mailed("The audit log was downloaded"); !slices.Equal(got, []string{"ann@example.org", "office@cloverdale.example", "pat@cloverdale.example"}) {
		t.Fatalf("the download emailed %v", got)
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action IN ('audit.approved', 'audit.released', 'audit.downloaded') AND subjects LIKE '%' || ? || '%'`, uid); n != 3 {
		t.Fatalf("%d audit rows for its steps", n)
	}
	if p := ann.get("/notices"); !strings.Contains(p.body, "Pat Admin downloaded the entries about Mia Member") {
		t.Fatal("the bell does not tell of the download")
	}

	// One a day for each admin; the notice stays 30 days from the ask.
	if p := pat.get(auditPage); !strings.Contains(p.body, "You asked in the last day") {
		t.Fatal("the daily limit is not shown")
	}
	if r := pat.post(auditPage, auditPage, url.Values{"purpose": {"legal"}, "scope": {"all"}}); r.status != http.StatusConflict {
		t.Fatalf("a second ask in a day: %d", r.status)
	}
	asked := time.Unix(int64(s.Count(t, `SELECT created_at FROM audit_requests WHERE uid = ?`, uid)), 0)
	s.Clock.Set(asked.Add(policy.AuditBanner - time.Minute))
	ann = s.sessionFor("ann@example.org")
	ann.giveCode("ann@example.org")
	if p := ann.get("/admin/requests"); !banner.MatchString(p.body) {
		t.Fatal("the notice is gone before 30 days")
	}
	s.Clock.Set(asked.Add(policy.AuditBanner))
	if p := ann.get("/admin/requests"); strings.Contains(p.body, "asked for the audit log") {
		t.Fatal("the notice stays past 30 days")
	}
	if p := ann.get(auditPage); !strings.Contains(p.body, `name="purpose"`) {
		t.Fatal("asking again is not offered")
	}
}

// Another admin refuses; the asker withdraws; a request nobody decides
// lapses after 7 days. Each is in the log and emails every admin and the
// office.
func TestRefusedWithdrawnAndLapsed(t *testing.T) {
	s, pat, ann := twoAdmins(t)
	all := []string{"ann@example.org", "office@cloverdale.example", "pat@cloverdale.example"}
	pat.post(auditPage, auditPage, url.Values{"purpose": {policy.AuditLegal}, "scope": {policy.AuditAll}})
	uid, _ := s.newestRequest()
	page := auditPage + "/" + uid
	if r := ann.post(page, page+"/refuse", nil); r.status != http.StatusSeeOther {
		t.Fatalf("refuse: %d", r.status)
	}
	s.work()
	if _, state := s.newestRequest(); state != policy.AuditRefused || len(s.releases()) != 0 || !slices.Equal(s.mailed("was refused"), all) {
		t.Fatalf("refused: %s %v %v", state, s.releases(), s.mailed("was refused"))
	}
	if p := pat.get(page); !strings.Contains(p.body, "Ann Admin refused Pat Admin&#39;s request") || strings.Contains(p.body, "Withdraw") {
		t.Fatal("the page does not say it was refused")
	}

	s.Clock.Advance(policy.AuditAskEvery)
	pat, ann = s.sessionFor("pat@cloverdale.example"), s.sessionFor("ann@example.org")
	pat.giveCode("pat@cloverdale.example")
	ann.giveCode("ann@example.org")
	pat.post(auditPage, auditPage, url.Values{"purpose": {policy.AuditSecurity}, "scope": {policy.AuditAll}})
	uid, _ = s.newestRequest()
	page = auditPage + "/" + uid
	s.Clock.Advance(policy.FreshCodeFor) // withdrawing needs no code given just now
	if r := ann.post(page, page+"/withdraw", nil); r.status != http.StatusConflict {
		t.Fatalf("another admin withdraws it: %d", r.status)
	}
	if r := pat.post(page, page+"/withdraw", nil); r.status != http.StatusSeeOther {
		t.Fatalf("withdraw: %d", r.status)
	}
	s.work()
	if _, state := s.newestRequest(); state != policy.AuditWithdrawn || !slices.Equal(s.mailed("was withdrawn"), all) {
		t.Fatalf("withdrawn: %s %v", state, s.mailed("was withdrawn"))
	}

	// Ann asks about Pat, and nobody decides it, so it lapses.
	ann.giveCode("ann@example.org")
	ann.post(auditPage, auditPage, url.Values{"purpose": {policy.AuditSafeguarding}, "scope": {policy.AuditPerson}, "person": {s.uidOf("pat@cloverdale.example")}})
	uid, _ = s.newestRequest()
	if p := ann.get(auditPage + "/" + uid); !strings.Contains(p.body, "it lapses on") {
		t.Fatal("the page does not say when it lapses")
	}
	asked := time.Unix(int64(s.Count(t, `SELECT created_at FROM audit_requests WHERE uid = ?`, uid)), 0)
	s.Clock.Set(asked.Add(policy.AuditLapse - time.Minute))
	s.work()
	if _, state := s.newestRequest(); state != policy.AuditOpen {
		t.Fatalf("lapsed early: %s", state)
	}
	s.Clock.Set(asked.Add(policy.AuditLapse))
	s.work()
	if _, state := s.newestRequest(); state != policy.AuditLapsed || !slices.Equal(s.mailed("lapsed"), all) || len(s.releases()) != 0 {
		t.Fatalf("lapsed: %s %v", state, s.mailed("lapsed"))
	}
	for _, action := range []string{"audit.refused", "audit.withdrawn", "audit.lapsed"} {
		if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action = ?`, action); n != 1 {
			t.Errorf("%d %s rows", n, action)
		}
	}
}

// R16, R17: with one admin, every leader of an approved, active group but
// the asker is emailed too, and the log is released only once those emails
// have gone; with no such leader it is refused, office email or not.
func TestALoneAdminsRequest(t *testing.T) {
	s := newSite(t)
	pat := s.finishSetup()
	s.office("office@cloverdale.example")
	s.approvedGroup(pat, pat, "Pat's Group")
	form := url.Values{"purpose": {policy.AuditSecurity}, "scope": {policy.AuditAll}}
	if p := pat.get(auditPage); !strings.Contains(p.body, "First, the church needs someone else to tell") {
		t.Fatalf("a lone admin who leads every group: %s", between(p.body, "<main", "</main>"))
	}
	s.work()
	before := len(s.outbox.All())
	if r := pat.post(auditPage, auditPage, form); r.status != http.StatusConflict || s.Count(t, `SELECT count(*) FROM audit_requests`) != 0 {
		t.Fatalf("asked with nobody else to tell: %d", r.status)
	}
	s.work()
	if len(s.outbox.All()) != before {
		t.Fatal("a refused request emailed someone")
	}

	lee := s.member("Lee Leader", "lee@example.org")
	s.approvedGroup(pat, lee, "Supper Club")
	pending := s.member("Pam Pending", "pam@example.org")
	s.start(pending, "Not Yet", "church")
	s.member("Mia Member", "mia@example.org")
	s.work()
	if r := pat.post(auditPage, auditPage, form); r.status != http.StatusSeeOther {
		t.Fatalf("ask: %d %s", r.status, r.body)
	}
	uid, _ := s.newestRequest()
	page := auditPage + "/" + uid
	// Lee's email is the last queued; it waits an hour, as a retry would.
	s.Writer.Exec(`UPDATE jobs SET run_at = run_at + 3600 WHERE id = (SELECT max(id) FROM jobs WHERE kind = 'mail.audit')`)
	s.work()
	if _, state := s.newestRequest(); state != policy.AuditOpen || len(s.releases()) != 0 || len(s.mailed("Someone asked")) != 2 {
		t.Fatalf("released before Lee was emailed: %s %v", state, s.mailed("Someone asked"))
	}
	if p := pat.get(page); !strings.Contains(p.body, "so every group leader is being emailed") || strings.Contains(p.body, `/approve"`) || !strings.Contains(p.body, `data-live="/live/audit/`+uid+`"`) || !strings.Contains(p.body, `hx-trigger="live"`) {
		t.Fatalf("while its emails go: %s", between(p.body, "<main", "</main>"))
	}
	s.Clock.Advance(time.Hour)
	s.work()
	s.Clock.Advance(time.Minute) // the job looks again each minute
	s.work()
	if got := s.mailed("Someone asked"); !slices.Equal(got, []string{"lee@example.org", "office@cloverdale.example", "pat@cloverdale.example"}) {
		t.Fatalf("emailed %v", got)
	}
	m, _ := s.outbox.LatestTo("lee@example.org")
	if !strings.Contains(m.Text, "No other administrator has been one for 30 days or more to approve it, so every leader of an active group is told too") || strings.Contains(m.Text, "/admin/") {
		t.Fatalf("Lee's email: %s", m.Text)
	}
	if _, state := s.newestRequest(); state != policy.AuditReleased || len(s.releases()) != 1 {
		t.Fatalf("not released once the emails went: %s", state)
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'audit.released' AND details LIKE '%"intact":"true"%'`); n != 1 {
		t.Fatalf("the release's row: %s", s.dump("audit_log"))
	}
	cut := s.Count(t, `SELECT max(seq) FROM audit_log WHERE action <> 'audit.released'`)
	pat.giveCode("pat@cloverdale.example")
	head, rows, bad := parseRelease(t, pat.post(page, page+"/download", nil))
	if !slices.Equal(seqs(rows), s.seqsWhere(`seq <= ?`, cut)) || len(bad) != 0 || !head.Report.Chain.Intact || head.Report.Scope != policy.AuditAll {
		t.Fatalf("everything: %v, %+v", seqs(rows), head.Report)
	}
}

// The chain report says broken when a row was changed behind the log's
// back; a range of dates holds just those days' rows; a release nobody
// downloads is deleted at 24 hours.
func TestReleaseReportsATamperedChainAndExpires(t *testing.T) {
	s, _, _ := twoAdmins(t)
	first := s.Count(t, `SELECT max(at) FROM audit_log`)
	s.Clock.Advance(48 * time.Hour)
	s.work()
	pat, ann := s.sessionFor("pat@cloverdale.example"), s.sessionFor("ann@example.org")
	pat.giveCode("pat@cloverdale.example")
	ann.giveCode("ann@example.org")
	day := time.Unix(int64(first), 0).In(boise).Format("2006-01-02")
	if r := pat.post(auditPage, auditPage, url.Values{"purpose": {policy.AuditLegal}, "scope": {policy.AuditDates}, "from": {"2026-13-01"}, "to": {day}}); r.status != http.StatusUnprocessableEntity ||
		!strings.Contains(r.body, "Enter the first day.") {
		t.Fatalf("a day that isn't one: %d", r.status)
	}
	pat.post(auditPage, auditPage, url.Values{"purpose": {policy.AuditLegal}, "scope": {policy.AuditDates}, "from": {day}, "to": {day}})
	uid, _ := s.newestRequest()
	page := auditPage + "/" + uid
	if _, err := s.Writer.Exec(`DROP TRIGGER audit_log_no_update`); err != nil {
		t.Fatal(err)
	}
	s.Writer.Exec(`UPDATE audit_log SET details = '{"changed":"yes"}' WHERE seq = 3`)
	ann.post(page, page+"/approve", nil)
	s.work()
	start, _ := time.ParseInLocation("2006-01-02", day, boise)
	want := s.seqsWhere(`at >= ? AND at < ?`, start.Unix(), start.AddDate(0, 0, 1).Unix())
	files := s.releases()
	head, rows, bad := parseRelease(t, pat.post(page, page+"/download", nil))
	if c := head.Report.Chain; c.Intact || c.BrokenAt != 3 || !strings.Contains(c.Problem, "changed") || !slices.Equal(bad, []int64{3}) {
		t.Fatalf("a changed row is not reported: %+v", c)
	}
	if !slices.Equal(seqs(rows), want) || len(want) == 0 {
		t.Fatalf("rows %v, want %v", seqs(rows), want)
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'audit.released' AND details LIKE '%"intact":"false"%'`); n != 1 || len(files) != 1 {
		t.Fatal("the release's row does not say the chain was broken")
	}

	// The next one waits its 24 hours, then is deleted, and expires.
	s.Clock.Advance(policy.AuditAskEvery)
	ann = s.sessionFor("ann@example.org")
	ann.giveCode("ann@example.org")
	ann.post(auditPage, auditPage, url.Values{"purpose": {policy.AuditLegal}, "scope": {policy.AuditAll}})
	uid, _ = s.newestRequest()
	pat = s.sessionFor("pat@cloverdale.example")
	pat.giveCode("pat@cloverdale.example")
	pat.post(auditPage+"/"+uid, auditPage+"/"+uid+"/approve", nil)
	s.work()
	if len(s.releases()) != 1 {
		t.Fatalf("not released: %v", s.releases())
	}
	os.WriteFile(filepath.Join(s.Dir, "audit-releases", "stray"), []byte("x"), 0o600)
	s.Clock.Advance(policy.AuditKept)
	s.work()
	if _, state := s.newestRequest(); state != policy.AuditExpired || len(s.releases()) != 0 {
		t.Fatalf("past its day: %s %v", state, s.releases())
	}
	ann = s.sessionFor("ann@example.org")
	ann.giveCode("ann@example.org")
	if r := ann.post(auditPage+"/"+uid, auditPage+"/"+uid+"/download", nil); r.status != http.StatusConflict {
		t.Fatalf("downloaded past its day: %d", r.status)
	}
	if p := ann.get(auditPage + "/" + uid); !strings.Contains(p.body, "wasn&#39;t downloaded within 24 hours") {
		t.Fatal("the page does not say it expired")
	}
}

// docs/HAZARDS.md section 9: no GET of the request's routes changes
// anything, whoever opens it.
func TestAuditGETsChangeNothing(t *testing.T) {
	s, pat, ann := twoAdmins(t)
	pat.post(auditPage, auditPage, url.Values{"purpose": {policy.AuditLegal}, "scope": {policy.AuditAll}})
	uid, _ := s.newestRequest()
	src, err := os.ReadFile("routes.go")
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, m := range regexp.MustCompile(`"(?:GET|POST) "\+auditPath(\+"[^"]*")?`).FindAllStringSubmatch(string(src), -1) {
		paths = append(paths, auditPage+strings.ReplaceAll(strings.Trim(m[1], `+"`), "{uid}", uid))
	}
	if len(paths) != 7 {
		t.Fatalf("found %d routes: %v", len(paths), paths)
	}
	state := func() string {
		return s.dump("audit_requests") + strconv.Itoa(s.Count(t, `SELECT count(*) FROM audit_log`)) + strconv.Itoa(s.Count(t, `SELECT count(*) FROM jobs`))
	}
	s.work()
	before := state()
	for _, b := range []*browser{pat, ann, s.sessionFor("mia@example.org")} {
		for _, p := range paths {
			b.get(p)
		}
	}
	if after := state(); after != before {
		t.Fatalf("a GET changed something:\n%s\n%s", before, after)
	}
}

func (s *site) bounce(email string) {
	s.t.Helper()
	if _, err := s.Writer.Exec(`INSERT INTO mail_stops (person_id, kind, stream, address, since) SELECT id, 'bounce', 'transactional', email, 0 FROM people WHERE email = ?`, email); err != nil {
		s.t.Fatal(err)
	}
}

// R17: a leader the site may not email is nobody to tell, and an email
// telling of a lone admin's request that cannot go holds it: nothing is
// released, the page says so, and it lapses after 7 days.
func TestALoneAdminsRequestIsHeldByAnEmailThatCannotGo(t *testing.T) {
	s := newSite(t)
	pat := s.finishSetup()
	s.office("office@cloverdale.example")
	s.approvedGroup(pat, s.member("Lee Leader", "lee@example.org"), "Supper Club")
	s.bounce("lee@example.org")
	form := url.Values{"purpose": {policy.AuditSecurity}, "scope": {policy.AuditAll}}
	s.work()
	before := len(s.outbox.All())
	if r := pat.post(auditPage, auditPage, form); r.status != http.StatusConflict || s.Count(t, `SELECT count(*) FROM audit_requests`) != 0 {
		t.Fatalf("asked with only a bouncing leader to tell: %d", r.status)
	}
	s.work()
	if len(s.outbox.All()) != before {
		t.Fatal("a refused request emailed someone")
	}

	s.Writer.Exec(`DELETE FROM mail_stops`)
	if r := pat.post(auditPage, auditPage, form); r.status != http.StatusSeeOther {
		t.Fatalf("ask: %d", r.status)
	}
	uid, _ := s.newestRequest()
	s.bounce("lee@example.org") // after the ask, before its email goes
	s.work()
	if _, state := s.newestRequest(); state != policy.AuditOpen || len(s.releases()) != 0 ||
		s.Count(t, `SELECT count(*) FROM jobs WHERE kind = 'mail.audit' AND state = 'failed'`) != 1 {
		t.Fatalf("released on an email that did not go: %s %v", state, s.releases())
	}
	if p := pat.get(auditPage + "/" + uid); !strings.Contains(p.body, "could not be sent, so nothing will be released") || strings.Contains(p.body, `hx-trigger="every 3s"`) {
		t.Fatalf("a held request: %s", between(p.body, "<main", "</main>"))
	}
	asked := time.Unix(int64(s.Count(t, `SELECT created_at FROM audit_requests WHERE uid = ?`, uid)), 0)
	s.Clock.Set(asked.Add(policy.AuditLapse))
	s.work()
	if _, state := s.newestRequest(); state != policy.AuditLapsed || len(s.releases()) != 0 ||
		!slices.Equal(s.mailed("lapsed"), []string{"office@cloverdale.example", "pat@cloverdale.example"}) {
		t.Fatalf("held, then: %s %v", state, s.mailed("lapsed"))
	}
}

// The hourly cleanup moves on a request whose own job was lost; and the
// request's emails go outside the always-sent daily cap.
func TestHourlyAdvancesAndTheCapDoesNotHold(t *testing.T) {
	s, pat, ann := twoAdmins(t)
	s.Writer.Exec(`INSERT INTO notices (person_id, kind, created_at) SELECT id, 'answer.promoted', ? FROM people, (SELECT 1 UNION SELECT 2 UNION SELECT 3 UNION SELECT 4 UNION SELECT 5)
		WHERE email = 'ann@example.org'`, s.Clock.Now().Unix())
	s.Writer.Exec(`INSERT INTO jobs (kind, ref, run_at, created_at, state) SELECT 'mail.notice', n.id, 0, ?, 'done' FROM notices n JOIN people p ON p.id = n.person_id
		WHERE p.email = 'ann@example.org' AND n.kind = 'answer.promoted'`, s.Clock.Now().Unix())
	pat.post(auditPage, auditPage, url.Values{"purpose": {policy.AuditLegal}, "scope": {policy.AuditAll}})
	uid, _ := s.newestRequest()
	ann.post(auditPage+"/"+uid, auditPage+"/"+uid+"/approve", nil)
	s.Writer.Exec(`UPDATE jobs SET state = 'cancelled' WHERE kind = 'audit.advance' AND state = 'pending'`)
	s.work()
	if _, state := s.newestRequest(); state != policy.AuditApproved {
		t.Fatalf("moved on without its job: %s", state)
	}
	if got := s.mailed("Someone asked"); !slices.Contains(got, "ann@example.org") {
		t.Fatalf("an admin past the day's cap was not told: %v", got)
	}
	s.Writer.Exec(`INSERT INTO jobs (kind, ref, run_at, created_at) VALUES ('guests.cleanup', 0, 0, 0)`)
	s.work()
	if _, state := s.newestRequest(); state != policy.AuditReleased || len(s.releases()) != 1 {
		t.Fatalf("the hourly cleanup did not release it: %s", state)
	}
}

// R99: an admin made yesterday neither approves a request nor counts as
// another admin, so it follows the one-admin rules: the leaders are told,
// and it is released once they have been; one who leads a group too gets
// one email. An admin of 31 days approves as usual, and the leaders are
// not told.
func TestANewAdminDoesNotCount(t *testing.T) {
	s := newSite(t)
	pat := s.finishSetup()
	s.office("office@cloverdale.example")
	s.approvedGroup(pat, s.member("Lee Leader", "lee@example.org"), "Supper Club")
	pup := s.admin(pat, "Pup Puppet", "pup@example.org")
	pup.setUpSecondFactor("pup@example.org")
	s.approvedGroup(pat, pup, "Pup's Group") // an admin and a leader: emailed once, as an admin
	s.adminFor("pat@cloverdale.example", 365*24*time.Hour)
	s.adminFor("pup@example.org", 24*time.Hour)
	s.work()
	form := url.Values{"purpose": {policy.AuditLegal}, "scope": {policy.AuditAll}}
	if r := pat.post(auditPage, auditPage, form); r.status != http.StatusSeeOther {
		t.Fatalf("ask: %d %s", r.status, r.body)
	}
	uid, _ := s.newestRequest()
	page := auditPage + "/" + uid
	if p := pup.get(page); strings.Contains(p.body, `/approve"`) || !strings.Contains(p.body, "No other administrator has been one for 30 days or more to approve it, so every group leader is being emailed") {
		t.Fatalf("a new admin's view: %s", between(p.body, "<main", "</main>"))
	}
	if r := pup.post(page, page+"/approve", nil); r.status != http.StatusConflict {
		t.Fatalf("an admin made yesterday approves: %d", r.status)
	}
	if err := s.Exec.Run(context.Background(), sessionOf(pup), auditreq.Move{UID: uid, To: policy.AuditApproved}); !errors.Is(err, write.ErrNotAllowed) {
		t.Fatalf("the approval by an admin made yesterday: %v", err)
	}
	s.work()
	if got := s.mailed("Someone asked"); !slices.Equal(got, []string{"lee@example.org", "office@cloverdale.example", "pat@cloverdale.example", "pup@example.org"}) {
		t.Fatalf("emailed %v", got)
	}
	if m, _ := s.outbox.LatestTo("lee@example.org"); !strings.Contains(m.Text, "No other administrator has been one for 30 days or more to approve it, so every leader of an active group is told too") {
		t.Fatalf("Lee is not told why: %s", m.Text)
	}
	if _, state := s.newestRequest(); state != policy.AuditReleased || len(s.releases()) != 1 {
		t.Fatalf("not released once the leaders were told: %s", state)
	}

	// A month on, Pup has been an admin 31 days and approves as usual.
	s.Clock.Advance(30 * 24 * time.Hour)
	s.work()
	pat, pup = s.sessionFor("pat@cloverdale.example"), s.sessionFor("pup@example.org")
	pat.giveCode("pat@cloverdale.example")
	pup.giveCode("pup@example.org")
	pat.post(auditPage, auditPage, form)
	uid, _ = s.newestRequest()
	page = auditPage + "/" + uid
	if p := pup.get(page); !strings.Contains(p.body, `action="/admin/audit/`+uid+`/approve"`) {
		t.Fatalf("an admin of 31 days is not offered the approval: %s", between(p.body, "<main", "</main>"))
	}
	if r := pup.post(page, page+"/approve", nil); r.status != http.StatusSeeOther {
		t.Fatalf("approve: %d", r.status)
	}
	s.work()
	if _, state := s.newestRequest(); state != policy.AuditReleased || len(s.mailed("Someone asked")) != 7 || s.mailsTo("lee@example.org", "Someone asked") != 1 {
		t.Fatalf("approved: %s, %v", state, s.mailed("Someone asked"))
	}
}

// A request is released only once every email telling of it has gone, on
// the two-admin path too: the asking's or the approval's, one still trying
// waits, and one that failed holds it until it lapses.
func TestTwoAdminsReleaseWaitsForEveryEmail(t *testing.T) {
	newest := `(SELECT max(id) FROM jobs WHERE kind = 'mail.audit' AND state = 'pending')`
	for _, c := range []struct {
		name     string
		approval bool   // the approval's email, not the asking's
		change   string // what happens to it
	}{
		{"an asking email still trying", false, `UPDATE jobs SET run_at = run_at + 3600 WHERE id = ` + newest},
		{"an asking email that failed", false, `UPDATE jobs SET state = 'failed' WHERE id = ` + newest},
		{"an approval email still trying", true, `UPDATE jobs SET run_at = run_at + 3600 WHERE id = ` + newest},
		{"an approval email that failed", true, `UPDATE jobs SET state = 'failed' WHERE id = ` + newest},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, pat, ann := twoAdmins(t)
			pat.post(auditPage, auditPage, url.Values{"purpose": {policy.AuditLegal}, "scope": {policy.AuditAll}})
			uid, _ := s.newestRequest()
			page := auditPage + "/" + uid
			if !c.approval {
				s.Writer.Exec(c.change)
			} else {
				s.work()
			}
			if r := ann.post(page, page+"/approve", nil); r.status != http.StatusSeeOther {
				t.Fatalf("approve: %d", r.status)
			}
			if c.approval {
				s.Writer.Exec(c.change)
			}
			s.work()
			if _, state := s.newestRequest(); state != policy.AuditApproved || len(s.releases()) != 0 {
				t.Fatalf("released before every email went: %s %v", state, s.releases())
			}
			if strings.Contains(c.change, "failed") {
				if p := pat.get(page); !strings.Contains(p.body, "could not be sent, so nothing will be released") {
					t.Fatalf("a held request: %s", between(p.body, "<main", "</main>"))
				}
				decided := time.Unix(int64(s.Count(t, `SELECT decided_at FROM audit_requests WHERE uid = ?`, uid)), 0)
				s.Clock.Set(decided.Add(policy.AuditLapse))
				s.work()
				if _, state := s.newestRequest(); state != policy.AuditLapsed || len(s.releases()) != 0 {
					t.Fatalf("held, then: %s", state)
				}
				return
			}
			s.Clock.Advance(time.Hour)
			s.work()
			s.Clock.Advance(time.Minute)
			s.work()
			if _, state := s.newestRequest(); state != policy.AuditReleased || len(s.releases()) != 1 {
				t.Fatalf("not released once its emails went: %s", state)
			}
		})
	}
}

// A restore cancels the emails waiting in the backup, so a request open
// in it is stopped, never released, and every admin and the office are
// told afresh. A cancelled email counts as one that did not go.
func TestARestoreStopsARequest(t *testing.T) {
	s := newSite(t)
	pat := s.finishSetup()
	s.office("office@cloverdale.example")
	s.approvedGroup(pat, s.member("Lee Leader", "lee@example.org"), "Supper Club")
	s.work()
	form := url.Values{"purpose": {policy.AuditSecurity}, "scope": {policy.AuditAll}}
	pat.post(auditPage, auditPage, form)
	m, err := backup.Take(context.Background(), s.Exec, s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := backup.Restore(context.Background(), s.Exec, s.Dir, m.Name); err != nil {
		t.Fatal(err)
	}
	uid, state := s.newestRequest()
	if state != policy.AuditStopped || s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'audit.stopped' AND subjects LIKE '%' || ? || '%'`, uid) != 1 {
		t.Fatalf("after a restore: %s", state)
	}
	s.work()
	s.Clock.Advance(time.Hour)
	s.work()
	if _, state := s.newestRequest(); state != policy.AuditStopped || len(s.releases()) != 0 ||
		!slices.Equal(s.mailed("was stopped"), []string{"office@cloverdale.example", "pat@cloverdale.example"}) {
		t.Fatalf("stopped, then: %s %v", state, s.mailed("was stopped"))
	}
	pat = s.sessionFor("pat@cloverdale.example")
	pat.giveCode("pat@cloverdale.example")
	if p := pat.get(auditPage + "/" + uid); !strings.Contains(p.body, "The site was restored from a backup, so Pat Admin&#39;s request") {
		t.Fatal("the page does not say it was stopped")
	}

	s.Clock.Advance(policy.AuditAskEvery)
	pat = s.sessionFor("pat@cloverdale.example")
	pat.giveCode("pat@cloverdale.example")
	pat.post(auditPage, auditPage, form)
	s.Writer.Exec(`UPDATE jobs SET state = 'cancelled' WHERE id = (SELECT max(id) FROM jobs WHERE kind = 'mail.audit' AND state = 'pending')`)
	s.work()
	if _, state := s.newestRequest(); state != policy.AuditOpen || len(s.releases()) != 0 {
		t.Fatalf("released past a cancelled email: %s", state)
	}
}

// A release sealed under a key since replaced is not deleted by trying to
// download it: it is ended, deleted, and the page says to ask again.
func TestAnUnopenableReleaseExpires(t *testing.T) {
	s, pat, ann := twoAdmins(t)
	pat.post(auditPage, auditPage, url.Values{"purpose": {policy.AuditLegal}, "scope": {policy.AuditAll}})
	uid, _ := s.newestRequest()
	page := auditPage + "/" + uid
	ann.post(page, page+"/approve", nil)
	s.work()
	files := s.releases()
	if len(files) != 1 {
		t.Fatalf("not released: %v", files)
	}
	os.WriteFile(filepath.Join(s.Dir, "audit-releases", files[0]), []byte("sealed under another key"), 0o600)
	r := pat.post(page, page+"/download", nil)
	if r.status != http.StatusConflict || !strings.Contains(r.body, "could not be opened") {
		t.Fatalf("an unopenable release: %d", r.status)
	}
	if _, state := s.newestRequest(); state != policy.AuditExpired || len(s.releases()) != 0 ||
		s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'audit.expired' AND details LIKE '%"why":"unopened"%'`) != 1 {
		t.Fatalf("after: %s %v", state, s.releases())
	}
}

// An asker removed as an admin while their request is open has it
// withdrawn, in the same write, and every admin, the office and they are
// told.
func TestRemovingTheAskerWithdrawsTheirRequest(t *testing.T) {
	s, pat, ann := twoAdmins(t)
	pat.post(auditPage, auditPage, url.Values{"purpose": {policy.AuditLegal}, "scope": {policy.AuditAll}})
	uid, _ := s.newestRequest()
	p := personUID(s, "pat@cloverdale.example")
	if r := ann.post("/admin/people/"+p, "/admin/people/"+p+"/admin/remove", nil); r.status != http.StatusSeeOther {
		t.Fatalf("remove: %d", r.status)
	}
	if _, state := s.newestRequest(); state != policy.AuditWithdrawn ||
		s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'admin.remove' AND subjects LIKE '%' || ? || '%' AND details LIKE '%"audit_request":"withdrawn"%'`, uid) != 1 {
		t.Fatalf("after removing the asker: %s %s", state, s.dump("audit_log"))
	}
	s.work()
	if got := s.mailed("was withdrawn"); !slices.Equal(got, []string{"ann@example.org", "office@cloverdale.example", "pat@cloverdale.example"}) {
		t.Fatalf("emailed %v", got)
	}
	if pg := ann.get(auditPage + "/" + uid); !strings.Contains(pg.body, "Pat Admin is no longer an administrator, so their request") {
		t.Fatal("the page does not say why it was withdrawn")
	}
}

// A request's dates are on the church's clock as it was when it was
// asked, which the request keeps.
func TestARequestKeepsItsZone(t *testing.T) {
	s, pat, _ := twoAdmins(t)
	pat.post(auditPage, auditPage, url.Values{"purpose": {policy.AuditLegal}, "scope": {policy.AuditDates}, "from": {"2026-11-01"}, "to": {"2026-11-03"}})
	uid, _ := s.newestRequest()
	words := regexp.MustCompile(`the entries from [^.]*`)
	before := words.FindString(pat.get(auditPage + "/" + uid).body)
	s.Writer.Exec(`UPDATE settings SET value = 'Asia/Tokyo' WHERE key = 'church.zone'`)
	after := words.FindString(pat.get(auditPage + "/" + uid).body)
	if before != "the entries from Sun, Nov 1, 2026 to Tue, Nov 3, 2026" || after != before ||
		s.Count(t, `SELECT count(*) FROM audit_requests WHERE zone = 'America/Boise'`) != 1 {
		t.Fatalf("before %q, after %q", before, after)
	}
}
