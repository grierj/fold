package app_test

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"fold/internal/testenv"
)

// askEmail is step 1 in b, and returns the link sent to the current address.
func (s *site) askEmail(b *browser, from, to string) string {
	s.t.Helper()
	r := b.post("/profile", "/profile/email", url.Values{"email": {to}})
	if r.status != http.StatusSeeOther || r.header.Get("Location") != "/profile?done=email-sent" {
		s.t.Fatalf("ask: %d %s", r.status, between(r.body, "<main", "</main>"))
	}
	s.work()
	return s.linkIn(from)
}

// proveEmail is step 2, pressed in a browser that did not ask, and returns
// the page it answers with.
func (s *site) proveEmail(token string) resp {
	s.t.Helper()
	r := s.browser().post("/l/"+token, "/l/"+token, nil)
	s.work()
	return r
}

// changeEmail runs all three steps for b, pressing the last in b, and
// returns the undo link sent to the old address.
func (s *site) changeEmail(b *browser, from, to string) string {
	s.t.Helper()
	s.proveEmail(s.askEmail(b, from, to))
	tok := s.linkIn(to)
	if r := b.post("/l/"+tok, "/l/"+tok, nil); r.status != http.StatusSeeOther {
		s.t.Fatalf("confirm: %d %s", r.status, between(r.body, "<main", "</main>"))
	}
	s.work()
	return s.linkIn(from)
}

func (s *site) emailOf(uid string) string {
	var e string
	s.Writer.QueryRow(`SELECT email FROM people WHERE uid = ?`, uid).Scan(&e)
	return e
}

const deadLink = "This link no longer works"

// press posts a link's button again, with b's CSRF token from another
// page, as a second press from a page still open would.
func (b *browser) press(token string) resp {
	b.s.t.Helper()
	m := csrfPattern.FindStringSubmatch(b.get("/signin").body)
	return b.postRaw("/l/"+token, url.Values{"csrf": {m[1]}}, nil)
}

// R81, P3, docs/HAZARDS.md section 5: three links in order, each single use
// and for 24 hours; the first only to the current address; afterwards the
// person's other sessions and links are dead, and the new address signs in.
func TestEmailChangeInThreeSteps(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	miaUID := personUID(s, "mia@example.org")
	other := s.signInAs("mia@example.org")
	// A sign-in link still out, asked for elsewhere.
	s.browser().post("/signin", "/signin", url.Values{"email": {"mia@example.org"}})
	s.work()
	outstanding := s.linkIn("mia@example.org")

	if r := mia.post("/profile", "/profile/email", url.Values{"email": {"mia@example.org"}}); r.status != http.StatusUnprocessableEntity ||
		!strings.Contains(r.body, "That&#39;s the address you have now.") {
		t.Fatalf("the same address: %d", r.status)
	}
	if r := mia.post("/profile", "/profile/email", url.Values{"email": {"not an address"}}); r.status != http.StatusUnprocessableEntity {
		t.Fatalf("a bad address: %d", r.status)
	}
	current := s.askEmail(mia, "mia@example.org", " Mia.New@Example.org ")
	if _, ok := s.outbox.LatestTo("mia.new@example.org"); ok {
		t.Fatal("step 1 emailed the new address")
	}
	m, _ := s.outbox.LatestTo("mia@example.org")
	if m.Subject != "Confirm you want to change your email" || !strings.Contains(m.Text, "mia.new@example.org") {
		t.Fatalf("step 1's email: %q", m.Subject)
	}
	if n := s.Count(t, `SELECT count(*) FROM links WHERE purpose = 'email_current' AND expires_at - created_at = 86400 AND instr(sealed, 'mia.new') = 0`); n != 1 {
		t.Fatal("step 1's link isn't 24 hours, or holds the address in the clear")
	}
	if r := mia.get("/profile"); !strings.Contains(r.body, "Waiting for you to confirm") || !strings.Contains(r.body, "open the link we emailed to mia@example.org") {
		t.Fatal("the profile doesn't say the change is waiting")
	}

	// Opened in another browser it only shows its button.
	fresh := s.browser()
	if r := fresh.get("/l/" + current); !strings.Contains(r.body, "Yes, change my email") {
		t.Fatalf("step 2's page: %d", r.status)
	}
	s.work()
	if _, ok := s.outbox.LatestTo("mia.new@example.org"); ok {
		t.Fatal("opening step 2's link acted")
	}
	if r := fresh.post("/l/"+current, "/l/"+current, nil); !strings.Contains(r.body, "Check your new inbox") {
		t.Fatalf("step 2: %d", r.status)
	}
	if r := fresh.press(current); !strings.Contains(r.body, deadLink) {
		t.Fatal("step 2's link worked twice")
	}
	s.work()
	m, _ = s.outbox.LatestTo("mia.new@example.org")
	if m.Subject != "Confirm your new email for Cloverdale Church of God" || strings.Contains(m.Text, "Mia Member") {
		t.Fatalf("step 2's email: %q", m.Subject)
	}
	confirm := s.linkIn("mia.new@example.org")
	if n := s.Count(t, `SELECT count(*) FROM links WHERE purpose = 'email_new' AND expires_at - created_at = 86400`); n != 1 {
		t.Fatal("step 2's link isn't 24 hours")
	}
	if r := mia.get("/profile"); !strings.Contains(r.body, "Waiting for you to confirm mia.new@example.org") {
		t.Fatal("the profile doesn't say it waits for the new address")
	}

	// Opened in her own browser, the new address's link still only shows
	// its button.
	if r := mia.get("/l/" + confirm); !strings.Contains(r.body, "Confirm my new email") || s.emailOf(miaUID) != "mia@example.org" {
		t.Fatal("opening step 3's link acted")
	}
	r := mia.post("/l/"+confirm, "/l/"+confirm, nil)
	if r.status != http.StatusSeeOther || r.header.Get("Location") != "/profile?done=email-changed" {
		t.Fatalf("step 3: %d %s", r.status, r.header.Get("Location"))
	}
	if s.emailOf(miaUID) != "mia.new@example.org" {
		t.Fatal("the email didn't change")
	}
	if r := mia.get("/profile?done=email-changed"); strings.Count(r.body, "You sign in with this address now") != 1 || !strings.Contains(r.body, "mia.new@example.org") {
		t.Fatal("the profile doesn't say it once")
	}
	if r := mia.get("/"); !greeted(r.body, "Mia") {
		t.Fatal("the browser that confirmed it was signed out")
	}
	if r := other.get("/"); greeted(r.body, "Mia") {
		t.Fatal("another session is still signed in")
	}
	if r := s.browser().press(outstanding); !strings.Contains(r.body, deadLink) {
		t.Fatal("a sign-in link from before still works")
	}
	if r := mia.press(confirm); !strings.Contains(r.body, deadLink) {
		t.Fatal("step 3's link worked twice")
	}
	if n := s.Count(t, `SELECT count(*) FROM links WHERE purpose IN ('email_current', 'email_new')`); n != 0 {
		t.Fatal("the change's address is still kept")
	}
	s.work()
	m, _ = s.outbox.LatestTo("mia@example.org")
	if !strings.HasPrefix(m.Subject, "Your email at Cloverdale Church of God was changed") || !strings.Contains(m.Text, "mia.new@example.org") {
		t.Fatalf("the old address isn't told: %q", m.Subject)
	}
	if n := s.Count(t, `SELECT count(*) FROM links WHERE purpose = 'email_undo' AND expires_at - created_at = 7 * 86400`); n != 1 {
		t.Fatal("the undo link isn't seven days")
	}
	if r := s.signInAs("mia.new@example.org").get("/"); !greeted(r.body, "Mia") {
		t.Fatal("the new address doesn't sign in")
	}
	// Audited at each step, as the person, without an address.
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action IN ('email.change_ask', 'email.change_proved', 'email.change') AND subjects LIKE ?`, "%"+miaUID+"%"); n != 3 {
		t.Fatalf("%d audit rows for the steps", n)
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action LIKE 'email.change%' AND (details LIKE '%@%' OR subjects LIKE '%@%' OR text LIKE '%@%')`); n != 0 {
		t.Fatal("an address is in the audit log")
	}
}

// R26: the first link acts at once in the browser that asked; the new
// address's link never does, even in a browser marked for that address.
func TestEmailChangeOneClick(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	current := s.askEmail(mia, "mia@example.org", "mia.new@example.org")
	if r := mia.get("/l/" + current); !strings.Contains(r.body, "Check your new inbox") {
		t.Fatalf("the asking browser didn't act at once: %d", r.status)
	}
	s.work()
	confirm := s.linkIn("mia.new@example.org")
	mia.post("/signin", "/signin", url.Values{"email": {"mia.new@example.org"}})
	if r := mia.get("/l/" + confirm); !strings.Contains(r.body, "Confirm my new email") || s.emailOf(personUID(s, "mia@example.org")) != "mia@example.org" {
		t.Fatal("the new address's link acted when opened")
	}
}

// emailSection is the profile's email section, without its tokens.
func emailSection(b *browser) string {
	return stripTokens(between(b.get("/profile").body, `id="contact-h"`, "</section>"))
}

// docs/HAZARDS.md section 3: an address that is already someone's, a
// member's or a guest's, gets the same pages and profile as any other, and
// no link that confirms the change; the email there says someone tried.
func TestEmailChangeToAnAddressInUse(t *testing.T) {
	s, _, _, date := publicDate(t, "")
	s.guestGoing(date, "Gina Guest", "gina@example.org")
	s.member("Sam Member", "sam@example.org")
	mia := s.member("Mia Member", "mia@example.org")

	steps := func(to string) (string, string) {
		page := s.proveEmail(s.askEmail(mia, "mia@example.org", to))
		return stripTokens(between(page.body, "<main", "</main>")), strings.ReplaceAll(emailSection(mia), to, "NEW")
	}
	freePage, freeProfile := steps("mia.new@example.org")
	mia.post("/profile", "/profile/email/cancel", nil)
	for _, taken := range []string{"sam@example.org", "gina@example.org"} {
		before := len(s.outbox.All())
		page, profile := steps(taken)
		if page != freePage {
			t.Errorf("%s: the page differs:\n%s\n%s", taken, page, freePage)
		}
		if profile != freeProfile {
			t.Errorf("%s: the profile differs:\n%s\n%s", taken, profile, freeProfile)
		}
		m, _ := s.outbox.LatestTo(taken)
		if len(s.outbox.All()) != before+2 || !strings.HasPrefix(m.Subject, "Someone tried to use your email") || linkPattern.MatchString(m.Text) {
			t.Errorf("%s: %q", taken, m.Subject)
		}
		mia.post("/profile", "/profile/email/cancel", nil)
	}
	if r := mia.get("/profile?done=email-cancelled"); !strings.Contains(r.body, "Cancelled. Your email stays as it is.") || strings.Contains(r.body, "Waiting for you") {
		t.Fatal("cancelling didn't say so")
	}
	if s.emailOf(personUID(s, "mia@example.org")) != "mia@example.org" {
		t.Fatal("the email changed")
	}
}

// The undo link: its GET does nothing; its button puts the address back,
// ends every session and works once.
func TestEmailUndo(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	miaUID := personUID(s, "mia@example.org")
	undo := s.changeEmail(mia, "mia@example.org", "mia.new@example.org")
	scanner := s.browser()
	if r := scanner.get("/l/" + undo); !strings.Contains(r.body, "Undo the change") {
		t.Fatalf("the undo page: %d", r.status)
	}
	// Nor in a browser marked for either address (R26).
	for _, addr := range []string{"mia@example.org", "mia.new@example.org"} {
		mia.post("/signin", "/signin", url.Values{"email": {addr}})
		mia.get("/l/" + undo)
	}
	if s.emailOf(miaUID) != "mia.new@example.org" {
		t.Fatal("opening the undo link acted")
	}
	r := scanner.post("/l/"+undo, "/l/"+undo, nil)
	if !strings.Contains(r.body, "Your email is back as it was") || s.emailOf(miaUID) != "mia@example.org" {
		t.Fatalf("undo: %d", r.status)
	}
	if r := mia.get("/"); greeted(r.body, "Mia") {
		t.Fatal("a session outlived the undo")
	}
	if r := scanner.press(undo); !strings.Contains(r.body, deadLink) {
		t.Fatal("the undo link worked twice")
	}
	if n := s.Count(t, `SELECT count(*) FROM links WHERE person_id = (SELECT id FROM people WHERE uid = ?) AND used_at IS NULL AND cancelled_at IS NULL`, miaUID); n != 0 {
		t.Fatalf("%d links still work", n)
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'email.change_undone' AND details NOT LIKE '%@%' AND subjects LIKE ?`, "%"+miaUID+"%"); n != 1 {
		t.Fatal("the undo isn't audited")
	}
	if r := s.signInAs("mia@example.org").get("/"); !greeted(r.body, "Mia") {
		t.Fatal("the old address doesn't sign in again")
	}
}

// The undo link stops after seven days, and its address is erased then.
func TestEmailUndoLastsSevenDays(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	undo := s.changeEmail(mia, "mia@example.org", "mia.new@example.org")
	s.Clock.Advance(7*24*time.Hour + time.Minute)
	if r := s.browser().get("/l/" + undo); !strings.Contains(r.body, deadLink) {
		t.Fatal("the undo link works after seven days")
	}
	if r := s.browser().press(undo); !strings.Contains(r.body, deadLink) {
		t.Fatal("the undo link acted after seven days")
	}
	s.work()
	if s.emailOf(personUID(s, "mia.new@example.org")) != "mia.new@example.org" {
		t.Fatal("the address went back")
	}
	if n := s.Count(t, `SELECT count(*) FROM links WHERE sealed IS NOT NULL`); n != 0 {
		t.Fatal("the old address is still kept")
	}
}

// Undo links chain: the first address has the last word for its seven
// days, and putting it back ends the later address's undo link.
func TestEmailUndoAfterASecondChange(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	miaUID := personUID(s, "mia@example.org")
	undoA := s.changeEmail(mia, "mia@example.org", "b@example.org")
	undoB := s.changeEmail(mia, "b@example.org", "c@example.org")
	s.browser().post("/l/"+undoB, "/l/"+undoB, nil)
	if s.emailOf(miaUID) != "b@example.org" {
		t.Fatal("undo from B")
	}
	s.browser().post("/l/"+undoA, "/l/"+undoA, nil)
	if s.emailOf(miaUID) != "mia@example.org" {
		t.Fatal("A's undo link didn't survive the second change")
	}

	// Again, A first: B's link dies with it.
	s.Clock.Advance(time.Hour) // past the hour's limit on asking
	mia = s.signInAs("mia@example.org")
	undoA = s.changeEmail(mia, "mia@example.org", "b@example.org")
	undoB = s.changeEmail(mia, "b@example.org", "c@example.org")
	s.browser().post("/l/"+undoA, "/l/"+undoA, nil)
	if r := s.browser().get("/l/" + undoB); !strings.Contains(r.body, deadLink) || s.emailOf(miaUID) != "mia@example.org" {
		t.Fatal("a later address took the account back")
	}
}

// A change waiting is erased when cancelled or when its link expires.
func TestPendingEmailIsErased(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	current := s.askEmail(mia, "mia@example.org", "mia.new@example.org")
	mia.post("/profile", "/profile/email/cancel", nil)
	if n := s.Count(t, `SELECT count(*) FROM links WHERE sealed IS NOT NULL`); n != 0 {
		t.Fatal("a cancelled change is still kept")
	}
	if r := s.browser().get("/l/" + current); !strings.Contains(r.body, deadLink) {
		t.Fatal("a cancelled change's link still works")
	}
	s.proveEmail(s.askEmail(mia, "mia@example.org", "mia.new@example.org"))
	s.Clock.Advance(24*time.Hour + time.Minute)
	s.work()
	if n := s.Count(t, `SELECT count(*) FROM links WHERE sealed IS NOT NULL`); n != 0 {
		t.Fatal("an expired change is still kept")
	}
	if r := mia.get("/profile"); strings.Contains(r.body, "Waiting for you") || !strings.Contains(r.body, "Change my email") {
		t.Fatal("the profile still shows an expired change")
	}
}

// docs/HAZARDS.md section 3: the request is rate-limited per person and per
// new address, with one answer.
func TestEmailChangeIsRateLimited(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	sam := s.member("Sam Member", "sam@example.org")
	ann := s.member("Ann Other", "ann@example.org")
	for _, to := range []string{"x@example.org", "y@example.org", "x@example.org"} {
		s.askEmail(mia, "mia@example.org", to)
	}
	r := mia.post("/profile", "/profile/email", url.Values{"email": {"z@example.org"}})
	if r.status != http.StatusUnprocessableEntity || !strings.Contains(r.body, "could not be saved") {
		t.Fatalf("a fourth in an hour: %d", r.status)
	}
	s.askEmail(sam, "sam@example.org", "x+sam@example.org")
	if r := ann.post("/profile", "/profile/email", url.Values{"email": {"x+ann@example.org"}}); r.status != http.StatusUnprocessableEntity || !strings.Contains(r.body, "could not be saved") {
		t.Fatalf("a fourth to one inbox in an hour: %d", r.status)
	}
}

// Step 3 pressed in a browser that isn't the person's own: every session of
// theirs ends, and that browser stays as it was.
func TestEmailChangeConfirmedElsewhere(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	sam := s.member("Sam Member", "sam@example.org")
	s.proveEmail(s.askEmail(mia, "mia@example.org", "mia.new@example.org"))
	confirm := s.linkIn("mia.new@example.org")
	r := sam.post("/l/"+confirm, "/l/"+confirm, nil)
	if !strings.Contains(r.body, "Your email is changed") {
		t.Fatalf("pressed in Sam's browser: %d", r.status)
	}
	for _, c := range r.header.Values("Set-Cookie") {
		if strings.HasPrefix(c, "session=") {
			t.Fatalf("a session cookie was set: %s", c)
		}
	}
	if r := sam.get("/"); !greeted(r.body, "Sam") {
		t.Fatal("Sam's own session was touched")
	}
	if r := mia.get("/"); greeted(r.body, "Mia") {
		t.Fatal("Mia's session outlived the change")
	}
	if s.emailOf(personUID(s, "mia.new@example.org")) != "mia.new@example.org" {
		t.Fatal("the email didn't change")
	}
}

// An address that becomes someone's between the second and third steps:
// nothing changes, the change ends, and the page says so.
func TestEmailTakenBeforeTheLastStep(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	miaUID := personUID(s, "mia@example.org")
	s.proveEmail(s.askEmail(mia, "mia@example.org", "mia.new@example.org"))
	confirm := s.linkIn("mia.new@example.org")
	s.member("Someone Else", "mia.new@example.org")
	r := s.browser().post("/l/"+confirm, "/l/"+confirm, nil)
	if r.status != http.StatusOK || !strings.Contains(r.body, "Your email could not be changed") {
		t.Fatalf("step 3: %d %s", r.status, between(r.body, "<main", "</main>"))
	}
	if s.emailOf(miaUID) != "mia@example.org" {
		t.Fatal("the email changed")
	}
	if r := mia.get("/"); !greeted(r.body, "Mia") {
		t.Fatal("a refused change signed Mia out")
	}
	if n := s.Count(t, `SELECT count(*) FROM links WHERE sealed IS NOT NULL`); n != 0 {
		t.Fatal("the address is still kept")
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'email.change' AND details = '{"outcome":"in_use"}' AND subjects LIKE ?`, "%"+miaUID+"%"); n != 1 {
		t.Fatal("the attempt isn't audited")
	}
}

// An old address that became someone's before the undo: nothing changes,
// the page says so, and the link stays for when it is sorted out.
func TestUndoWhenTheOldAddressIsTaken(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	miaUID := personUID(s, "mia@example.org")
	undo := s.changeEmail(mia, "mia@example.org", "mia.new@example.org")
	s.member("Someone Else", "mia@example.org")
	r := s.browser().post("/l/"+undo, "/l/"+undo, nil)
	if r.status != http.StatusOK || !strings.Contains(r.body, "Your email could not be changed back") {
		t.Fatalf("undo: %d %s", r.status, between(r.body, "<main", "</main>"))
	}
	if s.emailOf(miaUID) != "mia.new@example.org" {
		t.Fatal("the email changed")
	}
	if r := mia.get("/"); !greeted(r.body, "Mia") {
		t.Fatal("a refused undo signed Mia out")
	}
	if r := s.browser().get("/l/" + undo); !strings.Contains(r.body, "Undo the change") {
		t.Fatal("the undo link no longer shows its button")
	}
}

// Bounce stops are by address: a new address starts clean, and the old
// one's stop comes back with it.
func TestNewAddressStartsClean(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	miaUID := personUID(s, "mia@example.org")
	current := s.askEmail(mia, "mia@example.org", "mia.new@example.org")
	s.proveEmail(current)
	if _, err := s.Writer.Exec(`INSERT INTO mail_stops (person_id, kind, stream, address, since) SELECT id, 'bounce', 'transactional', 'mia@example.org', 0 FROM people WHERE uid = ?`, miaUID); err != nil {
		t.Fatal(err)
	}
	if r := admin.get("/admin/people/" + miaUID); !strings.Contains(r.body, "Email bouncing since") {
		t.Fatal("the stop isn't in force")
	}
	tok := s.linkIn("mia.new@example.org")
	mia.post("/l/"+tok, "/l/"+tok, nil)
	s.work()
	if r := admin.get("/admin/people/" + miaUID); strings.Contains(r.body, "Email bouncing since") {
		t.Fatal("the old address's bounce stops the new one")
	}
	if r := s.signInAs("mia.new@example.org").get("/"); !greeted(r.body, "Mia") {
		t.Fatal("the new address isn't emailed")
	}
}

// docs/HAZARDS.md section 5: no link of an email change reaches the log.
func TestEmailChangeLinksStayOutOfTheLog(t *testing.T) {
	var buf bytes.Buffer
	env := testenv.New(t)
	env.Log = slog.New(slog.NewTextHandler(&buf, nil))
	s := newSiteOn(t, env)
	s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	current := s.askEmail(mia, "mia@example.org", "mia.new@example.org")
	mia.get("/l/" + current)
	s.work()
	confirm := s.linkIn("mia.new@example.org")
	mia.get("/l/" + confirm)
	mia.post("/l/"+confirm, "/l/"+confirm, nil)
	s.work()
	undo := s.linkIn("mia@example.org")
	s.browser().get("/l/" + undo)
	s.browser().post("/l/"+undo, "/l/"+undo, nil)
	for _, tok := range []string{current, confirm, undo} {
		if strings.Contains(buf.String(), tok) {
			t.Fatalf("a token is in the log:\n%s", buf.String())
		}
	}
	if !strings.Contains(buf.String(), "/l/REDACTED") {
		t.Fatal("the link routes aren't logged at all")
	}
}
