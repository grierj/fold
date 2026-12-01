package app_test

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"fold/internal/backup"
	"fold/internal/mail"
)

// studyGroup is a church-only group Mel leads, approved, with Ann as a
// member; it returns the admin's, Mel's and Ann's browsers and the uid.
func studyGroup(t *testing.T, s *site) (admin, mel, ann *browser, uid string) {
	t.Helper()
	admin = s.finishSetup()
	mel = s.member("Mel Leader", "mel@example.org")
	ann = s.member("Ann Member", "ann@example.org")
	uid = s.start(mel, "Tuesday Study", "church")
	admin.post("/admin/groups", "/admin/groups/"+uid+"/approve", url.Values{})
	ann.post("/groups/"+uid, "/groups/"+uid+"/join", nil)
	s.work()
	return admin, mel, ann, uid
}

func announceForm(action, subject, body string) url.Values {
	return url.Values{"action": {action}, "subject": {subject}, "body": {body}}
}

// write posts the composer for an audience ("group=uid", "date=uid", ...).
func (b *browser) write(to string, form url.Values) resp {
	b.s.t.Helper()
	k, v, _ := strings.Cut(to, "=")
	form.Set(k, v)
	page := "/announcements/new?" + to
	return b.post(page, "/announcements/new", form)
}

var announcementPath = regexp.MustCompile(`^/announcements/([a-z0-9]+)\?done=`)

func sentUID(t *testing.T, r resp) string {
	t.Helper()
	m := announcementPath.FindStringSubmatch(r.header.Get("Location"))
	if m == nil {
		t.Fatalf("not sent: %d %s %s", r.status, r.header.Get("Location"), between(r.body, "<main", "</main>"))
	}
	return m[1]
}

// R54, R55, DEC-130, R30: a leader writes to their group. The preview shows
// who it will reach; the list is taken again at the send, so someone who
// joins in between gets it. It comes From "Mel via the church", with
// Reply-To the church's address, on the broadcast stream, with the
// messages-from-leaders foot; the audit row keeps the words, the author
// and the people it went to, never an address.
func TestALeaderWritesToTheGroup(t *testing.T) {
	s := newSite(t)
	_, mel, ann, group := studyGroup(t, s)
	if r := ann.get("/announcements/new?group=" + group); r.status != http.StatusNotFound {
		t.Fatalf("a member opened the composer: %d", r.status)
	}
	if r := mel.get("/groups/" + group); !strings.Contains(r.body, `href="/announcements/new?group=`+group+`"`) {
		t.Fatal("no way to write from the group page")
	}
	bo := s.member("Bo Leaver", "bo@example.org")
	bo.post("/groups/"+group, "/groups/"+group+"/join", nil)
	rob := s.member("Rob Removed", "rob@example.org")
	rob.post("/groups/"+group, "/groups/"+group+"/join", nil)
	body := "Hi all,\nbring a friend.\n\nDetails: https://example.org/study?week=2 <b>bold</b> javascript:alert(1)"
	before := len(s.outbox.All())
	r := mel.write("group="+group, announceForm("preview", "This week", body))
	if !strings.Contains(r.body, "Who it will reach") || !strings.Contains(r.body, "Bo Leaver") || !strings.Contains(r.body, "4 people.") {
		t.Fatalf("preview: %s", between(r.body, "<main", "</main>"))
	}
	if !strings.Contains(r.body, `<a href="https://example.org/study?week=2" rel="noopener noreferrer">`) || strings.Contains(r.body, "<b>bold") || strings.Contains(r.body, `href="javascript`) {
		t.Fatalf("the preview's text: %s", between(r.body, "Preview", "Who it will reach"))
	}
	s.work()
	if len(s.outbox.All()) != before || s.Count(t, `SELECT count(*) FROM messages`) != 0 {
		t.Fatal("a preview saved or sent something")
	}
	// Between the preview and the send one joins, one leaves, and one is
	// removed: the send takes the list as it stands then.
	joe := s.member("Joe Joiner", "joe@example.org")
	joe.post("/groups/"+group, "/groups/"+group+"/join", nil)
	bo.post("/groups/"+group, "/groups/"+group+"/leave", nil)
	mel.post("/groups/"+group+"/members", "/groups/"+group+"/members/"+personUID(s, "rob@example.org")+"/remove", nil)
	sent := len(s.outbox.All())
	uid := sentUID(t, mel.write("group="+group, announceForm("send", "This week", body)))
	s.work()
	got := s.outbox.All()[:len(s.outbox.All())-sent]
	to := map[string]mail.Sent{}
	for _, m := range got {
		to[m.To] = m
	}
	if len(to) != 3 || to["joe@example.org"].Subject == "" || to["ann@example.org"].Subject != "This week" || to["bo@example.org"].Subject != "" || to["rob@example.org"].Subject != "" {
		t.Fatalf("sent to %v", keys(to))
	}
	m := to["ann@example.org"]
	if m.FromName != "Mel Leader via Cloverdale Church of God" || m.ReplyTo != "office@cloverdale.example" || !m.Broadcast || m.Unsubscribe == "" ||
		!strings.Contains(m.Text, body) || !strings.Contains(m.Text, "messages from leaders are on") || strings.Contains(m.Text+m.HTML, "mel@example.org") {
		t.Fatalf("the email: %+v", m)
	}
	var text, subjects, details string
	s.Writer.QueryRow(`SELECT text, subjects, details FROM audit_log WHERE action = 'announcement.send'`).Scan(&text, &subjects, &details)
	if !strings.Contains(text, "This week") || !strings.Contains(text, body) || !strings.Contains(details, personUID(s, "mel@example.org")) ||
		!strings.Contains(subjects, personUID(s, "joe@example.org")) || strings.Contains(subjects+details, "@") {
		t.Fatalf("the audit row: %q %s %s", text, subjects, details)
	}
	if r := mel.get("/announcements/" + uid); !strings.Contains(r.body, "3 sent.") {
		t.Fatalf("the author's page: %s", between(r.body, "<main", "</main>"))
	}
	if r := mel.get("/announcements"); !strings.Contains(r.body, "This week") {
		t.Fatal("the author's list")
	}
}

func keys(m map[string]mail.Sent) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

// R55, R63: a group's announcements show on its page and their own to its
// current members and leaders: a new member sees older ones, someone who
// left loses them, and a stranger, signed out or in, finds nothing.
func TestGroupAnnouncementsShowToCurrentMembers(t *testing.T) {
	s := newSite(t)
	_, mel, ann, group := studyGroup(t, s)
	s.Writer.Exec(`UPDATE groups SET visibility = 'public'`)
	uid := sentUID(t, mel.write("group="+group, announceForm("send", "Older news", "Hello")))
	s.work()
	if r := ann.get("/groups/" + group); !strings.Contains(r.body, "Older news") {
		t.Fatal("a member doesn't see it on the group page")
	}
	stranger := s.member("Sam Stranger", "sam@example.org")
	for name, b := range map[string]*browser{"a stranger": stranger, "signed out": s.browser()} {
		if r := b.get("/groups/" + group); r.status != http.StatusOK || strings.Contains(r.body, "Older news") {
			t.Errorf("%s sees it on the public group's page: %d", name, r.status)
		}
		if r := b.get("/announcements/" + uid); r.status != http.StatusNotFound {
			t.Errorf("%s reads it: %d", name, r.status)
		}
	}
	stranger.post("/groups/"+group, "/groups/"+group+"/join", nil)
	if r := stranger.get("/announcements/" + uid); r.status != http.StatusOK || !strings.Contains(r.body, "Older news") {
		t.Fatalf("a new member can't read an older one: %d", r.status)
	}
	ann.post("/groups/"+group, "/groups/"+group+"/leave", nil)
	if r := ann.get("/announcements/" + uid); r.status != http.StatusNotFound {
		t.Fatalf("someone who left still reads it: %d", r.status)
	}
}

// A leader who lost the role before a scheduled send sends nothing, and is
// told at the bell; a scheduled one can be changed and cancelled until it
// goes.
func TestAScheduledSendChecksAgain(t *testing.T) {
	s := newSite(t)
	admin, mel, ann, group := studyGroup(t, s)
	f := announceForm("schedule", "Tomorrow", "See you")
	f.Set("day", "2026-11-26")
	f.Set("time", "09:00")
	uid := sentUID(t, mel.write("group="+group, f))
	if r := mel.get("/announcements/" + uid); !strings.Contains(r.body, "Scheduled for") || !strings.Contains(r.body, "Change it") {
		t.Fatalf("the scheduled page: %s", between(r.body, "<main", "</main>"))
	}
	if r := ann.get("/announcements/" + uid); r.status != http.StatusNotFound || strings.Contains(ann.get("/groups/"+group).body, "Tomorrow") {
		t.Fatal("a member reads one not sent yet")
	}
	edit := "/announcements/" + uid + "/edit"
	if r := mel.get(edit); r.status != http.StatusOK || !strings.Contains(r.body, `value="Tomorrow"`) || !strings.Contains(r.body, `name="version" value="1"`) {
		t.Fatalf("the author's edit form: %d %s", r.status, between(r.body, "<main", "</main>"))
	}
	if r := ann.get(edit); r.status != http.StatusNotFound {
		t.Fatalf("another member's edit form: %d", r.status)
	}
	f.Set("subject", "Tomorrow, changed")
	f.Set("version", "1")
	if r := mel.post(edit, edit, f); r.header.Get("Location") != "/announcements/"+uid+"?done=schedule" {
		t.Fatalf("change: %d %s", r.status, between(r.body, "<main", "</main>"))
	}
	admin.post("/groups/"+group+"/members", "/groups/"+group+"/members/"+personUID(s, "ann@example.org")+"/leader", nil)
	admin.post("/groups/"+group+"/members", "/groups/"+group+"/members/"+personUID(s, "mel@example.org")+"/member", nil)
	if s.Count(t, `SELECT count(*) FROM memberships WHERE role = 'leader' AND person_id = (SELECT id FROM people WHERE email = 'mel@example.org')`) != 0 {
		t.Fatal("Mel is still a leader")
	}
	sent := len(s.outbox.All())
	s.Clock.Advance(24 * time.Hour)
	s.work()
	for _, m := range s.outbox.All()[:len(s.outbox.All())-sent] {
		if strings.Contains(m.Subject, "Tomorrow") {
			t.Fatalf("sent after the author lost the role: %s to %s", m.Subject, m.To)
		}
	}
	if r := mel.get("/notices"); !strings.Contains(r.body, "“Tomorrow, changed” wasn&#39;t sent, because you can no longer write to those people.") {
		t.Fatalf("the author wasn't told: %s", between(r.body, "<main", "</main>"))
	}
	if n := s.Count(t, `SELECT count(*) FROM recipients`); n != 0 {
		t.Fatalf("%d recipients for a refused send", n)
	}

	// Cancelled, it never goes.
	admin2 := admin
	g2 := s.start(admin2, "Choir", "church")
	f.Set("day", "2026-11-28")
	c := sentUID(t, admin2.write("group="+g2, f))
	admin2.post("/announcements/"+c, "/announcements/"+c+"/cancel", nil)
	s.Clock.Advance(48 * time.Hour)
	s.work()
	if n := s.Count(t, `SELECT count(*) FROM messages WHERE uid = ? AND state = 'cancelled'`, c); n != 1 || s.Count(t, `SELECT count(*) FROM recipients`) != 0 {
		t.Fatal("a cancelled announcement went")
	}
	if r := admin2.get("/announcements/" + c + "/edit"); r.header.Get("Location") != "/announcements/"+c {
		t.Fatalf("editing a cancelled one: %d %s", r.status, r.header.Get("Location"))
	}
}

// R61: a leader's sixth announcement in a day to one group's people is
// refused before any list is built; admins have no limit.
func TestASixthSendInADayIsRefused(t *testing.T) {
	s := newSite(t)
	admin, mel, _, group := studyGroup(t, s)
	for i := range 5 {
		sentUID(t, mel.write("group="+group, announceForm("send", "News "+string(rune('A'+i)), "Hello")))
	}
	r := mel.write("group="+group, announceForm("send", "Sixth", "Hello"))
	if r.status != http.StatusUnprocessableEntity || !strings.Contains(r.body, "five announcements to these people today") || s.Count(t, `SELECT count(*) FROM messages WHERE subject = 'Sixth'`) != 0 {
		t.Fatalf("a sixth send: %d", r.status)
	}
	if r := mel.write("group="+group, announceForm("preview", "Sixth", "Hello")); strings.Contains(r.body, "Who it will reach") || !strings.Contains(r.body, "five announcements") {
		t.Fatal("a preview past the limit built the list")
	}
	// One scheduled while within the limit is refused when it would go.
	f := announceForm("schedule", "Later", "Hello")
	f.Set("day", "2026-11-25")
	f.Set("time", "23:00")
	later := sentUID(t, mel.write("group="+group, f))
	s.Clock.Advance(14 * time.Hour)
	s.work()
	if s.Count(t, `SELECT count(*) FROM messages WHERE uid = ? AND state = 'refused' AND refused = 'limit'`, later) != 1 {
		t.Fatal("a scheduled sixth went")
	}
	for range 6 {
		sentUID(t, admin.write("group="+group, announceForm("send", "From the office", "Hello")))
	}
}

// R57, R46: an event's or a date's people are those signed up with the
// chosen answers, guests among them, tagged; a guest is never reached by a
// group or the whole church. Someone who turned the switch off is counted
// as not getting it, and gets nothing; someone turned off is not reached.
func TestEventAudiencesAndGuests(t *testing.T) {
	s, admin, event, date := publicDate(t, "")
	s.guestGoing(date, "Gina Guest", "gina@example.org")
	mia := s.member("Mia Member", "mia@example.org")
	ned := s.member("Ned Maybe", "ned@example.org")
	off := s.member("Olive Off", "olive@example.org")
	gone := s.member("Gus Gone", "gus@example.org")
	answer(mia, date, "going", "date")
	answer(ned, date, "maybe", "date")
	answer(off, date, "going", "date")
	answer(gone, date, "going", "date")
	off.post("/email", "/email", url.Values{"set": {"leaders.off"}})
	admin.post("/admin/people/"+personUID(s, "gus@example.org"), "/admin/people/"+personUID(s, "gus@example.org")+"/disable", nil)

	f := announceForm("preview", "Parking", "Park at the back.")
	f["answer"] = []string{"going", "waiting"}
	r := admin.write("date="+date, f)
	if !strings.Contains(r.body, `Gina Guest <span class="tag">Guest</span>`) || !strings.Contains(r.body, "Mia Member") || strings.Contains(r.body, "Ned Maybe") ||
		strings.Contains(r.body, "Gus Gone") || !strings.Contains(r.body, "1 of them won&#39;t get this email.") {
		t.Fatalf("the date's preview: %s", between(r.body, "Who it will reach", "</section>"))
	}
	sent := len(s.outbox.All())
	f.Set("action", "send")
	admin.write("date="+date, f)
	s.work()
	got := map[string]bool{}
	for _, m := range s.outbox.All()[:len(s.outbox.All())-sent] {
		got[m.To] = true
	}
	if len(got) != 2 || !got["gina@example.org"] || !got["mia@example.org"] {
		t.Fatalf("sent to %v", got)
	}
	ev := announceForm("preview", "x", "y")
	ev["answer"] = []string{"going"}
	if r := admin.write("event="+event, ev); !strings.Contains(r.body, "Gina Guest") {
		t.Fatal("an event's preview leaves out the guest")
	}
	for _, to := range []string{"to=church", "group=" + s.groupOf(event)} {
		if r := admin.write(to, announceForm("preview", "x", "y")); strings.Contains(r.body, "Gina Guest") {
			t.Errorf("%s reaches a guest", to)
		}
	}
	// The guest reads it signed in, as someone signed up.
	g := s.browser()
	g.post("/signin", "/signin", url.Values{"email": {"gina@example.org"}})
	s.work()
	g.get("/l/" + s.linkIn("gina@example.org"))
	if r := g.get("/dates/" + date); !strings.Contains(r.body, "Parking") {
		t.Fatal("the guest doesn't see it on the date page")
	}
	if r := ned.get("/dates/" + date); !strings.Contains(r.body, "Parking") {
		t.Fatal("someone signed up now doesn't read it (R63)")
	}
	if r := s.member("Pia Passer", "pia@example.org").get("/dates/" + date); strings.Contains(r.body, "Parking") {
		t.Fatal("someone not signed up reads it")
	}
}

// HAZARDS 2: someone signed up who can no longer see the date, here a
// public event made invite-only, is not reached, guest or member.
func TestAnEventMadePrivateReachesOnlyThoseWhoSeeIt(t *testing.T) {
	s, admin, _, date := publicDate(t, "")
	s.guestGoing(date, "Gina Guest", "gina@example.org")
	mia := s.member("Mia Member", "mia@example.org")
	answer(mia, date, "going", "date")
	s.Writer.Exec(`UPDATE events SET visibility = 'invite_only'`)
	f := announceForm("preview", "Parking", "Park at the back.")
	f["answer"] = []string{"going"}
	if r := admin.write("date="+date, f); strings.Contains(r.body, "Gina Guest") || strings.Contains(r.body, "Mia Member") || !strings.Contains(r.body, "Nobody, right now.") {
		t.Fatalf("reached people who can't see it: %s", between(r.body, "Who it will reach", "</section>"))
	}
}

// groupOf is the uid of an event's group.
func (s *site) groupOf(event string) string {
	var uid string
	s.Writer.QueryRow(`SELECT g.uid FROM events e JOIN groups g ON g.id = e.group_id WHERE e.uid = ?`, event).Scan(&uid)
	return uid
}

// DEC-131: a send that failed can be tried again for just the people it
// failed for, each asked about again: someone who left since gets nothing.
// A job that gave up after its retries counts as failed too.
func TestTryAgainReachesOnlyThoseItFailedFor(t *testing.T) {
	s := newSite(t)
	_, mel, ann, group := studyGroup(t, s)
	bo := s.member("Bo Member", "bo@example.org")
	bo.post("/groups/"+group, "/groups/"+group+"/join", nil)
	s.outbox.Fail = errors.New("the mail service is down")
	uid := sentUID(t, mel.write("group="+group, announceForm("send", "Rain plan", "Indoors")))
	for range 8 {
		s.work()
		s.Clock.Advance(time.Hour)
	}
	s.outbox.Fail = nil
	if r := mel.get("/announcements/" + uid); !strings.Contains(r.body, "3 failed") || !strings.Contains(r.body, "Try again for the ones that failed") {
		t.Fatalf("after failing: %s", between(r.body, "Its emails", "</section>"))
	}
	bo.post("/groups/"+group, "/groups/"+group+"/leave", nil)
	sent := len(s.outbox.All())
	mel.post("/announcements/"+uid, "/announcements/"+uid+"/retry", nil)
	s.work()
	got := map[string]bool{}
	for _, m := range s.outbox.All()[:len(s.outbox.All())-sent] {
		got[m.To] = true
	}
	if len(got) != 2 || !got["ann@example.org"] || !got["mel@example.org"] || got["bo@example.org"] {
		t.Fatalf("tried again for %v", got)
	}
	if r := mel.get("/announcements/" + uid); !strings.Contains(r.body, "2 sent, 1 didn&#39;t get it by email.") {
		t.Fatalf("after trying again: %s", between(r.body, "Its emails", "</section>"))
	}
	_ = ann
}

// The subject is one line, so it can add no header; the words are length
// checked before anything is saved. "Send a test to me" goes to the author
// alone, and keeps no announcement.
func TestComposerChecksAndTests(t *testing.T) {
	s := newSite(t)
	admin, mel, _, group := studyGroup(t, s)
	admin.post("/admin/settings", "/admin/settings", url.Values{"address": {""}, "reply_to": {"replies@cloverdale.example"}})
	for name, f := range map[string]url.Values{
		"a line break in the subject": announceForm("send", "Hi\r\nBcc: x@evil.test", "Hello"),
		"no subject":                  announceForm("send", "", "Hello"),
		"a long body":                 announceForm("send", "Hi", strings.Repeat("x", 10001)),
	} {
		if r := mel.write("group="+group, f); r.status != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d", name, r.status)
		}
	}
	if s.Count(t, `SELECT count(*) FROM messages`) != 0 {
		t.Fatal("a refused announcement was saved")
	}
	sent := len(s.outbox.All())
	if r := mel.write("group="+group, announceForm("test", "Trial", "Just me")); !strings.Contains(r.body, "A test is on its way") {
		t.Fatalf("test: %s", between(r.body, "<main", "</main>"))
	}
	s.work()
	got := s.outbox.All()[:len(s.outbox.All())-sent]
	if len(got) != 1 || got[0].To != "mel@example.org" || got[0].Subject != "Test: Trial" || got[0].Unsubscribe != "" || s.Count(t, `SELECT count(*) FROM messages`) != 0 ||
		got[0].ReplyTo != "replies@cloverdale.example" || got[0].FromName != "Mel Leader via Cloverdale Church of God" {
		t.Fatalf("the test: %+v", got)
	}
}

// HAZARDS 2 (#350): an email that waits, here for a retry, asks again at
// delivery whether its person may still read it: someone who left in
// between gets nothing.
func TestDeliveryChecksTheReaderAgain(t *testing.T) {
	s := newSite(t)
	_, mel, ann, group := studyGroup(t, s)
	s.outbox.Fail = errors.New("the mail service is busy")
	uid := sentUID(t, mel.write("group="+group, announceForm("send", "Rain plan", "Indoors")))
	s.work()
	s.outbox.Fail = nil
	ann.post("/groups/"+group, "/groups/"+group+"/leave", nil)
	s.Clock.Advance(time.Hour)
	s.work()
	if m, _ := s.outbox.LatestTo("ann@example.org"); m.Subject == "Rain plan" {
		t.Fatal("someone who left was sent it")
	}
	if r := mel.get("/announcements/" + uid); !strings.Contains(r.body, "1 sent, 1 didn&#39;t get it by email.") {
		t.Fatalf("after delivery: %s", between(r.body, "Its emails", "</section>"))
	}
}

// A scheduled announcement's send job outlives a restore, which cancels
// other waiting jobs, so it still goes.
func TestAScheduledSendSurvivesARestore(t *testing.T) {
	s := newSite(t)
	_, mel, _, group := studyGroup(t, s)
	f := announceForm("schedule", "Next week", "Hello")
	f.Set("day", "2026-11-27")
	f.Set("time", "09:00")
	sentUID(t, mel.write("group="+group, f))
	m, err := backup.Take(t.Context(), s.Exec, s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Clock.Advance(time.Minute)
	if _, err := backup.Restore(t.Context(), s.Exec, s.Dir, m.Name); err != nil {
		t.Fatal(err)
	}
	s.Clock.Advance(48 * time.Hour)
	s.work()
	if m, ok := s.outbox.LatestTo("ann@example.org"); !ok || m.Subject != "Next week" {
		t.Fatal("a scheduled announcement didn't go after a restore")
	}
}

// A scheduled announcement whose people are gone by its time is refused
// and its author told at the bell: its date cancelled or over, its event
// deleted, its group deleted or archived. A date's announcement can't be
// set to go after the date is over.
func TestAScheduledSendIsRefusedWhenItsPeopleAreGone(t *testing.T) {
	for _, c := range []struct{ name, to, change string }{
		{"a date cancelled", "date", `UPDATE dates SET status = 'cancelled', cancelled_by = 'person'`},
		{"a date over", "date", `UPDATE dates SET starts_at = 1795593600, ends_at = 1795597200`},
		{"its event deleted", "event", `UPDATE events SET status = 'deleted'`},
		{"its group deleted", "group", `UPDATE groups SET status = 'deleted'`},
		{"its group archived", "group", `UPDATE groups SET status = 'archived'`},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, admin, event, date := publicDate(t, "")
			mia := s.member("Mia Member", "mia@example.org")
			answer(mia, date, "going", "date")
			to := map[string]string{"date": "date=" + date, "event": "event=" + event, "group": "group=" + s.groupOf(event)}[c.to]
			f := announceForm("schedule", "Supper news", "Hello")
			if c.to != "group" {
				f["answer"] = []string{"going"}
			}
			f.Set("day", "2026-11-27")
			f.Set("time", "09:00")
			uid := sentUID(t, admin.write(to, f))
			s.Writer.Exec(c.change)
			s.Clock.Advance(3 * 24 * time.Hour)
			s.work()
			if s.Count(t, `SELECT count(*) FROM messages WHERE uid = ? AND state = 'refused'`, uid) != 1 || s.Count(t, `SELECT count(*) FROM recipients`) != 0 {
				t.Fatal("it went")
			}
			if r := admin.get("/notices"); !strings.Contains(r.body, "Supper news") {
				t.Fatal("the author wasn't told")
			}
		})
	}
	s, admin, _, date := publicDate(t, "")
	f := announceForm("schedule", "Too late", "Hello")
	f["answer"] = []string{"going"}
	f.Set("day", "2026-12-02")
	f.Set("time", "09:00")
	if r := admin.write("date="+date, f); r.status != http.StatusUnprocessableEntity || !strings.Contains(r.body, "The date is over by then") {
		t.Fatalf("scheduled after the date: %d", r.status)
	}
	if s.Count(t, `SELECT count(*) FROM messages`) != 0 {
		t.Fatal("it was saved")
	}
}

// Someone signed up to two dates of an event is one of its people, and is
// emailed once.
func TestTwoDatesOneEmail(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	group := s.start(admin, "Supper Club", "public")
	event := s.schedule(admin, group, eventForm("Supper", "2026-12-01", "18:00", "weekly"))
	mia := s.member("Mia Member", "mia@example.org")
	rows, _ := s.Writer.Query(`SELECT uid FROM dates ORDER BY starts_at LIMIT 2`)
	var dates []string
	for rows.Next() {
		var uid string
		rows.Scan(&uid)
		dates = append(dates, uid)
	}
	rows.Close()
	for _, d := range dates {
		answer(mia, d, "going", "date")
	}
	sent := len(s.outbox.All())
	f := announceForm("send", "All of December", "Hello")
	f["answer"] = []string{"going"}
	sentUID(t, admin.write("event="+event, f))
	s.work()
	n := 0
	for _, m := range s.outbox.All()[:len(s.outbox.All())-sent] {
		if m.To == "mia@example.org" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("mailed %d times", n)
	}
}

// Past the composer's limit, Try again says so on the page it returns to.
func TestTryAgainPastTheLimitSaysSo(t *testing.T) {
	s := newSite(t)
	_, mel, _, group := studyGroup(t, s)
	uid := sentUID(t, mel.write("group="+group, announceForm("send", "Hi", "Hello")))
	s.work()
	var r resp
	for range 61 {
		r = mel.post("/announcements/"+uid, "/announcements/"+uid+"/retry", nil)
	}
	if r.header.Get("Location") != "/announcements/"+uid+"?done=many" || !strings.Contains(mel.get(r.header.Get("Location")).body, "That&#39;s a lot of changes in a short time") {
		t.Fatalf("past the limit: %s", r.header.Get("Location"))
	}
}
