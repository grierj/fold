package app_test

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	foldkeys "fold/internal/keys"
	"fold/internal/server"
	"fold/internal/testenv"
)

// R103: the composer counts someone who unsubscribed from the broadcast
// stream in their email app among those who won't get it, the reason only
// to an admin.
func TestTheComposerCountsABroadcastStop(t *testing.T) {
	s := newSite(t)
	admin, mel, _, group := studyGroup(t, s)
	user, password, _ := s.hookSecret(admin, "")
	s.hook(user, password, unsubscribed(1, "ann@example.org"))
	f := announceForm("preview", "Rain plan", "Indoors")
	if r := mel.write("group="+group, f); !strings.Contains(r.body, "1 of them won&#39;t get this email.") || strings.Contains(r.body, "unsubscribed") {
		t.Fatalf("a leader's preview: %s", between(r.body, "Who it will reach", "</section>"))
	}
	if r := admin.write("group="+group, f); !strings.Contains(r.body, "1 of them won&#39;t get this email. They unsubscribed from announcements and reminders through their email app.") {
		t.Fatalf("an admin's preview: %s", between(r.body, "Who it will reach", "</section>"))
	}
}

// R103: someone who unsubscribed from the broadcast stream gets no
// announcement and no reminder, each recorded as not emailed, while a
// notice under event updates, which goes on the transactional stream, and
// a sign-in link still reach them.
func TestABroadcastStopHoldsAnnouncementsAndReminders(t *testing.T) {
	s, admin, _, date := reminderEvent(t, "")
	ann := s.member("Ann Member", "ann@example.org")
	mia := s.member("Mia Member", "mia@example.org")
	answer(ann, date, "going", "date")
	answer(mia, date, "going", "date")
	user, password, _ := s.hookSecret(admin, "")
	s.hook(user, password, unsubscribed(1, "ann@example.org"))
	f := announceForm("send", "Parking", "Park at the back.")
	f["answer"] = []string{"going"}
	sent := len(s.outbox.All())
	sentUID(t, admin.write("date="+date, f))
	s.work()
	s.remindAt("2026-11-30T18:00")
	// Made a host of a church-wide event: event updates, on the
	// transactional stream.
	r := admin.post("/events/new", "/events/new", eventForm("Family supper", "2026-12-05", "11:00", "once"))
	wide := strings.TrimPrefix(strings.SplitN(r.header.Get("Location"), "?", 2)[0], "/events/")
	admin.post("/events/"+wide+"/hosts", "/events/"+wide+"/hosts/add", url.Values{"person": {s.uidOf("ann@example.org")}})
	s.work()
	got := map[string][]string{}
	for _, m := range s.outbox.All()[:len(s.outbox.All())-sent] {
		got[m.To] = append(got[m.To], m.Subject)
	}
	if subjects := strings.Join(got["ann@example.org"], "|"); !strings.Contains(subjects, "You're hosting an event") || strings.Contains(subjects, "Parking") || strings.Contains(subjects, "Reminder") {
		t.Fatalf("she got %q", got["ann@example.org"])
	}
	if len(got["mia@example.org"]) != 2 {
		t.Fatalf("Mia got %q", got["mia@example.org"])
	}
	annID := `(SELECT id FROM people WHERE email = 'ann@example.org')`
	if s.Count(t, `SELECT count(*) FROM recipients WHERE state = 'off' AND person_id = `+annID) != 1 ||
		s.Count(t, `SELECT count(*) FROM reminders WHERE state = 'off' AND person_id = `+annID) != 1 ||
		s.Count(t, `SELECT count(*) FROM unsubscribes WHERE kind = 'leaders' AND person_id = `+annID) != 0 {
		t.Fatal("not recorded as not emailed, or an unsubscribe link made for email never sent")
	}
	// A sign-in link still goes.
	s.browser().post("/signin", "/signin", url.Values{"email": {"ann@example.org"}})
	s.work()
	if m, ok := s.outbox.LatestTo("ann@example.org"); !ok || !strings.Contains(m.Subject, "sign-in link") {
		t.Fatal("no sign-in link")
	}
}

// fakePostmark is Postmark's API for lifting a stop: it keeps each request
// to lift one and answers status, with "Deleted" on a 200 unless failed;
// its list of the stream's stops holds the address only while listed.
type fakePostmark struct {
	mu             sync.Mutex
	status         int
	failed, listed bool
	requests       []string // method, path, token and body
}

func (f *fakePostmark) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.HasSuffix(r.URL.Path, "/suppressions/dump") {
		if f.listed {
			fmt.Fprintf(w, `{"Suppressions":[{"EmailAddress":%q,"SuppressionReason":"ManualSuppression","Origin":"Recipient"}]}`, r.URL.Query().Get("EmailAddress"))
		} else {
			w.Write([]byte(`{"Suppressions":[]}`))
		}
		return
	}
	b, _ := io.ReadAll(r.Body)
	f.requests = append(f.requests, r.Method+" "+r.URL.Path+" "+r.Header.Get("X-Postmark-Server-Token")+" "+string(b))
	w.WriteHeader(f.status)
	if f.status == http.StatusOK {
		fmt.Fprintf(w, `{"Suppressions":[{"EmailAddress":"x","Status":%q,"Message":null}]}`, map[bool]string{true: "Failed", false: "Deleted"}[f.failed])
	}
}

func (f *fakePostmark) set(status int, failed, listed bool) {
	f.mu.Lock()
	f.status, f.failed, f.listed = status, failed, listed
	f.mu.Unlock()
}

func (f *fakePostmark) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests...)
}

// postmarkSite is a study group on a site whose jobs call pm for
// Postmark, logging into buf.
func postmarkSite(t *testing.T, pm *fakePostmark, buf *bytes.Buffer) (s *site, admin, mel, ann *browser, group string) {
	t.Helper()
	srv := httptest.NewServer(pm)
	t.Cleanup(srv.Close)
	env := testenv.New(t)
	env.Log = slog.New(slog.NewTextHandler(buf, nil))
	s = newSiteOn(t, env, func(d *server.JobDeps) { d.PostmarkAPI = srv.URL })
	admin, mel, ann, group = studyGroup(t, s)
	return s, admin, mel, ann, group
}

// onPostmark makes Postmark the church's mail service, with its token and
// a broadcast stream of its own id. Every email job would then go to the
// real Postmark, so the caller runs jobs only while none is waiting.
func (s *site) onPostmark(on bool) {
	s.t.Helper()
	provider := map[bool]string{true: "postmark", false: "outbox"}[on]
	for k, v := range map[string]string{"mail.provider": provider, "mail.postmark.broadcast": "church-news",
		"mail.postmark.token.sealed": base64.StdEncoding.EncodeToString(s.Keys.Seal(foldkeys.Settings, []byte("pm-token")))} {
		if _, err := s.Writer.Exec(`INSERT INTO settings (key, value, updated_at) VALUES (?, ?, 0) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, k, v); err != nil {
			s.t.Fatal(err)
		}
	}
}

// runOnly runs the jobs due, which must be the one job kind given.
func (s *site) runOnly(kind string) {
	s.t.Helper()
	if n := s.Count(s.t, `SELECT count(*) FROM jobs WHERE state = 'pending' AND run_at <= ? AND kind <> ?`, s.Clock.Now().Unix(), kind); n != 0 {
		s.t.Fatalf("%d other jobs waiting, which would go to the real Postmark", n)
	}
	s.work()
}

const stoppedLine = "Announcements and reminders are stopped, because you unsubscribed from one in your email app."

// R103: the person's own Email settings page says what stopped and offers
// Turn them back on, a POST with its CSRF token. It lifts the site's stop
// at once, audited as them, and the job after it lifts Postmark's: one
// request to the church's broadcast stream with the server token and the
// address, which is sealed in the job, gone when it ends, and in no log.
// The same unsubscribe sent again stops nothing; a new one stops them
// again. The admin's person page says so with no Clear, and neither its
// Clear nor an admin's own press lifts it.
func TestTurningThemBackOn(t *testing.T) {
	var buf bytes.Buffer
	pm := &fakePostmark{status: http.StatusOK}
	s, admin, mel, ann, group := postmarkSite(t, pm, &buf)
	user, password, _ := s.hookSecret(admin, "")
	if r := ann.get("/email"); strings.Contains(r.body, "Turn them back on") {
		t.Fatal("offered with nothing stopped")
	}
	s.hook(user, password, unsubscribed(1, "ann@example.org"))
	r := ann.get("/email")
	if !strings.Contains(r.body, stoppedLine) || !strings.Contains(r.body, `action="/email/broadcast"`) || !strings.Contains(r.body, "Turn them back on") {
		t.Fatalf("her page: %s", between(r.body, "<main", "</main>"))
	}
	uid := personUID(s, "ann@example.org")
	page := admin.get("/admin/people/" + uid).body
	if !strings.Contains(page, "Unsubscribed from announcements and reminders through their email app since Wed, Nov 25, 2026") ||
		!strings.Contains(page, "It&#39;s their choice, so only they can turn them back on") || strings.Contains(page, "kind=broadcast") || strings.Contains(page, ">Clear<") {
		t.Fatalf("the admin's page: %s", between(page, "<main", "</main>"))
	}
	if r := admin.post("/admin/people/"+uid, "/admin/people/"+uid+"/email/clear?kind=broadcast", nil); r.status != http.StatusNotFound {
		t.Fatalf("an admin's Clear: %d", r.status)
	}
	admin.post("/email", "/email/broadcast", nil)
	mel.post("/email", "/email/broadcast", nil)
	if len(s.stops("ann@example.org")) != 1 || s.Count(t, `SELECT count(*) FROM jobs WHERE kind = 'mail.broadcast_on'`) != 0 {
		t.Fatal("someone else turned hers back on")
	}

	s.onPostmark(true)
	if r := ann.postRaw("/email/broadcast", url.Values{}, nil); len(s.stops("ann@example.org")) != 1 || !strings.Contains(r.body, "That page was out of date") {
		t.Fatal("turned back on without a CSRF token")
	}
	r = ann.post("/email", "/email/broadcast", nil)
	if r.header.Get("Location") != "/email?done=broadcast-on" || len(s.stops("ann@example.org")) != 0 {
		t.Fatalf("turn them back on: %d %s", r.status, r.header.Get("Location"))
	}
	var actor, subjects, details string
	s.Writer.QueryRow(`SELECT actor, subjects, details FROM audit_log WHERE action = 'email.broadcast_on'`).Scan(&actor, &subjects, &details)
	if actor != uid || !strings.Contains(subjects, uid) || strings.Contains(subjects+details, "@") {
		t.Fatalf("the audit row: %s %s %s", actor, subjects, details)
	}
	if strings.Contains(s.dump("jobs"), "ann@") {
		t.Fatal("the address is in the jobs table unsealed")
	}
	s.runOnly("mail.broadcast_on")
	if got := pm.seen(); len(got) != 1 || got[0] != `POST /message-streams/church-news/suppressions/delete pm-token {"Suppressions":[{"EmailAddress":"ann@example.org"}]}` {
		t.Fatalf("Postmark was asked %q", got)
	}
	if s.Count(t, `SELECT count(*) FROM jobs WHERE kind = 'mail.broadcast_on' AND state = 'done' AND secret IS NULL`) != 1 {
		t.Fatal("the job didn't end done, its secret erased")
	}
	if r := ann.get("/email?done=broadcast-on"); !strings.Contains(r.body, "Turned back on. Announcements and reminders come to you again.") || strings.Contains(r.body, stoppedLine) {
		t.Fatalf("her page after: %s", between(r.body, "<main", "</main>"))
	}
	if strings.Contains(buf.String(), "ann@") {
		t.Fatalf("her address is in the log:\n%s", buf.String())
	}
	s.onPostmark(false)

	// Postmark's own record of the lift, and the first unsubscribe sent
	// again, change nothing; an announcement reaches her.
	s.hook(user, password, subscriptionChange(2, "ann@example.org", "church-news", "", "Customer", false))
	s.hook(user, password, subscriptionChange(1, "ann@example.org", "church-news", "ManualSuppression", "Recipient", true))
	if len(s.stops("ann@example.org")) != 0 {
		t.Fatal("stopped again by a record already used")
	}
	sentUID(t, mel.write("group="+group, announceForm("send", "Rain plan", "Indoors")))
	s.work()
	if m, ok := s.outbox.LatestTo("ann@example.org"); !ok || m.Subject != "Rain plan" {
		t.Fatal("no announcement once turned back on")
	}
	// Pressed again from an old page: nothing to do, and nothing queued.
	ann.post("/email", "/email/broadcast", nil)
	if s.Count(t, `SELECT count(*) FROM jobs WHERE kind = 'mail.broadcast_on'`) != 1 {
		t.Fatal("a second press queued another job")
	}
	s.hook(user, password, subscriptionChange(3, "ann@example.org", "church-news", "ManualSuppression", "Recipient", true))
	if got := s.stops("ann@example.org"); len(got) != 1 || got[0] != "broadcast" {
		t.Fatalf("a new unsubscribe: %v", got)
	}
}

const notOnLine = "Announcements and reminders could not be turned back on. Try again on your Email settings page, or ask an admin."

// When Postmark refuses to lift its stop, or the last try fails, the
// site's stop goes back on as it was, so the page offers to turn them back
// on again, and the person is told at the bell, with no email. Nothing
// reaches the log.
func TestAFailedTurnBackOnTellsThem(t *testing.T) {
	var buf bytes.Buffer
	pm := &fakePostmark{status: http.StatusUnprocessableEntity}
	s, admin, _, ann, _ := postmarkSite(t, pm, &buf)
	user, password, _ := s.hookSecret(admin, "")
	s.hook(user, password, unsubscribed(1, "ann@example.org"))
	since := s.Count(t, `SELECT since FROM mail_stops WHERE kind = 'broadcast'`)
	s.onPostmark(true)
	s.Clock.Advance(time.Hour)
	ann.post("/email", "/email/broadcast", nil)
	sent := len(s.outbox.All())
	s.runOnly("mail.broadcast_on")
	if len(pm.seen()) != 1 || s.Count(t, `SELECT count(*) FROM jobs WHERE kind = 'mail.broadcast_on' AND state = 'failed'`) != 1 {
		t.Fatalf("asked Postmark %d times", len(pm.seen()))
	}
	if got := s.stops("ann@example.org"); len(got) != 1 || s.Count(t, `SELECT since FROM mail_stops WHERE kind = 'broadcast'`) != since {
		t.Fatalf("the stop didn't go back on as it was: %v", got)
	}
	if r := ann.get("/notices"); !strings.Contains(r.body, notOnLine) {
		t.Fatalf("her bell: %s", between(r.body, "<main", "</main>"))
	}
	if r := ann.get("/email"); !strings.Contains(r.body, stoppedLine) || !strings.Contains(r.body, "Turn them back on") {
		t.Fatal("not offered again")
	}
	if len(s.outbox.All()) != sent {
		t.Fatal("the failure was emailed")
	}

	// Postmark down for every try: the last puts it back.
	pm.set(http.StatusServiceUnavailable, false, false)
	ann.post("/email", "/email/broadcast", nil)
	for range 8 {
		s.runOnly("mail.broadcast_on")
		if len(s.stops("ann@example.org")) != 0 && len(pm.seen()) < 7 {
			t.Fatalf("put back after %d tries", len(pm.seen())-1)
		}
		s.Clock.Advance(time.Hour)
	}
	if len(pm.seen()) != 7 || len(s.stops("ann@example.org")) != 1 || s.Count(t, `SELECT count(*) FROM notices WHERE kind = 'email.broadcast_not_on'`) != 2 {
		t.Fatalf("after %d tries: stops %v", len(pm.seen())-1, s.stops("ann@example.org"))
	}
	if strings.Contains(buf.String(), "ann@") {
		t.Fatalf("her address is in the log:\n%s", buf.String())
	}
}

// After a restore the site may hold a stop Postmark no longer has. Postmark
// failing to lift a stop it is not holding is what was asked for: the job
// ends done and nobody is told. Failing while its list still holds the
// address is a refusal, which puts the stop back.
func TestAStopPostmarkNoLongerHolds(t *testing.T) {
	var buf bytes.Buffer
	pm := &fakePostmark{status: http.StatusOK, failed: true}
	s, admin, _, ann, _ := postmarkSite(t, pm, &buf)
	user, password, _ := s.hookSecret(admin, "")
	s.hook(user, password, unsubscribed(1, "ann@example.org"))
	s.onPostmark(true)
	ann.post("/email", "/email/broadcast", nil)
	s.runOnly("mail.broadcast_on")
	if len(s.stops("ann@example.org")) != 0 || s.Count(t, `SELECT count(*) FROM jobs WHERE kind = 'mail.broadcast_on' AND state = 'done'`) != 1 ||
		s.Count(t, `SELECT count(*) FROM notices WHERE kind = 'email.broadcast_not_on'`) != 0 {
		t.Fatalf("a stop Postmark wasn't holding: stops %v", s.stops("ann@example.org"))
	}
	s.hook(user, password, subscriptionChange(2, "ann@example.org", "church-news", "ManualSuppression", "Recipient", true))
	pm.set(http.StatusOK, true, true)
	ann.post("/email", "/email/broadcast", nil)
	s.runOnly("mail.broadcast_on")
	if len(s.stops("ann@example.org")) != 1 || s.Count(t, `SELECT count(*) FROM notices WHERE kind = 'email.broadcast_not_on'`) != 1 {
		t.Fatalf("a refusal: stops %v", s.stops("ann@example.org"))
	}
}

// R70, narrowed: Postmark keeps its stops per stream, and so does the site.
// Turning announcements and reminders back on, and Postmark's record of
// the lift on the broadcast stream, leave a bounce from the transactional
// stream, which keeps sign-in links from going until that stream sends
// again. A bounce on the broadcast stream is lifted there.
func TestAReactivationClearsOnlyItsStream(t *testing.T) {
	s := newSite(t)
	admin, mel, ann, _ := studyGroup(t, s)
	user, password, _ := s.hookSecret(admin, "")
	s.hook(user, password, hardBounce(1, "ann@example.org"))
	s.hook(user, password, unsubscribed(2, "ann@example.org"))
	ann.post("/email", "/email/broadcast", nil)
	s.work()
	s.hook(user, password, subscriptionChange(3, "ann@example.org", "broadcast", "", "Customer", false))
	if got := s.stops("ann@example.org"); strings.Join(got, " ") != "bounce" {
		t.Fatalf("after turning them back on and the lift's record: %v", got)
	}
	if r := admin.get("/admin/people/" + personUID(s, "ann@example.org")); !strings.Contains(r.body, "Email bouncing since") {
		t.Fatal("the bounce isn't shown")
	}
	sent := len(s.outbox.All())
	s.browser().post("/signin", "/signin", url.Values{"email": {"ann@example.org"}})
	s.work()
	if len(s.outbox.All()) != sent {
		t.Fatal("a sign-in link went to an address the transactional stream still stops")
	}
	s.hook(user, password, subscriptionChange(4, "ann@example.org", "outbound", "", "Customer", false))
	if got := s.stops("ann@example.org"); len(got) != 0 {
		t.Fatalf("the transactional stream sending again: %v", got)
	}

	// A bounce on each stream is two stops; each stream lifts its own.
	s.hook(user, password, hardBounce(5, "mel@example.org"))
	s.hook(user, password, subscriptionChange(6, "mel@example.org", "broadcast", "HardBounce", "Recipient", true))
	s.hook(user, password, subscriptionChange(7, "mel@example.org", "broadcast", "SpamComplaint", "Recipient", true))
	s.hook(user, password, subscriptionChange(8, "mel@example.org", "broadcast", "", "Customer", false))
	if got := s.stops("mel@example.org"); strings.Join(got, " ") != "bounce" {
		t.Fatalf("the broadcast stream sending again: %v", got)
	}
	s.hook(user, password, subscriptionChange(9, "mel@example.org", "broadcast", "HardBounce", "Recipient", true))
	s.hook(user, password, subscriptionChange(10, "mel@example.org", "outbound", "", "Customer", false))
	if got := s.stops("mel@example.org"); strings.Join(got, " ") != "bounce" {
		t.Fatalf("the transactional stream sending again: %v", got)
	}
	_ = mel
}

// The page after Turn them back on promises announcements and reminders
// only when the person's switches let them come, and says nothing changed
// when there was no stop, as for a second press from an old page.
func TestTheConfirmationSaysWhatIsTrue(t *testing.T) {
	s := newSite(t)
	admin, _, ann, _ := studyGroup(t, s)
	user, password, _ := s.hookSecret(admin, "")
	press := func(want string) {
		t.Helper()
		r := ann.post("/email", "/email/broadcast", nil)
		if page := ann.get(r.header.Get("Location")); !strings.Contains(page.body, want) {
			t.Fatalf("after the press %s: %s", r.header.Get("Location"), between(page.body, "<main", "</main>"))
		}
	}
	const promise, choices = "Turned back on. Announcements and reminders come to you again.", "Turned back on. Your email choices below still decide what comes."
	ann.post("/email", "/email", url.Values{"set": {"leaders.off"}})
	s.hook(user, password, unsubscribed(1, "ann@example.org"))
	press(choices)
	ann.post("/email", "/email", url.Values{"set": {"leaders.on"}})
	ann.post("/email", "/email", url.Values{"set": {"all.off"}})
	s.hook(user, password, unsubscribed(2, "ann@example.org"))
	press(choices)
	ann.post("/email", "/email", url.Values{"set": {"all.on"}})
	s.hook(user, password, unsubscribed(3, "ann@example.org"))
	press(promise)
	press("Nothing changed: announcements and reminders weren&#39;t stopped.")
	if r := ann.get("/email?done=broadcast-unchanged"); strings.Contains(r.body, promise) || strings.Contains(r.body, choices) {
		t.Fatal("a press that changed nothing says it turned them back on")
	}
}

// churchBlock is the church blocking an address on the broadcast stream,
// in Postmark's pages (R104).
func churchBlock(n int, email string) string {
	return subscriptionChange(n, email, "broadcast", "ManualSuppression", "Customer", true)
}

const blockedLine = "Announcements and reminders are stopped for your address. Ask an admin if you&#39;d like them again."

// R104: a block the church made on the broadcast stream stops
// announcements and reminders and nothing else: a sign-in link and a
// notice still go. The person's page says the church stopped them, with
// no button, and a press from an old page lifts nothing; the admin's page
// says so with no Clear. The composer gives the reason to an admin.
// Reactivating the address on the broadcast stream lifts it (R70).
func TestAChurchBlockStopsOnlyAnnouncements(t *testing.T) {
	s := newSite(t)
	admin, mel, ann, group := studyGroup(t, s)
	user, password, _ := s.hookSecret(admin, "")
	s.hook(user, password, churchBlock(1, "ann@example.org"))
	if got := s.stops("ann@example.org"); len(got) != 1 || got[0] != "blocked" {
		t.Fatalf("stops %v", got)
	}
	if r := admin.write("group="+group, announceForm("preview", "Rain plan", "Indoors")); !strings.Contains(r.body, "1 of them won&#39;t get this email. They&#39;re blocked from announcements and reminders in Postmark.") {
		t.Fatalf("an admin's preview: %s", between(r.body, "Who it will reach", "</section>"))
	}
	sent := len(s.outbox.All())
	sentUID(t, mel.write("group="+group, announceForm("send", "Rain plan", "Indoors")))
	other := s.start(mel, "Choir", "church")
	admin.post("/admin/groups", "/admin/groups/"+other+"/approve", url.Values{})
	s.addTo(admin, other, "ann@example.org")
	s.browser().post("/signin", "/signin", url.Values{"email": {"ann@example.org"}})
	s.work()
	var subjects []string
	for _, m := range s.outbox.All()[:len(s.outbox.All())-sent] {
		if m.To == "ann@example.org" {
			subjects = append(subjects, m.Subject)
		}
	}
	if got := strings.Join(subjects, "|"); strings.Contains(got, "Rain plan") || !strings.Contains(got, "sign-in link") || !strings.Contains(got, "added to a group") {
		t.Fatalf("she got %q", subjects)
	}
	r := ann.get("/email")
	if !strings.Contains(r.body, blockedLine) || strings.Contains(r.body, "Turn them back on") || strings.Contains(r.body, "email app") || strings.Contains(r.body, "bounced") {
		t.Fatalf("her page: %s", between(r.body, "<main", "</main>"))
	}
	if r := ann.post("/email", "/email/broadcast", nil); r.header.Get("Location") != "/email" || len(s.stops("ann@example.org")) != 1 ||
		s.Count(t, `SELECT count(*) FROM jobs WHERE kind = 'mail.broadcast_on'`) != 0 {
		t.Fatalf("a press lifted the church's block: %s", r.header.Get("Location"))
	}
	uid := personUID(s, "ann@example.org")
	page := admin.get("/admin/people/" + uid).body
	if !strings.Contains(page, "Blocked from announcements and reminders in Postmark since Wed, Nov 25, 2026") || strings.Contains(page, "bouncing") || strings.Contains(page, ">Clear<") {
		t.Fatalf("the admin's page: %s", between(page, "<main", "</main>"))
	}
	if r := admin.post("/admin/people/"+uid, "/admin/people/"+uid+"/email/clear?kind=blocked", nil); r.status != http.StatusNotFound {
		t.Fatalf("an admin's Clear: %d", r.status)
	}
	// The same block, as Postmark's Bounce record of it, adds nothing.
	s.hook(user, password, `{"RecordType":"Bounce","MessageStream":"broadcast","ID":2,"Type":"ManuallyDeactivated","MessageID":"m-2","Email":"ann@example.org","BouncedAt":"2026-11-25T16:33:54Z"}`)
	if got := s.stops("ann@example.org"); len(got) != 1 || got[0] != "blocked" {
		t.Fatalf("after the Bounce record: %v", got)
	}
	s.hook(user, password, subscriptionChange(3, "ann@example.org", "broadcast", "", "Customer", false))
	if got := s.stops("ann@example.org"); len(got) != 0 {
		t.Fatalf("the broadcast stream sending again: %v", got)
	}
	if r := ann.get("/email"); strings.Contains(r.body, blockedLine) {
		t.Fatal("still shown once lifted")
	}
}

// R104: a hard bounce on the broadcast stream holds announcements and
// reminders but not a sign-in link or a notice, and says so on both pages
// in its own words; so does a spam complaint there.
func TestABroadcastBounceHoldsOnlyBroadcastMail(t *testing.T) {
	s := newSite(t)
	admin, mel, ann, group := studyGroup(t, s)
	user, password, _ := s.hookSecret(admin, "")
	s.hook(user, password, `{"RecordType":"Bounce","MessageStream":"broadcast","ID":1,"Type":"HardBounce","MessageID":"m-1","Email":"ann@example.org","BouncedAt":"2026-11-25T16:33:54Z"}`)
	sent := len(s.outbox.All())
	sentUID(t, mel.write("group="+group, announceForm("send", "Rain plan", "Indoors")))
	s.browser().post("/signin", "/signin", url.Values{"email": {"ann@example.org"}})
	s.work()
	var subjects []string
	for _, m := range s.outbox.All()[:len(s.outbox.All())-sent] {
		if m.To == "ann@example.org" {
			subjects = append(subjects, m.Subject)
		}
	}
	if got := strings.Join(subjects, "|"); strings.Contains(got, "Rain plan") || !strings.Contains(got, "sign-in link") {
		t.Fatalf("she got %q", subjects)
	}
	r := ann.get("/email")
	if !strings.Contains(r.body, "Announcements and reminders can&#39;t reach your address right now (they bounced). Ask an admin to check it.") ||
		strings.Contains(r.body, "We can&#39;t reach your email address") || strings.Contains(r.body, "Turn them back on") {
		t.Fatalf("her page: %s", between(r.body, "<main", "</main>"))
	}
	page := admin.get("/admin/people/" + personUID(s, "ann@example.org")).body
	if !strings.Contains(page, "Announcements and reminders bouncing since") || strings.Contains(page, "Email bouncing since") || !strings.Contains(page, "kind=bounce") {
		t.Fatalf("the admin's page: %s", between(page, "<main", "</main>"))
	}

	// A spam complaint about an announcement: in its own words too.
	s.hook(user, password, `{"RecordType":"SpamComplaint","MessageStream":"broadcast","ID":2,"Type":"SpamComplaint","MessageID":"m-2","Email":"mel@example.org","BouncedAt":"2026-11-25T16:33:54Z"}`)
	r = mel.get("/email")
	if !strings.Contains(r.body, "Announcements and reminders to you are paused, because one was marked as spam. To get them again, ask an admin.") ||
		strings.Contains(r.body, "Optional email to you is paused") || strings.Contains(r.body, "Turn them back on") {
		t.Fatalf("his page: %s", between(r.body, "<main", "</main>"))
	}
	page = admin.get("/admin/people/" + personUID(s, "mel@example.org")).body
	if !strings.Contains(page, "Marked an announcement or reminder as spam on Wed, Nov 25, 2026") || strings.Contains(page, "Marked our email as spam") ||
		!strings.Contains(page, `/email/clear?kind=complaint"`) {
		t.Fatalf("the admin's page: %s", between(page, "<main", "</main>"))
	}
}

// Guests get the same on their Email settings page (R57).
func TestAGuestTurnsThemBackOn(t *testing.T) {
	s, admin, _, date := publicDate(t, "")
	g := s.guestGoing(date, "Gina Guest", "gina@example.org")
	user, password, _ := s.hookSecret(admin, "")
	s.hook(user, password, unsubscribed(1, "gina@example.org"))
	if r := g.get("/email"); !strings.Contains(r.body, stoppedLine) {
		t.Fatalf("her page: %s", between(r.body, "<main", "</main>"))
	}
	if r := g.post("/email", "/email/broadcast", nil); r.header.Get("Location") != "/email?done=broadcast-on" || len(s.stops("gina@example.org")) != 0 {
		t.Fatalf("turn them back on: %d", r.status)
	}
	// With the outbox, as on SMTP, there is no stop at the mail service to lift.
	s.work()
	if s.Count(t, `SELECT count(*) FROM jobs WHERE kind = 'mail.broadcast_on' AND state = 'done'`) != 1 {
		t.Fatal("the job didn't end done")
	}
}
