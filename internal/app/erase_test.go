package app_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"fold/internal/accounts"
	"fold/internal/backup"
	"fold/internal/events"
	"fold/internal/groups"
	"fold/internal/settings"
	"fold/internal/write"
)

func (s *site) statusOf(email string) string {
	var status string
	s.Writer.QueryRow(`SELECT status FROM people WHERE email = ?`, email).Scan(&status)
	return status
}

func (s *site) erased(uid string) bool {
	return s.Count(s.t, `SELECT count(*) FROM people WHERE uid = ? AND status = 'erased'`, uid) == 1
}

// R76: a member deletes their own account from the profile, typing their
// name, from a sign-in made just now. Afterwards they are signed out, can
// never sign in again, get no mail and are found by no search.
func TestDeleteYourOwnAccount(t *testing.T) {
	s := newSite(t)
	pat := s.finishSetup()
	sam := s.member("Sam Member", "sam@example.org")
	uid := personUID(s, "sam@example.org")
	if r := sam.get("/profile"); !strings.Contains(r.body, `href="/profile/delete"`) {
		t.Fatal("the profile has no way to delete the account")
	}
	r := sam.get("/profile/delete")
	kept := "for up to " + strconv.Itoa(backup.Keep) + " days, and are never used to bring your account back" // R97
	for _, want := range []string{"What goes", "What stays", "a former member", "sealed record", kept, "copy of its disk", `action="/profile/delete"`} {
		if !strings.Contains(r.body, want) {
			t.Errorf("the delete page lacks %q", want)
		}
	}
	if r := sam.post("/profile/delete", "/profile/delete", url.Values{"name": {"Sam"}}); r.status != http.StatusUnprocessableEntity ||
		!strings.Contains(r.body, "Type your name as it shows on your profile.") || s.statusOf("sam@example.org") != "active" {
		t.Fatalf("a wrong name: %d", r.status)
	}
	// The command asks for the name itself, and the fresh sign-in, not
	// only its page.
	run := func(c write.Command) error {
		return s.Exec.Run(context.Background(), write.Session(accounts.Hash(sam.sessionToken())), c)
	}
	if err := run(accounts.Erase{Name: "Sam", List: accounts.ErasedListIn(s.Dir)}); !errors.Is(err, write.ErrNotAllowed) {
		t.Fatalf("a wrong name, to the command: %v", err)
	}

	// A sign-in older than ten minutes signs in again first, and the link
	// brings them back here.
	s.Clock.Advance(11 * time.Minute)
	r = sam.get("/profile/delete")
	if !strings.Contains(r.body, "sign in again first") || strings.Contains(r.body, `action="/profile/delete"`) {
		t.Fatal("a stale sign-in was offered the form")
	}
	if r := sam.post("/profile/delete", "/profile/delete", url.Values{"name": {"Sam Member"}}); r.status != http.StatusUnprocessableEntity || s.statusOf("sam@example.org") != "active" {
		t.Fatalf("a stale sign-in deleted the account: %d", r.status)
	}
	if err := run(accounts.Erase{Name: "Sam Member", List: accounts.ErasedListIn(s.Dir)}); !errors.Is(err, accounts.ErrStaleSignIn) {
		t.Fatalf("a stale sign-in, to the command: %v", err)
	}
	sam.post("/profile/delete", "/signin", url.Values{"email": {"sam@example.org"}, "next": {"delete"}})
	s.work()
	if r := sam.get("/l/" + s.linkIn("sam@example.org")); r.header.Get("Location") != "/profile/delete" {
		t.Fatalf("the link landed on %q", r.header.Get("Location"))
	}

	r = sam.post("/profile/delete", "/profile/delete", url.Values{"name": {"  sam   MEMBER "}})
	if r.status != http.StatusOK || !strings.Contains(r.body, "Your account is deleted") || !s.erased(uid) {
		t.Fatalf("delete: %d %s", r.status, r.body)
	}
	if r := sam.get("/profile"); r.status != http.StatusSeeOther {
		t.Fatal("still signed in")
	}
	mails := len(s.outbox.All())
	s.browser().post("/signin", "/signin", url.Values{"email": {"sam@example.org"}})
	s.work()
	if len(s.outbox.All()) != mails {
		t.Fatal("an erased address was sent a sign-in link")
	}
	for _, q := range []string{"/admin/people?q=Sam", "/admin/people?q=erased"} {
		if r := pat.get(q); strings.Contains(r.body, uid) {
			t.Errorf("%s finds them", q)
		}
	}
	if r := pat.get("/admin/people/" + uid); r.status != http.StatusNotFound {
		t.Errorf("their admin page: %d", r.status)
	}
	if n := s.Count(t, `SELECT count(*) FROM notices WHERE kind = 'admin.person_erased'`); n != 0 {
		t.Error("a member deleting their own account told the admins") // R96
	}
	if s.mailsTo("sam@example.org", "was deleted") != 0 || s.Count(t, `SELECT count(*) FROM jobs WHERE kind = ?`, accounts.JobErasedMail) != 0 {
		t.Error("deleting your own account sent an email") // R95: the page is enough
	}
}

// DEC-144: an admin deletes a member, having given their code just now.
// Every admin is told, by email whatever their switches; the church's data
// waiting is deleted; the member's announcements stay, from a former
// member (R82).
func TestAnAdminDeletesSomeone(t *testing.T) {
	s := newSite(t)
	admin, mel, _, group := studyGroup(t, s)
	ivy := "ivy@example.org"
	s.member("Ivy Admin", ivy)
	s.Writer.Exec(`UPDATE people SET is_admin = 1 WHERE email = ?`, ivy)
	s.Writer.Exec(`INSERT INTO mail_off (person_id, kind) SELECT id, 'admin' FROM people WHERE email = ?`, ivy)
	ann := personUID(s, "ann@example.org")
	ann2 := s.member("Ann Two", "ann2@example.org")
	ann2.post("/groups/"+group, "/groups/"+group+"/join", nil)
	mel.post("/groups/"+group+"/members", "/groups/"+group+"/members/"+personUID(s, "ann2@example.org")+"/leader", nil)
	// Ann, now a co-leader, writes to the group.
	s.Writer.Exec(`UPDATE memberships SET role = 'leader' WHERE person_id = (SELECT id FROM people WHERE uid = ?)`, ann)
	s.Writer.Exec(`INSERT INTO messages (uid, author_id, audience, group_id, subject, body, state, send_at, sent_at, created_at, updated_at)
		SELECT 'annsnote', p.id, 'group', g.id, 'Snacks', 'Bring cookies.', 'sent', 0, 0, 0, 0 FROM people p, groups g WHERE p.uid = ? AND g.uid = ?`, ann, group)
	for _, key := range []string{settings.ReplyTo, settings.OfficeEmail} {
		s.Writer.Exec(`INSERT OR REPLACE INTO settings (key, value, updated_at) VALUES (?, 'Ann@example.org', 0)`, key)
	}
	exports := filepath.Join(s.Dir, "exports")
	os.MkdirAll(exports, 0o700)
	os.WriteFile(filepath.Join(exports, "someone-123.sealed"), []byte("x"), 0o600)

	page := "/admin/people/" + ann
	if r := admin.get(page); !strings.Contains(r.body, `id="erase"`) || !strings.Contains(r.body, "for up to "+strconv.Itoa(backup.Keep)+" days") {
		t.Fatal("no delete dialog")
	}
	s.Clock.Advance(11 * time.Minute)
	if r := admin.get(page); strings.Contains(r.body, `id="erase"`) || !strings.Contains(r.body, "/second-factor?next=") {
		t.Fatal("a stale code was offered the dialog")
	}
	r := admin.post(page, page+"/delete", nil)
	if !strings.HasPrefix(r.header.Get("Location"), "/second-factor?next=") || s.erased(ann) {
		t.Fatalf("a stale code: %d %s", r.status, r.header.Get("Location"))
	}
	err := s.Exec.Run(context.Background(), write.Session(accounts.Hash(admin.sessionToken())), accounts.Erase{PersonUID: ann, List: accounts.ErasedListIn(s.Dir)})
	if !errors.Is(err, write.ErrStaleCode) || s.erased(ann) {
		t.Fatalf("a stale code, to the command: %v", err)
	}
	admin.giveCode("pat@cloverdale.example")
	r = admin.post(page, page+"/delete", nil)
	if r.header.Get("Location") != "/admin/people?done=erased" || !s.erased(ann) {
		t.Fatalf("delete: %d %s", r.status, r.body)
	}
	if r := admin.get("/admin/people?done=erased"); !strings.Contains(r.body, "erased from the site, and every administrator") {
		t.Error("no status line")
	}
	if _, err := os.Stat(filepath.Join(exports, "someone-123.sealed")); !errors.Is(err, os.ErrNotExist) {
		t.Error("the church's data waiting was kept")
	}
	if s.Count(t, `SELECT count(*) FROM jobs WHERE kind = ? AND secret IS NOT NULL AND instr(secret, 'ann@') = 0`, accounts.JobErasedMail) != 1 {
		t.Fatal("no last email queued, its address sealed")
	}
	s.work()
	if m, ok := s.outbox.LatestTo("ann@example.org"); !ok || !strings.Contains(m.Text, "Your account at Cloverdale Church of God was deleted by an admin.") {
		t.Errorf("the last email (R95): %+v", m)
	}
	if s.Count(t, `SELECT count(*) FROM jobs WHERE kind = ? AND state = 'done' AND secret IS NULL`, accounts.JobErasedMail) != 1 {
		t.Error("the address stayed in the job after it was sent")
	}
	if s.setting(settings.ReplyTo) != "" || s.setting(settings.OfficeEmail) != "" {
		t.Error("the church's settings kept their address")
	}
	if r := admin.get("/notices"); !strings.Contains(r.body, "Give it a new address under Admin, Settings") {
		t.Error("the admins weren't told the settings need a new address")
	}
	if s.mailsTo(ivy, "A person's account was deleted") != 1 {
		t.Error("Ivy, with admin email off, was not emailed")
	}
	if r := admin.get("/notices"); !strings.Contains(r.body, "You deleted a person") {
		t.Error("Pat's bell")
	}
	if r := admin.get("/announcements/annsnote"); !strings.Contains(r.body, "From a former member") {
		t.Errorf("the announcement's author: %s", r.body)
	}
}

// DEC-36, R76: a sole leader hands their groups on first, and the last
// admin cannot be deleted, each told plainly what to do.
func TestSoleLeaderAndLastAdminAreRefused(t *testing.T) {
	s := newSite(t)
	pat := s.finishSetup()
	mel := s.member("Mel Leader", "mel@example.org")
	group := s.start(mel, "Tuesday Study", "church")
	pat.post("/admin/groups", "/admin/groups/"+group+"/approve", url.Values{})
	if r := mel.get("/profile/delete"); !strings.Contains(r.body, "someone else needs to lead your groups") ||
		!strings.Contains(r.body, "/groups/"+group+"/members") || strings.Contains(r.body, `action="/profile/delete"`) {
		t.Fatal("a sole leader was offered the form")
	}
	if r := mel.post("/profile/delete", "/profile/delete", url.Values{"name": {"Mel Leader"}}); r.status != http.StatusUnprocessableEntity || s.statusOf("mel@example.org") != "active" {
		t.Fatalf("a sole leader deleted themselves: %d", r.status)
	}
	melUID := personUID(s, "mel@example.org")
	if r := pat.get("/admin/people/" + melUID); strings.Contains(r.body, `id="erase"`) || !strings.Contains(r.body, "only leader of a group") {
		t.Fatal("an admin was offered to delete a sole leader")
	}
	if r := pat.post("/admin/people/"+melUID, "/admin/people/"+melUID+"/delete", nil); r.status != http.StatusUnprocessableEntity || s.statusOf("mel@example.org") != "active" {
		t.Fatalf("a sole leader deleted: %d", r.status)
	}
	if r := pat.get("/profile/delete"); !strings.Contains(r.body, "the only administrator, so your account") {
		t.Fatal("the last admin was offered the form")
	}
	if r := pat.post("/profile/delete", "/profile/delete", url.Values{"name": {"Pat Admin"}}); r.status != http.StatusUnprocessableEntity || s.statusOf("pat@cloverdale.example") != "active" {
		t.Fatalf("the last admin deleted: %d", r.status)
	}
}

// An erased person is refused by every command that names them, and the
// sealed log has no row for any of the tries.
func TestEveryCommandRefusesATombstone(t *testing.T) {
	s := newSite(t)
	pat, mel, _, group := studyGroup(t, s)
	ann := personUID(s, "ann@example.org")
	s.Writer.Exec(`INSERT INTO mail_stops (person_id, kind, stream, address, since) SELECT id, 'bounce', 'transactional', email, 0 FROM people WHERE uid = ?`, ann)
	pat.post("/admin/people/"+ann, "/admin/people/"+ann+"/delete", nil)
	if !s.erased(ann) {
		t.Fatal("not erased")
	}
	if s.Count(t, `SELECT count(*) FROM jobs WHERE kind = ?`, accounts.JobErasedMail) != 0 {
		t.Error("a last email was queued to a bouncing address") // R95
	}
	s.Writer.Exec(`INSERT INTO events (uid, title, visibility, zone, starts_local, minutes, repeat, created_at, updated_at)
		VALUES ('churchwide', 'Picnic', 'church', 'America/Boise', '2026-12-05T12:00', 60, 'once', 0, 0)`)
	rows := s.Count(t, `SELECT count(*) FROM audit_log`)
	for _, c := range []struct {
		as  *browser
		cmd write.Command
	}{
		{pat, accounts.MakeAdmin{PersonUID: ann}},
		{pat, accounts.RemoveAdmin{PersonUID: ann}},
		{pat, accounts.Disable{PersonUID: ann}},
		{pat, &accounts.Enable{PersonUID: ann}},
		{pat, accounts.StartEmailChange{PersonUID: ann, Email: "ann.new@example.org"}},
		{pat, accounts.ResetSecondFactor{PersonUID: ann}},
		{pat, accounts.Erase{PersonUID: ann, List: accounts.ErasedListIn(s.Dir)}},
		{pat, groups.Add{GroupUID: group, PersonUID: ann}},
		{pat, groups.SetRole{GroupUID: group, PersonUID: ann, Leader: true}},
		{pat, groups.Remove{GroupUID: group, PersonUID: ann}},
		{pat, events.AddHost{EventUID: "churchwide", PersonUID: ann}},
		{mel, accounts.InviteByName{GroupUID: group, PersonUID: ann}},
		{pat, accounts.Disable{PersonUID: personUID(s, "mel@example.org"), Successors: map[string]string{group: ann}}},
	} {
		err := s.Exec.Run(context.Background(), write.Session(accounts.Hash(c.as.sessionToken())), c.cmd)
		if !errors.Is(err, write.ErrNotAllowed) {
			t.Errorf("%s: %v", c.cmd.Action(), err)
		}
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log`); n != rows {
		t.Errorf("%d audit rows for refused commands", n-rows)
	}
}

// P10: restoring a backup taken before an erasure erases them again before
// it goes live. The erased list is beside the database, outside the
// backups, and the restore leaves it as it was.
func TestRestoreErasesThemAgain(t *testing.T) {
	s := newSite(t)
	pat := s.finishSetup()
	s.member("Sam Member", "sam@example.org")
	uid := personUID(s, "sam@example.org")
	ctx := context.Background()
	m, err := backup.Take(ctx, s.Exec, s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	pat.post("/admin/people/"+uid, "/admin/people/"+uid+"/delete", nil)
	if !s.erased(uid) {
		t.Fatal("not erased")
	}
	list := filepath.Join(s.Dir, "erased.list")
	entries, _ := os.ReadDir(backup.Dir(s.Dir))
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".db") && !strings.HasSuffix(e.Name(), ".json") {
			t.Errorf("the backups folder holds %s", e.Name())
		}
	}
	if _, err := backup.Restore(ctx, s.Exec, s.Dir, m.Name); err != nil {
		t.Fatal(err)
	}
	if !s.erased(uid) || s.Count(t, `SELECT count(*) FROM people WHERE email = 'sam@example.org'`) != 0 {
		t.Fatal("the restore brought them back")
	}
	if b, _ := os.ReadFile(list); !strings.Contains(string(b), uid) {
		t.Fatalf("the list after the restore: %q", b)
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'person.erase_again' AND seq > (SELECT seq FROM audit_log WHERE action = 'backup.restored')`); n != 1 {
		t.Fatalf("%d erase_again rows after the restored row", n)
	}
	if rep, err := s.Exec.Verify(ctx); err != nil || !rep.Intact() {
		t.Fatalf("the chain: %v %+v", err, rep)
	}
}

// An admin deletes their own account with their code given just now, and
// every other admin is told; another admin's page offers no delete until
// they are removed as an admin, which tells them (R77).
func TestAnAdminDeletesTheirOwnAccount(t *testing.T) {
	s := newSite(t)
	pat := s.finishSetup()
	s.member("Mia Member", "mia@example.org")
	mia := personUID(s, "mia@example.org")
	pat.post("/admin/people/"+mia, "/admin/people/"+mia+"/admin/make", nil)
	if r := pat.get("/admin/people/" + mia); strings.Contains(r.body, `id="erase"`) || !strings.Contains(r.body, "Remove them as one first") {
		t.Fatal("an admin was offered to delete another admin")
	}
	if r := pat.post("/admin/people/"+mia, "/admin/people/"+mia+"/delete", nil); r.status != http.StatusUnprocessableEntity || s.erased(mia) {
		t.Fatalf("an admin deleted another: %d", r.status)
	}
	b := s.sessionFor("mia@example.org")
	b.setUpSecondFactor("mia@example.org")
	s.Clock.Advance(11 * time.Minute)
	if r := b.get("/profile/delete"); !strings.Contains(r.body, "enter the code from your authenticator app first") {
		t.Fatal("a stale code was offered the form")
	}
	if r := b.post("/profile/delete", "/profile/delete", url.Values{"name": {"Mia Member"}}); !strings.HasPrefix(r.header.Get("Location"), "/second-factor?next=") || s.erased(mia) {
		t.Fatalf("a stale code: %d %s", r.status, r.header.Get("Location"))
	}
	b.giveCode("mia@example.org")
	if r := b.post("/profile/delete", "/profile/delete", url.Values{"name": {"Mia Member"}}); r.status != http.StatusOK || !s.erased(mia) {
		t.Fatalf("delete: %d", r.status)
	}
	s.work()
	if r := pat.get("/notices"); !strings.Contains(r.body, "An administrator deleted their own account") {
		t.Error("Pat was not told")
	}
}

// No rate limiter holds an address: each counts an inbox by its MAC, so
// the process never keeps the addresses strangers type.
func TestLimitersHoldNoAddress(t *testing.T) {
	s, admin, _, date := publicDate(t, "")
	sam := s.member("Sam Member", "sam@example.org")
	sam.post("/profile", "/profile/email", url.Values{"email": {"sam.new+church@example.org"}})
	uid := personUID(s, "sam@example.org")
	admin.post("/admin/people/"+uid, "/admin/people/"+uid+"/email", url.Values{"email": {"sam.phone@example.org"}})
	visitor := s.browser()
	visitor.post("/signin", "/signin", url.Values{"email": {"pat+x@cloverdale.example"}})
	visitor.post("/request", "/request", requestForm("New Person", "new@example.org"))
	visitor.rsvp(date, "Gail Guest", "gail@example.org")
	keys := s.app.LimiterKeys()
	if len(keys) < 10 {
		t.Fatalf("only %d keys counted: %q", len(keys), keys)
	}
	for _, k := range keys {
		if strings.Contains(k, "@") || strings.Contains(k, "example") {
			t.Errorf("a limiter holds %q", k)
		}
	}
}
