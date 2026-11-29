package app_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// mailsTo counts the emails sent to addr whose subject contains subject.
func (s *site) mailsTo(addr, subject string) int {
	n := 0
	for _, m := range s.outbox.All() {
		if m.To == addr && strings.Contains(m.Subject, subject) {
			n++
		}
	}
	return n
}

// R77: an admin makes an active adult member an admin, then removes them.
// Each is audited, and every admin, the person it is about included, is
// told at the bell and by email. A removed admin's next request reaches no
// admin page.
func TestMakeAndRemoveAnAdmin(t *testing.T) {
	s := newSite(t)
	pat := s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	miaUID := personUID(s, "mia@example.org")

	page := pat.get("/admin/people/" + miaUID)
	if !strings.Contains(page.body, "Make Mia Member an administrator?") {
		t.Fatal("no Make an admin dialog")
	}
	if r := mia.get("/admin/people"); r.status != http.StatusNotFound {
		t.Fatalf("a member reaches the admin pages: %d", r.status)
	}
	r := pat.post("/admin/people/"+miaUID, "/admin/people/"+miaUID+"/admin/make", nil)
	if r.status != http.StatusSeeOther || !strings.HasSuffix(r.header.Get("Location"), "?done=made-admin") {
		t.Fatalf("make: %d %s", r.status, r.header.Get("Location"))
	}
	// Being made an admin signs them out everywhere. Signed in again, a new
	// admin sets up their authenticator app before any admin page opens
	// (R73), and comes back to the page they asked for.
	if r := mia.get("/"); greeted(r.body, "Mia") {
		t.Fatal("a new admin's session outlived being made one")
	}
	mia = s.sessionFor("mia@example.org")
	if r := mia.get("/admin/people"); r.status != http.StatusSeeOther || r.header.Get("Location") != "/second-factor/setup?next=%2Fadmin%2Fpeople" {
		t.Fatalf("a new admin isn't sent to set up their second factor: %d %s", r.status, r.header.Get("Location"))
	}
	mia.setUpSecondFactor("mia@example.org")
	if r := mia.get("/admin/people"); r.status != http.StatusOK {
		t.Fatalf("a new admin is refused: %d", r.status)
	}
	s.work()
	if r := mia.get("/notices"); !strings.Contains(r.body, "Pat Admin made you an administrator.") {
		t.Fatal("the new admin isn't told at the bell")
	}
	if r := pat.get("/notices"); !strings.Contains(r.body, "You made Mia Member an administrator.") {
		t.Fatal("the admin who made them isn't told at the bell")
	}
	if s.mailsTo("mia@example.org", "You're an administrator now") != 1 || s.mailsTo("pat@cloverdale.example", "A new administrator") != 1 {
		t.Fatal("making an admin isn't emailed to every admin")
	}

	// Mia turns admin notices off, and has an admin page open when Pat
	// removes her.
	mia.post("/email", "/email", url.Values{"set": {"admin.off"}})
	if n := s.Count(t, `SELECT count(*) FROM mail_off WHERE kind = 'admin'`); n != 1 {
		t.Fatal("admin notices weren't turned off")
	}
	open := mia.get("/admin/people")
	tok := csrfPattern.FindStringSubmatch(open.body)[1]
	r = pat.post("/admin/people/"+miaUID, "/admin/people/"+miaUID+"/admin/remove", nil)
	if r.status != http.StatusSeeOther || !strings.HasSuffix(r.header.Get("Location"), "?done=removed-admin") {
		t.Fatalf("remove: %d %s", r.status, r.header.Get("Location"))
	}
	if r := mia.get("/admin/people"); r.status != http.StatusNotFound {
		t.Fatalf("a removed admin still reaches admin pages: %d", r.status)
	}
	if n := s.Count(t, `SELECT count(*) FROM second_factors WHERE person_id = (SELECT id FROM people WHERE uid = ?)`, miaUID); n != 0 {
		t.Fatal("a removed admin's second factor was kept")
	}
	annUID := personUID(s, "pat@cloverdale.example")
	if r := mia.postRaw("/admin/people/"+annUID+"/admin/remove", url.Values{"csrf": {tok}}, nil); r.status != http.StatusNotFound {
		t.Fatalf("a removed admin's open page still acts: %d", r.status)
	}
	s.work()
	if r := mia.get("/notices"); !strings.Contains(r.body, "Pat Admin removed you as an administrator.") {
		t.Fatal("the removed admin isn't told at the bell")
	}
	// Mia turned admin notices off while she was one; being removed is
	// still emailed to her, though she no longer has that switch.
	if s.mailsTo("mia@example.org", "You're no longer an administrator") != 1 || s.mailsTo("pat@cloverdale.example", "An administrator was removed") != 1 {
		t.Fatal("removing an admin isn't emailed to every admin and to them")
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action IN ('admin.make', 'admin.remove') AND subjects LIKE ? AND details NOT LIKE '%@%'`, "%"+miaUID+"%"); n != 2 {
		t.Fatalf("%d audit rows", n)
	}
	if n := s.Count(t, `SELECT count(*) FROM people WHERE is_admin = 1`); n != 1 {
		t.Fatalf("%d admins", n)
	}
}

// R77: the last admin can never be removed, which includes removing
// yourself; with another admin, removing yourself works.
func TestTheLastAdminStays(t *testing.T) {
	s := newSite(t)
	pat := s.finishSetup()
	patUID := personUID(s, "pat@cloverdale.example")
	page := pat.get("/admin/people/" + patUID)
	if !strings.Contains(page.body, "You&#39;re the only administrator, so you can&#39;t stop being one.") || strings.Contains(page.body, "Remove as admin") {
		t.Fatal("the only admin is offered Remove as admin")
	}
	if r := pat.post("/admin/people/"+patUID, "/admin/people/"+patUID+"/admin/remove", nil); r.status != http.StatusUnprocessableEntity {
		t.Fatalf("the last admin removing themselves: %d", r.status)
	}
	if n := s.Count(t, `SELECT count(*) FROM people WHERE is_admin = 1 AND status = 'active'`); n != 1 {
		t.Fatal("the last admin was removed")
	}

	s.member("Ann Other", "ann@example.org")
	annUID := personUID(s, "ann@example.org")
	pat.post("/admin/people/"+annUID, "/admin/people/"+annUID+"/admin/make", nil)
	ann := s.sessionFor("ann@example.org")
	ann.setUpSecondFactor("ann@example.org")
	if r := pat.get("/admin/people/" + patUID); !strings.Contains(r.body, "Stop being an administrator?") {
		t.Fatal("with another admin, no way to stop being one")
	}
	r := pat.post("/admin/people/"+patUID, "/admin/people/"+patUID+"/admin/remove", nil)
	if r.status != http.StatusSeeOther || r.header.Get("Location") != "/profile?done=not-admin" {
		t.Fatalf("removing yourself: %d %s", r.status, r.header.Get("Location"))
	}
	if r := pat.get("/profile?done=not-admin"); !strings.Contains(r.body, "You&#39;re no longer an administrator.") {
		t.Fatal("no word that it's done")
	}
	if r := pat.get("/admin/people"); r.status != http.StatusNotFound {
		t.Fatalf("a removed admin reaches admin pages: %d", r.status)
	}
	s.work()
	if r := pat.get("/notices"); !strings.Contains(r.body, "You removed yourself as an administrator.") {
		t.Fatal("not told at the bell")
	}
	// Now Ann is the last.
	if r := ann.post("/admin/people/"+annUID, "/admin/people/"+annUID+"/admin/remove", nil); r.status != http.StatusUnprocessableEntity {
		t.Fatalf("the new last admin removed themselves: %d", r.status)
	}
	if n := s.Count(t, `SELECT count(*) FROM people WHERE is_admin = 1 AND email = 'ann@example.org'`); n != 1 {
		t.Fatal("the last admin was removed")
	}
}

// R77: only an active adult member, never a guest, becomes an admin.
func TestOnlyActiveMembersBecomeAdmins(t *testing.T) {
	s, pat, _, date := publicDate(t, "")
	s.guestGoing(date, "Gina Guest", "gina@example.org")
	s.member("Dee Disabled", "dee@example.org")
	deeUID := personUID(s, "dee@example.org")
	pat.post("/admin/people/"+deeUID, "/admin/people/"+deeUID+"/disable", nil)
	s.browser().post("/request", "/request", requestForm("Wes Waiting", "wes@example.org"))
	s.work()
	for _, email := range []string{"gina@example.org", "dee@example.org", "wes@example.org"} {
		uid := personUID(s, email)
		if r := pat.get("/admin/people/" + uid); strings.Contains(r.body, "Make an admin") {
			t.Errorf("%s is offered Make an admin", email)
		}
		r := pat.post("/admin/people", "/admin/people/"+uid+"/admin/make", nil)
		if r.status == http.StatusSeeOther {
			t.Errorf("%s was made an admin", email)
		}
	}
	if n := s.Count(t, `SELECT count(*) FROM people WHERE is_admin = 1`); n != 1 {
		t.Fatalf("%d admins", n)
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'admin.make'`); n != 0 {
		t.Fatal("a refused make wrote an audit row")
	}
}
