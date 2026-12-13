package app_test

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"fold/internal/mail"
)

var (
	sixDigitRe = regexp.MustCompile(`instead: (\d{3} \d{3})`)
	linkPathRe = regexp.MustCompile(`/l/[A-Za-z0-9_-]{43}`)
)

func latestMailTo(t *testing.T, s *site, to string) mail.Sent {
	t.Helper()
	m, ok := s.outbox.LatestTo(to)
	if !ok {
		t.Fatalf("no email sent to %s", to)
	}
	return m
}

func linkIn(t *testing.T, body string) string {
	t.Helper()
	m := linkPathRe.FindString(body)
	if m == "" {
		t.Fatalf("no /l/ link in email:\n%s", body)
	}
	return m
}

func signInCodeFrom(t *testing.T, body string) string {
	t.Helper()
	m := sixDigitRe.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no 6-digit sign-in code in email:\n%s", body)
	}
	return m[1]
}

// Cross-device sign-in with the 6-digit code works once, consumes the link row,
// expires after 15 minutes, locks after 5 wrong tries, reveals nothing about
// unknown addresses, and preserves ?next= without open redirects.
func TestSignInSixDigitCodeAndNextRedirect(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	g := s.start(admin, "Bible Study", "church")
	member := s.member("Mia Member", "mia@example.org")
	member.post("/groups/"+g, "/groups/"+g+"/join", nil)
	member.post("/", "/signout", nil)

	// Signed-out 404 on a church-only group and a missing path answer byte-for-byte
	// alike with 404 and offer a warm Sign in link.
	rHidden := member.get("/groups/" + g)
	rMissing := member.get("/groups/does-not-exist")
	if rHidden.status != http.StatusNotFound || rMissing.status != http.StatusNotFound || rHidden.body != rMissing.body {
		t.Fatalf("statuses: hidden=%d missing=%d (identical=%v)", rHidden.status, rMissing.status, rHidden.body == rMissing.body)
	}
	if !strings.Contains(rHidden.body, `href="/signin"`) {
		t.Fatalf("signed-out 404 missing Sign in link: %s", rHidden.body)
	}

	// Request a sign-in link while preserving next=/groups/<g>.
	r := member.post("/signin?next=/groups/"+g, "/signin", url.Values{
		"email": {"mia@example.org"},
		"next":  {"/groups/" + g},
	})
	if r.status != http.StatusOK || !strings.Contains(r.body, `action="/signin/code"`) {
		t.Fatalf("signin_sent missing code form: %d %s", r.status, r.body)
	}
	s.work()
	mail := latestMailTo(t, s, "mia@example.org")
	code := signInCodeFrom(t, mail.Text)
	link := linkIn(t, mail.Text)

	// Wrong code gives the exact same generic error for real and unknown emails.
	rWrong := member.post("/signin", "/signin/code", url.Values{"email": {"mia@example.org"}, "code": {"000000"}})
	rUnknown := member.post("/signin", "/signin/code", url.Values{"email": {"nobody@example.org"}, "code": {"000000"}})
	if rWrong.status != http.StatusUnprocessableEntity || rUnknown.status != http.StatusUnprocessableEntity {
		t.Fatalf("wrong statuses: %d %d", rWrong.status, rUnknown.status)
	}
	if !strings.Contains(rWrong.body, "That code didn&#39;t work or has expired") ||
		!strings.Contains(rUnknown.body, "That code didn&#39;t work or has expired") {
		t.Fatal("wrong code error mismatch")
	}

	// Signing in with the 6-digit code (with spaces) succeeds and redirects to ?next=.
	rOK := member.post("/signin", "/signin/code", url.Values{"email": {"mia@example.org"}, "code": {code}})
	if rOK.status != http.StatusSeeOther || rOK.header.Get("Location") != "/groups/"+g {
		t.Fatalf("code sign-in redirect = %d %q, want 303 /groups/%s", rOK.status, rOK.header.Get("Location"), g)
	}
	if gPage := member.get("/groups/" + g); gPage.status != http.StatusOK || !strings.Contains(gPage.body, "Bible Study") {
		t.Fatalf("signed-in member couldn't open group: %d", gPage.status)
	}

	// The emailed link from the same row is now spent and cannot be reused.
	if rSpent := s.browser().get(link); !strings.Contains(rSpent.body, "no longer works") && !strings.Contains(rSpent.body, "expired") && !strings.Contains(rSpent.body, "Get a new sign-in link") {
		t.Fatalf("link still usable after code consumed it: %s", rSpent.body)
	}

	// Audit log recorded signin.code.
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'signin.code'`); n != 1 {
		t.Fatalf("signin.code audit rows = %d, want 1", n)
	}
}

func TestSignInCodeExpiryLockoutAndSameDeviceLink(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	s.member("Sam", "sam@example.org")

	// 1. Same-device one-click link still goes straight through.
	b1 := s.browser()
	b1.post("/signin", "/signin", url.Values{"email": {"sam@example.org"}, "next": {"/groups"}})
	s.work()
	link1 := linkIn(t, latestMailTo(t, s, "sam@example.org").Text)
	r1 := b1.get(link1)
	if r1.status != http.StatusSeeOther || r1.header.Get("Location") != "/groups" {
		t.Fatalf("same-device one-click failed: %d %q", r1.status, r1.header.Get("Location"))
	}

	// 2. Code expires after 15 minutes, while the 24-hour link still works.
	b2 := s.browser()
	b2.post("/signin", "/signin", url.Values{"email": {"sam@example.org"}})
	s.work()
	mail2 := latestMailTo(t, s, "sam@example.org")
	code2 := signInCodeFrom(t, mail2.Text)
	link2 := linkIn(t, mail2.Text)
	s.Clock.Advance(16 * time.Minute)
	if r := b2.post("/signin", "/signin/code", url.Values{"email": {"sam@example.org"}, "code": {code2}}); r.status != http.StatusUnprocessableEntity {
		t.Fatalf("expired code accepted: %d", r.status)
	}
	if r := b2.get(link2); r.status != http.StatusSeeOther {
		t.Fatalf("24h link should still work after 16m: %d", r.status)
	}

	// 3. 5 wrong guesses clear code_hash in DB so even the real code fails on try 6.
	b3 := s.browser()
	b3.post("/signin", "/signin", url.Values{"email": {"sam@example.org"}})
	s.work()
	code3 := signInCodeFrom(t, latestMailTo(t, s, "sam@example.org").Text)
	wrong := "000000"
	if wrong == strings.ReplaceAll(code3, " ", "") {
		wrong = "111111"
	}
	for range 5 {
		b3.post("/signin", "/signin/code", url.Values{"email": {"sam@example.org"}, "code": {wrong}})
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action LIKE 'signin.code%'`); n != 0 {
		t.Fatalf("failed code guesses should write 0 audit rows, got %d", n)
	}
	if n := s.Count(t, `SELECT count(*) FROM links WHERE purpose = 'signin' AND used_at IS NULL AND cancelled_at IS NULL AND code_hash IS NOT NULL`); n != 0 {
		t.Fatalf("code_hash should be cleared after 5 failures, found %d", n)
	}
	if r := b3.post("/signin", "/signin/code", url.Values{"email": {"sam@example.org"}, "code": {code3}}); r.status != http.StatusUnprocessableEntity {
		t.Fatalf("code accepted after 5 wrong tries: %d", r.status)
	}

	// 4. Open redirect values in ?next= are ignored.
	for i, evil := range []string{"https://evil.example/x", "//evil.example/x", `/\evil.example`, "/signin", "/l/abc"} {
		addr := "redir" + string(rune('a'+i)) + "@example.org"
		s.member("Redir", addr)
		b4 := s.browser()
		b4.post("/signin", "/signin", url.Values{"email": {addr}, "next": {evil}})
		s.work()
		l := linkIn(t, latestMailTo(t, s, addr).Text)
		res := b4.get(l)
		if res.header.Get("Location") != "/?welcome=1" {
			t.Fatalf("evil next %q redirected to %q", evil, res.header.Get("Location"))
		}
	}
}

func TestApprovedAccountEmailCarriesSignInCode(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()

	// Request an account and have the admin approve it.
	b := s.browser()
	b.post("/request", "/request", url.Values{"name": {"Pat Approved"}, "email": {"pat@example.org"}, "age": {"adult"}})
	s.work()
	var uid string
	if err := s.Writer.QueryRow(`SELECT uid FROM people WHERE email = 'pat@example.org'`).Scan(&uid); err != nil {
		t.Fatalf("lookup pending uid: %v", err)
	}
	admin.post("/admin/requests", "/admin/requests/"+uid+"/approve", nil)
	s.work()

	// Approval email carries a 6-digit code and GET /signin exposes code entry directly.
	approved := latestMailTo(t, s, "pat@example.org")
	code := signInCodeFrom(t, approved.Text)
	signinPage := b.get("/signin?next=/groups")
	if !strings.Contains(signinPage.body, `Already have a 6-digit code?`) || !strings.Contains(signinPage.body, `action="/signin/code"`) {
		t.Fatalf("GET /signin missing direct code entry form: %s", signinPage.body)
	}

	// Entering the approval code directly on /signin/code signs Pat in and honors next.
	res := b.post("/signin?next=/groups", "/signin/code", url.Values{
		"email": {"pat@example.org"},
		"code":  {code},
		"next":  {"/groups"},
	})
	if res.status != http.StatusSeeOther || res.header.Get("Location") != "/groups" {
		t.Fatalf("approval code sign-in = %d %q, want 303 /groups", res.status, res.header.Get("Location"))
	}
}

func TestMobileAdminShortcutAndPendingBadges(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	// Create a pending account request and a pending group.
	m := s.member("Lee", "lee@example.org")
	s.start(m, "Hiking Group", "public")
	s.browser().post("/request", "/request", url.Values{"name": {"New Person"}, "email": {"new@example.org"}, "age": {"adult"}})
	s.work()

	// Verified admin sees mobile Admin link and pending count badges (1 request + 1 group = 2).
	home := admin.get("/")
	mobile := between(home.body, `<div class="sm:hidden">`, "</div>")
	if !strings.Contains(mobile, `href="/admin/requests">Admin <span class="admin-badge">2<span class="sr-only"> waiting</span></span>`) {
		t.Fatalf("mobile admin badge missing on home: %s", between(home.body, "<header", "</header>"))
	}
	reqPage := admin.get("/admin/requests")
	for _, path := range []string{"/admin/requests", "/announcements", "/events/new"} {
		header := between(admin.get(path).body, "<header", "</header>")
		if strings.Count(header, `href="/admin/requests" aria-current="page"`) != 2 {
			t.Errorf("both shortcuts should mark the admin section on %s", path)
		}
	}
	if !strings.Contains(reqPage.body, `Account requests <span class="admin-badge">1<span class="sr-only"> waiting</span></span>`) ||
		!strings.Contains(reqPage.body, `Groups to approve <span class="admin-badge">1<span class="sr-only"> waiting</span></span>`) {
		t.Fatalf("adminnav missing pending badges: %s", between(reqPage.body, `<nav aria-label="Admin"`, "</nav>"))
	}
}

func TestInvitationSurvivesSignInRetriesAndOtherTabs(t *testing.T) {
	s, _, _, date := publicDate(t, "")
	const addr = "mia@example.org"
	s.member("Mia Member", addr)
	path := "/dates/" + date
	start := "/signin?next=" + path
	retry := "/signin?next=" + url.QueryEscape(path)
	b := s.browser()
	sent := b.post(start, "/signin", url.Values{"email": {addr}, "next": {path}})
	s.work()
	code := signInCodeFrom(t, latestMailTo(t, s, addr).Text)
	// Another tab requests a sign-in email while the invitation is open.
	b.post("/signin", "/signin", url.Values{"email": {"other@example.org"}, "next": {"/groups"}})
	bad := b.post(start, "/signin/code", url.Values{"email": {addr}, "next": {path}, "code": {"invalid"}})
	for _, step := range []resp{sent, bad} {
		for _, want := range []string{`href="` + path + `"`, `href="` + retry + `"`, `name="next" value="` + path + `"`} {
			if !strings.Contains(step.body, want) {
				t.Errorf("sign-in retry lacks %q", want)
			}
		}
	}
	if r := b.post(start, "/signin/code", url.Values{"email": {"invalid"}, "next": {path}}); r.header.Get("Location") != retry {
		t.Error("correcting the address should keep the invitation")
	}
	r := b.post(start, "/signin/code", url.Values{"email": {addr}, "next": {path}, "code": {code}})
	if r.header.Get("Location") != path {
		t.Fatalf("code sign-in used the other tab's destination: %s", r.header.Get("Location"))
	}
}

func TestSignInRetriesRejectUnsafeDestinations(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	b := s.browser()
	for _, next := range []string{"https://example.org/other", "//example.org", "/g/secret", "/l/secret", "/feed/secret"} {
		r := b.post("/signin", "/signin/code", url.Values{"email": {"member@example.org"}, "next": {next}, "code": {"invalid"}})
		if r.status != http.StatusUnprocessableEntity || strings.Contains(r.body, "Back to the invitation") ||
			strings.Contains(r.body, `name="next"`) || strings.Contains(r.body, "/signin?next=") {
			t.Fatalf("sign-in recovery reused unsafe destination %q", next)
		}
	}
}
