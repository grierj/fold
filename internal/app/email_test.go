package app_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"fold/internal/backup"
	"fold/internal/mail"
	"fold/internal/testenv"
)

var unsubscribePattern = regexp.MustCompile(`/u/([A-Za-z0-9_-]{43})$`)

// unsubscribeIn is the one-click link of the newest email to addr, which
// must be optional mail.
func (s *site) unsubscribeIn(addr string) string {
	s.t.Helper()
	m, ok := s.outbox.LatestTo(addr)
	l := unsubscribePattern.FindStringSubmatch(m.Unsubscribe)
	if !ok || l == nil {
		s.t.Fatalf("no unsubscribe link in the newest email to %s: %q", addr, m.Unsubscribe)
	}
	return l[1]
}

// addTo has an admin add someone to a group directly (R32), which tells
// them under group updates.
func (s *site) addTo(admin *browser, group, email string) {
	s.t.Helper()
	admin.post("/groups/"+group+"/members", "/groups/"+group+"/members/add", url.Values{"person": {personUID(s, email)}})
	s.work()
}

func (s *site) off(email string) []string {
	s.t.Helper()
	rows, err := s.Writer.Query(`SELECT kind FROM mail_off WHERE person_id = (SELECT id FROM people WHERE email = ?) ORDER BY kind`, email)
	if err != nil {
		s.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		rows.Scan(&k)
		out = append(out, k)
	}
	return out
}

// oneClick is the inbox's one-click POST (RFC 8058): no cookie, no CSRF
// token, and from the mail provider, not this site.
func (s *site) oneClick(token string, form url.Values) resp {
	s.t.Helper()
	if form == nil {
		form = url.Values{"List-Unsubscribe": {"One-Click"}}
	}
	return s.browser().postRaw("/u/"+token, form, http.Header{"Origin": {"https://mail.example.com"}})
}

// DEC-115, DEC-98: each switch saves when changed and says "Saved", with
// htmx or without, and only a person's own switches can be set.
func TestEmailSettingsSaveWhenChanged(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	if r := s.browser().get("/email"); r.status != http.StatusSeeOther || r.header.Get("Location") != "/signin" {
		t.Fatalf("signed out: %d", r.status)
	}
	r := mia.get("/email")
	for _, want := range []string{"Group updates", "Event updates", "Messages from leaders", "Turn off all optional email", "Always sent"} {
		if !strings.Contains(r.body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Contains(r.body, "Admin notices") || !strings.Contains(admin.get("/email").body, "If you turn this off, they still wait in your notices") {
		t.Error("admin notices, and what turning them off means, are for admins")
	}
	if !strings.Contains(mia.get("/profile").body, `href="/email"`) || !strings.Contains(mia.get("/notices").body, `href="/email"`) {
		t.Error("the profile or the notices don't lead to the settings")
	}

	r = htmxPost(mia, "/email", "/email", "#choices", url.Values{"set": {"group.off"}})
	if r.status != http.StatusOK || !strings.Contains(r.body, "Saved.") || strings.Contains(r.body, "<html") ||
		!strings.Contains(r.body, `aria-pressed="false" name="set" value="group.on"`) {
		t.Fatalf("htmx: %d %s", r.status, r.body)
	}
	r = mia.post("/email", "/email", url.Values{"set": {"event.off"}})
	if r.header.Get("Location") != "/email?done=saved" || !strings.Contains(mia.get("/email?done=saved").body, "Saved.") {
		t.Fatalf("without JavaScript: %d %s", r.status, r.header.Get("Location"))
	}
	mia.post("/email", "/email", url.Values{"set": {"group.on"}})
	if got := s.off("mia@example.org"); len(got) != 1 || got[0] != "event" {
		t.Fatalf("off: %v", got)
	}
	for _, bad := range []string{"admin.off", "always.off", "group.maybe", "", "all", "event.off.on"} {
		if r := mia.post("/email", "/email", url.Values{"set": {bad}}); r.status != http.StatusUnprocessableEntity || !strings.Contains(r.body, "could not be saved") {
			t.Errorf("%q: %d", bad, r.status)
		}
	}
	if got := s.off("mia@example.org"); len(got) != 1 {
		t.Fatalf("a refused choice saved: %v", got)
	}
	r = htmxPost(mia, "/email", "/email", "#choices", url.Values{"set": {"all.off"}})
	if !strings.Contains(r.body, "All optional email is off") || !strings.Contains(r.body, `value="group.off" disabled`) || !strings.Contains(r.body, `aria-pressed="true" name="set" value="all.on"`) {
		t.Fatalf("all off: %s", r.body)
	}
	// Each choice is the person's own act, with no address in the row.
	miaUID := personUID(s, "mia@example.org")
	rows, _ := s.Writer.Query(`SELECT actor, subjects, details FROM audit_log WHERE action = 'email.choice' ORDER BY seq`)
	defer rows.Close()
	n := 0
	for rows.Next() {
		var actor, subjects, details string
		rows.Scan(&actor, &subjects, &details)
		if actor != miaUID || strings.Contains(subjects+details, "@") || !strings.Contains(details, `"switch"`) {
			t.Errorf("audit row %s %s %s", actor, subjects, details)
		}
		n++
	}
	if n != 4 {
		t.Fatalf("%d audit rows for four changes", n)
	}
}

// DEC-114, DEC-116: optional email says why it came, links to turn its kind
// off and to the settings, gives the church's address, and carries both
// unsubscribe headers; required mail has none of that. A switch turned off
// stops its kind's email, and the bell still tells them.
func TestOptionalEmailFootAndSwitches(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	admin.post("/admin/settings", "/admin/settings", url.Values{"address": {"1234 W Main St, Boise, ID 83702"}, "reply_to": {"office@cloverdale.example"}})
	mia := s.member("Mia Member", "mia@example.org")
	signin, _ := s.outbox.LatestTo("mia@example.org")
	if signin.Unsubscribe != "" || signin.ReplyTo != "" || strings.Contains(signin.Text, "/u/") || strings.Contains(signin.Text, "1234 W Main") {
		t.Fatalf("a sign-in email has the optional foot: %q", signin.Text)
	}
	study := s.start(admin, "Study", "church")
	s.addTo(admin, study, "mia@example.org")
	m, _ := s.outbox.LatestTo("mia@example.org")
	token := s.unsubscribeIn("mia@example.org")
	for _, want := range []string{"added you to “Study”", "You're getting this because group updates are on in your email settings.",
		"Turn off group updates: " + s.srv.URL + "/u/" + token, "Email settings: " + s.srv.URL + "/email", "1234 W Main St, Boise, ID 83702"} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("the email lacks %q:\n%s", want, m.Text)
		}
	}
	if strings.Contains(m.Text, "mia@example.org") || strings.Contains(m.Text, "pat@cloverdale.example") {
		t.Error("a notice email carries an address")
	}

	mia.post("/email", "/email", url.Values{"set": {"group.off"}})
	sent := len(s.outbox.All())
	choir := s.start(admin, "Choir", "church")
	s.addTo(admin, choir, "mia@example.org")
	if len(s.outbox.All()) != sent || !strings.Contains(mia.get("/notices").body, "added you to “Choir”") {
		t.Fatal("group updates off still emailed, or the bell didn't tell")
	}
	// A kind turned off after its email was queued is not sent, and its
	// link goes with it; so does the link of one the provider refuses.
	links := func() int {
		return s.Count(t, `SELECT count(*) FROM unsubscribes WHERE person_id = (SELECT id FROM people WHERE email = 'mia@example.org')`)
	}
	before := links()
	mia.post("/email", "/email", url.Values{"set": {"group.on"}})
	band := s.start(admin, "Band", "church")
	admin.post("/groups/"+band+"/members", "/groups/"+band+"/members/add", url.Values{"person": {personUID(s, "mia@example.org")}})
	if links() != before+1 {
		t.Fatal("no link was made with the email")
	}
	mia.post("/email", "/email", url.Values{"set": {"all.off"}})
	s.work()
	if len(s.outbox.All()) != sent || links() != before {
		t.Fatalf("an email went after its kind was turned off, or its link stayed: %d links", links())
	}
	mia.post("/email", "/email", url.Values{"set": {"all.on"}})
	s.outbox.Fail = &mail.SendError{Provider: "test", Message: "inactive recipient", Permanent: true}
	s.addTo(admin, s.start(admin, "Choir", "church"), "mia@example.org")
	s.outbox.Fail = nil
	if links() != before || s.Count(t, `SELECT count(*) FROM jobs WHERE kind = 'mail.notice_optional' AND state = 'failed'`) != 1 {
		t.Fatalf("a refused email's link stayed: %d links", links())
	}
}

// DEC-114: opening an unsubscribe link changes nothing; its button, or the
// inbox's one-click with no cookie and no CSRF token, turns off that one
// kind and nothing else, whatever else is sent with it; it works without
// signing in, and turning mail back on needs signing in.
func TestUnsubscribeTurnsOffOneKind(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	study := s.start(admin, "Study", "church")
	s.addTo(admin, study, "mia@example.org")
	token := s.unsubscribeIn("mia@example.org")

	r := s.browser().get("/u/" + token)
	if r.status != http.StatusOK || !strings.Contains(r.body, "Turn off group updates?") || !strings.Contains(r.body, `action="/u/`+token+`"`) {
		t.Fatalf("the page: %d %s", r.status, between(r.body, "<main", "</main>"))
	}
	if len(s.off("mia@example.org")) != 0 {
		t.Fatal("opening the link turned something off")
	}
	// Whatever is sent with it, it can only turn its own kind off.
	mia.post("/email", "/email", url.Values{"set": {"event.off"}})
	r = s.oneClick(token, url.Values{"List-Unsubscribe": {"One-Click"}, "set": {"event.on"}, "kind": {"leaders"}, "off": {"0"}, "switch": {"all"}})
	if r.status != http.StatusOK || !strings.Contains(r.body, "You're unsubscribed") {
		t.Fatalf("one-click: %d %s", r.status, r.body)
	}
	if got := s.off("mia@example.org"); strings.Join(got, " ") != "event group" {
		t.Fatalf("off after one-click: %v", got)
	}
	var actor, subjects string
	s.Writer.QueryRow(`SELECT actor, subjects FROM audit_log WHERE action = 'email.unsubscribe'`).Scan(&actor, &subjects)
	if actor != "anonymous" || !strings.Contains(subjects, personUID(s, "mia@example.org")) {
		t.Fatalf("audited as %s %s", actor, subjects)
	}
	// Again changes nothing and answers the same; the next email of the
	// kind is not sent.
	again := s.oneClick(token, nil)
	if stripTokens(again.body) != stripTokens(r.body) || s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'email.unsubscribe'`) != 1 {
		t.Fatal("a second one-click wrote again, or answered differently")
	}
	sent := len(s.outbox.All())
	s.addTo(admin, s.start(admin, "Choir", "church"), "mia@example.org")
	if len(s.outbox.All()) != sent {
		t.Fatal("group updates still emailed")
	}
	// The page's button is the same POST.
	mia.post("/email", "/email", url.Values{"set": {"group.on"}})
	if r := s.browser().postRaw("/u/"+token, url.Values{}, nil); !strings.Contains(r.body, "You're unsubscribed") || len(s.off("mia@example.org")) != 2 {
		t.Fatalf("the button: %d", r.status)
	}
	// Any other POST still needs its CSRF token.
	if r := s.browser().postRaw("/u/"+token+"/x", url.Values{}, nil); r.status != http.StatusForbidden {
		t.Fatalf("a path under the link skipped the CSRF check: %d", r.status)
	}
	if r := s.browser().postRaw("/email", url.Values{"set": {"group.on"}}, nil); r.status != http.StatusForbidden {
		t.Fatalf("the settings page skipped the CSRF check: %d", r.status)
	}
}

// DEC-114: a link never made, malformed, or whose person was turned off
// (even on again), or a guest's with no date to come, answers exactly as
// one never made, and changes nothing.
func TestDeadUnsubscribeLinksAnswerAlike(t *testing.T) {
	s, admin, event, date := publicDate(t, "")
	s.member("Mia Member", "mia@example.org")
	study := s.start(admin, "Study", "church")
	s.addTo(admin, study, "mia@example.org")
	good := s.unsubscribeIn("mia@example.org")
	done := s.oneClick(good, nil)
	s.Writer.Exec(`DELETE FROM mail_off`)

	s.addTo(admin, s.start(admin, "Choir", "church"), "mia@example.org")
	revoked := s.unsubscribeIn("mia@example.org")
	if r := s.browser().get("/u/" + revoked); r.status != http.StatusOK {
		t.Fatalf("the link before the account was turned off: %d", r.status)
	}
	uid := personUID(s, "mia@example.org")
	admin.post("/admin/people/"+uid, "/admin/people/"+uid+"/disable", nil)
	admin.post("/admin/people/"+uid, "/admin/people/"+uid+"/enable", nil)
	if s.Count(t, `SELECT count(*) FROM people WHERE uid = ? AND status = 'active'`, uid) != 1 {
		t.Fatal("not on again")
	}

	// A guest's link, from a new time for their date, ends with the date.
	s.guestGoing(date, "Gina Guest", "gina@example.org")
	edit := "/events/" + event + "/edit"
	admin.post(edit, edit, editForm(eventForm("Supper", "2026-12-01", "18:30", "once"), "1"))
	s.work()
	guest := s.unsubscribeIn("gina@example.org")
	if r := s.browser().get("/u/" + guest); !strings.Contains(r.body, "Turn off event updates?") {
		t.Fatalf("the guest's link: %s", between(r.body, "<main", "</main>"))
	}
	s.Clock.Set(time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC))

	never := strings.Repeat("A", 43)
	dead := s.browser().get("/u/" + never)
	if dead.status != http.StatusNotFound || !strings.Contains(dead.body, "This link no longer works") {
		t.Fatalf("a link never made: %d", dead.status)
	}
	audits := s.Count(t, `SELECT count(*) FROM audit_log`)
	for name, token := range map[string]string{"malformed": "abc", "revoked": revoked, "a guest's after the date": guest} {
		if r := s.browser().get("/u/" + token); r.status != dead.status || stripTokens(r.body) != stripTokens(dead.body) {
			t.Errorf("GET %s: %d", name, r.status)
		}
		if r := s.oneClick(token, nil); r.status != http.StatusOK || stripTokens(r.body) != stripTokens(done.body) {
			t.Errorf("POST %s: %d", name, r.status)
		}
	}
	if len(s.off("mia@example.org"))+len(s.off("gina@example.org")) != 0 || s.Count(t, `SELECT count(*) FROM audit_log`) != audits {
		t.Fatal("a dead link changed something")
	}
}

// R57: a guest's settings are event updates and messages from leaders,
// and nothing else can be set.
func TestAGuestHasTwoSwitches(t *testing.T) {
	s, _, _, date := publicDate(t, "")
	g := s.guestGoing(date, "Gina Guest", "gina@example.org")
	r := g.get("/email")
	if r.status != http.StatusOK || !strings.Contains(r.body, "Event updates") || !strings.Contains(r.body, "Messages from leaders") || strings.Contains(r.body, "Group updates") {
		t.Fatalf("a guest's page: %d %s", r.status, between(r.body, "<main", "</main>"))
	}
	if r := g.post("/email", "/email", url.Values{"set": {"group.off"}}); r.status != http.StatusUnprocessableEntity || len(s.off("gina@example.org")) != 0 {
		t.Fatalf("a guest set group updates: %d", r.status)
	}
	if r := g.post("/email", "/email", url.Values{"set": {"event.off"}}); r.status != http.StatusSeeOther || len(s.off("gina@example.org")) != 1 {
		t.Fatalf("a guest's own switch: %d", r.status)
	}
}

// Limits on the unsubscribe link are spent before any lookup; a one-click
// past them answers as usual and changes nothing.
func TestUnsubscribeLimits(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	s.member("Mia Member", "mia@example.org")
	s.addTo(admin, s.start(admin, "Study", "church"), "mia@example.org")
	token := s.unsubscribeIn("mia@example.org")
	for range 20 {
		s.browser().get("/u/" + token)
	}
	if r := s.browser().get("/u/" + token); r.status != http.StatusTooManyRequests {
		t.Fatalf("the 21st open: %d", r.status)
	}
	if r := s.oneClick(token, nil); r.status != http.StatusOK || !strings.Contains(r.body, "You're unsubscribed") || len(s.off("mia@example.org")) != 0 {
		t.Fatalf("past the limit: %d, off %v", r.status, s.off("mia@example.org"))
	}
	big := url.Values{"List-Unsubscribe": {strings.Repeat("x", 5000)}}
	if r := s.oneClick(strings.Repeat("B", 43), big); r.status != http.StatusRequestEntityTooLarge {
		t.Fatalf("a large body: %d", r.status)
	}
}

// HAZARDS 5: an unsubscribe link never reaches the log, on any path.
func TestUnsubscribeLinksStayOutOfTheLog(t *testing.T) {
	var buf bytes.Buffer
	env := testenv.New(t)
	env.Log = slog.New(slog.NewTextHandler(&buf, nil))
	s := newSiteOn(t, env)
	admin := s.finishSetup()
	s.member("Mia Member", "mia@example.org")
	s.addTo(admin, s.start(admin, "Study", "church"), "mia@example.org")
	token := s.unsubscribeIn("mia@example.org")
	s.browser().get("/u/" + token)
	s.oneClick(token, nil)
	s.browser().postRaw("/u/"+token+"/x", nil, nil)
	for range 25 {
		s.oneClick(token, nil)
	}
	if strings.Contains(buf.String(), token) || !strings.Contains(buf.String(), "/u/REDACTED") {
		t.Fatalf("the log:\n%s", buf.String())
	}
}

// DEC-116, DEC-130: the church's mailing address and where replies go are
// one line each, checked before saving, cleared by emptying, and audited
// without either value.
func TestAdminEmailSettings(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	if r := mia.get("/admin/settings"); r.status != http.StatusNotFound {
		t.Fatalf("a member sees the settings: %d", r.status)
	}
	if r := admin.get("/admin/requests"); !strings.Contains(r.body, `href="/admin/settings"`) {
		t.Fatal("the admin nav doesn't lead to the settings")
	}
	if r := admin.get("/admin/settings"); !strings.Contains(r.body, "Add your mailing address") {
		t.Fatal("no reminder while the address is unset")
	}
	for name, form := range map[string]url.Values{
		"a line break in the address":    {"address": {"1 Main St\r\nBcc: x@evil.test"}, "reply_to": {""}},
		"a line break in the reply-to":   {"address": {""}, "reply_to": {"office@cloverdale.example\r\nBcc: x@evil.test"}},
		"a display name in the reply-to": {"address": {""}, "reply_to": {"Office <office@cloverdale.example>"}},
		"two addresses":                  {"address": {""}, "reply_to": {"a@cloverdale.example, b@cloverdale.example"}},
		"a long address":                 {"address": {strings.Repeat("x", 201)}, "reply_to": {""}},
	} {
		if r := admin.post("/admin/settings", "/admin/settings", form); r.status != http.StatusUnprocessableEntity || !strings.Contains(r.body, "Check these") {
			t.Errorf("%s: %d", name, r.status)
		}
	}
	if s.Count(t, `SELECT count(*) FROM settings WHERE key IN ('church.address', 'mail.reply_to')`) != 0 {
		t.Fatal("a refused value was saved")
	}
	r := admin.post("/admin/settings", "/admin/settings", url.Values{"address": {" 1234 W Main St, Boise, ID 83702 "}, "reply_to": {"Office@Cloverdale.example"}})
	if r.header.Get("Location") != "/admin/settings?done=saved" {
		t.Fatalf("save: %d", r.status)
	}
	if page := admin.get("/admin/settings?done=saved").body; !strings.Contains(page, "Saved.") || !strings.Contains(page, `value="1234 W Main St, Boise, ID 83702"`) || !strings.Contains(page, `value="office@cloverdale.example"`) {
		t.Fatal("the saved values don't show")
	}
	admin.post("/admin/settings", "/admin/settings", url.Values{"address": {""}, "reply_to": {""}})
	if s.Count(t, `SELECT count(*) FROM settings WHERE key IN ('church.address', 'mail.reply_to') AND value <> ''`) != 0 {
		t.Fatal("emptying a field didn't clear it")
	}
	rows, _ := s.Writer.Query(`SELECT details FROM audit_log WHERE action = 'settings.email' ORDER BY seq`)
	defer rows.Close()
	n := 0
	for rows.Next() {
		var d string
		rows.Scan(&d)
		if strings.Contains(d, "Main") || strings.Contains(d, "@") || !strings.Contains(d, "church.address+mail.reply_to") {
			t.Errorf("audit details %s", d)
		}
		n++
	}
	if n != 2 {
		t.Fatalf("%d audit rows", n)
	}
}

// A restore stops every emailed link but the unsubscribe links already in
// inboxes: each can only turn mail off, and an inbox's button that answered
// "unsubscribed" while changing nothing would mislead. Choices made since
// the backup are lost, and the restore says so (R65).
func TestRestoreKeepsUnsubscribeLinks(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	s.member("Mia Member", "mia@example.org")
	s.addTo(admin, s.start(admin, "Study", "church"), "mia@example.org")
	token := s.unsubscribeIn("mia@example.org")
	m, err := backup.Take(t.Context(), s.Exec, s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Clock.Advance(time.Minute)
	if _, err := backup.Restore(t.Context(), s.Exec, s.Dir, m.Name); err != nil {
		t.Fatal(err)
	}
	s.oneClick(token, nil)
	if got := s.off("mia@example.org"); len(got) != 1 || got[0] != "group" {
		t.Fatalf("after a restore the link turned off %v", got)
	}
}

// R78: every email's foot links both pages by the site's own address:
// required mail (a sign-in link), optional mail (a notice under group
// updates) and the administrators' own (the monthly checkpoint).
func TestEveryEmailLinksTheLegalPages(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	s.member("Mia Member", "mia@example.org")
	want := "Privacy: " + s.srv.URL + "/privacy\nTerms: " + s.srv.URL + "/terms\n"
	check := func(what, addr string) {
		t.Helper()
		m, ok := s.outbox.LatestTo(addr)
		if what == "the monthly checkpoint" && m.Subject != "This month's audit checkpoint" {
			t.Fatalf("the newest email to %s is %q", addr, m.Subject)
		}
		if !ok || !strings.Contains(m.Text, want) || !strings.Contains(m.HTML, `href="`+s.srv.URL+`/privacy"`) || !strings.Contains(m.HTML, `href="`+s.srv.URL+`/terms"`) {
			t.Errorf("%s (%q) lacks the links:\n%s", what, m.Subject, m.Text)
		}
	}
	check("a sign-in link", "mia@example.org")
	s.addTo(admin, s.start(admin, "Study", "church"), "mia@example.org")
	if s.unsubscribeIn("mia@example.org") == "" {
		t.Fatal("not optional mail")
	}
	check("an optional notice", "mia@example.org")
	s.runner.Schedule(context.Background())
	s.Clock.Advance(40 * 24 * time.Hour)
	s.work()
	check("the monthly checkpoint", "pat@cloverdale.example")
}
