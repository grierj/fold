package app_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"fold/internal/accounts"
	"fold/internal/write"
)

func requestTeen(t *testing.T, s *site, b *browser, email, guardian string) string {
	t.Helper()
	b.post("/request", "/request", url.Values{"name": {"Teen Member"}, "email": {email}, "age": {"teen"}})
	s.work()
	path := "/l/" + s.linkIn(email)
	r := b.post(path, path, url.Values{"birth_date": {"2010-02-22"}, "guardian_email": {guardian}})
	if r.status != http.StatusOK {
		t.Fatalf("request returned %d", r.status)
	}
	return personUID(s, email)
}

func TestGuardianApprovalAndWithdrawal(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	const guardianEmail = "guardian@example.org"
	guardian := s.member("Lee Parent", guardianEmail)
	unrelated := s.member("Other Member", "other@example.org")
	teen := s.browser()
	const addr = "young@example.org"
	uid := requestTeen(t, s, teen, addr, guardianEmail)
	const page = "/teen-accounts"
	submit := func(b *browser, decision, version string) resp {
		return b.post("/signin", page+"/"+uid+"/"+decision, url.Values{"version": {version}})
	}
	version := func() string { return strconv.Itoa(s.Count(t, "SELECT version FROM people WHERE uid=?", uid)) }
	original := version()
	if strings.Contains(guardian.get(page).body, "Teen Member") {
		t.Fatal("guardian saw an unverified relationship")
	}
	admin.post("/admin/requests", "/admin/requests/"+uid+"/approve", nil)
	if got := submit(guardian, "verify", original); got.status != http.StatusNotFound {
		t.Fatalf("guardian verified relationship: %d", got.status)
	}
	if r := submit(admin, "verify", original); r.header.Get("Location") != page+"?done=verify" {
		t.Fatalf("admin verify: %d %v", r.status, r.header)
	}
	s.work()
	if mail, ok := s.outbox.LatestTo(guardianEmail); !ok || !strings.Contains(mail.Text, "Teen Member") {
		t.Fatal("no guardian review email")
	}
	if got := guardian.get(page); !strings.Contains(got.body, "Give guardian consent") || strings.Contains(got.body, addr) {
		t.Fatal("guardian's consent form or privacy incorrect")
	}
	if strings.Contains(unrelated.get(page).body, "Teen Member") {
		t.Fatal("another member saw relationship")
	}
	for _, b := range []*browser{unrelated, admin} {
		if r := submit(b, "grant", version()); r.status != http.StatusNotFound {
			t.Fatal("someone else gave guardian consent")
		}
	}
	if s.Count(t, "SELECT count(*) FROM people WHERE uid=? AND status='pending'", uid) != 1 {
		t.Fatal("one approval unlocked login")
	}
	if r := submit(guardian, "grant", original); r.header.Get("Location") != page+"?done=changed" {
		t.Fatalf("stale grant: %v", r.header)
	}
	submit(guardian, "grant", version())
	s.work()
	token := s.linkIn(addr)
	teen.post("/l/"+token, "/l/"+token, nil)
	if r := teen.get("/profile"); r.status != http.StatusOK {
		t.Fatal("approved teen did not sign in")
	}
	if strings.Contains(admin.get(page).body, "Withdraw consent") || submit(admin, "withdraw", version()).status != http.StatusNotFound {
		t.Fatal("administrator could withdraw consent for the guardian")
	}
	submit(guardian, "withdraw", version())
	if r := teen.get("/profile"); r.header.Get("Location") != "/signin" {
		t.Fatal("withdrawal left a live session")
	}
	if s.Count(t, "SELECT count(*) FROM people WHERE uid=? AND status='pending'", uid) != 1 {
		t.Fatal("withdrawal should block sign-in")
	}
	if strings.Contains(admin.get(page).body, page+"/"+uid+"/decline") || submit(admin, "decline", version()).status != http.StatusNotFound {
		t.Fatal("the first-application decline could delete a previously active member")
	}
	if s.Count(t, "SELECT count(*) FROM audit_log WHERE action IN ('teen.verify','teen.grant','teen.withdraw')") != 3 {
		t.Fatal("missing or duplicate audit rows")
	}
}

func TestTeenBirthdayUsesChurchDate(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	_, err := s.Writer.Exec(`INSERT INTO people(uid,name,email,status,teen_birth_date,created_at,updated_at) VALUES('birthday','Teen','t@example.org','disabled','2008-11-26',1,1)`)
	if err != nil {
		t.Fatal(err)
	}
	sweep := func() {
		if err := s.Exec.Run(context.Background(), write.System(), accounts.Birthdays{}); err != nil {
			t.Fatal(err)
		}
	}
	s.Clock.Advance(8 * time.Hour) // November 26 UTC, still November 25 in Boise
	sweep()
	if s.Count(t, "SELECT count(*) FROM people WHERE uid='birthday' AND teen_birth_date IS NOT NULL") != 1 {
		t.Fatal("aged out before local midnight")
	}
	s.Clock.Advance(8 * time.Hour)
	sweep()
	sweep()
	if s.Count(t, "SELECT count(*) FROM people WHERE uid='birthday' AND teen_birth_date IS NULL AND status='disabled'") != 1 {
		t.Fatal("birthday failed or lifted independent suspension")
	}
}

func TestBirthdayRestoresPriorStanding(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	for _, item := range []struct{ uid, prior, want string }{
		{"new", "", "pending"}, {"returning", "active", "active"}, {"visitor", "guest", "guest"},
	} {
		_, err := s.Writer.Exec(`INSERT INTO people(uid,name,email,status,disabled_from,teen_birth_date,created_at,updated_at) VALUES(?, 'Young adult',?,'pending',nullif(?,''),'2008-11-25',0,0)`, item.uid, item.uid+"@example.org", item.prior)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Exec.Run(context.Background(), write.System(), accounts.Birthdays{}); err != nil {
			t.Fatal(err)
		}
		if s.Count(t, `SELECT count(*) FROM people WHERE uid=? AND status=? AND disabled_from IS NULL AND teen_birth_date IS NULL AND ((requested_at IS NOT NULL)=(status='guest'))`, item.uid, item.want) != 1 {
			t.Errorf("%s did not regain its prior standing", item.uid)
		}
	}
}

func TestDeclineFirstTeenApplication(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	g := s.member("Guardian", "guardian@example.org")
	teen := s.browser()
	const email = "young@example.org"
	uid := requestTeen(t, s, teen, email, "guardian@example.org")
	p := "/teen-accounts/" + uid
	version := func() url.Values {
		return url.Values{"version": {strconv.Itoa(s.Count(t, "SELECT version FROM people WHERE uid=?", uid))}}
	}
	if !strings.Contains(admin.get("/teen-accounts").body, p+"/decline") {
		t.Fatal("missing application decline")
	}
	stale := version()
	admin.post("/teen-accounts", p+"/verify", stale)
	admin.post("/teen-accounts", p+"/decline", stale)
	if r := g.post("/teen-accounts", p+"/decline", version()); r.status != http.StatusNotFound {
		t.Fatal("guardian declined whole application")
	}
	teen.post("/request", "/request", url.Values{"name": {"Teen Member"}, "email": {email}, "age": {"teen"}})
	s.work()
	outstanding := "/l/" + s.linkIn(email)
	if r := admin.post("/teen-accounts", p+"/decline", version()); r.header.Get("Location") != "/teen-accounts?done=decline" {
		t.Fatalf("decline: %d %s", r.status, r.header.Get("Location"))
	}
	s.work()
	if s.Count(t, "SELECT count(*) FROM people WHERE email=?", email) != 0 || s.Count(t, "SELECT count(*) FROM teen_guardians") != 0 {
		t.Fatal("declined teen data retained")
	}
	teen.post("/signin", outstanding, url.Values{"birth_date": {"2010-02-22"}, "guardian_email": {"guardian@example.org"}})
	if s.Count(t, "SELECT count(*) FROM people WHERE email=?", email) != 0 {
		t.Fatal("old verification link reopened a declined application")
	}
	if next := requestTeen(t, s, teen, email, "guardian@example.org"); next == uid {
		t.Fatal("new application reused declined identity")
	}
}

func TestTeenCanJoinFromAcceptedInvitationAfterBirthday(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	leader := s.member("Leader", "leader@example.org")
	group := s.approvedGroup(admin, leader, "Youth")
	teen := s.member("Skye Young", teenAddr)
	if _, err := s.Writer.Exec("UPDATE people SET teen_birth_date='2008-11-26' WHERE email=?", teenAddr); err != nil {
		t.Fatal(err)
	}
	roster := "/groups/" + group + "/members"
	leader.post(roster, roster+"/ask", url.Values{"person": {personUID(s, teenAddr)}})
	var uid string
	if err := s.Writer.QueryRow("SELECT uid FROM invitations").Scan(&uid); err != nil {
		t.Fatal(err)
	}
	page := "/invitations/" + uid
	teen.post(page, page+"/accept", nil)
	s.Clock.Advance(24 * time.Hour)
	if err := s.Exec.Run(context.Background(), write.System(), accounts.Birthdays{}); err != nil {
		t.Fatal(err)
	}
	if got := teen.get(page); !strings.Contains(got.body, page+"/accept") || strings.Contains(admin.get("/admin/requests").body, "Skye Young accepted") {
		t.Fatal("turning 18 left the invitation waiting on staff")
	}
	teen.post(page, page+"/accept", nil)
	if !s.inGroup(teenAddr, "Youth") {
		t.Fatal("adult could not finish invitation")
	}
}

func TestNewLeaderCanReplaceInactiveInvitation(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	leader := s.member("Leader", "leader@example.org")
	group := s.approvedGroup(admin, leader, "Youth")
	teen := s.member("Skye Young", teenAddr)
	markTeen(t, s, teenAddr)
	roster := "/groups/" + group + "/members"
	form := url.Values{"person": {personUID(s, teenAddr)}}
	leader.post(roster, roster+"/ask", form)
	var original string
	if err := s.Writer.QueryRow("SELECT uid FROM invitations").Scan(&original); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Writer.Exec("UPDATE memberships SET role='member' WHERE person_id=(SELECT id FROM people WHERE email='leader@example.org')"); err != nil {
		t.Fatal(err)
	}
	admin.post(roster, roster+"/ask", form)
	if _, err := s.Writer.Exec("UPDATE memberships SET role='leader' WHERE person_id=(SELECT id FROM people WHERE email='leader@example.org')"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(teen.get("/invitations/"+original).body, "no longer open") {
		t.Fatal("replaced invitation came back")
	}
	var replacement string
	if err := s.Writer.QueryRow("SELECT uid FROM invitations WHERE state='open' AND uid<>?", original).Scan(&replacement); err != nil {
		t.Fatal(err)
	}
	page := "/invitations/" + replacement
	teen.post(page, page+"/accept", nil)
	if !s.inGroup(teenAddr, "Youth") {
		t.Fatal("replacement invitation did not work")
	}
}
