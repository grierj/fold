package app_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// R85: when someone's old inbox is gone, an admin starts their change of
// email. The link goes only to the new address and the person opens it;
// the change then works as their own does. Every admin is told, the row is
// the admin's, and the admin never sees a link or becomes the person.
func TestAdminStartsAnEmailChange(t *testing.T) {
	s := newSite(t)
	pat := s.finishSetup()
	ann := s.member("Ann Admin", "ann@example.org")
	pat.post("/admin/people/"+personUID(s, "ann@example.org"), "/admin/people/"+personUID(s, "ann@example.org")+"/admin/make", nil)
	mia := s.member("Mia Member", "mia@example.org")
	miaUID, patUID := personUID(s, "mia@example.org"), personUID(s, "pat@cloverdale.example")
	s.work()
	before := len(s.outbox.All())

	if r := pat.get("/admin/people/" + miaUID); !strings.Contains(r.body, "Change their email") || !strings.Contains(r.body, "Check who they are in person first") {
		t.Fatal("no way to start the change")
	}
	r := pat.post("/admin/people/"+miaUID, "/admin/people/"+miaUID+"/email", url.Values{"email": {" Mia.New@Example.org "}})
	if r.status != http.StatusSeeOther || !strings.HasSuffix(r.header.Get("Location"), "?done=email-started") {
		t.Fatalf("start: %d %s", r.status, between(r.body, "<main", "</main>"))
	}
	page := pat.get("/admin/people/" + miaUID + "?done=email-started")
	if !strings.Contains(page.body, "Nothing changes until they open the link") || linkPattern.MatchString(page.body) {
		t.Fatal("the page doesn't say so, or shows a link")
	}
	s.work()
	for _, m := range s.outbox.All()[:len(s.outbox.All())-before] {
		if m.To == "mia@example.org" {
			t.Fatalf("the old address was emailed: %q", m.Subject)
		}
	}
	confirm := s.linkIn("mia.new@example.org")
	for _, admin := range []*browser{pat, ann} {
		if r := admin.get("/notices"); !strings.Contains(r.body, "started a change of Mia Member&#39;s email") {
			t.Fatal("an admin isn't told")
		}
	}
	if s.mailsTo("ann@example.org", "An administrator started a change of email") != 1 {
		t.Fatal("the other admin isn't emailed")
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'email.change_started' AND actor = ? AND subjects = json_array(?) AND details NOT LIKE '%@%'`, patUID, miaUID); n != 1 {
		t.Fatal("the start isn't audited as the admin's")
	}
	if r := mia.get("/profile"); !strings.Contains(r.body, "Waiting for you to confirm mia.new@example.org") {
		t.Fatal("Mia's profile doesn't show the change waiting")
	}

	// Mia opens it on her new phone.
	phone := s.browser()
	if r := phone.post("/l/"+confirm, "/l/"+confirm, nil); !strings.Contains(r.body, "Your email is changed") {
		t.Fatalf("confirm: %d", r.status)
	}
	if s.emailOf(miaUID) != "mia.new@example.org" {
		t.Fatal("the email didn't change")
	}
	if r := mia.get("/"); greeted(r.body, "Mia") {
		t.Fatal("Mia's old session outlived the change")
	}
	if r := pat.get("/"); !greeted(r.body, "Pat") {
		t.Fatal("the admin is no longer themselves")
	}
	s.work()
	if m, _ := s.outbox.LatestTo("mia@example.org"); !strings.HasPrefix(m.Subject, "Your email at") || !linkPattern.MatchString(m.Text) {
		t.Fatal("the old address isn't sent its undo link")
	}
	if r := s.signInAs("mia.new@example.org").get("/"); !greeted(r.body, "Mia") {
		t.Fatal("the new address doesn't sign in")
	}
}

// R85: the address-in-use rule holds for an admin too; only an admin may
// start it, for someone else, never a guest; and each admin is limited.
func TestAdminStartedEmailChangeRules(t *testing.T) {
	s, pat, _, date := publicDate(t, "")
	s.guestGoing(date, "Gina Guest", "gina@example.org")
	s.member("Sam Member", "sam@example.org")
	mia := s.member("Mia Member", "mia@example.org")
	miaUID, patUID := personUID(s, "mia@example.org"), personUID(s, "pat@cloverdale.example")
	start := func(b *browser, uid, to string) resp {
		return b.post("/admin/people", "/admin/people/"+uid+"/email", url.Values{"email": {to}})
	}

	s.work()
	if r := start(pat, miaUID, "sam@example.org"); r.status != http.StatusSeeOther || !strings.HasSuffix(r.header.Get("Location"), "?done=email-started") {
		t.Fatalf("to an address in use: %d", r.status)
	}
	s.work()
	if m, _ := s.outbox.LatestTo("sam@example.org"); !strings.HasPrefix(m.Subject, "Someone tried to use your email") || linkPattern.MatchString(m.Text) {
		t.Fatalf("the address in use got: %q", m.Subject)
	}
	if r := mia.get("/profile"); !strings.Contains(r.body, "Waiting for you to confirm sam@example.org") {
		t.Fatal("an address in use reads differently")
	}

	if r := start(mia, patUID, "x@example.org"); r.status != http.StatusNotFound {
		t.Fatalf("a member started a change: %d", r.status)
	}
	if r := pat.get("/admin/people/" + patUID); strings.Contains(r.body, "Change their email") {
		t.Fatal("an admin is offered it for themselves")
	}
	if r := start(pat, patUID, "x@example.org"); r.status != http.StatusUnprocessableEntity {
		t.Fatalf("an admin started their own: %d", r.status)
	}
	if r := start(pat, personUID(s, "gina@example.org"), "x@example.org"); r.status != http.StatusUnprocessableEntity {
		t.Fatalf("for a guest: %d", r.status)
	}
	if r := start(pat, miaUID, "mia@example.org"); r.status != http.StatusUnprocessableEntity {
		t.Fatalf("to the address they have: %d", r.status)
	}
	// Each admin may start five an hour, refused ones included.
	s.Clock.Advance(time.Hour)
	for _, to := range []string{"a@example.org", "b@example.org", "c@example.org", "d@example.org", "f@example.org"} {
		if r := start(pat, miaUID, to); r.status != http.StatusSeeOther {
			t.Fatalf("start to %s: %d", to, r.status)
		}
	}
	if r := start(pat, miaUID, "e@example.org"); r.status != http.StatusUnprocessableEntity || !strings.Contains(r.body, "could not be saved") {
		t.Fatalf("a sixth in an hour: %d", r.status)
	}
	if s.emailOf(miaUID) != "mia@example.org" {
		t.Fatal("the email changed without the link")
	}
}
