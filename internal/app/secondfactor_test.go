package app_test

import (
	"bytes"
	"context"
	"encoding/base32"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"fold/internal/accounts"
	"fold/internal/backup"
	"fold/internal/testenv"
	"fold/internal/totp"
	"fold/internal/write"
)

// admin makes a member an admin, as pat, and returns their browser, which
// has no second factor yet.
func (s *site) admin(pat *browser, name, email string) *browser {
	s.t.Helper()
	b := s.member(name, email)
	uid := personUID(s, email)
	if r := pat.post("/admin/people/"+uid, "/admin/people/"+uid+"/admin/make", nil); r.status != http.StatusSeeOther {
		s.t.Fatalf("make %s an admin: %d", email, r.status)
	}
	return b
}

// wrongCode is six digits that are no code of the secret's near now.
func (s *site) wrongCode(email string) string {
	at := totp.StepAt(s.Clock.Now())
	for _, c := range []string{"000000", "111111", "222222", "333333"} {
		if c != totp.Code(s.secrets[email], at-1) && c != totp.Code(s.secrets[email], at) && c != totp.Code(s.secrets[email], at+1) {
			return c
		}
	}
	panic("no wrong code")
}

func (b *browser) enter(code string) resp {
	b.s.t.Helper()
	return b.post("/profile", "/second-factor", url.Values{"code": {code}, "next": {"/admin/people"}})
}

const askCode = "/second-factor?next="

// R73: setup makes a secret that counts for nothing until its first
// correct code. The QR code and the secret to type are shown only while it
// is set up; the first code shows ten recovery codes, once, and opens the
// page the admin asked for.
func TestSetupGoesLiveOnlyAfterACorrectCode(t *testing.T) {
	s := newSite(t)
	pat := s.finishSetup()
	ann := s.admin(pat, "Ann Admin", "ann@example.org")

	if r := ann.get("/admin/people?q=Mia"); r.status != http.StatusSeeOther || r.header.Get("Location") != "/second-factor/setup?next=%2Fadmin%2Fpeople%3Fq%3DMia" {
		t.Fatalf("an admin without one isn't sent to set it up: %d %s", r.status, r.header.Get("Location"))
	}
	intro := ann.get("/second-factor/setup?next=%2Fadmin%2Fpeople%3Fq%3DMia")
	if !strings.Contains(intro.body, "Set up your authenticator app") || strings.Contains(intro.body, `id="secret"`) {
		t.Fatal("the setup page shows a secret before it is started")
	}
	if r := ann.post("/second-factor/setup", "/second-factor/setup", url.Values{"next": {"/admin/people?q=Mia"}}); r.status != http.StatusSeeOther {
		t.Fatalf("start: %d", r.status)
	}
	page := ann.get("/second-factor/setup?next=%2Fadmin%2Fpeople%3Fq%3DMia")
	m := secretPattern.FindStringSubmatch(page.body)
	if m == nil || !strings.Contains(page.body, `aria-label="QR code to scan with your authenticator app"`) {
		t.Fatal("no QR code or secret to type while setting up")
	}
	secret, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ReplaceAll(m[1], " ", ""))
	s.secrets["ann@example.org"] = secret
	if n := s.Count(t, `SELECT count(*) FROM second_factors f JOIN people p ON p.id = f.person_id WHERE p.email = 'ann@example.org' AND f.live_at IS NULL`); n != 1 {
		t.Fatal("no secret waiting")
	}

	// Another session of the same inbox is not shown the secret waiting,
	// and cannot confirm it.
	elsewhere := s.sessionFor("ann@example.org")
	if r := elsewhere.get("/second-factor/setup"); strings.Contains(r.body, m[1]) || secretPattern.MatchString(r.body) {
		t.Fatal("another session was shown the secret waiting")
	}
	if r := elsewhere.post("/profile", "/second-factor/setup/confirm", url.Values{"code": {totp.Code(secret, totp.StepAt(s.Clock.Now()))}}); r.status != http.StatusSeeOther || n(s, `SELECT count(*) FROM second_factors WHERE live_at IS NOT NULL`) != 1 {
		t.Fatal("another session confirmed the secret waiting")
	}
	r := ann.post("/second-factor/setup", "/second-factor/setup/confirm", url.Values{"code": {s.wrongCode("ann@example.org")}, "next": {"/admin/people?q=Mia"}})
	if r.status != http.StatusUnprocessableEntity || !strings.Contains(r.body, "That code didn&#39;t work") || !secretPattern.MatchString(r.body) {
		t.Fatalf("a wrong first code: %d", r.status)
	}
	if r := ann.get("/admin/people"); r.status != http.StatusSeeOther || !strings.HasPrefix(r.header.Get("Location"), "/second-factor/setup") {
		t.Fatal("a secret not confirmed opened the admin pages")
	}

	r = ann.post("/second-factor/setup", "/second-factor/setup/confirm", url.Values{"code": {s.code("ann@example.org")}, "next": {"/admin/people?q=Mia"}})
	codes := recoveryCodes(t, r.body)
	if r.status != http.StatusOK || !strings.Contains(r.body, "Print or save these now") || !strings.Contains(r.body, `href="/admin/people?q=Mia"`) {
		t.Fatalf("confirm: %d", r.status)
	}
	if r := ann.get("/admin/people?q=Mia"); r.status != http.StatusOK {
		t.Fatalf("the code given at setup doesn't open the admin pages: %d", r.status)
	}
	// Once live, setup is closed, and no page shows the secret or the codes.
	for _, path := range []string{"/second-factor/setup", "/admin/second-factor", "/profile"} {
		r := ann.get(path)
		if strings.Contains(r.body, m[1]) || strings.Contains(r.body, codes[0]) {
			t.Fatalf("%s shows the secret or a recovery code", path)
		}
	}
	if r := ann.get("/second-factor/setup"); r.status != http.StatusSeeOther || !strings.HasPrefix(r.header.Get("Location"), "/second-factor?") {
		t.Fatalf("setup is open once live: %d", r.status)
	}
	if r := ann.post("/profile", "/second-factor/setup", nil); r.status != http.StatusSeeOther || n(s, `SELECT count(*) FROM second_factors WHERE live_at IS NULL`) != 0 {
		t.Fatal("a live second factor was replaced by a new start")
	}
	if r := ann.get("/admin/second-factor"); !strings.Contains(r.body, "You have 10 of 10 left.") {
		t.Fatal("the recovery codes left")
	}
}

func n(s *site, query string, args ...any) int { return s.Count(s.t, query, args...) }

var adminRoute = regexp.MustCompile(`mux\.Handle\("(GET|POST) (/admin/[^"]*)"`)

// R73: no admin page or admin POST opens for an admin whose session has not
// given the code: every route under /admin/ in routes.go, and the
// church-wide event form, sends them to give it. The same requests from a
// session that gave it are the control.
func TestEveryAdminRouteNeedsTheCode(t *testing.T) {
	s := newSite(t)
	pat := s.finishSetup()
	src, err := os.ReadFile("routes.go")
	if err != nil {
		t.Fatal(err)
	}
	type route struct{ method, path string }
	routes := []route{{"GET", "/events/new"}, {"POST", "/events/new"}}
	for _, m := range adminRoute.FindAllStringSubmatch(string(src), -1) {
		routes = append(routes, route{m[1], strings.NewReplacer("{uid}", "x", "{person}", "x").Replace(m[2])})
	}
	if len(routes) < 25 {
		t.Fatalf("found %d admin routes", len(routes))
	}
	without := s.sessionFor("pat@cloverdale.example")
	for _, rt := range routes {
		var r, control resp
		if rt.method == "GET" {
			r, control = without.get(rt.path), pat.get(rt.path)
		} else {
			r, control = without.post("/profile", rt.path, nil), pat.post("/profile", rt.path, nil)
		}
		loc := r.header.Get("Location")
		if r.status != http.StatusSeeOther || !strings.HasPrefix(loc, askCode) {
			t.Errorf("%s %s without the code: %d %s", rt.method, rt.path, r.status, loc)
		}
		if rt.method == "GET" && loc != askCode+url.QueryEscape(rt.path) {
			t.Errorf("%s comes back to %s", rt.path, loc)
		}
		if strings.HasPrefix(control.header.Get("Location"), "/second-factor") || control.status == http.StatusForbidden {
			t.Errorf("%s %s with the code: %d %s", rt.method, rt.path, control.status, control.header.Get("Location"))
		}
	}
	// Signing in without it still works for everything else.
	for _, path := range []string{"/", "/groups", "/calendar", "/notices", "/profile"} {
		if r := without.get(path); r.status != http.StatusOK {
			t.Errorf("%s without the code: %d", path, r.status)
		}
	}
	if r := without.get("/profile"); !strings.Contains(r.body, `href="/admin/requests"`) {
		t.Error("no way to the admin pages before the code")
	}
}

// R73: the executor asks too. A command an admin may run is refused to a
// session that has not given the code, whatever page sent it.
func TestTheExecutorAsksForTheCode(t *testing.T) {
	s := newSite(t)
	pat := s.finishSetup()
	s.member("Mia Member", "mia@example.org")
	mia := personUID(s, "mia@example.org")
	without := s.sessionFor("pat@cloverdale.example")
	err := s.Exec.Run(context.Background(), write.Session(accounts.Hash(without.sessionToken())), accounts.MakeAdmin{PersonUID: mia})
	if !errors.Is(err, write.ErrNotAllowed) {
		t.Fatalf("an admin command without the code: %v", err)
	}
	if err := s.Exec.Run(context.Background(), write.Session(accounts.Hash(pat.sessionToken())), accounts.MakeAdmin{PersonUID: mia}); err != nil {
		t.Fatalf("with the code: %v", err)
	}
}

// R73: after signing in, the first admin page asks for the code and then
// goes on to it. A code works once: the same code in another session, in
// the same 30 seconds, is refused.
func TestACodeWorksOnce(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	b := s.sessionFor("pat@cloverdale.example")
	if r := b.get("/admin/people?q=Mia"); r.status != http.StatusSeeOther || r.header.Get("Location") != askCode+"%2Fadmin%2Fpeople%3Fq%3DMia" {
		t.Fatalf("the first admin page: %d %s", r.status, r.header.Get("Location"))
	}
	page := b.get("/second-factor?next=%2Fadmin%2Fpeople%3Fq%3DMia")
	if !strings.Contains(page.body, "Enter the 6-digit code from your authenticator app.") || !strings.Contains(page.body, `value="/admin/people?q=Mia"`) {
		t.Fatal("the code's page")
	}
	code := s.code("pat@cloverdale.example")
	r := b.post("/second-factor", "/second-factor", url.Values{"code": {code[:3] + " " + code[3:]}, "next": {"/admin/people?q=Mia"}})
	if r.status != http.StatusSeeOther || r.header.Get("Location") != "/admin/people?q=Mia" {
		t.Fatalf("a right code: %d %s", r.status, r.header.Get("Location"))
	}
	if r := b.get("/admin/people"); r.status != http.StatusOK {
		t.Fatal("the code doesn't open the admin pages")
	}
	again := s.sessionFor("pat@cloverdale.example")
	if r := again.enter(code); r.status != http.StatusUnprocessableEntity || !strings.Contains(r.body, "That code didn&#39;t work") {
		t.Fatalf("a code used once already: %d", r.status)
	}
	if n := n(s, `SELECT count(*) FROM audit_log WHERE action = 'second_factor.given' AND details LIKE '%"with":"app"%'`); n != 1 {
		t.Fatalf("%d codes audited", n)
	}
}

// docs/HAZARDS.md section 9: five wrong codes in fifteen minutes lock code
// entry for the account for fifteen minutes, calmly; the sixth is refused
// even when right, and the lock lifts after.
func TestTheSixthWrongCodeIsRefused(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	const pat = "pat@cloverdale.example"
	b := s.sessionFor(pat)
	for i := range 5 {
		s.Clock.Advance(time.Minute)
		r := b.enter(s.wrongCode(pat))
		if r.status != http.StatusUnprocessableEntity {
			t.Fatalf("wrong code %d: %d", i+1, r.status)
		}
		if locked := strings.Contains(r.body, "code entry is paused"); locked != (i == 4) {
			t.Fatalf("wrong code %d: locked %v", i+1, locked)
		}
	}
	r := b.enter(s.code(pat))
	if r.status != http.StatusTooManyRequests || !strings.Contains(r.body, "That&#39;s too many codes that didn&#39;t work") || !strings.Contains(r.body, "try again after 10:20 am") {
		t.Fatalf("the sixth: %d %s", r.status, between(r.body, "<main", "</main>"))
	}
	if r := b.get("/admin/people"); r.status != http.StatusSeeOther {
		t.Fatal("a code refused while locked opened the admin pages")
	}
	if r := b.get("/second-factor"); !strings.Contains(r.body, "Code entry is paused") || strings.Contains(r.body, `name="code"`) {
		t.Fatal("the code's page while locked")
	}
	s.Clock.Advance(14 * time.Minute)
	if r := b.enter(s.code(pat)); r.status != http.StatusTooManyRequests {
		t.Fatalf("the lock lifted early: %d", r.status)
	}
	s.Clock.Advance(time.Minute)
	if r := b.enter(s.code(pat)); r.status != http.StatusSeeOther {
		t.Fatalf("after fifteen minutes: %d", r.status)
	}
}

// Guessing spaced to miss the fifteen-minute lock is stopped by the day's:
// twenty wrong codes in a day lock code entry for a day.
func TestSteadyGuessingIsLockedForADay(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	const pat = "pat@cloverdale.example"
	b := s.sessionFor(pat)
	for i := range 20 {
		if r := b.enter(s.wrongCode(pat)); r.status != http.StatusUnprocessableEntity {
			t.Fatalf("wrong code %d: %d", i+1, r.status)
		}
		s.Clock.Advance(4 * time.Minute)
	}
	if r := b.enter(s.code(pat)); r.status != http.StatusTooManyRequests || !strings.Contains(r.body, "try again after Thursday at 11:16 am") {
		t.Fatalf("the twenty-first: %d %s", r.status, between(r.body, "<main", "</main>"))
	}
	s.Clock.Advance(24 * time.Hour)
	if r := b.enter(s.code(pat)); r.status != http.StatusSeeOther {
		t.Fatalf("a day later: %d", r.status)
	}
}

// R73: a recovery code opens the admin pages once in place of the app's
// code, whatever its case or dashes, and the admin is told at the bell and
// by email, always.
func TestARecoveryCodeWorksOnceAndTellsTheAdmin(t *testing.T) {
	s := newSite(t)
	pat := s.finishSetup()
	const email = "pat@cloverdale.example"
	pat.post("/email", "/email", url.Values{"set": {"all.off"}})
	codes := s.recovery[email]
	b := s.sessionFor(email)
	if r := b.get("/second-factor?recovery=1&next=%2Fadmin%2Fpeople"); !strings.Contains(r.body, "Recovery code") || !strings.Contains(r.body, `name="recovery" value="1"`) {
		t.Fatal("no way to give a recovery code")
	}
	if r := b.post("/profile", "/second-factor", url.Values{"code": {strings.ToLower(strings.ReplaceAll(codes[3], "-", ""))}, "recovery": {"1"}, "next": {"/admin/people"}}); r.status != http.StatusSeeOther {
		t.Fatalf("a recovery code: %d %s", r.status, between(r.body, "<main", "</main>"))
	}
	if r := b.get("/admin/people"); r.status != http.StatusOK {
		t.Fatal("a recovery code doesn't open the admin pages")
	}
	s.work()
	if r := b.get("/notices"); !strings.Contains(r.body, "One of your recovery codes was used to open the admin pages as you.") {
		t.Fatal("not told at the bell")
	}
	if s.mailsTo(email, "A recovery code was used") != 1 {
		t.Fatal("not told by email, with every optional email off")
	}
	if r := b.get("/admin/second-factor"); !strings.Contains(r.body, "You have 9 of 10 left.") {
		t.Fatal("the count left")
	}
	again := s.sessionFor(email)
	if r := again.enter(codes[3]); r.status != http.StatusUnprocessableEntity {
		t.Fatalf("a recovery code used twice: %d", r.status)
	}
	if r := again.enter("ABCDE-FGHJK"); r.status != http.StatusUnprocessableEntity {
		t.Fatalf("a made-up recovery code: %d", r.status)
	}
	if n := n(s, `SELECT count(*) FROM audit_log WHERE action = 'second_factor.given' AND details LIKE '%"with":"recovery"%'`); n != 1 {
		t.Fatalf("%d recovery codes audited", n)
	}
}

// R73: new recovery codes, behind a code given just now, replace all ten.
func TestNewRecoveryCodesReplaceTheOld(t *testing.T) {
	s := newSite(t)
	pat := s.finishSetup()
	const email = "pat@cloverdale.example"
	old := s.recovery[email]
	if r := pat.get("/admin/second-factor"); !strings.Contains(r.body, "Make new recovery codes?") {
		t.Fatal("no Make new recovery codes dialog")
	}
	r := pat.post("/admin/second-factor", "/admin/second-factor/recovery", nil)
	fresh := recoveryCodes(t, r.body)
	if r.status != http.StatusOK || !strings.Contains(r.body, "the ones you had before no longer work") {
		t.Fatalf("new codes: %d", r.status)
	}
	if r := s.sessionFor(email).enter(old[0]); r.status != http.StatusUnprocessableEntity {
		t.Fatalf("an old recovery code still works: %d", r.status)
	}
	if r := s.sessionFor(email).enter(fresh[9]); r.status != http.StatusSeeOther {
		t.Fatalf("a new recovery code: %d", r.status)
	}
	if n := n(s, `SELECT count(*) FROM audit_log WHERE action = 'second_factor.recovery_new'`); n != 1 {
		t.Fatal("not audited")
	}
}

// The fresh-code helper: an action that needs the code given in the last
// ten minutes refuses one given longer ago, in the executor and on the
// page, which asks for it again and comes back.
func TestTheFreshCodeHelperRefusesAnOldCode(t *testing.T) {
	s := newSite(t)
	pat := s.finishSetup()
	s.Clock.Advance(10 * time.Minute)
	err := s.Exec.Run(context.Background(), write.Session(accounts.Hash(pat.sessionToken())), &accounts.NewRecoveryCodes{})
	if !errors.Is(err, write.ErrStaleCode) {
		t.Fatalf("new recovery codes with a code ten minutes old: %v", err)
	}
	page := pat.get("/admin/second-factor")
	if page.status != http.StatusOK || strings.Contains(page.body, "Make new recovery codes?") || !strings.Contains(page.body, `href="/second-factor?next=%2Fadmin%2Fsecond-factor"`) {
		t.Fatal("the page offers the action without the code first")
	}
	r := pat.post("/admin/second-factor", "/admin/second-factor/recovery", nil)
	if r.status != http.StatusSeeOther || r.header.Get("Location") != askCode+"%2Fadmin%2Fsecond-factor" {
		t.Fatalf("a stale post: %d %s", r.status, r.header.Get("Location"))
	}
	if r := pat.get("/second-factor?next=%2Fadmin%2Fsecond-factor"); !strings.Contains(r.body, "Enter your code again") {
		t.Fatal("the code's page doesn't say why it asks again")
	}
	pat.giveCode("pat@cloverdale.example")
	if r := pat.get("/admin/second-factor"); !strings.Contains(r.body, "Make new recovery codes?") {
		t.Fatal("a fresh code doesn't offer it")
	}
	if r := pat.get("/second-factor?next=%2Fadmin%2Fsecond-factor"); r.status != http.StatusSeeOther || r.header.Get("Location") != "/admin/second-factor" {
		t.Fatal("a fresh code is asked for again")
	}
}

// R84: another admin, behind a fresh code and a confirmation, resets an
// admin's second factor. The secret and codes go, every session of theirs
// ends, they and every admin are told, always, and it is audited. They set
// it up again when they next open an admin page.
func TestResetTellsEveryoneAndEndsSessions(t *testing.T) {
	s := newSite(t)
	pat := s.finishSetup()
	ann := s.admin(pat, "Ann Admin", "ann@example.org")
	ann.setUpSecondFactor("ann@example.org")
	other := s.sessionFor("ann@example.org")
	mia := s.member("Mia Member", "mia@example.org")
	annUID, patUID := personUID(s, "ann@example.org"), personUID(s, "pat@cloverdale.example")
	for _, b := range []*browser{pat, ann} {
		b.post("/email", "/email", url.Values{"set": {"all.off"}})
	}

	if r := pat.get("/admin/people/" + personUID(s, "mia@example.org")); strings.Contains(r.body, "Reset their second factor") {
		t.Fatal("offered for a member")
	}
	if r := pat.get("/admin/people/" + patUID); strings.Contains(r.body, "Reset their second factor") {
		t.Fatal("offered for their own")
	}
	if r := pat.post("/admin/people/"+patUID, "/admin/people/"+patUID+"/second-factor/reset", nil); r.status != http.StatusUnprocessableEntity {
		t.Fatalf("resetting their own: %d", r.status)
	}
	page := pat.get("/admin/people/" + annUID)
	if !strings.Contains(page.body, "Reset Ann Admin&#39;s second factor?") || !strings.Contains(page.body, `action="/admin/people/`+annUID+`/second-factor/reset"`) {
		t.Fatal("no reset dialog")
	}
	r := pat.post("/admin/people/"+annUID, "/admin/people/"+annUID+"/second-factor/reset", nil)
	if r.status != http.StatusSeeOther || r.header.Get("Location") != "/admin/people/"+annUID+"?done=second-factor-reset" {
		t.Fatalf("reset: %d %s", r.status, r.header.Get("Location"))
	}
	if r := pat.get(r.header.Get("Location")); !strings.Contains(r.body, "Reset. They&#39;ve been signed out everywhere") || strings.Contains(r.body, "Reset Ann Admin&#39;s second factor?") {
		t.Fatal("the page after")
	}
	for _, b := range []*browser{ann, other} {
		if r := b.get("/"); greeted(r.body, "Ann") {
			t.Fatal("a session of theirs survived the reset")
		}
	}
	if n(s, `SELECT count(*) FROM second_factors WHERE person_id = (SELECT id FROM people WHERE uid = ?)`, annUID) != 0 {
		t.Fatal("the secret was kept")
	}
	if r := mia.get("/"); !greeted(r.body, "Mia") {
		t.Fatal("someone else was signed out")
	}
	s.work()
	if s.mailsTo("ann@example.org", "Your second factor was reset") != 1 || s.mailsTo("pat@cloverdale.example", "An administrator's second factor was reset") != 1 {
		t.Fatal("not emailed to them and every admin, with optional email off")
	}
	if r := pat.get("/notices"); !strings.Contains(r.body, "You reset Ann Admin&#39;s second factor.") {
		t.Fatal("the admin who reset it isn't told at the bell")
	}
	ann = s.sessionFor("ann@example.org")
	if r := ann.get("/notices"); !strings.Contains(r.body, "Pat Admin reset your second factor.") {
		t.Fatal("they aren't told at the bell")
	}
	if r := ann.get("/admin/requests"); r.status != http.StatusSeeOther || !strings.HasPrefix(r.header.Get("Location"), "/second-factor/setup") {
		t.Fatal("they aren't asked to set it up again")
	}
	if n := n(s, `SELECT count(*) FROM audit_log WHERE action = 'second_factor.reset' AND actor = ? AND subjects = json_array(?)`, patUID, annUID); n != 1 {
		t.Fatal("not audited as the admin's")
	}

	// A code given longer ago sends the admin to give it again first.
	ann.setUpSecondFactor("ann@example.org")
	s.Clock.Advance(11 * time.Minute)
	page = pat.get("/admin/people/" + annUID)
	if strings.Contains(page.body, "Reset Ann Admin&#39;s second factor?") || !strings.Contains(page.body, `href="/second-factor?next=%2Fadmin%2Fpeople%2F`+annUID+`%23second-factor"`) {
		t.Fatal("offered without a fresh code")
	}
	r = pat.post("/admin/people/"+annUID, "/admin/people/"+annUID+"/second-factor/reset", nil)
	if r.status != http.StatusSeeOther || !strings.HasPrefix(r.header.Get("Location"), askCode) || n(s, `SELECT count(*) FROM second_factors WHERE live_at IS NOT NULL`) != 2 {
		t.Fatalf("reset with a stale code: %d %s", r.status, r.header.Get("Location"))
	}
}

// R73: a code given for one second factor counts for nothing once it is
// gone. Removed and made an admin again, Ann sets it up in a new browser;
// her old browser, which gave the old one's code, is asked again.
func TestAnOldCodeDoesNotCountForANewSecondFactor(t *testing.T) {
	s := newSite(t)
	pat := s.finishSetup()
	old := s.admin(pat, "Ann Admin", "ann@example.org")
	old.setUpSecondFactor("ann@example.org")
	uid := personUID(s, "ann@example.org")
	pat.post("/admin/people/"+uid, "/admin/people/"+uid+"/admin/remove", nil)
	s.Clock.Advance(time.Minute)
	pat.post("/admin/people/"+uid, "/admin/people/"+uid+"/admin/make", nil)
	if r := old.get("/admin/people"); r.status != http.StatusSeeOther || !strings.HasPrefix(r.header.Get("Location"), "/second-factor/setup") {
		t.Fatal("made an admin again, the old browser isn't asked to set it up")
	}
	s.sessionFor("ann@example.org").setUpSecondFactor("ann@example.org")
	if r := old.get("/admin/people"); r.status != http.StatusSeeOther || !strings.HasPrefix(r.header.Get("Location"), askCode) {
		t.Fatalf("the old browser's code counted for the new second factor: %d %s", r.status, r.header.Get("Location"))
	}
}

// A restore ends every session, so no session from the backup carries a
// code into the restored site: signing in again asks for it.
func TestARestoreLeavesNoCodeGiven(t *testing.T) {
	s := newSite(t)
	pat := s.finishSetup()
	ctx := context.Background()
	m, err := backup.Take(ctx, s.Exec, s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := backup.Restore(ctx, s.Exec, s.Dir, m.Name); err != nil {
		t.Fatal(err)
	}
	if r := pat.get("/admin/people"); r.status == http.StatusOK {
		t.Fatal("a session from before the restore still opens the admin pages")
	}
	if n := n(s, `SELECT count(*) FROM sessions WHERE ended_at IS NULL`); n != 0 {
		t.Fatalf("%d sessions live after the restore", n)
	}
	if r := s.sessionFor("pat@cloverdale.example").get("/admin/people"); r.status != http.StatusSeeOther || !strings.HasPrefix(r.header.Get("Location"), askCode) {
		t.Fatal("signed in again after the restore, the code isn't asked for")
	}
}

// The secret is sealed: neither it nor the recovery codes are in the
// database file or its log in the clear, in an audit row, or in the
// server's log.
func TestTheSecretIsSealed(t *testing.T) {
	env := testenv.New(t)
	var logs bytes.Buffer
	env.Log = slog.New(slog.NewTextHandler(&logs, nil))
	s := newSiteOn(t, env)
	pat := s.finishSetup()
	const email = "pat@cloverdale.example"
	b := s.sessionFor(email)
	b.enter(s.recovery[email][0])
	b.enter(s.wrongCode(email))
	pat.post("/admin/second-factor", "/admin/second-factor/recovery", nil)
	secret := s.secrets[email]
	text := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(secret)
	var files []byte
	for _, suffix := range []string{"", "-wal"} {
		b, err := os.ReadFile(s.Path + suffix)
		if err != nil && suffix == "" {
			t.Fatal(err)
		}
		files = append(files, b...)
	}
	var audit string
	s.Writer.QueryRow(`SELECT group_concat(action || subjects || details, ' ') FROM audit_log`).Scan(&audit)
	for what, in := range map[string]string{"the database": string(files), "the audit log": audit, "the server's log": logs.String()} {
		for _, leak := range append([]string{string(secret), text, text[:16]}, s.recovery[email]...) {
			if strings.Contains(in, leak) || strings.Contains(in, strings.ReplaceAll(leak, "-", "")) {
				t.Errorf("%s holds %q", what, leak)
			}
		}
	}
	if !strings.Contains(audit, "second_factor.live") {
		t.Fatal("no audit row to check")
	}
}

// A member's site is as it was: no code is asked for, and the second
// factor's pages are missing to them.
func TestAMembersExperienceIsUnchanged(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	for _, path := range []string{"/", "/groups", "/calendar", "/notices", "/profile", "/email"} {
		r := mia.get(path)
		if r.status != http.StatusOK || strings.Contains(r.body, "second factor") || strings.Contains(r.body, "authenticator") {
			t.Errorf("%s: %d", path, r.status)
		}
	}
	for _, path := range []string{"/second-factor", "/second-factor/setup", "/admin/second-factor", "/admin/requests"} {
		if r := mia.get(path); r.status != http.StatusNotFound {
			t.Errorf("GET %s: %d", path, r.status)
		}
	}
	for _, path := range []string{"/second-factor", "/second-factor/setup", "/second-factor/setup/confirm"} {
		if r := mia.post("/profile", path, url.Values{"code": {"123456"}}); r.status != http.StatusNotFound {
			t.Errorf("POST %s: %d", path, r.status)
		}
	}
	if n := n(s, `SELECT count(*) FROM second_factors WHERE person_id = (SELECT id FROM people WHERE email = 'mia@example.org')`); n != 0 {
		t.Fatal("a member started a second factor")
	}
	if r := s.browser().get("/second-factor"); r.status != http.StatusSeeOther || r.header.Get("Location") != "/signin" {
		t.Fatal("signed out, the code's page")
	}
}

// After the code, the admin goes back to a page on this site and nowhere
// else.
func TestTheCodeGoesBackToThisSiteOnly(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	for next, want := range map[string]string{
		"/admin/people?q=Mia#x":     "/admin/people?q=Mia#x",
		"//evil.example/x":          "/admin/requests",
		"https://evil.example/":     "/admin/requests",
		`/\evil.example`:            "/admin/requests",
		"javascript:alert(1)":       "/admin/requests",
		"evil.example":              "/admin/requests",
		"/%2F%2Fevil.example":       "/%2F%2Fevil.example",
		"http:/evil.example":        "/admin/requests",
		"/admin/people\r\nX-Evil:1": "/admin/requests",
	} {
		b := s.sessionFor("pat@cloverdale.example")
		r := b.post("/profile", "/second-factor", url.Values{"code": {s.code("pat@cloverdale.example")}, "next": {next}})
		if r.status != http.StatusSeeOther || r.header.Get("Location") != want {
			t.Errorf("next %q: %d %q", next, r.status, r.header.Get("Location"))
		}
	}
}
