package app_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"fold/internal/accounts"
	"fold/internal/events"
	"fold/internal/groups"
	"fold/internal/notices"
	"fold/internal/write"
)

var (
	confirmPattern = regexp.MustCompile(`/l/([A-Za-z0-9_-]{43})`)
	managePattern  = regexp.MustCompile(`/g/([A-Za-z0-9_-]{43})`)
)

func guestForm(name, email string) url.Values {
	return url.Values{"name": {name}, "email": {email}, "adult": {"yes"}}
}

// publicDate is a public group's one-off supper on Tuesday, December 1,
// with an optional seat limit, and the admin's browser.
func publicDate(t *testing.T, seats string) (*site, *browser, string, string) {
	s := newSite(t)
	admin := s.finishSetup()
	group := s.start(admin, "Supper Club", "public")
	f := eventForm("Supper", "2026-12-01", "18:00", "once")
	if seats != "" {
		f.Set("seats", seats)
	}
	uid := s.schedule(admin, group, f)
	return s, admin, uid, firstDate(admin.get("/events/" + uid).body)
}

func (b *browser) rsvp(date, name, email string) resp {
	b.s.t.Helper()
	return b.post("/dates/"+date+"/guest", "/dates/"+date+"/guest", guestForm(name, email))
}

func (s *site) confirmLink(addr string) string {
	s.t.Helper()
	m, ok := s.outbox.LatestTo(addr)
	if !ok {
		s.t.Fatalf("no email to %s", addr)
	}
	l := confirmPattern.FindStringSubmatch(m.Text)
	if l == nil {
		s.t.Fatalf("no confirm link in %q", m.Text)
	}
	return l[1]
}

var csrfValue = regexp.MustCompile(`value="[A-Za-z0-9_-]{43}"`)

func stripTokens(body string) string { return csrfValue.ReplaceAllString(body, "") }

// The guest form answers alike for a new address, a member, a guest, a waiting
// request and a turned-off account, and when a limit is reached; every address
// gets the same row, job and email shape.
func TestGuestFormGivesOneAnswer(t *testing.T) {
	s, admin, _, date := publicDate(t, "")
	s.member("Mia Member", "mia@example.org")
	s.Writer.Exec(`INSERT INTO people (uid, name, email, status, created_at, updated_at) VALUES
		('g1', 'Gus Guest', 'gus@example.org', 'guest', 0, 0), ('w1', 'Wes Waiting', 'wes@example.org', 'pending', 0, 0),
		('d1', 'Dee Off', 'dee@example.org', 'disabled', 0, 0)`)
	people := s.Count(t, `SELECT count(*) FROM people`)
	addrs := []string{"new@example.org", "mia@example.org", "gus@example.org", "wes@example.org", "dee@example.org"}
	var first string
	for _, a := range addrs {
		r := s.browser().rsvp(date, "Zorro Typed", a)
		body := strings.ReplaceAll(stripTokens(between(r.body, "<main", "</main>")), a, "ADDR")
		if r.status != http.StatusOK || !strings.Contains(body, "Check your email") {
			t.Fatalf("%s: %d", a, r.status)
		}
		if first == "" {
			first = body
		} else if body != first {
			t.Errorf("%s answered differently", a)
		}
	}
	s.work()
	if n := s.Count(t, `SELECT count(*) FROM links WHERE purpose = 'guest'`); n != len(addrs) {
		t.Fatalf("%d confirm links for %d addresses", n, len(addrs))
	}
	if s.Count(t, `SELECT count(*) FROM people`) != people || s.Count(t, `SELECT count(*) FROM answers`) != 0 {
		t.Fatal("a person or an answer exists before anyone confirmed")
	}
	var mail string
	for _, a := range addrs {
		m, ok := s.outbox.LatestTo(a)
		if !ok {
			t.Fatalf("no email to %s", a)
		}
		text := confirmPattern.ReplaceAllString(m.Text, "LINK")
		if strings.Contains(text, "Zorro") {
			t.Fatal("the confirm email carries what the stranger typed")
		}
		if mail == "" {
			mail = m.Subject + text
		} else if m.Subject+text != mail {
			t.Errorf("%s got a different email", a)
		}
	}
	// A limit answers with the same page.
	b := s.browser()
	for i := 0; i < 25; i++ {
		r := b.rsvp(date, "Someone", "flood@example.org")
		if r.status != http.StatusOK || !strings.Contains(r.body, "Check your email") {
			t.Fatalf("request %d: %d", i, r.status)
		}
	}
	s.work()
	if n := s.Count(t, `SELECT count(*) FROM links WHERE purpose = 'guest'`); n != len(addrs)+1 {
		t.Fatalf("%d links; the same address and date replace each other", n)
	}
	_ = admin
}

func TestGuestFormChecksFirst(t *testing.T) {
	s, _, _, date := publicDate(t, "")
	s.member("Mia Member", "mia@example.org")
	for _, f := range []url.Values{
		guestForm("Mi\x00a", "mia@example.org"), guestForm("Mi\x00a", "nobody@example.org"),
		guestForm("Mia\r\nBcc: all@example.org", "mia@example.org"), guestForm(strings.Repeat("a", 101), "mia@example.org"),
		guestForm("Mia", "mia@example.org\r\nBcc: x@example.org"), {"name": {"Mia"}, "email": {"mia@example.org"}},
	} {
		r := s.browser().post("/dates/"+date+"/guest", "/dates/"+date+"/guest", f)
		if r.status != http.StatusUnprocessableEntity || !strings.Contains(r.body, "Check these, then try again") {
			t.Errorf("%q: %d", f, r.status)
		}
	}
	s.work()
	if n := s.Count(t, `SELECT count(*) FROM links WHERE purpose = 'guest'`); n != 0 {
		t.Fatalf("%d links from bad forms", n)
	}
}

// The confirm link is one click in the browser that asked and a button anywhere
// else; it works once, within 24 hours, and its row is gone after use or expiry.
// Using it makes the guest, answers Going, signs them in, and emails a manage
// link.
func TestConfirmLink(t *testing.T) {
	s, _, _, date := publicDate(t, "")
	asker := s.browser()
	asker.rsvp(date, "Gina Guest", "gina@example.org")
	s.work()
	tok := s.confirmLink("gina@example.org")
	other := s.browser()
	if m := latestMailTo(t, s, "gina@example.org"); strings.Contains(m.Text, "waitlist") {
		t.Error("an unlimited event's confirmation email should not mention the waitlist")
	}
	if r := other.get("/l/" + tok); r.status != http.StatusOK || !strings.Contains(r.body, "Confirm my RSVP") || strings.Contains(r.body, "waitlist") {
		t.Fatalf("another browser: %d", r.status)
	}
	if s.Count(t, `SELECT count(*) FROM people WHERE email = 'gina@example.org'`) != 0 {
		t.Fatal("opening the link elsewhere made a person")
	}
	r := asker.get("/l/" + tok)
	if loc := r.header.Get("Location"); loc != "/dates/"+date+"?done=guest" {
		t.Fatalf("one click in the asking browser: %d %s", r.status, loc)
	}
	if s.Count(t, `SELECT count(*) FROM people p JOIN answers a ON a.person_id = p.id WHERE p.email = 'gina@example.org' AND p.status = 'guest' AND a.status = 'going'`) != 1 {
		t.Fatal("no guest going")
	}
	if s.Count(t, `SELECT count(*) FROM links WHERE purpose = 'guest'`) != 0 {
		t.Fatal("the confirm link's row survived its use")
	}
	page := asker.get("/dates/" + date + "?done=guest")
	if !strings.Contains(page.body, "We&#39;ve emailed you a link") || !strings.Contains(page.body, "Cancel my RSVP") || !strings.Contains(page.body, "Gina Guest, guest") {
		t.Fatalf("the date page for the guest: %s", between(page.body, "<header", "</section>"))
	}
	if r := other.post("/signin", "/l/"+tok, nil); !strings.Contains(r.body, "This link no longer works") {
		t.Fatal("the link worked twice")
	}
	// The audit rows name the date and the person by id, never what was typed.
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action IN ('guest.request', 'guest.confirm')`); n != 2 {
		t.Fatalf("%d audit rows for a request and a confirm", n)
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action LIKE 'guest.%' AND (subjects || details) LIKE '%gina%'`); n != 0 {
		t.Fatal("an audit row carries the guest's name or address")
	}
	s.work()
	m, _ := s.outbox.LatestTo("gina@example.org")
	if !strings.Contains(m.Text, "You're going to") || managePattern.FindString(m.Text) == "" {
		t.Fatalf("the going email: %q", m.Text)
	}
	// A link left a day expires, and the cleanup deletes it with its sealed address.
	s.browser().rsvp(date, "Late Larry", "larry@example.org")
	s.work()
	late := s.confirmLink("larry@example.org")
	s.Clock.Advance(25 * time.Hour)
	if r := s.browser().post("/signin", "/l/"+late, nil); !strings.Contains(r.body, "This link no longer works") {
		t.Fatal("an expired link worked")
	}
	if err := accounts.CleanupLinks(s.Exec)(context.Background(), write.Job{}); err != nil {
		t.Fatal(err)
	}
	if s.Count(t, `SELECT count(*) FROM links WHERE purpose = 'guest'`) != 0 {
		t.Fatal("an expired confirm link was kept")
	}
}

func TestConfirmRechecksTheDate(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(s *site, admin *browser, event, date string)
	}{
		{"made church only", func(s *site, _ *browser, event, _ string) {
			s.Writer.Exec(`UPDATE events SET visibility = 'church' WHERE uid = ?`, event)
		}},
		{"cancelled", func(s *site, admin *browser, _, date string) {
			admin.post("/dates/"+date, "/dates/"+date+"/cancel", nil)
		}},
		{"ended", func(s *site, _ *browser, _, _ string) { s.Clock.Set(time.Date(2026, 12, 2, 6, 0, 0, 0, time.UTC)) }}, // the asking was the day before
	} {
		t.Run(c.name, func(t *testing.T) {
			s, admin, event, date := publicDate(t, "")
			s.Clock.Set(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
			b := s.browser()
			b.rsvp(date, "Gina Guest", "gina@example.org")
			s.work()
			tok := s.confirmLink("gina@example.org")
			c.change(s, admin, event, date)
			r := b.get("/l/" + tok)
			if !strings.Contains(r.body, "isn&#39;t taking RSVPs now") || !strings.Contains(between(r.body, "<main", "</main>"), `href="/calendar"`) {
				t.Fatalf("%d %s", r.status, between(r.body, "<main", "</main>"))
			}
			if s.Count(t, `SELECT count(*) FROM people WHERE email = 'gina@example.org'`)+s.Count(t, `SELECT count(*) FROM links WHERE purpose = 'guest'`) != 0 {
				t.Fatal("something was kept")
			}
		})
	}
}

func TestConfirmForAnExistingAccount(t *testing.T) {
	s, admin, _, date := publicDate(t, "")
	mia := s.member("Mia Member", "mia@example.org")
	_ = mia
	b := s.browser()
	b.rsvp(date, "Not Mia", "mia@example.org")
	s.work()
	b.get("/l/" + s.confirmLink("mia@example.org"))
	if s.Count(t, `SELECT count(*) FROM answers a JOIN people p ON p.id = a.person_id WHERE p.email = 'mia@example.org' AND a.status = 'going' AND p.name = 'Mia Member' AND p.status = 'active'`) != 1 {
		t.Fatal("a member's address didn't answer as the member, or the typed name replaced theirs")
	}
	rob := s.member("Rob Removed", "rob@example.org")
	group := strings.TrimPrefix(between(admin.get("/dates/"+date).body, `href="/groups/`, `"`), "")
	rob.post("/groups/"+group, "/groups/"+group+"/join", nil)
	admin.post("/groups/"+group+"/members", "/groups/"+group+"/members/"+s.uidOf("rob@example.org")+"/remove", nil)
	s.Writer.Exec(`INSERT INTO people (uid, name, email, status, created_at, updated_at) VALUES ('d1', 'Dee Off', 'dee@example.org', 'disabled', 0, 0)`)
	for _, a := range []string{"rob@example.org", "dee@example.org"} {
		b := s.browser()
		b.rsvp(date, "Someone", a)
		s.work()
		r := b.get("/l/" + s.confirmLink(a))
		if !strings.Contains(r.body, "Your RSVP could not be saved") || r.header.Get("Set-Cookie") != "" && strings.Contains(r.header.Get("Set-Cookie"), "session=") && !strings.Contains(r.header.Get("Set-Cookie"), "Max-Age=0") {
			t.Fatalf("%s: %s", a, between(r.body, "<main", "</main>"))
		}
		if s.Count(t, `SELECT count(*) FROM answers a JOIN people p ON p.id = a.person_id WHERE p.email = ?`, a) != 0 {
			t.Fatalf("%s answered", a)
		}
	}
}

func TestAGuestIsSignedOutElsewhere(t *testing.T) {
	s, admin, _, date := publicDate(t, "")
	church := s.start(admin, "Elders", "church")
	churchEvent := s.schedule(admin, church, func() url.Values {
		f := eventForm("Elders meeting", "2026-12-02", "19:00", "once")
		f.Set("visibility", "church")
		return f
	}())
	churchDate := firstDate(admin.get("/events/" + churchEvent).body)
	g := s.browser()
	g.rsvp(date, "Gina Guest", "gina@example.org")
	s.work()
	g.get("/l/" + s.confirmLink("gina@example.org"))
	for path, want := range map[string]int{
		"/dates/" + churchDate:           http.StatusNotFound,
		"/groups/" + church:              http.StatusNotFound,
		"/groups/" + church + "/members": http.StatusNotFound,
		"/admin/requests":                http.StatusNotFound,
		"/admin/people":                  http.StatusNotFound,
		"/groups/new":                    http.StatusSeeOther,
		"/profile":                       http.StatusSeeOther,
	} {
		if r := g.get(path); r.status != want {
			t.Errorf("%s: %d, want %d", path, r.status, want)
		}
	}
	if r := g.get("/groups"); strings.Contains(r.body, "Elders") {
		t.Error("a guest finds a church-only group")
	}
	if r := g.get("/notices"); r.status != http.StatusOK {
		t.Errorf("a guest's notices: %d", r.status)
	}
	if r := g.get("/"); !strings.Contains(r.body, "Your RSVPs") || !strings.Contains(r.body, "Supper") ||
		!strings.Contains(r.body, "Room 4 &amp; the hall") || !strings.Contains(r.body, `class="cal-label">Going</span>`) {
		t.Error("a guest's home should show their public meeting, place and saved reply")
	}
	// A date since made church only drops out of their list and hides.
	s.Writer.Exec(`UPDATE events SET visibility = 'church' WHERE title = 'Supper'`)
	if r := g.get("/"); strings.Contains(r.body, "Supper") || strings.Contains(r.body, "Room 4") {
		t.Error("a guest's list shows a church-only date")
	}
	if r := g.get("/dates/" + date); r.status != http.StatusNotFound {
		t.Errorf("a guest sees a church-only date: %d", r.status)
	}
	visitor := s.browser()
	hidden := visitor.post("/signin", "/dates/"+date+"/withdraw", nil)
	missing := visitor.post("/signin", "/dates/missing/withdraw", nil)
	if hidden.status != http.StatusNotFound || missing.status != http.StatusNotFound || hidden.body != missing.body {
		t.Error("a signed-out cancellation reveals a hidden date")
	}
	s.Writer.Exec(`UPDATE events SET visibility = 'public' WHERE title = 'Supper'`)
	// Joining, starting a group and editing a profile are refused.
	public := between(admin.get("/dates/"+date).body, `href="/groups/`, `"`)
	g.post("/groups/"+public, "/groups/"+public+"/join", nil)
	if s.Count(t, `SELECT count(*) FROM memberships m JOIN people p ON p.id = m.person_id WHERE p.email = 'gina@example.org'`) != 0 {
		t.Fatal("a guest joined a group")
	}
	var token string
	for _, c := range g.c.Jar.Cookies(mustURL(s.srv.URL)) {
		if strings.HasSuffix(c.Name, "session") {
			token = c.Value
		}
	}
	err := s.Exec.Run(context.Background(), write.Session(accounts.Hash(token)), accounts.EditName{Name: "Hacked", Version: 1})
	if !errors.Is(err, write.ErrNotAllowed) {
		t.Fatalf("a guest edited a profile: %v", err)
	}
}

func mustURL(s string) *url.URL {
	u, _ := url.Parse(s)
	return u
}

// The manage link shows the date and a Cancel; Cancel takes the answer back and
// revokes the link; every link that does not work answers alike, and it dies
// when the date ends. It never signs anyone in.
func TestManageLink(t *testing.T) {
	s, _, _, date := publicDate(t, "")
	b := s.browser()
	b.rsvp(date, "Gina Guest", "gina@example.org")
	s.work()
	b.get("/l/" + s.confirmLink("gina@example.org"))
	s.work()
	m, _ := s.outbox.LatestTo("gina@example.org")
	tok := managePattern.FindStringSubmatch(m.Text)[1]
	stranger := s.browser()
	r := stranger.get("/g/" + tok)
	if r.status != http.StatusOK || !strings.Contains(r.body, "Cancel my RSVP") || !strings.Contains(r.body, "Supper") || strings.Contains(r.body, "maps") {
		t.Fatalf("manage page: %d", r.status)
	}
	if !strings.Contains(r.body, `src="/static/covers/meal.png?v=`) || strings.Contains(r.body, `property="og:`) {
		t.Error("a valid management link should have the same supper cover but no public preview")
	}
	if strings.Contains(r.header.Get("Set-Cookie"), "session=") || !strings.Contains(r.header.Get("Cache-Control"), "no-store") || r.header.Get("Referrer-Policy") != "same-origin" {
		t.Fatal("the manage page signs someone in, or may be cached or leak its address")
	}
	dead := func(path string) resp { return s.browser().get(path) }
	unknown := dead("/g/" + strings.Repeat("A", 43))
	if strings.Contains(unknown.body, "/static/covers/") || strings.Contains(unknown.body, `property="og:`) {
		t.Error("an unusable management link must not reveal any invitation artwork")
	}
	// An unknown link says only that it no longer works.
	if !strings.Contains(unknown.body, "This link no longer works") || !strings.Contains(between(unknown.body, "<main", "</main>"), `href="/calendar"`) || strings.Contains(unknown.body, "RSVP as a guest again") {
		t.Errorf("an unknown link says %q", between(unknown.body, "<main", "</main>"))
	}
	s.browser().rsvp(date, "Zed", "zed@example.org")
	s.work()
	for name, got := range map[string]resp{"short": dead("/g/abc"), "a confirm token": dead("/g/" + s.confirmLink("zed@example.org"))} {
		if got.status != unknown.status || stripTokens(got.body) != stripTokens(unknown.body) {
			t.Errorf("%s answers differently from an unknown link", name)
		}
	}
	// Once the event is church only, the link shows nothing of it.
	s.Writer.Exec(`UPDATE events SET visibility = 'church'`)
	if got := dead("/g/" + tok); got.status != unknown.status || stripTokens(got.body) != stripTokens(unknown.body) {
		t.Error("a manage link shows a church-only date")
	}
	s.Writer.Exec(`UPDATE events SET visibility = 'public'`)
	// A manage token never signs anyone in: at /l/ it is an unknown link.
	unknownL := s.browser().get("/l/" + strings.Repeat("A", 43))
	for _, got := range []resp{s.browser().get("/l/" + tok), s.browser().post("/signin", "/l/"+tok, nil)} {
		if got.status != unknownL.status || stripTokens(got.body) != stripTokens(unknownL.body) || strings.Contains(got.header.Get("Set-Cookie"), "session=") {
			t.Error("a manage token at /l/ answers differently from an unknown link, or signs in")
		}
	}
	if r := stranger.post("/g/"+tok, "/g/"+tok, url.Values{"action": {"cancel"}}); !strings.Contains(r.body, "Your RSVP is cancelled") {
		t.Fatalf("cancel: %s", between(r.body, "<main", "</main>"))
	}
	if s.Count(t, `SELECT count(*) FROM answers WHERE status = 'cancelled'`) != 1 {
		t.Fatal("the answer wasn't taken back")
	}
	// Revoked with the date still open to guests, it says how to RSVP again.
	if got := dead("/g/" + tok); got.status != unknown.status || !strings.Contains(got.body, "RSVP as a guest again from the date&#39;s page") || !strings.Contains(got.body, `href="/dates/`+date+`"`) {
		t.Errorf("a revoked link says %q", between(got.body, "<main", "</main>"))
	}
	// Answer again, and the new link dies when the date ends.
	b.post("/dates/"+date, "/dates/"+date+"/answer", url.Values{"answer": {"going"}, "scope": {"date"}})
	var tok2 string
	if err := s.Exec.Run(context.Background(), write.System(), manageFor{email: "gina@example.org", out: &tok2}); err != nil {
		t.Fatal(err)
	}
	if r := dead("/g/" + tok2); r.status != http.StatusOK {
		t.Fatalf("a new manage link: %d", r.status)
	}
	s.Clock.Set(time.Date(2026, 12, 2, 6, 0, 0, 0, time.UTC))
	if got := dead("/g/" + tok2); got.status != unknown.status || stripTokens(got.body) != stripTokens(unknown.body) {
		t.Error("a link for an ended date answers differently from an unknown one")
	}
}

// A manage link that died with its RSVP still standing, as after a
// restore, says to RSVP as a guest again from the date's page; doing so,
// with the same email, keeps the one person and their answer and sends a
// link that works. Once the date is no longer public, or is over, it says
// only that the link no longer works, as an unknown one does.
func TestDeadManageLinkAsksForANewOne(t *testing.T) {
	s, _, _, date := publicDate(t, "")
	b := s.browser()
	b.rsvp(date, "Gina Guest", "gina@example.org")
	s.work()
	b.get("/l/" + s.confirmLink("gina@example.org"))
	s.work()
	m, _ := s.outbox.LatestTo("gina@example.org")
	old := managePattern.FindStringSubmatch(m.Text)[1]
	s.Writer.Exec(`UPDATE links SET cancelled_at = 1 WHERE purpose = 'manage'`)
	unknown := s.browser().get("/g/" + strings.Repeat("A", 43))
	if r := s.browser().get("/g/" + old); !strings.Contains(r.body, "RSVP as a guest again from the date&#39;s page, with the same email") || !strings.Contains(r.body, `href="/dates/`+date+`"`) {
		t.Fatalf("the dead link: %s", between(r.body, "<main", "</main>"))
	}
	s.Writer.Exec(`UPDATE events SET visibility = 'church'`)
	if r := s.browser().get("/g/" + old); r.status != unknown.status || stripTokens(r.body) != stripTokens(unknown.body) {
		t.Error("a dead link for a date no longer public answers differently from an unknown one")
	}
	s.Writer.Exec(`UPDATE events SET visibility = 'public'`)
	again := s.browser()
	if r := again.get("/dates/" + date); !strings.Contains(r.body, "RSVP as a guest") {
		t.Fatal("the date's page doesn't offer the guest RSVP")
	}
	again.rsvp(date, "Gina Guest", "gina@example.org")
	s.work()
	again.get("/l/" + s.confirmLink("gina@example.org"))
	s.work()
	m, _ = s.outbox.LatestTo("gina@example.org")
	tok := managePattern.FindStringSubmatch(m.Text)[1]
	if r := s.browser().get("/g/" + tok); tok == old || r.status != http.StatusOK || !strings.Contains(r.body, "Cancel my RSVP") {
		t.Fatalf("the new link: %d", r.status)
	}
	if s.Count(t, `SELECT count(*) FROM people WHERE email = 'gina@example.org'`) != 1 || s.Count(t, `SELECT count(*) FROM answers WHERE status = 'going'`) != 1 {
		t.Fatal("asking again made a second person or answer")
	}
	s.Clock.Set(time.Date(2026, 12, 2, 6, 0, 0, 0, time.UTC))
	if r := s.browser().get("/g/" + old); r.status != unknown.status || stripTokens(r.body) != stripTokens(unknown.body) {
		t.Error("a dead link for a date that is over answers differently from an unknown one")
	}
}

type manageFor struct {
	email string
	out   *string
}

func (manageFor) Action() string { return "test.manage" }
func (c manageFor) Apply(tx *write.Tx) error {
	var person, date int64
	if err := tx.QueryRow(`SELECT a.person_id, a.date_id FROM answers a JOIN people p ON p.id = a.person_id WHERE p.email = ?`, c.email).Scan(&person, &date); err != nil {
		return err
	}
	_, tok, err := notices.ManageLink(tx, person, date)
	*c.out = tok
	return err
}

// Seats and the waitlist apply to guests, who can cancel only their own.
func TestGuestsWaitAndCancelTheirOwn(t *testing.T) {
	s, admin, _, date := publicDate(t, "1")
	answer(admin, date, "going", "date")
	g := s.browser()
	sent := g.rsvp(date, "Gina Guest", "gina@example.org")
	s.work()
	token := s.confirmLink("gina@example.org")
	email := latestMailTo(t, s, "gina@example.org")
	for _, step := range []string{sent.body, email.Text} {
		if !strings.Contains(step, "join the waitlist") {
			t.Error("confirmation should explain that a full event means joining the waitlist")
		}
	}
	g.get("/l/" + token)
	if s.Count(t, `SELECT count(*) FROM answers WHERE status = 'waiting'`) != 1 {
		t.Fatal("a guest on a full date isn't waiting")
	}
	s.work()
	if m, _ := s.outbox.LatestTo("gina@example.org"); !strings.Contains(m.Text, "you're on the waitlist") {
		t.Fatalf("the going email for a waiting guest: %q", m.Text)
	}
	if r := g.get("/dates/" + date); !strings.Contains(r.body, "You&#39;re on the waitlist, number 1.") {
		t.Fatal("the guest doesn't see their place")
	}
	// A seat frees: the guest moves up, and their email carries a manage link.
	answer(admin, date, "cant", "date")
	s.work()
	m, _ := s.outbox.LatestTo("gina@example.org")
	if !strings.Contains(m.Text, "A seat opened") || managePattern.FindString(m.Text) == "" {
		t.Fatalf("the moved-up email: %q", m.Text)
	}
	// Another guest can't cancel Gina's answer.
	h := s.browser()
	h.rsvp(date, "Hal Guest", "hal@example.org")
	s.work()
	h.get("/l/" + s.confirmLink("hal@example.org"))
	h.post("/dates/"+date, "/dates/"+date+"/withdraw", nil)
	h.post("/dates/"+date, "/dates/"+date+"/withdraw", nil)
	if s.Count(t, `SELECT count(*) FROM answers a JOIN people p ON p.id = a.person_id WHERE p.email = 'gina@example.org' AND a.status = 'going'`) != 1 {
		t.Fatal("someone else's cancel reached Gina's answer")
	}
	if r := g.post("/dates/"+date, "/dates/"+date+"/withdraw", nil); r.header.Get("Location") != "/dates/"+date+"?done=guest-cancelled" {
		t.Fatalf("the guest's own cancel: %s", r.header.Get("Location"))
	}
	// A member's form can't cancel; a member's answer can't be made a guest's.
	if r := admin.post("/dates/"+date, "/dates/"+date+"/withdraw", nil); r.status != http.StatusNotFound {
		t.Fatalf("a member used the guest cancel: %d", r.status)
	}
}

// A guest who asks for an account stays a guest with their answers until
// an admin decides; approving makes them a member, declining keeps them a
// guest.
func TestAGuestAsksForAnAccount(t *testing.T) {
	s, admin, _, date := publicDate(t, "")
	g := s.browser()
	g.rsvp(date, "Gina Guest", "gina@example.org")
	s.work()
	g.get("/l/" + s.confirmLink("gina@example.org"))
	s.browser().post("/request", "/request", url.Values{"name": {"Someone Else"}, "email": {"gina@example.org"}, "age": {"adult"}})
	s.work()
	if r := admin.get("/admin/requests"); !strings.Contains(r.body, "Gina Guest") {
		t.Fatal("the guest's ask isn't waiting for an admin")
	}
	uid := s.uidOf("gina@example.org")
	admin.post("/admin/requests", "/admin/requests/"+uid+"/approve", nil)
	if s.Count(t, `SELECT count(*) FROM people p JOIN answers a ON a.person_id = p.id WHERE p.uid = ? AND p.status = 'active' AND p.name = 'Gina Guest' AND a.status = 'going'`, uid) != 1 {
		t.Fatal("approving didn't make a member with their answers")
	}
	h := s.browser()
	h.rsvp(date, "Hal Guest", "hal@example.org")
	s.work()
	h.get("/l/" + s.confirmLink("hal@example.org"))
	s.browser().post("/request", "/request", url.Values{"name": {"Hal"}, "email": {"hal@example.org"}, "age": {"adult"}})
	s.work()
	admin.post("/admin/requests", "/admin/requests/"+s.uidOf("hal@example.org")+"/decline", nil)
	if s.Count(t, `SELECT count(*) FROM people p JOIN answers a ON a.person_id = p.id WHERE p.email = 'hal@example.org' AND p.status = 'guest' AND p.requested_at IS NULL`) != 1 {
		t.Fatal("declining a guest's ask didn't leave them a guest with their answer")
	}
}

func TestAGuestSignsInByLink(t *testing.T) {
	s, _, _, date := publicDate(t, "")
	g := s.browser()
	g.rsvp(date, "Gina Guest", "gina@example.org")
	s.work()
	g.get("/l/" + s.confirmLink("gina@example.org"))
	b := s.browser()
	b.post("/signin", "/signin", url.Values{"email": {"gina@example.org"}})
	s.work()
	if r := b.get("/l/" + s.linkIn("gina@example.org")); r.header.Get("Location") != "/?welcome=1" {
		t.Fatalf("a guest's sign-in link: %d %s", r.status, r.header.Get("Location"))
	}
	if r := b.get("/"); !strings.Contains(r.body, "Your RSVPs") || !strings.Contains(r.body, "Supper") {
		t.Fatal("a signed-in guest doesn't see their RSVPs")
	}
}

// A restore cancels links rather than deleting them: a cancelled confirm
// link is refused and makes no person.
func TestACancelledConfirmLinkIsRefused(t *testing.T) {
	s, _, _, date := publicDate(t, "")
	b := s.browser()
	b.rsvp(date, "Gina Guest", "gina@example.org")
	s.work()
	tok := s.confirmLink("gina@example.org")
	s.Writer.Exec(`UPDATE links SET cancelled_at = 1 WHERE purpose = 'guest'`)
	if r := b.get("/l/" + tok); !strings.Contains(r.body, "This link no longer works") {
		t.Fatal("a cancelled confirm link worked")
	}
	if s.Count(t, `SELECT count(*) FROM people WHERE email = 'gina@example.org'`) != 0 {
		t.Fatal("a cancelled link made a person")
	}
}

func sessionOf(b *browser) write.ActorRef {
	for _, c := range b.c.Jar.Cookies(mustURL(b.s.srv.URL)) {
		if strings.HasSuffix(c.Name, "session") {
			return write.Session(accounts.Hash(c.Value))
		}
	}
	b.s.t.Fatal("no session")
	return write.ActorRef{}
}

// Through the executor a guest is refused what members do, and as the
// person acted on, nothing makes a guest a member, a leader or a successor.
func TestAGuestThroughTheExecutor(t *testing.T) {
	s, admin, event, date := publicDate(t, "")
	group := between(admin.get("/dates/"+date).body, `href="/groups/`, `"`)
	g := s.browser()
	g.rsvp(date, "Gina Guest", "gina@example.org")
	s.work()
	g.get("/l/" + s.confirmLink("gina@example.org"))
	gina := s.uidOf("gina@example.org")
	mia := s.member("Mia Member", "mia@example.org")
	mia.post("/groups/"+group, "/groups/"+group+"/join", nil)
	ctx, guest, boss := context.Background(), sessionOf(g), sessionOf(admin)
	once := events.Input{Title: "x", Visibility: "public", Pattern: events.Pattern{Start: "2026-12-10T10:00", Minutes: 60, Repeat: "once"}}
	for name, c := range map[string]write.Command{
		"join":              groups.Join{UID: group},
		"start a group":     &groups.Create{Name: "Mine", Visibility: "public"},
		"church-wide event": &events.Create{Input: once},
		"group event":       &events.Create{GroupUID: group, Input: once},
		"remove an answer":  &events.RemoveAnswer{DateUID: date, PersonUID: s.uidOf("mia@example.org")},
		"delete the event":  events.Delete{UID: event},
		"decide an account": accounts.DecideAccount{PersonUID: gina, Approve: true},
		"disable someone":   accounts.Disable{PersonUID: s.uidOf("mia@example.org")},
		"invite by name":    accounts.InviteByName{GroupUID: group, PersonUID: s.uidOf("mia@example.org")},
		"invite by email":   accounts.InviteByEmail{GroupUID: group, Name: "X", Email: "x@example.org"},
		"add to a group":    groups.Add{GroupUID: group, PersonUID: gina},
		"make a leader":     groups.SetRole{GroupUID: group, PersonUID: s.uidOf("mia@example.org"), Leader: true},
		"remove from group": groups.Remove{GroupUID: group, PersonUID: s.uidOf("mia@example.org")},
		"answer maybe":      &events.Answer{DateUID: date, Status: "maybe", Scope: "date"},
		"set a zone":        accounts.SetZone{Zone: "America/Boise"},
	} {
		if err := s.Exec.Run(ctx, guest, c); !errors.Is(err, write.ErrNotAllowed) {
			t.Errorf("a guest's %s: %v", name, err)
		}
	}
	for name, c := range map[string]write.Command{
		"add a guest":           groups.Add{GroupUID: group, PersonUID: gina},
		"make a guest a leader": groups.SetRole{GroupUID: group, PersonUID: gina, Leader: true},
		"remove a guest":        groups.Remove{GroupUID: group, PersonUID: gina},
		"invite a guest":        accounts.InviteByName{GroupUID: group, PersonUID: gina},
	} {
		if err := s.Exec.Run(ctx, boss, c); !errors.Is(err, write.ErrNotAllowed) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A guest can't take over a group from someone turned off; an admin can.
	mine := s.start(mia, "Mia's circle", "public")
	admin.post("/admin/groups", "/admin/groups/"+mine+"/approve", nil)
	miaUID := s.uidOf("mia@example.org")
	if err := s.Exec.Run(ctx, boss, accounts.Disable{PersonUID: miaUID, Successors: map[string]string{mine: gina}}); !errors.Is(err, write.ErrNotAllowed) {
		t.Fatalf("a guest as successor: %v", err)
	}
	if err := s.Exec.Run(ctx, boss, accounts.Disable{PersonUID: miaUID, Successors: map[string]string{mine: s.uidOf("pat@cloverdale.example")}}); err != nil {
		t.Fatalf("an admin as successor: %v", err)
	}
	if s.Count(t, `SELECT count(*) FROM memberships m JOIN people p ON p.id = m.person_id WHERE p.uid = ?`, gina) != 0 {
		t.Fatal("a guest got a membership")
	}
}

func (s *site) guestGoing(date, name, email string) *browser {
	s.t.Helper()
	g := s.browser()
	g.rsvp(date, name, email)
	s.work()
	g.get("/l/" + s.confirmLink(email))
	s.work()
	return g
}

func TestGuestsAreMarked(t *testing.T) {
	s, admin, event, date := publicDate(t, "")
	s.guestGoing(date, "Gina Guest", "gina@example.org")
	mia := s.member("Mia Member", "mia@example.org")
	tag := `Gina Guest <span class="tag">Guest</span>`
	if r := mia.get("/dates/" + date); !strings.Contains(r.body, tag) {
		t.Fatalf("a member doesn't see the guest marked: %s", between(r.body, `id="answer"`, "</section>"))
	}
	if r := admin.get("/dates/" + date); !strings.Contains(r.body, tag) {
		t.Fatal("those running it don't see the guest marked")
	}
	edit := "/events/" + event + "/edit"
	narrowed := editForm(eventForm("Supper", "2026-12-01", "18:00", "once"), "1")
	narrowed.Set("visibility", "church")
	if r := admin.post(edit, edit, narrowed); !strings.Contains(r.body, tag) {
		t.Fatalf("the visibility review list doesn't mark the guest: %s", between(r.body, "<main", "</main>"))
	}
}

func TestTakenOffIsEmailed(t *testing.T) {
	s, admin, _, date := publicDate(t, "")
	s.guestGoing(date, "Gina Guest", "gina@example.org")
	mia := s.member("Mia Member", "mia@example.org")
	answer(mia, date, "going", "date")
	sent := len(s.outbox.All())
	for _, who := range []string{"gina@example.org", "mia@example.org"} {
		admin.post("/dates/"+date, "/dates/"+date+"/people/"+s.uidOf(who)+"/remove", nil)
	}
	s.work()
	if len(s.outbox.All()) != sent+2 {
		t.Fatalf("%d emails for two removals, want two", len(s.outbox.All())-sent)
	}
	for _, who := range []string{"gina@example.org", "mia@example.org"} {
		m, _ := s.outbox.LatestTo(who)
		if !strings.Contains(m.Text, "took you off the list") || !strings.Contains(m.Text, "/dates/"+date) || m.Unsubscribe != "" || strings.Contains(m.Text, "/u/") {
			t.Fatalf("the email to %s: %q", who, m.Text)
		}
	}
}

func TestAdminsTurnAGuestOff(t *testing.T) {
	s, admin, _, date := publicDate(t, "1")
	s.guestGoing(date, "Gina Guest", "gina@example.org")
	mia := s.member("Mia Member", "mia@example.org")
	answer(mia, date, "going", "date")
	if r := admin.get("/admin/people?q=gina"); !strings.Contains(r.body, `Gina Guest</a> <span class="tag">Guest</span>`) {
		t.Fatalf("the people page: %s", between(r.body, "<ul", "</ul>"))
	}
	uid := s.uidOf("gina@example.org")
	if r := admin.get("/admin/people/" + uid); !strings.Contains(r.body, "Turn their account off") {
		t.Fatal("no way to turn a guest off")
	}
	if r := admin.post("/admin/people/"+uid, "/admin/people/"+uid+"/disable", nil); r.header.Get("Location") != "/admin/people/"+uid+"?done=disabled" {
		t.Fatalf("disable a guest: %d %s", r.status, r.header.Get("Location"))
	}
	if s.Count(t, `SELECT count(*) FROM answers a JOIN people p ON p.id = a.person_id WHERE p.email = 'mia@example.org' AND a.status = 'going'`) != 1 {
		t.Fatal("the next person didn't move up when the guest was turned off")
	}
	if r := admin.get("/dates/" + date); strings.Contains(r.body, "Gina Guest") {
		t.Fatal("a turned-off guest still shows as coming")
	}
	admin.post("/admin/people/"+uid, "/admin/people/"+uid+"/enable", nil)
	if s.Count(t, `SELECT count(*) FROM people WHERE uid = ? AND status = 'guest' AND disabled_from IS NULL`, uid) != 1 {
		t.Fatal("turned on again, a guest became something else")
	}
}

func TestAConfirmLinkIsDeletedAtExpiry(t *testing.T) {
	s, _, _, date := publicDate(t, "")
	s.browser().rsvp(date, "Gina Guest", "gina@example.org")
	s.work()
	s.Clock.Advance(accounts.LinkLife - time.Second)
	s.work()
	if s.Count(t, `SELECT count(*) FROM links WHERE purpose = 'guest'`) != 1 {
		t.Fatal("deleted early")
	}
	s.Clock.Advance(time.Second)
	s.work()
	if s.Count(t, `SELECT count(*) FROM links WHERE purpose = 'guest'`) != 0 {
		t.Fatal("the sealed row outlived its 24 hours")
	}
}

// A confirm row whose seal no longer opens is deleted when used, and reads
// as a used link.
func TestAnUnreadableConfirmLinkIsDeleted(t *testing.T) {
	s, _, _, date := publicDate(t, "")
	b := s.browser()
	b.rsvp(date, "Gina Guest", "gina@example.org")
	s.work()
	tok := s.confirmLink("gina@example.org")
	s.Writer.Exec(`UPDATE links SET sealed = x'00' WHERE purpose = 'guest'`)
	if r := s.browser().post("/signin", "/l/"+tok, nil); !strings.Contains(r.body, "This link no longer works") {
		t.Fatalf("%d %s", r.status, between(r.body, "<main", "</main>"))
	}
	if s.Count(t, `SELECT count(*) FROM links WHERE purpose = 'guest'`)+s.Count(t, `SELECT count(*) FROM people WHERE email = 'gina@example.org'`) != 0 {
		t.Fatal("an unreadable confirm link was kept, or made a person")
	}
}

// The guest lines after a confirm are for guests: a member's crafted
// address says nothing about an email they weren't sent.
func TestGuestLinesAreForGuests(t *testing.T) {
	_, admin, _, date := publicDate(t, "")
	answer(admin, date, "going", "date")
	if r := admin.get("/dates/" + date + "?done=guest"); strings.Contains(r.body, "We&#39;ve emailed you") {
		t.Fatal("a member is told of an email they weren't sent")
	}
}

// A leader's emailed invitation makes a guest a member, keeping their
// answers, with the invitation's own checks.
func TestAGuestAcceptsAnInvitation(t *testing.T) {
	s, admin, _, date := publicDate(t, "")
	g := s.guestGoing(date, "Gina Guest", "gina@example.org")
	group := between(admin.get("/dates/"+date).body, `href="/groups/`, `"`)
	admin.post("/groups/"+group+"/members", "/groups/"+group+"/invite", url.Values{"name": {"Gina"}, "email": {"gina@example.org"}, "adult": {"yes"}})
	s.work()
	tok := s.inviteLink("gina@example.org")
	r := g.post("/invite/"+tok, "/invite/"+tok, url.Values{"name": {"Gina Guest"}, "age": {"adult"}})
	if !strings.HasSuffix(r.header.Get("Location"), "done=joined") {
		t.Fatalf("accepting: %d %s %s", r.status, r.header.Get("Location"), between(r.body, "<main", "</main>"))
	}
	if s.Count(t, `SELECT count(*) FROM people p JOIN answers a ON a.person_id = p.id JOIN active_memberships m ON m.person_id = p.id
		WHERE p.email = 'gina@example.org' AND p.status = 'active' AND a.status = 'going'`) != 1 {
		t.Fatal("the guest isn't a member with their answer")
	}
}

func TestAGuestAnsweringAgainGetsALink(t *testing.T) {
	s, _, _, date := publicDate(t, "")
	g := s.guestGoing(date, "Gina Guest", "gina@example.org")
	g.post("/dates/"+date, "/dates/"+date+"/withdraw", nil)
	before := len(s.outbox.All())
	g.post("/dates/"+date, "/dates/"+date+"/answer", url.Values{"answer": {"going"}, "scope": {"date"}})
	s.work()
	m, _ := s.outbox.LatestTo("gina@example.org")
	if len(s.outbox.All()) != before+1 || !strings.Contains(m.Text, "You're going to") || managePattern.FindString(m.Text) == "" {
		t.Fatalf("answering again: %q", m.Text)
	}
	tok := managePattern.FindStringSubmatch(m.Text)[1]
	if r := s.browser().get("/g/" + tok); r.status != http.StatusOK {
		t.Fatalf("the new manage link: %d", r.status)
	}
	g.post("/dates/"+date, "/dates/"+date+"/answer", url.Values{"answer": {"going"}, "scope": {"date"}})
	s.work()
	if len(s.outbox.All()) != before+1 {
		t.Fatal("pressing Going again sent another email")
	}
}

// One address may have three confirm links waiting; a fourth answers with
// the same page and makes nothing.
func TestAFourthWaitingLinkIsRefused(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	group := s.start(admin, "Supper Club", "public")
	uid := s.schedule(admin, group, eventForm("Supper", "2026-12-01", "18:00", "weekly"))
	body := admin.get("/events/" + uid + "?all=1").body
	var dates []string
	for _, m := range regexp.MustCompile(`href="/dates/([a-z0-9]+)"`).FindAllStringSubmatch(body, 4) {
		dates = append(dates, m[1])
	}
	if len(dates) != 4 {
		t.Fatalf("expected four dates, got %d", len(dates))
	}
	var last resp
	for _, d := range dates {
		last = s.browser().rsvp(d, "Gina Guest", "gina@example.org")
		if last.status != http.StatusOK {
			t.Fatalf("guest form: %d", last.status)
		}
	}
	s.work()
	if n := s.Count(t, `SELECT count(*) FROM links WHERE purpose = 'guest'`); n != accounts.MaxGuestPending {
		t.Fatalf("%d links waiting for one address, want %d", n, accounts.MaxGuestPending)
	}
	// Each page now includes its own public date and time. Compare a
	// refused and an accepted request for exactly the same invitation.
	accepted := s.browser().rsvp(dates[3], "Gina Guest", "other@example.org")
	s.work()
	if _, ok := s.outbox.LatestTo("other@example.org"); !ok {
		t.Fatal("the comparison request did not receive a link")
	}
	if last.status != accepted.status || stripTokens(last.body) != strings.ReplaceAll(stripTokens(accepted.body), "other@example.org", "gina@example.org") {
		t.Fatal("the guest can tell the fourth request was refused")
	}
}

func TestGuestLocationChangeAndOriginalRSVPLink(t *testing.T) {
	s, admin, _, date := publicDate(t, "")
	const email = "gina@example.org"
	guest := s.guestGoing(date, "Gina Guest", email)
	confirmation, _ := s.outbox.LatestTo(email)
	link := managePattern.FindString(confirmation.Text)
	if link == "" {
		t.Fatal("missing RSVP link")
	}
	edit := "/dates/" + date + "/edit"
	if r := admin.submitDate(edit, url.Values{"time": {"18:00"}, "hours": {"1"}, "minutes": {"30"}, "place": {"Chapel"}}); r.status != http.StatusSeeOther {
		t.Fatalf("change location: %d", r.status)
	}
	s.work()
	updates := 0
	for _, m := range s.outbox.All() {
		if m.To == email && strings.Contains(m.Subject, "location changed") && strings.Contains(m.Text, "/dates/"+date) {
			updates++
		}
	}
	if updates != 1 {
		t.Errorf("got %d location emails, want one with a link to the date", updates)
	}
	if r := guest.get(link); r.status != http.StatusOK || !strings.Contains(r.body, "Chapel") || strings.Contains(r.body, "Room 4") {
		t.Fatalf("original RSVP link should show the new location: %d", r.status)
	}
}

func TestVisitorCanExploreAndReturnToDate(t *testing.T) {
	s, _, event, date := publicDate(t, "")
	b := s.browser()
	main := between(b.get("/").body, "<main", "</main>")
	if !strings.Contains(main, "/dates/"+date) || strings.Index(main, "/dates/"+date) > strings.Index(main, "Request an account") {
		t.Error("visitors should see the public event before account actions")
	}
	path := "/dates/" + date
	group := between(b.get(path).body, `href="/groups/`, `"`)
	for _, dest := range []string{path, "/events/" + event, "/groups/" + group} {
		header := between(b.get(dest).body, "<header", "</header>")
		if !strings.Contains(header, `href="/signin?next=`+dest+`"`) {
			t.Errorf("header sign-in loses %s", dest)
		}
	}
	sent := b.rsvp(date, "Vera Visitor", "vera@example.org")
	for _, r := range []resp{b.get(path + "/guest"), b.rsvp(date, "", ""), sent} {
		if !strings.Contains(between(r.body, "<header", "</header>"), `href="/signin?next=`+path+`"`) {
			t.Error("guest header loses the invitation")
		}
		main := between(r.body, "<main", "</main>")
		for _, want := range []string{"Supper", "Tuesday, December 1", "Room 4 &amp; the hall", `href="` + path + `"`, "/static/covers/meal.png?v="} {
			if !strings.Contains(main, want) {
				t.Errorf("guest step lacks %q", want)
			}
		}
	}
	if strings.Contains(sent.body, "waitlist") {
		t.Error("an unlimited event should not suggest guests might be waitlisted")
	}
	if !strings.Contains(sent.body, `href="`+path+`/guest"`) {
		t.Error("a guest cannot request a replacement link")
	}
	for action, dest := range map[string]string{
		path + "/answer": path, path + "/withdraw": path, "/groups/" + group + "/join": "/groups/" + group,
	} {
		if r := b.post("/signin", action, nil); r.status != http.StatusSeeOther || r.header.Get("Location") != "/signin?next="+dest {
			t.Errorf("expired session on %s loses the destination", action)
		}
	}
	token := csrfPattern.FindStringSubmatch(b.get("/signin").body)[1]
	r := b.postRaw(path+"/answer", url.Values{"answer": {"going"}, "csrf": {token}}, http.Header{"HX-Request": {"true"}})
	if r.header.Get("HX-Redirect") != "/signin?next="+path || r.status != http.StatusOK {
		t.Error("the live RSVP must navigate to sign-in when a session has ended")
	}
}

func TestGuestInvitationUsesCurrentRoomAndOvernightTime(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	group := s.start(admin, "Prayer", "public")
	form := eventForm("Night watch", "2026-12-01", "23:00", "once")
	form.Set("hours", "2")
	form.Set("minutes", "0")
	event := s.schedule(admin, group, form)
	date := firstDate(admin.get("/events/" + event).body)
	path := "/dates/" + date
	if r := admin.submitDate(path+"/edit", url.Values{"time": {"23:00"}, "hours": {"2"}, "minutes": {"00"}, "place": {"Chapel"}}); r.status != http.StatusSeeOther {
		t.Fatalf("change time and location: %d", r.status)
	}
	b := s.browser()
	guestPage := b.get(path + "/guest")
	sent := b.rsvp(date, "Gina Guest", "gina@example.org")
	s.work()
	b.get("/l/" + s.confirmLink("gina@example.org"))
	s.work()
	link := managePattern.FindString(latestMailTo(t, s, "gina@example.org").Text)
	for _, step := range []resp{guestPage, sent, s.browser().get(link)} {
		if !strings.Contains(step.body, "Chapel") || strings.Contains(step.body, "Room 4") ||
			!strings.Contains(step.body, "11:00 pm to Wed, Dec 2, 1:00 am") {
			t.Errorf("guest step should show the updated location and the next day's end time: %d", step.status)
		}
	}
}
