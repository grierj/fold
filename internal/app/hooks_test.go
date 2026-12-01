package app_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"fold/internal/testenv"
)

var hookFieldPattern = regexp.MustCompile(`id="hook-(user|password)"[^>]*? value="([^"]*)"`)

// hookSecret has the admin make the webhook's secret, or with replaces a
// new one, and returns it as the page shows it, once.
func (s *site) hookSecret(admin *browser, replaces string) (user, password string, page resp) {
	s.t.Helper()
	action := "/admin/settings/webhook"
	if replaces != "" {
		action += "?replaces=" + replaces
	}
	page = admin.post("/admin/settings", action, nil)
	for _, m := range hookFieldPattern.FindAllStringSubmatch(page.body, -1) {
		if m[1] == "user" {
			user = m[2]
		} else {
			password = m[2]
		}
	}
	return user, password, page
}

// hook is one record from Postmark's webhook, with the credential given.
func (s *site) hook(user, password, body string) resp {
	s.t.Helper()
	req, _ := http.NewRequest("POST", s.srv.URL+"/hooks/postmark", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if user != "" || password != "" {
		req.SetBasicAuth(user, password)
	}
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return resp{r.StatusCode, string(b), r.Header}
}

func hardBounce(id int, email string) string {
	return fmt.Sprintf(`{"RecordType":"Bounce","ID":%d,"Type":"HardBounce","MessageID":"m-%d","Email":%q,"BouncedAt":"2026-11-25T16:33:54Z"}`, id, id, email)
}

func spamComplaint(id int, email string) string {
	return fmt.Sprintf(`{"RecordType":"SpamComplaint","ID":%d,"Type":"SpamComplaint","MessageID":"m-%d","Email":%q,"BouncedAt":"2026-11-25T16:33:54Z"}`, id, id, email)
}

func subscriptionChange(n int, email, stream, reason, origin string, suppress bool) string {
	return fmt.Sprintf(`{"RecordType":"SubscriptionChange","MessageID":"s-%d","MessageStream":%q,"ChangedAt":"2026-11-25T10:53:%02dZ","Recipient":%q,"SuppressSending":%v,"SuppressionReason":%q,"Origin":%q}`,
		n, stream, n, email, suppress, reason, origin)
}

// unsubscribed is the person's own unsubscribe on the broadcast stream,
// through Postmark's link or their inbox's button (R103).
func unsubscribed(n int, email string) string {
	return subscriptionChange(n, email, "broadcast", "ManualSuppression", "Recipient", true)
}

// pageChange is a change made in Postmark's own pages: no message, no id.
func pageChange(email string, suppress bool) string {
	return fmt.Sprintf(`{"RecordType":"SubscriptionChange","MessageID":"","ChangedAt":"2026-11-26T09:00:00Z","Recipient":%q,"Origin":"Customer","SuppressSending":%v,"SuppressionReason":"ManualSuppression"}`,
		email, suppress)
}

// stops is a person's stops in force, as "bounce", "complaint" and
// "broadcast".
func (s *site) stops(email string) []string {
	s.t.Helper()
	rows, err := s.Writer.Query(`SELECT st.kind FROM live_mail_stops st JOIN people p ON p.id = st.person_id WHERE p.email = ? ORDER BY st.kind`, email)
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

// R60: the webhook's secret is made on the settings page and shown once,
// on the page that made it; only its hash is kept, and the audit row has
// neither. A page sent again keeps the newest secret; Make a new secret
// stops the old one at once. Neither reaches the log.
func TestWebhookSecret(t *testing.T) {
	var buf bytes.Buffer
	env := testenv.New(t)
	env.Log = slog.New(slog.NewTextHandler(&buf, nil))
	s := newSiteOn(t, env)
	admin := s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	if r := admin.get("/admin/settings"); !strings.Contains(r.body, "Bounces and spam complaints") || !strings.Contains(r.body, "Make a webhook secret") {
		t.Fatalf("before: %s", between(r.body, "<main", "</main>"))
	}
	if r := mia.post("/email", "/admin/settings/webhook", nil); r.status != http.StatusNotFound || s.Count(t, `SELECT count(*) FROM settings WHERE key = 'mail.postmark.hook'`) != 0 {
		t.Fatalf("a member made a secret: %d", r.status)
	}
	user, password, page := s.hookSecret(admin, "")
	if len(user) != 16 || len(password) != 43 || !strings.Contains(page.body, "This is the only time these are shown") ||
		!strings.Contains(page.body, s.srv.URL+"/hooks/postmark") || page.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("the secret's page: %q %q %s", user, password, between(page.body, "hook-h", "</section>"))
	}
	// Postmark's webhooks are per stream: one on each, or announcements'
	// and reminders' bounces never arrive.
	if !strings.Contains(page.body, "to both the transactional stream and the broadcast stream") || !strings.Contains(page.body, "Do the same on the broadcast stream.") {
		t.Fatal("the page doesn't say to add the webhook to both streams")
	}
	if r := admin.get("/admin/settings"); strings.Contains(r.body, password) || strings.Contains(r.body, user) || !strings.Contains(r.body, "Make a new secret") {
		t.Fatal("the secret showed again")
	}
	header := base64.StdEncoding.EncodeToString([]byte(user + ":" + password))
	for _, table := range []string{"settings", "audit_log", "jobs", "notices"} {
		dump := s.dump(table)
		if strings.Contains(dump, password) || strings.Contains(dump, header) {
			t.Errorf("the secret is in %s", table)
		}
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'settings.webhook'`); n != 1 {
		t.Fatalf("%d audit rows", n)
	}
	if r := s.hook(user, password, hardBounce(1, "nobody@example.org")); r.status != http.StatusOK {
		t.Fatalf("the secret didn't work: %d", r.status)
	}
	// The same page sent again changes nothing.
	if u, _, r := s.hookSecret(admin, ""); u != "" || !strings.Contains(r.body, "the newest one still works") {
		t.Fatal("a page sent again made a new secret")
	}
	var print string
	s.Writer.QueryRow(`SELECT substr(value, 1, 8) FROM settings WHERE key = 'mail.postmark.hook'`).Scan(&print)
	user2, password2, page := s.hookSecret(admin, print)
	if user2 == "" || user2 == user || !strings.Contains(page.body, "The one before it no longer works") {
		t.Fatalf("make a new secret: %s", between(page.body, "hook-h", "</section>"))
	}
	if r := s.hook(user, password, hardBounce(2, "nobody@example.org")); r.status != http.StatusUnauthorized {
		t.Fatalf("the old secret still works: %d", r.status)
	}
	if r := s.hook(user2, password2, hardBounce(3, "nobody@example.org")); r.status != http.StatusOK {
		t.Fatalf("the new secret doesn't: %d", r.status)
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'settings.webhook' AND details LIKE '%replaced%'`); n != 1 {
		t.Fatalf("%d replacements audited", n)
	}
	for _, secret := range []string{password, password2, header} {
		if strings.Contains(buf.String(), secret) {
			t.Fatalf("a secret is in the log:\n%s", buf.String())
		}
	}
}

// dump is every row of a table as text, for looking for a secret.
func (s *site) dump(table string) string {
	s.t.Helper()
	rows, err := s.Writer.Query(`SELECT * FROM ` + table)
	if err != nil {
		s.t.Fatal(err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	var b strings.Builder
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		rows.Scan(ptrs...)
		for _, v := range vals {
			fmt.Fprintf(&b, "%s|", v)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// R60: a church on SMTP is told bounces come back to its own mailbox, and
// cannot make a secret.
func TestSMTPChurchHasNoWebhook(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	s.Writer.Exec(`UPDATE settings SET value = 'smtp' WHERE key = 'mail.provider'`)
	r := admin.get("/admin/settings")
	if !strings.Contains(r.body, "through your own mail server") || !strings.Contains(r.body, "office@cloverdale.example") || strings.Contains(r.body, "Make a webhook secret") {
		t.Fatalf("an SMTP church's page: %s", between(r.body, "hook-h", "</section>"))
	}
	if r := admin.post("/admin/settings", "/admin/settings/webhook", nil); r.status != http.StatusNotFound {
		t.Fatalf("an SMTP church made a secret: %d", r.status)
	}
}

// The webhook refuses anything without its secret, and changes nothing:
// no credential, a wrong one, or none made yet. A body over 64 KB is
// refused before anything is read, and one client is limited before the
// secret is looked up.
func TestWebhookRefusesWithoutItsSecret(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	s.member("Mia Member", "mia@example.org")
	if r := s.hook("someone", "anything", hardBounce(1, "mia@example.org")); r.status != http.StatusUnauthorized {
		t.Fatalf("before any secret: %d", r.status)
	}
	user, password, _ := s.hookSecret(admin, "")
	wrong := func(value string) string {
		if value[0] == 'A' {
			return "B" + value[1:]
		}
		return "A" + value[1:]
	}
	audit := s.Count(t, `SELECT count(*) FROM audit_log`)
	for name, r := range map[string]resp{
		"no credential":    s.hook("", "", hardBounce(1, "mia@example.org")),
		"a wrong password": s.hook(user, wrong(password), hardBounce(1, "mia@example.org")),
		"a wrong username": s.hook(wrong(user), password, hardBounce(1, "mia@example.org")),
		"them swapped":     s.hook(password, user, hardBounce(1, "mia@example.org")),
	} {
		if r.status != http.StatusUnauthorized || r.header.Get("WWW-Authenticate") == "" {
			t.Errorf("%s: %d", name, r.status)
		}
	}
	// A CSRF token and a session prove nothing here.
	if r := admin.post("/admin/settings", "/hooks/postmark", url.Values{"Email": {"mia@example.org"}}); r.status != http.StatusUnauthorized {
		t.Errorf("an admin's form: %d", r.status)
	}
	if len(s.stops("mia@example.org")) != 0 || s.Count(t, `SELECT count(*) FROM audit_log`) != audit || s.Count(t, `SELECT count(*) FROM mail_reports`) != 0 {
		t.Fatal("a refused request changed something")
	}
	big := hardBounce(1, "mia@example.org")
	big = big[:len(big)-1] + `,"Content":"` + strings.Repeat("x", 64<<10) + `"}`
	if r := s.hook(user, password, big); r.status != http.StatusRequestEntityTooLarge || len(s.stops("mia@example.org")) != 0 {
		t.Fatalf("a large body: %d", r.status)
	}
	// One whose size is not declared is cut off as it is read.
	req, _ := http.NewRequest("POST", s.srv.URL+"/hooks/postmark", io.MultiReader(strings.NewReader(big)))
	req.ContentLength = -1
	req.SetBasicAuth(user, password)
	if r, err := http.DefaultClient.Do(req); err != nil || r.StatusCode != http.StatusRequestEntityTooLarge || len(s.stops("mia@example.org")) != 0 {
		t.Fatalf("a large chunked body: %v %v", r, err)
	}
	for range 594 {
		s.hook("", "", "{}")
	}
	if r := s.hook(user, password, hardBounce(1, "mia@example.org")); r.status != http.StatusTooManyRequests || len(s.stops("mia@example.org")) != 0 {
		t.Fatalf("past the client's limit: %d", r.status)
	}
}

// DEC-112, HAZARDS 3: a hard bounce stops every email to that address, a
// sign-in link included, while the sign-in form answers as it always does.
// The audit row is the system's, with the person's id and no address.
func TestAHardBounceStopsAllMail(t *testing.T) {
	s := newSite(t)
	admin, mel, ann, group := studyGroup(t, s)
	user, password, _ := s.hookSecret(admin, "")
	if r := s.hook(user, password, hardBounce(7, "Ann@Example.org")); r.status != http.StatusOK {
		t.Fatalf("the bounce: %d", r.status)
	}
	if got := s.stops("ann@example.org"); len(got) != 1 || got[0] != "bounce" {
		t.Fatalf("stops %v", got)
	}
	var actor, subjects, details string
	s.Writer.QueryRow(`SELECT actor, subjects, details FROM audit_log WHERE action = 'email.report'`).Scan(&actor, &subjects, &details)
	if actor != "system" || !strings.Contains(subjects, personUID(s, "ann@example.org")) || strings.Contains(subjects+details, "@") || !strings.Contains(details, "bounce") {
		t.Fatalf("the audit row: %s %s %s", actor, subjects, details)
	}
	sent := len(s.outbox.All())
	b := s.browser()
	bounced := b.post("/signin", "/signin", url.Values{"email": {"ann@example.org"}})
	fine := b.post("/signin", "/signin", url.Values{"email": {"mel@example.org"}})
	if bounced.status != fine.status || noisePattern.ReplaceAllString(bounced.body, "") != noisePattern.ReplaceAllString(fine.body, "") {
		t.Fatal("the sign-in form answered a bounced address differently")
	}
	// An optional notice and an announcement.
	other := s.start(mel, "Choir", "church")
	admin.post("/admin/groups", "/admin/groups/"+other+"/approve", url.Values{})
	s.addTo(admin, other, "ann@example.org")
	sentUID(t, mel.write("group="+group, announceForm("send", "Rain plan", "Indoors")))
	s.work()
	for _, m := range s.outbox.All()[:len(s.outbox.All())-sent] {
		if m.To == "ann@example.org" {
			t.Errorf("emailed a bounced address: %q", m.Subject)
		}
	}
	if _, ok := s.outbox.LatestTo("mel@example.org"); !ok {
		t.Fatal("nobody was emailed")
	}
	if n := s.Count(t, `SELECT count(*) FROM recipients r JOIN people p ON p.id = r.person_id WHERE p.email = 'ann@example.org' AND r.state = 'off'`); n != 1 {
		t.Fatal("the announcement wasn't marked as not emailed to her")
	}
	if n := s.Count(t, `SELECT count(*) FROM unsubscribes u JOIN people p ON p.id = u.person_id WHERE p.email = 'ann@example.org'`); n != 0 {
		t.Fatalf("%d unsubscribe links made for email never sent", n)
	}
	// She still has the bell, and her session works.
	if r := ann.get("/notices"); !strings.Contains(r.body, "Choir") {
		t.Fatal("the notice isn't in her bell")
	}
}

// DEC-113: a spam complaint stops optional email only: a sign-in link
// still goes, notices under a switch and announcements don't.
func TestAComplaintStopsOnlyOptionalMail(t *testing.T) {
	s := newSite(t)
	admin, mel, _, group := studyGroup(t, s)
	user, password, _ := s.hookSecret(admin, "")
	s.hook(user, password, spamComplaint(9, "ann@example.org"))
	if got := s.stops("ann@example.org"); len(got) != 1 || got[0] != "complaint" {
		t.Fatalf("stops %v", got)
	}
	sent := len(s.outbox.All())
	other := s.start(mel, "Choir", "church")
	admin.post("/admin/groups", "/admin/groups/"+other+"/approve", url.Values{})
	s.addTo(admin, other, "ann@example.org")
	sentUID(t, mel.write("group="+group, announceForm("send", "Rain plan", "Indoors")))
	s.browser().post("/signin", "/signin", url.Values{"email": {"ann@example.org"}})
	s.work()
	var subjects []string
	for _, m := range s.outbox.All()[:len(s.outbox.All())-sent] {
		if m.To == "ann@example.org" {
			subjects = append(subjects, m.Subject)
		}
	}
	if len(subjects) != 1 || !strings.Contains(subjects[0], "sign-in link") {
		t.Fatalf("she got %q", subjects)
	}
}

// On an event: a hard bounce stops the reminder and the always-sent
// "cancelled" email; a complaint stops the reminder only. A guest RSVP
// typed with a bounced address answers as for any address, and no confirm
// email goes.
func TestStopsOnAnEvent(t *testing.T) {
	s, admin, _, date := reminderEvent(t, "")
	mia := s.member("Mia Member", "mia@example.org")
	bo := s.member("Bo Member", "bo@example.org")
	cy := s.member("Cy Member", "cy@example.org")
	for _, b := range []*browser{mia, bo, cy} {
		answer(b, date, "going", "date")
	}
	user, password, _ := s.hookSecret(admin, "")
	s.hook(user, password, hardBounce(1, "mia@example.org"))
	s.hook(user, password, spamComplaint(2, "bo@example.org"))
	stranger := s.browser().rsvp(date, "Zorro Typed", "zed@example.org")
	bounced := s.browser().rsvp(date, "Zorro Typed", "mia@example.org")
	if stranger.status != bounced.status || strings.ReplaceAll(stripTokens(between(stranger.body, "<main", "</main>")), "zed@example.org", "ADDR") !=
		strings.ReplaceAll(stripTokens(between(bounced.body, "<main", "</main>")), "mia@example.org", "ADDR") {
		t.Fatal("the guest form answered a bounced address differently")
	}
	n := len(s.outbox.All())
	s.remindAt("2026-11-30T18:00")
	if got := s.reminders(n); len(got) != 1 || got["cy@example.org"].Subject == "" {
		t.Fatalf("reminded %v", keys(got))
	}
	n = len(s.outbox.All())
	admin.post("/dates/"+date, "/dates/"+date+"/cancel", nil)
	s.work()
	got := map[string]bool{}
	for _, m := range s.outbox.All()[:len(s.outbox.All())-n] {
		got[m.To] = true
	}
	if !got["bo@example.org"] || !got["cy@example.org"] || got["mia@example.org"] {
		t.Fatalf("the cancelled date went to %v", got)
	}
	if _, ok := s.outbox.LatestTo("zed@example.org"); !ok {
		t.Fatal("no confirm email to the stranger")
	}
	for _, m := range s.outbox.All() {
		if m.To == "mia@example.org" && strings.Contains(m.Subject, "RSVP") {
			t.Fatal("a confirm email went to a bounced address")
		}
	}
}

// R27: a request whose address bounced, from the "we got your request"
// email, says so beside it, since the approval email won't reach them; it
// is declined like any other, and nothing about it is kept.
func TestDecliningABouncedRequest(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	user, password, _ := s.hookSecret(admin, "")
	s.browser().post("/request", "/request", requestForm("Sam Typo", "sam@exmaple.org"))
	s.work()
	s.hook(user, password, hardBounce(1, "sam@exmaple.org"))
	if s.Count(t, `SELECT count(*) FROM mail_stops`) != 1 {
		t.Fatal("the bounce wasn't recorded on the waiting request")
	}
	page := admin.get("/admin/requests").body
	if !strings.Contains(page, "We can't email this address (it bounced)") {
		t.Fatal("the requests page doesn't say the address bounced")
	}
	uid := between(page, `/admin/requests/`, `/approve`)
	if r := admin.post("/admin/requests", "/admin/requests/"+uid+"/decline", nil); r.header.Get("Location") != "/admin/requests?done=declined" {
		t.Fatalf("decline: %d %s", r.status, r.header.Get("Location"))
	}
	if s.Count(t, `SELECT count(*) FROM people WHERE email = 'sam@exmaple.org'`)+s.Count(t, `SELECT count(*) FROM mail_stops`) != 0 {
		t.Fatal("something about a declined person was kept")
	}
}

// The monthly audit checkpoint, mailed straight to every admin, skips one
// whose address bounces; with nobody left, the log says so.
func TestCheckpointSkipsABouncedAdmin(t *testing.T) {
	var buf bytes.Buffer
	env := testenv.New(t)
	env.Log = slog.New(slog.NewTextHandler(&buf, nil))
	s := newSiteOn(t, env)
	admin := s.finishSetup()
	user, password, _ := s.hookSecret(admin, "")
	s.hook(user, password, hardBounce(1, "pat@cloverdale.example"))
	s.runner.Schedule(context.Background())
	s.Clock.Advance(40 * 24 * time.Hour)
	s.work()
	for _, m := range s.outbox.All() {
		if m.Subject == "This month's audit checkpoint" {
			t.Fatal("the checkpoint went to a bounced address")
		}
	}
	if n := s.Count(t, `SELECT count(*) FROM jobs WHERE state = 'failed'`); n != 0 {
		t.Fatalf("%d jobs failed", n)
	}
	if !strings.Contains(buf.String(), "went to nobody") {
		t.Fatal("nothing in the log about an email that reached no administrator")
	}
}

// R103: the person's own unsubscribe on the broadcast stream records a
// broadcast stop, audited as the system, and turns no switch off; the same
// record again changes nothing. Only the broadcast stream sending again
// lifts it. On either stream a hard bounce or complaint is still one. A
// suppression the church made is a block on the broadcast stream (R104)
// and a bounce on the transactional one (R72); an unsubscribe on a stream
// the site does not send on changes nothing.
func TestSubscriptionChanges(t *testing.T) {
	s := newSite(t)
	admin, mel, _, _ := studyGroup(t, s)
	user, password, _ := s.hookSecret(admin, "")
	audit := s.Count(t, `SELECT count(*) FROM audit_log`)
	s.hook(user, password, unsubscribed(1, "Ann@Example.org"))
	if got := s.stops("ann@example.org"); len(got) != 1 || got[0] != "broadcast" || len(s.off("ann@example.org")) != 0 {
		t.Fatalf("an unsubscribe on the broadcast stream: stops %v, off %v", got, s.off("ann@example.org"))
	}
	var actor, subjects, details string
	s.Writer.QueryRow(`SELECT actor, subjects, details FROM audit_log WHERE action = 'email.report' ORDER BY seq DESC LIMIT 1`).Scan(&actor, &subjects, &details)
	if actor != "system" || !strings.Contains(subjects, personUID(s, "ann@example.org")) || !strings.Contains(details, `"report":"broadcast"`) || strings.Contains(subjects+details, "@") {
		t.Fatalf("the audit row: %s %s %s", actor, subjects, details)
	}
	s.hook(user, password, unsubscribed(1, "ann@example.org"))
	s.hook(user, password, unsubscribed(2, "ann@example.org"))
	if s.Count(t, `SELECT count(*) FROM audit_log`) != audit+1 || len(s.stops("ann@example.org")) != 1 {
		t.Fatal("the same unsubscribe again wrote")
	}
	s.hook(user, password, subscriptionChange(3, "ann@example.org", "outbound", "", "Customer", false))
	if got := s.stops("ann@example.org"); len(got) != 1 || s.Count(t, `SELECT count(*) FROM audit_log`) != audit+1 {
		t.Fatalf("the transactional stream sending again lifted it: %v", got)
	}
	s.hook(user, password, subscriptionChange(4, "ann@example.org", "broadcast", "", "Customer", false))
	if got := s.stops("ann@example.org"); len(got) != 0 {
		t.Fatalf("the broadcast stream sending again didn't lift it: %v", got)
	}
	s.hook(user, password, subscriptionChange(5, "mel@example.org", "broadcast", "HardBounce", "Recipient", true))
	s.hook(user, password, subscriptionChange(6, "mel@example.org", "broadcast", "SpamComplaint", "Recipient", true))
	if got := s.stops("mel@example.org"); strings.Join(got, " ") != "bounce complaint" {
		t.Fatalf("Postmark's own suppressions on the broadcast stream: %v", got)
	}
	s.hook(user, password, subscriptionChange(7, "pat@cloverdale.example", "broadcast", "ManualSuppression", "Customer", true))
	if got := s.stops("pat@cloverdale.example"); len(got) != 1 || got[0] != "blocked" {
		t.Fatalf("the church's own suppression on the broadcast stream: %v", got)
	}
	s.hook(user, password, subscriptionChange(9, "pat@cloverdale.example", "outbound", "ManualSuppression", "Customer", true))
	if got := s.stops("pat@cloverdale.example"); strings.Join(got, " ") != "blocked bounce" {
		t.Fatalf("the church's own suppression on the transactional stream: %v", got)
	}
	audit = s.Count(t, `SELECT count(*) FROM audit_log`)
	s.hook(user, password, subscriptionChange(8, "ann@example.org", "old-news", "ManualSuppression", "Recipient", true))
	if len(s.stops("ann@example.org"))+len(s.off("ann@example.org")) != 0 || s.Count(t, `SELECT count(*) FROM audit_log`) != audit {
		t.Fatal("an unsubscribe on another stream changed something")
	}
	_ = mel
}

// A church whose broadcast stream has another id: an unsubscribe there is
// the one that stops announcements and reminders.
func TestABroadcastStreamOfAnotherID(t *testing.T) {
	s := newSite(t)
	admin, _, _, _ := studyGroup(t, s)
	user, password, _ := s.hookSecret(admin, "")
	s.Writer.Exec(`INSERT INTO settings (key, value, updated_at) VALUES ('mail.postmark.broadcast', 'church-news', 0)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`)
	s.hook(user, password, unsubscribed(1, "ann@example.org"))
	s.hook(user, password, subscriptionChange(2, "mel@example.org", "church-news", "ManualSuppression", "Recipient", true))
	if len(s.stops("ann@example.org")) != 0 || strings.Join(s.stops("mel@example.org"), "") != "broadcast" {
		t.Fatalf("stops %v %v", s.stops("ann@example.org"), s.stops("mel@example.org"))
	}
}

// R70: Postmark sending to an address again clears Fold's stops on it,
// bounce and complaint alike, audited as the system; a change made in
// Postmark's own pages, with no message id, counts like any other.
func TestReactivatingInPostmarkClears(t *testing.T) {
	s := newSite(t)
	admin, _, _, _ := studyGroup(t, s)
	user, password, _ := s.hookSecret(admin, "")
	s.hook(user, password, hardBounce(1, "ann@example.org"))
	s.hook(user, password, spamComplaint(2, "ann@example.org"))
	s.hook(user, password, subscriptionChange(3, "ann@example.org", "outbound", "", "Customer", false))
	if got := s.stops("ann@example.org"); len(got) != 0 {
		t.Fatalf("still stopped: %v", got)
	}
	var actor, details string
	s.Writer.QueryRow(`SELECT actor, details FROM audit_log WHERE action = 'email.report' ORDER BY seq DESC LIMIT 1`).Scan(&actor, &details)
	if actor != "system" || !strings.Contains(details, "resubscribe") || strings.Contains(details, "@") {
		t.Fatalf("the audit row: %s %s", actor, details)
	}
	s.browser().post("/signin", "/signin", url.Values{"email": {"ann@example.org"}})
	s.work()
	if m, ok := s.outbox.LatestTo("ann@example.org"); !ok || !strings.Contains(m.Subject, "sign-in link") {
		t.Fatal("no sign-in link once Postmark sends again")
	}
	// From Postmark's own pages: suppressed by hand is a bounce (R72), and
	// reactivated by hand clears it.
	s.hook(user, password, pageChange("ann@example.org", true))
	if got := s.stops("ann@example.org"); len(got) != 1 || got[0] != "bounce" {
		t.Fatalf("a suppression made in Postmark's pages: %v", got)
	}
	s.hook(user, password, pageChange("ann@example.org", false))
	if got := s.stops("ann@example.org"); len(got) != 0 {
		t.Fatalf("a reactivation made in Postmark's pages: %v", got)
	}
}

// R72: Postmark's other stops, a badly formed address and one deactivated
// or suppressed by hand, are bounces: shown on the person, cleared the
// same way, and never a switch of theirs turned off. Two made in Postmark's
// pages in the same instant, for two addresses, both count.
func TestPostmarksOtherStopsAreBounces(t *testing.T) {
	s := newSite(t)
	admin, mel, ann, group := studyGroup(t, s)
	bo := s.member("Bo Member", "bo@example.org")
	bo.post("/groups/"+group, "/groups/"+group+"/join", nil)
	user, password, _ := s.hookSecret(admin, "")
	s.hook(user, password, strings.Replace(hardBounce(1, "ann@example.org"), "HardBounce", "BadEmailAddress", 1))
	s.hook(user, password, strings.Replace(hardBounce(2, "mel@example.org"), "HardBounce", "ManuallyDeactivated", 1))
	s.hook(user, password, pageChange("bo@example.org", true))
	s.hook(user, password, pageChange("pat@cloverdale.example", true))
	for _, a := range []string{"ann@example.org", "mel@example.org", "bo@example.org", "pat@cloverdale.example"} {
		if got := s.stops(a); len(got) != 1 || got[0] != "bounce" || len(s.off(a)) != 0 {
			t.Errorf("%s: stops %v, off %v", a, got, s.off(a))
		}
	}
	if r := admin.get("/admin/people/" + personUID(s, "bo@example.org")); !strings.Contains(r.body, "Email bouncing since") {
		t.Fatal("not shown on the person")
	}
	bouncing := personUID(s, "bo@example.org")
	admin.post("/admin/people/"+bouncing, "/admin/people/"+bouncing+"/email/clear?kind=bounce", nil)
	if got := s.stops("bo@example.org"); len(got) != 0 {
		t.Fatalf("not cleared: %v", got)
	}
	_, _ = mel, ann
}

// Mail already queued when the bounce arrives is not sent when its job
// runs, and is marked not sent: an optional notice, an announcement and a
// reminder, each held back by a mail service that was down.
func TestQueuedMailStopsWhenTheBounceArrives(t *testing.T) {
	s, admin, event, date := reminderEvent(t, "")
	ann := s.member("Ann Member", "ann@example.org")
	answer(ann, date, "going", "date")
	user, password, _ := s.hookSecret(admin, "")
	s.outbox.Fail = fmt.Errorf("the mail service is down")
	s.addTo(admin, s.groupOf(event), "ann@example.org")
	f := announceForm("send", "Parking", "Park at the back.")
	f["answer"] = []string{"going"}
	uid := sentUID(t, admin.write("date="+date, f))
	s.remindAt("2026-11-30T18:00")
	if n := s.Count(t, `SELECT count(*) FROM jobs WHERE state = 'pending' AND kind IN ('mail.notice_optional', 'mail.announcement', 'mail.reminder')`); n < 3 {
		t.Fatalf("%d emails waiting, want the notice, the announcement and the reminder", n)
	}
	s.outbox.Fail = nil
	s.hook(user, password, hardBounce(1, "ann@example.org"))
	sent := len(s.outbox.All())
	for range 3 {
		s.Clock.Advance(time.Hour)
		s.work()
	}
	for _, m := range s.outbox.All()[:len(s.outbox.All())-sent] {
		if m.To == "ann@example.org" {
			t.Errorf("sent %q after the bounce", m.Subject)
		}
	}
	if s.Count(t, `SELECT count(*) FROM jobs WHERE state = 'pending' AND kind LIKE 'mail.%'`) != 0 {
		t.Fatal("email still waiting")
	}
	annID := `(SELECT id FROM people WHERE email = 'ann@example.org')`
	if s.Count(t, `SELECT count(*) FROM recipients WHERE state = 'off' AND person_id = `+annID) != 1 ||
		s.Count(t, `SELECT count(*) FROM reminders WHERE state = 'off' AND person_id = `+annID) != 1 ||
		s.Count(t, `SELECT count(*) FROM unsubscribes WHERE person_id = `+annID) != 0 {
		t.Fatal("not marked as not sent, or an unsubscribe link outlived its email")
	}
	if r := admin.get("/announcements/" + uid); !strings.Contains(r.body, "didn&#39;t get it by email") {
		t.Fatalf("the announcement's page: %s", between(r.body, "Its emails", "</section>"))
	}
}

// A confirmed guest whose address bounces gets no more email: not the
// email moving them up off the waitlist with its manage link, nor the
// reminder.
func TestABouncedGuestGetsNothing(t *testing.T) {
	s, admin, _, date := reminderEvent(t, "1")
	mia := s.member("Mia Member", "mia@example.org")
	answer(mia, date, "going", "date")
	s.guestGoing(date, "Gina Guest", "gina@example.org")
	if answerOf(s, "gina@example.org") != "waiting" {
		t.Fatalf("the guest is %q", answerOf(s, "gina@example.org"))
	}
	user, password, _ := s.hookSecret(admin, "")
	s.hook(user, password, hardBounce(1, "gina@example.org"))
	sent := len(s.outbox.All())
	answer(mia, date, "cant", "date")
	s.work()
	if answerOf(s, "gina@example.org") != "going" {
		t.Fatal("the guest wasn't moved up")
	}
	s.remindAt("2026-11-30T18:00")
	for _, m := range s.outbox.All()[:len(s.outbox.All())-sent] {
		if m.To == "gina@example.org" {
			t.Errorf("sent %q to a bounced guest", m.Subject)
		}
	}
	if _, ok := s.outbox.LatestTo("mia@example.org"); !ok {
		t.Fatal("nobody was emailed")
	}
}

// R71: a person whose email is stopped sees it on their own email
// settings page, with what to do.
func TestTheirOwnPageSaysTheirEmailIsStopped(t *testing.T) {
	s := newSite(t)
	admin, _, ann, _ := studyGroup(t, s)
	if r := ann.get("/email"); strings.Contains(r.body, "Ask an admin") {
		t.Fatal("a stop shown with none")
	}
	user, password, _ := s.hookSecret(admin, "")
	s.hook(user, password, spamComplaint(1, "ann@example.org"))
	if r := ann.get("/email"); !strings.Contains(r.body, "Optional email to you is paused, because one of our emails was marked as spam.") {
		t.Fatalf("a complaint: %s", between(r.body, "<main", "</main>"))
	}
	s.hook(user, password, hardBounce(2, "ann@example.org"))
	if r := ann.get("/email"); !strings.Contains(r.body, "We can&#39;t reach your email address right now (it bounced). Ask an admin to check it.") {
		t.Fatalf("a bounce: %s", between(r.body, "<main", "</main>"))
	}
}

// A record about an address nobody has now (a guest's confirm link sent to
// a stranger, say), a soft bounce, a delivery, an unknown type or a body
// that is not a record: each is answered 200, so Postmark stops sending
// it, and changes nothing.
func TestRecordsThatChangeNothing(t *testing.T) {
	s := newSite(t)
	admin, _, _, _ := studyGroup(t, s)
	user, password, _ := s.hookSecret(admin, "")
	audit := s.Count(t, `SELECT count(*) FROM audit_log`)
	for name, body := range map[string]string{
		"nobody's address": hardBounce(1, "stranger@example.org"),
		"a soft bounce":    strings.Replace(hardBounce(2, "ann@example.org"), "HardBounce", "SoftBounce", 1),
		"a delivery":       `{"RecordType":"Delivery","MessageID":"m","Recipient":"ann@example.org","DeliveredAt":"2026-11-25T10:53:34Z"}`,
		"an unknown type":  `{"RecordType":"Inbound","Email":"ann@example.org"}`,
		"not JSON":         `Email=ann@example.org`,
		"empty":            ``,
	} {
		if r := s.hook(user, password, body); r.status != http.StatusOK {
			t.Errorf("%s: %d", name, r.status)
		}
	}
	if s.Count(t, `SELECT count(*) FROM mail_stops`)+s.Count(t, `SELECT count(*) FROM mail_off`) != 0 || s.Count(t, `SELECT count(*) FROM audit_log`) != audit {
		t.Fatal("a record that should change nothing changed something")
	}
}

// The same record sent again changes nothing, and never undoes a Clear; a
// new bounce after a Clear stops the address again. Clear is an admin's
// alone, asks first, is audited, and lets mail go again.
func TestReplaysAndClear(t *testing.T) {
	s := newSite(t)
	admin, mel, _, _ := studyGroup(t, s)
	user, password, _ := s.hookSecret(admin, "")
	s.hook(user, password, hardBounce(5, "ann@example.org"))
	s.hook(user, password, spamComplaint(6, "ann@example.org"))
	audit := s.Count(t, `SELECT count(*) FROM audit_log`)
	s.hook(user, password, hardBounce(5, "ann@example.org"))
	if s.Count(t, `SELECT count(*) FROM audit_log`) != audit || len(s.stops("ann@example.org")) != 2 {
		t.Fatal("a replay wrote")
	}
	ann := personUID(s, "ann@example.org")
	page := admin.get("/admin/people/" + ann)
	if !strings.Contains(page.body, "Email bouncing since Wed, Nov 25, 2026") || !strings.Contains(page.body, "Marked our email as spam on Wed, Nov 25, 2026") ||
		!strings.Contains(page.body, `action="/admin/people/`+ann+`/email/clear?kind=bounce"`) {
		t.Fatalf("the admin's page: %s", between(page.body, "<main", "</main>"))
	}
	if r := mel.post("/groups", "/admin/people/"+ann+"/email/clear?kind=bounce", nil); r.status != http.StatusNotFound || len(s.stops("ann@example.org")) != 2 {
		t.Fatalf("a leader cleared it: %d", r.status)
	}
	r := admin.post("/admin/people/"+ann, "/admin/people/"+ann+"/email/clear?kind=bounce", nil)
	if r.header.Get("Location") != "/admin/people/"+ann+"?done=cleared-bounce" || len(s.stops("ann@example.org")) != 1 {
		t.Fatalf("clear: %d %s", r.status, r.header.Get("Location"))
	}
	if page := admin.get(r.header.Get("Location")); !strings.Contains(page.body, "Cleared. The site emails them again.") || strings.Contains(page.body, "Email bouncing") {
		t.Fatal("the page after clearing")
	}
	var actor, subjects, details string
	s.Writer.QueryRow(`SELECT actor, subjects, details FROM audit_log WHERE action = 'email.clear'`).Scan(&actor, &subjects, &details)
	if actor != personUID(s, "pat@cloverdale.example") || !strings.Contains(subjects, ann) || !strings.Contains(details, "bounce") || strings.Contains(details, "@") {
		t.Fatalf("the audit row: %s %s %s", actor, subjects, details)
	}
	s.hook(user, password, hardBounce(5, "ann@example.org"))
	if got := s.stops("ann@example.org"); len(got) != 1 || got[0] != "complaint" {
		t.Fatalf("a replay undid the Clear: %v", got)
	}
	s.browser().post("/signin", "/signin", url.Values{"email": {"ann@example.org"}})
	s.work()
	if m, ok := s.outbox.LatestTo("ann@example.org"); !ok || !strings.Contains(m.Subject, "sign-in link") {
		t.Fatal("no sign-in link after clearing")
	}
	s.hook(user, password, hardBounce(8, "ann@example.org"))
	if got := s.stops("ann@example.org"); len(got) != 2 {
		t.Fatalf("a new bounce after a Clear: %v", got)
	}
}

// A stop holds only for the address it was about: once the person has
// another address, it no longer counts, and the old address is nobody's.
func TestAStopFollowsTheAddress(t *testing.T) {
	s := newSite(t)
	admin, _, _, _ := studyGroup(t, s)
	user, password, _ := s.hookSecret(admin, "")
	s.hook(user, password, hardBounce(5, "ann@example.org"))
	s.Writer.Exec(`UPDATE people SET email = 'ann@new.example' WHERE email = 'ann@example.org'`)
	if got := s.stops("ann@new.example"); len(got) != 0 {
		t.Fatalf("the stop followed her to a new address: %v", got)
	}
	if r := admin.get("/admin/people/" + personUID(s, "ann@new.example")); strings.Contains(r.body, "Email bouncing") {
		t.Fatal("the page shows an old address's bounce")
	}
}

// Milestone 2's composer counts a bounced or complained person among those
// who won't get it, the reason only to an admin; the send and Try again
// leave them out.
func TestComposerCountsStoppedAddresses(t *testing.T) {
	s := newSite(t)
	admin, mel, ann, group := studyGroup(t, s)
	bo := s.member("Bo Member", "bo@example.org")
	bo.post("/groups/"+group, "/groups/"+group+"/join", nil)
	cy := s.member("Cy Member", "cy@example.org")
	cy.post("/groups/"+group, "/groups/"+group+"/join", nil)
	cy.post("/email", "/email", url.Values{"set": {"leaders.off"}})
	user, password, _ := s.hookSecret(admin, "")
	s.hook(user, password, spamComplaint(1, "bo@example.org"))
	r := mel.write("group="+group, announceForm("preview", "Rain plan", "Indoors"))
	if !strings.Contains(r.body, "2 of them won&#39;t get this email.") || strings.Contains(r.body, "spam") || strings.Contains(r.body, "turned off") {
		t.Fatalf("a leader's preview: %s", between(r.body, "Who it will reach", "</section>"))
	}
	r = admin.write("group="+group, announceForm("preview", "Rain plan", "Indoors"))
	if !strings.Contains(r.body, "2 of them won&#39;t get this email: 1 turned off messages from leaders and 1 marked our email as spam.") {
		t.Fatalf("an admin's preview: %s", between(r.body, "Who it will reach", "</section>"))
	}
	// A send that fails for everyone; Ann's address bounces before Try
	// again, which leaves her out.
	s.outbox.Fail = fmt.Errorf("the mail service is down")
	uid := sentUID(t, mel.write("group="+group, announceForm("send", "Rain plan", "Indoors")))
	for range 8 {
		s.work()
		s.Clock.Advance(time.Hour)
	}
	s.outbox.Fail = nil
	s.hook(user, password, hardBounce(2, "ann@example.org"))
	sent := len(s.outbox.All())
	mel.post("/announcements/"+uid, "/announcements/"+uid+"/retry", nil)
	s.work()
	got := map[string]bool{}
	for _, m := range s.outbox.All()[:len(s.outbox.All())-sent] {
		got[m.To] = true
	}
	if len(got) != 1 || !got["mel@example.org"] {
		t.Fatalf("tried again for %v", got)
	}
	_ = ann
}

// AGENTS.md: exactly two POSTs carry no CSRF token, the one-click
// unsubscribe and the webhook, each matched exactly; every other route in
// routes.go, and every near miss, is refused without one.
func TestOnlyTwoPostsSkipTheCSRFCheck(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	src, err := os.ReadFile("routes.go")
	if err != nil {
		t.Fatal(err)
	}
	routes := regexp.MustCompile(`mux\.Handle\("POST ([^"]*)"(\+hookPath)?`).FindAllStringSubmatch(string(src), -1)
	if len(routes) < 60 {
		t.Fatalf("found only %d POST routes", len(routes))
	}
	var exempt []string
	paths := []string{"/hooks/postmark/", "/hooks/postmark/x", "/hooks/postmarkx", "/hooks/Postmark", "/hooks", "/u/x/y", "/u/"}
	for _, m := range routes {
		p := m[1]
		if m[2] != "" {
			p += "/hooks/postmark"
		}
		paths = append(paths, regexp.MustCompile(`\{[^}]+\}`).ReplaceAllString(p, "x"))
	}
	for _, p := range paths {
		r := s.browser().postRaw(p, url.Values{}, nil)
		if !strings.Contains(r.body, "That page was out of date") {
			exempt = append(exempt, p)
		}
	}
	if strings.Join(exempt, " ") != "/u/x /hooks/postmark" {
		t.Fatalf("posts without a CSRF token: %v", exempt)
	}
}
