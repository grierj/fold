package app_test

import (
	"bytes"
	"context"
	"errors"
	"fold/internal/testenv"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"fold/internal/mail"
	"fold/internal/notices"
	"fold/internal/remind"
)

// reminderEvent is a public group's one-time supper on Tue, Dec 1 at 6:00
// pm in Boise, with a video link and seats, if any; its 1-day reminder is
// due Mon, Nov 30 at 6:00 pm. It returns the site, the admin, the event
// and the date.
func reminderEvent(t *testing.T, seats string) (*site, *browser, string, string) {
	t.Helper()
	return reminderEventOn(newSite(t), seats)
}

func reminderEventOn(s *site, seats string) (*site, *browser, string, string) {
	admin := s.finishSetup()
	group := s.start(admin, "Supper Club", "public")
	f := eventForm("Supper", "2026-12-01", "18:00", "once")
	f.Set("video", "https://meet.example.org/supper")
	f.Set("seats", seats)
	uid := s.schedule(admin, group, f)
	return s, admin, uid, firstDate(admin.get("/events/" + uid).body)
}

// remindAt sets the clock to a wall time in Boise and runs the sweep, and
// then the jobs it queued, as the recurring job would.
func (s *site) remindAt(wall string) {
	s.t.Helper()
	at, err := time.ParseInLocation("2006-01-02T15:04", wall, boise)
	if err != nil {
		s.t.Fatal(err)
	}
	s.Clock.Set(at)
	if err := remind.Sweep(context.Background(), s.Exec); err != nil {
		s.t.Fatal(err)
	}
	s.work()
}

var boise, _ = time.LoadLocation("America/Boise")

var hiddenPattern = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)">`)

// reminders are the reminder emails sent after the first n, by address.
func (s *site) reminders(n int) map[string]mail.Sent {
	all := s.outbox.All()
	out := map[string]mail.Sent{}
	for _, m := range all[:len(all)-n] {
		if strings.HasPrefix(m.Subject, "Reminder: ") || strings.HasPrefix(m.Subject, "Still on the waitlist: ") {
			if _, twice := out[m.To]; twice {
				s.t.Fatalf("%s was reminded twice", m.To)
			}
			out[m.To] = m
		}
	}
	return out
}

// At its time, Going and Maybe get the reminder with the video link, the
// waitlist the note with each one's number and no link, and Can't go nothing.
// Each is in the reader's own zone, names nobody else, goes on the broadcast
// stream with the event updates foot, and never reaches the bell.
func TestRemindersGoToThoseComing(t *testing.T) {
	s, _, _, date := reminderEvent(t, "2")
	for _, p := range []struct{ name, email, answer string }{
		{"Mia Going", "mia@example.org", "going"}, {"Gus Going", "gus@example.org", "going"}, {"Ned Maybe", "ned@example.org", "maybe"},
		{"Wes Waiting", "wes@example.org", "going"}, {"Wren Waiting", "wren@example.org", "going"}, {"Cal Cant", "cal@example.org", "cant"},
	} {
		answer(s.member(p.name, p.email), date, p.answer, "date")
	}
	s.Writer.Exec(`UPDATE people SET zone = 'America/New_York' WHERE email = 'gus@example.org'`)
	bell := s.Count(t, `SELECT count(*) FROM notices`)
	sent := len(s.outbox.All())
	s.remindAt("2026-11-30T17:55")
	if got := s.reminders(sent); len(got) != 0 {
		t.Fatalf("reminded early: %v", keys(got))
	}
	s.remindAt("2026-11-30T18:00")
	got := s.reminders(sent)
	if len(got) != 5 || got["cal@example.org"].To != "" || got["pat@cloverdale.example"].To != "" {
		t.Fatalf("reminded %v", keys(got))
	}
	m := got["mia@example.org"]
	if strings.Contains(m.Text+m.HTML, "Open in maps") {
		t.Error("the room alone is not a map destination")
	}
	for _, want := range []string{"You're going to “Supper” on Tuesday, December 1 at 6:00 pm. See you there!", "Where: Room 4 & the hall",
		"Join the video call: https://meet.example.org/supper",
		"See the date:\n" + s.srv.URL + "/dates/" + date, "event updates are on", "Turn off event updates: " + s.srv.URL + "/u/"} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("the reminder lacks %q:\n%s", want, m.Text)
		}
	}
	if m.Subject != "Reminder: Supper, Tue, Dec 1 at 6:00 pm" || !m.Broadcast || m.Unsubscribe == "" || m.FromName != "Cloverdale Church of God" ||
		!strings.Contains(m.HTML, `href="https://meet.example.org/supper" rel="noopener noreferrer"`) || strings.Contains(m.Text, "This event keeps") {
		t.Fatalf("the reminder: %+v", m)
	}
	for _, other := range []string{"Gus", "Ned", "Wes", "Cal", "going,", "2 going"} {
		if strings.Contains(m.Text+m.HTML, other) {
			t.Errorf("the reminder names %q", other)
		}
	}
	if n := got["ned@example.org"]; !strings.Contains(n.Text, "You said maybe to “Supper”") || !strings.Contains(n.Text, "meet.example.org") {
		t.Errorf("the maybe's reminder: %s", n.Text)
	}
	if g := got["gus@example.org"]; g.Subject != "Reminder: Supper, Tue, Dec 1 at 8:00 pm" || !strings.Contains(g.Text, "on Tuesday, December 1 at 8:00 pm") ||
		!strings.Contains(g.Text, "This event keeps Boise time. The time here is New York time.") {
		t.Errorf("in another zone: %s %s", g.Subject, g.Text)
	}
	for who, n := range map[string]string{"wes@example.org": "1", "wren@example.org": "2"} {
		w := got[who]
		if w.Subject != "Still on the waitlist: Supper, Tue, Dec 1 at 6:00 pm" || !strings.Contains(w.Text, "you're still on the waitlist, number "+n+".") ||
			!strings.Contains(w.Text, "two hours before the start") || strings.Contains(w.Text+w.HTML, "meet.example.org") || !w.Broadcast || w.Unsubscribe == "" {
			t.Errorf("the note to %s: %s %s", who, w.Subject, w.Text)
		}
	}
	if s.Count(t, `SELECT count(*) FROM notices`) != bell {
		t.Fatal("a reminder went to the bell")
	}
	if n := s.Count(t, `SELECT count(*) FROM reminders WHERE state = 'sent'`); n != 5 {
		t.Fatalf("%d reminders recorded as sent", n)
	}
}

// Once per person per date: a send that failed is tried again and goes
// once, and later sweeps send nothing more.
func TestADateIsRemindedOnce(t *testing.T) {
	s, _, _, date := reminderEvent(t, "")
	answer(s.member("Mia Going", "mia@example.org"), date, "going", "date")
	sent := len(s.outbox.All())
	s.outbox.Fail = errors.New("the mail service is busy")
	s.remindAt("2026-11-30T18:00")
	s.outbox.Fail = nil
	for _, at := range []string{"2026-11-30T18:05", "2026-11-30T18:10", "2026-12-01T12:00"} {
		s.remindAt(at)
	}
	if got := s.reminders(sent); len(got) != 1 || got["mia@example.org"].To == "" {
		t.Fatalf("reminded %v", keys(got))
	}
}

// A change before the reminder goes moves it: a new choice, or a new time.
// A date retimed after it went is not reminded again; the "time changed"
// notice tells them.
func TestAChangeBeforeTheReminderMovesIt(t *testing.T) {
	s, admin, event, date := reminderEvent(t, "")
	answer(s.member("Mia Going", "mia@example.org"), date, "going", "date")
	edit := "/events/" + event + "/edit"
	f := editForm(eventForm("Supper", "2026-12-01", "18:00", "once"), "1")
	f.Set("remind", "2h")
	if r := admin.post(edit, edit, f); r.status != http.StatusSeeOther {
		t.Fatalf("edit: %d %s", r.status, between(r.body, "<main", "</main>"))
	}
	sent := len(s.outbox.All())
	s.remindAt("2026-11-30T18:00")
	s.remindAt("2026-12-01T15:55")
	if got := s.reminders(sent); len(got) != 0 {
		t.Fatal("reminded at the old choice's time")
	}
	s.remindAt("2026-12-01T16:00")
	if got := s.reminders(sent); got["mia@example.org"].Subject != "Reminder: Supper, Tue, Dec 1 at 6:00 pm" {
		t.Fatal("not reminded at the new choice's time")
	}

	s, admin, event, date = reminderEvent(t, "")
	answer(s.member("Mia Going", "mia@example.org"), date, "going", "date")
	edit = "/events/" + event + "/edit"
	admin.post(edit, edit, editForm(eventForm("Supper", "2026-12-01", "19:30", "once"), "1"))
	sent = len(s.outbox.All())
	s.remindAt("2026-11-30T18:00")
	if got := s.reminders(sent); len(got) != 0 {
		t.Fatal("reminded at the old time")
	}
	s.remindAt("2026-11-30T19:30")
	if got := s.reminders(sent); got["mia@example.org"].Subject != "Reminder: Supper, Tue, Dec 1 at 7:30 pm" {
		t.Fatalf("not reminded at the new time: %v", keys(got))
	}
	admin.post(edit, edit, editForm(eventForm("Supper", "2026-12-01", "20:00", "once"), "2"))
	s.work()
	if m, _ := s.outbox.LatestTo("mia@example.org"); !strings.Contains(m.Subject, "A time changed") {
		t.Fatalf("the retime wasn't told: %q", m.Subject)
	}
	s.remindAt("2026-11-30T20:00")
	s.remindAt("2026-12-01T19:00")
	if got := s.reminders(sent); len(got) != 1 {
		t.Fatal("reminded again after a retime")
	}
}

// A date cancelled, its event deleted, its group archived or deleted, its
// reminders turned off, or begun, sends nothing; nor does an email that
// waited, for a retry, past the date's start.
func TestGoneDatesSendNothing(t *testing.T) {
	for _, c := range []struct{ name, change, from string }{
		{"a date cancelled", `UPDATE dates SET status = 'cancelled', cancelled_by = 'person'`, "2026-11-30T18:00"},
		{"its event deleted", `UPDATE events SET status = 'deleted'`, "2026-11-30T18:00"},
		{"its group archived", `UPDATE groups SET status = 'archived'`, "2026-11-30T18:00"},
		{"its group deleted", `UPDATE groups SET status = 'deleted'`, "2026-11-30T18:00"},
		{"reminders off", `UPDATE events SET remind = 'off'`, "2026-11-30T18:00"},
		{"first swept once it began", ``, "2026-12-01T18:00"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _, _, date := reminderEvent(t, "")
			answer(s.member("Mia Going", "mia@example.org"), date, "going", "date")
			s.Writer.Exec(c.change)
			sent := len(s.outbox.All())
			s.remindAt(c.from)
			s.Clock.Advance(time.Hour)
			s.remindAt(s.Clock.Now().In(boise).Format("2006-01-02T15:04"))
			if got := s.reminders(sent); len(got) != 0 || s.Count(t, `SELECT count(*) FROM reminders`) != 0 {
				t.Fatal("reminded")
			}
		})
	}
	s, _, _, date := reminderEvent(t, "")
	answer(s.member("Mia Going", "mia@example.org"), date, "going", "date")
	sent := len(s.outbox.All())
	s.outbox.Fail = errors.New("the mail service is down")
	s.remindAt("2026-11-30T18:00")
	s.outbox.Fail = nil
	s.remindAt("2026-12-01T18:01")
	if got := s.reminders(sent); len(got) != 0 || s.Count(t, `SELECT count(*) FROM reminders WHERE state = 'off'`) != 1 {
		t.Fatal("an email that waited past the start went")
	}
}

// A date of an invite-only group's event opened to everyone reminds the outsider
// going to it as its page shows it: the event's title and place, the video link
// for Going, and the date's page, never the group, its leaders or the event's
// description.
func TestAnOpenedDateRemindsWithoutTheGroup(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	mel := s.member("Mel Leader", "mel@example.org")
	group := s.start(mel, "Elders Prayer", "invite_only")
	admin.post("/admin/groups", "/admin/groups/"+group+"/approve", nil)
	f := eventForm("Prayer night", "2026-12-01", "18:00", "once")
	f.Set("visibility", "invite_only")
	f.Set("video", "https://meet.example.org/prayer")
	f.Set("place", "1200 Elm St, Boise - Room 4")
	event := s.schedule(mel, group, f)
	date := firstDate(mel.get("/events/" + event).body)
	open := "/dates/" + date + "/open"
	mel.post(open, open, url.Values{"visibility": {"public"}, "reason": {"Our open night."}})
	mia := s.member("Mia Outsider", "mia@example.org")
	answer(mia, date, "going", "date")
	sent := len(s.outbox.All())
	s.remindAt("2026-11-30T18:00")
	m := s.reminders(sent)["mia@example.org"]
	if !strings.Contains(m.Text, "You're going to “Prayer night”") || !strings.Contains(m.Text, "Where: 1200 Elm St, Boise - Room 4") ||
		!strings.Contains(m.Text, "Open in maps: https://www.google.com/maps/search/?api=1&query=1200+Elm+St%2C+Boise\n") ||
		!strings.Contains(m.Text, "meet.example.org/prayer") || !strings.Contains(m.Text, "/dates/"+date) {
		t.Fatalf("the opened date's reminder: %s", m.Text)
	}
	for _, leak := range []string{"Elders Prayer", group, event, "Mel Leader", "Bring a Bible", "Our open night"} {
		if strings.Contains(m.Subject+m.Text+m.HTML, leak) {
			t.Errorf("the reminder shows %q", leak)
		}
	}
}

// A date made, or brought back, after its reminder time but before it
// begins is reminded at the next sweep.
func TestALateDateIsRemindedAtTheNextSweep(t *testing.T) {
	s, _, _, date := reminderEvent(t, "")
	answer(s.member("Mia Going", "mia@example.org"), date, "going", "date")
	s.Writer.Exec(`UPDATE dates SET status = 'cancelled', cancelled_by = 'person'`)
	sent := len(s.outbox.All())
	s.remindAt("2026-11-30T18:00")
	s.Writer.Exec(`UPDATE dates SET status = 'scheduled', cancelled_by = NULL`)
	s.remindAt("2026-12-01T09:00")
	if got := s.reminders(sent); got["mia@example.org"].To == "" {
		t.Fatal("a date brought back after its time wasn't reminded")
	}

	s = newSite(t)
	s.Clock.Set(time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)) // Mon, Nov 30, 8:00 pm in Boise
	admin := s.finishSetup()
	group := s.start(admin, "Supper Club", "public")
	event := s.schedule(admin, group, eventForm("Supper", "2026-12-01", "18:00", "once"))
	answer(s.member("Mia Going", "mia@example.org"), firstDate(admin.get("/events/"+event).body), "going", "date")
	sent = len(s.outbox.All())
	s.remindAt("2026-11-30T20:05")
	if got := s.reminders(sent); got["mia@example.org"].To == "" {
		t.Fatal("a date made after its time wasn't reminded")
	}
}

// A date made, or its reminders turned on, under half an hour before it
// begins gets no reminder, and is never looked at again.
func TestATooLateReminderIsNotSent(t *testing.T) {
	s := newSite(t)
	s.Clock.Set(time.Date(2026, 12, 2, 0, 40, 0, 0, time.UTC)) // Tue, Dec 1, 5:40 pm in Boise
	admin := s.finishSetup()
	group := s.start(admin, "Supper Club", "public")
	event := s.schedule(admin, group, eventForm("Supper", "2026-12-01", "18:00", "once"))
	date := firstDate(admin.get("/events/" + event).body)
	answer(s.member("Mia Going", "mia@example.org"), date, "going", "date")
	sent := len(s.outbox.All())
	s.remindAt("2026-12-01T17:45")
	s.remindAt("2026-12-01T17:50")
	if got := s.reminders(sent); len(got) != 0 || s.Count(t, `SELECT count(*) FROM dates WHERE uid = ? AND reminded_at IS NOT NULL`, date) != 1 ||
		s.Count(t, `SELECT count(*) FROM reminders`) != 0 {
		t.Fatal("a reminder went under half an hour before the date, or the date wasn't marked")
	}

	s, _, _, date = reminderEvent(t, "")
	answer(s.member("Mia Going", "mia@example.org"), date, "going", "date")
	s.Writer.Exec(`UPDATE events SET remind = 'off'`)
	sent = len(s.outbox.All())
	s.remindAt("2026-11-30T18:00")
	s.Writer.Exec(`UPDATE events SET remind = '1d'`)
	s.remindAt("2026-12-01T17:40")
	if got := s.reminders(sent); len(got) != 0 || s.Count(t, `SELECT count(*) FROM dates WHERE reminded_at IS NOT NULL`) != 1 {
		t.Fatal("reminders turned on too late went")
	}
}

// Turning an event's reminders off stops the ones already taken that have
// not gone yet, here waiting for a retry.
func TestTurningRemindersOffStopsTheirMail(t *testing.T) {
	s, admin, event, date := reminderEvent(t, "")
	answer(s.member("Mia Going", "mia@example.org"), date, "going", "date")
	sent := len(s.outbox.All())
	s.outbox.Fail = errors.New("the mail service is busy")
	s.remindAt("2026-11-30T18:00")
	s.outbox.Fail = nil
	edit := "/events/" + event + "/edit"
	off := editForm(eventForm("Supper", "2026-12-01", "18:00", "once"), "1")
	off.Set("remind", "off")
	if r := admin.post(edit, edit, off); r.status != http.StatusSeeOther {
		t.Fatalf("turning them off: %d", r.status)
	}
	s.remindAt("2026-11-30T19:00")
	if got := s.reminders(sent); len(got) != 0 || s.Count(t, `SELECT count(*) FROM reminders WHERE state = 'off'`) != 1 {
		t.Fatal("a reminder went after they were turned off")
	}
}

func TestGuestsAreRemindedWithAManageLink(t *testing.T) {
	s, _, _, date := reminderEvent(t, "")
	s.guestGoing(date, "Gina Guest", "gina@example.org")
	s.guestGoing(date, "Hal Guest", "hal@example.org")
	noon := time.Date(2026, 11, 30, 19, 0, 0, 0, time.UTC).Unix()
	for range notices.ManageMailsPerDay {
		s.Writer.Exec(`INSERT INTO links (purpose, person_id, date_id, token_hash, created_at, expires_at)
			SELECT 'manage', p.id, d.id, randomblob(32), ?, d.ends_at FROM people p, dates d WHERE p.email = 'hal@example.org' AND d.uid = ?`, noon, date)
	}
	sent := len(s.outbox.All())
	s.remindAt("2026-11-30T18:00")
	got := s.reminders(sent)
	g := got["gina@example.org"]
	tok := managePattern.FindStringSubmatch(g.Text)
	if g.Subject != "Reminder: Supper, Tue, Dec 1 at 6:00 pm" || tok == nil || !strings.Contains(g.Text, "See or cancel your RSVP") ||
		!strings.Contains(g.Text, "The button lets you cancel in one step.") || g.Unsubscribe == "" || !strings.Contains(g.Text, "meet.example.org") {
		t.Fatalf("the guest's reminder: %s", g.Text)
	}
	if r := s.browser().get("/g/" + tok[1]); r.status != http.StatusOK || !strings.Contains(r.body, "Supper") {
		t.Fatalf("the manage link: %d", r.status)
	}
	h := got["hal@example.org"]
	if h.Subject == "" || managePattern.MatchString(h.Text) || !strings.Contains(h.Text, "/dates/"+date) || !strings.Contains(h.Text, "Sign in with this email address to cancel.") {
		t.Fatalf("past the cap: %s", h.Text)
	}
}

func TestTheEventUpdatesSwitchStopsReminders(t *testing.T) {
	s, _, _, date := reminderEvent(t, "")
	mia := s.member("Mia Going", "mia@example.org")
	olive := s.member("Olive Off", "olive@example.org")
	ola := s.member("Ola AllOff", "ola@example.org")
	for _, b := range []*browser{mia, olive, ola} {
		answer(b, date, "going", "date")
	}
	olive.post("/email", "/email", url.Values{"set": {"event.off"}})
	ola.post("/email", "/email", url.Values{"set": {"all.off"}})
	sent := len(s.outbox.All())
	s.remindAt("2026-11-30T18:00")
	if got := s.reminders(sent); len(got) != 1 || got["mia@example.org"].To == "" {
		t.Fatalf("reminded %v", keys(got))
	}
	if n := s.Count(t, `SELECT count(*) FROM unsubscribes u JOIN people p ON p.id = u.person_id WHERE p.email IN ('olive@example.org', 'ola@example.org')`); n != 0 {
		t.Fatalf("%d unsubscribe links for people who got nothing", n)
	}
}

func TestSomeoneWhoCanNoLongerSeeTheDateGetsNothing(t *testing.T) {
	s, _, event, date := reminderEvent(t, "")
	s.guestGoing(date, "Gina Guest", "gina@example.org")
	answer(s.member("Mia Member", "mia@example.org"), date, "going", "date")
	mel := s.member("Mel Joined", "mel@example.org")
	group := s.groupOf(event)
	mel.post("/groups/"+group, "/groups/"+group+"/join", nil)
	answer(mel, date, "going", "date")
	s.Writer.Exec(`UPDATE events SET visibility = 'invite_only'`)
	sent := len(s.outbox.All())
	s.remindAt("2026-11-30T18:00")
	if got := s.reminders(sent); len(got) != 1 || got["mel@example.org"].To == "" {
		t.Fatalf("reminded %v", keys(got))
	}

	s, _, _, date = reminderEvent(t, "")
	answer(s.member("Mia Member", "mia@example.org"), date, "going", "date")
	sent = len(s.outbox.All())
	s.outbox.Fail = errors.New("the mail service is busy")
	s.remindAt("2026-11-30T18:00")
	s.outbox.Fail = nil
	s.Writer.Exec(`UPDATE events SET visibility = 'invite_only'`)
	s.remindAt("2026-11-30T19:00")
	if got := s.reminders(sent); len(got) != 0 {
		t.Fatal("an email that waited went to someone who can't see the date now")
	}
}

// The reminder choice is in the event form's More options, 1 day before to start
// with; it saves with the event, audited, and shows on the event page to those
// running it. An edit that leaves it out keeps it, and each confirmation carries
// it.
func TestTheEventFormOffersReminders(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	group := s.start(admin, "Study", "public")
	page := "/groups/" + group + "/events/new"
	if r := admin.get(page); !strings.Contains(r.body, `<select class="input" id="remind" name="remind"`) || !strings.Contains(r.body, `<option value="1d" selected>1 day before</option>`) ||
		strings.Contains(between(r.body, "vis-settings", ">"), "open") {
		t.Fatalf("the form: %s", between(r.body, "More options", "</details>"))
	}
	bad := eventForm("Study", "2026-12-01", "19:00", "weekly")
	bad.Set("remind", "3d")
	if r := admin.post(page, page, bad); r.status != http.StatusUnprocessableEntity || !strings.Contains(r.body, "Choose when the reminder goes.") {
		t.Fatalf("a choice not offered: %d", r.status)
	}
	f := eventForm("Study", "2026-12-01", "19:00", "weekly")
	f.Set("remind", "1w")
	uid := s.schedule(admin, group, f)
	var details string
	s.Writer.QueryRow(`SELECT details FROM audit_log WHERE action = 'event.create'`).Scan(&details)
	if s.Count(t, `SELECT count(*) FROM events WHERE remind = '1w'`) != 1 || !strings.Contains(details, `"remind":"1w"`) {
		t.Fatalf("saved: %s", details)
	}
	line := "People coming get a reminder email 1 week before each date."
	if r := admin.get("/events/" + uid); !strings.Contains(r.body, line) {
		t.Fatal("the event page doesn't say it to those running it")
	}
	if r := s.member("Mia Member", "mia@example.org").get("/events/" + uid); r.status != http.StatusOK || strings.Contains(r.body, "reminder email") {
		t.Fatal("the event page says it to someone not running it")
	}

	edit := "/events/" + uid + "/edit"
	off := editForm(eventForm("Study", "2026-12-01", "19:00", "weekly"), "1")
	off.Set("remind", "off")
	admin.post(edit, edit, off)
	s.Writer.QueryRow(`SELECT details FROM audit_log WHERE action = 'event.edit'`).Scan(&details)
	if s.Count(t, `SELECT count(*) FROM events WHERE remind = 'off'`) != 1 || !strings.Contains(details, `"remind":"off"`) {
		t.Fatalf("the edit: %s", details)
	}
	if r := admin.get(edit); !strings.Contains(r.body, `<option value="off" selected>No reminder</option>`) || !strings.Contains(between(r.body, "vis-settings", ">"), "open") {
		t.Fatal("the edit form doesn't show the choice")
	}
	if r := admin.get("/events/" + uid); !strings.Contains(r.body, "No reminder emails go out before its dates.") {
		t.Fatal("the event page doesn't say they're off")
	}
	admin.post(edit, edit, editForm(eventForm("Study Group", "2026-12-01", "19:00", "weekly"), "2"))
	if s.Count(t, `SELECT count(*) FROM events WHERE remind = 'off' AND title = 'Study Group'`) != 1 {
		t.Fatal("an edit without the choice changed it")
	}

	// Through the question about dropped dates, and the one about making it more
	// private.
	for _, c := range []struct{ choice, ask, day, vis string }{{"2h", "Save and cancel", "2026-12-02", "public"}, {"2d", "Make it Church only", "2026-12-02", "church"}} {
		form := editForm(eventForm("Study Group", c.day, "19:00", "weekly"), strconv.Itoa(s.Count(t, `SELECT version FROM events`)))
		form.Set("remind", c.choice)
		form.Set("visibility", c.vis)
		r := admin.post(edit, edit, form)
		if !strings.Contains(r.body, c.ask) || !strings.Contains(r.body, `name="remind" value="`+c.choice+`"`) {
			t.Fatalf("%s: the question doesn't carry the choice: %s", c.ask, between(r.body, "<main", "</main>"))
		}
		confirm := url.Values{}
		for _, m := range hiddenPattern.FindAllStringSubmatch(between(r.body, `action="`+edit+`"`, "</form>"), -1) {
			confirm.Set(m[1], html.UnescapeString(m[2]))
		}
		if r := admin.post(edit, edit, confirm); r.status != http.StatusSeeOther {
			t.Fatalf("%s: %d %s", c.ask, r.status, between(r.body, "<main", "</main>"))
		}
		if s.Count(t, `SELECT count(*) FROM events WHERE remind = ?`, c.choice) != 1 {
			t.Fatalf("%s didn't save the choice", c.ask)
		}
	}
}

func TestDeliveredReminderIsNotRetriedIfRecordingFails(t *testing.T) {
	env := testenv.New(t)
	var log bytes.Buffer
	env.Log = slog.New(slog.NewTextHandler(&log, nil))
	s, _, _, date := reminderEventOn(newSiteOn(t, env), "")
	answer(s.member("Mia Going", "mia@example.org"), date, "going", "date")
	if _, err := s.Writer.Exec(`CREATE TRIGGER fail_delivery BEFORE UPDATE OF state ON reminders
		WHEN NEW.state = 'sent' BEGIN SELECT RAISE(ABORT, 'recording failed'); END`); err != nil {
		t.Fatal(err)
	}
	sent := len(s.outbox.All())
	s.remindAt("2026-11-30T18:00")
	s.remindAt("2026-11-30T19:00")
	if len(s.reminders(sent)) != 1 || !strings.Contains(log.String(), "recording failed") {
		t.Fatal("expected a single delivery and a logged failure")
	}
}

func TestSignupRemindersListOnlyYourItems(t *testing.T) {
	s, admin, _, date := reminderEvent(t, "")
	slot := signupSlot(admin, date, "")
	path := "/dates/" + date
	action := path + "/signup/slots/" + slot + "/claim"
	const guest = "vera@example.org"
	b := s.browser()
	signupRequest(b, date, slot, guest, "2", "Rolls", false)
	s.work()
	b.get("/l/" + s.confirmLink(guest))
	s.work()
	signupPost(b, path, action, url.Values{"quantity": {"1"}, "note": {"Baguette"}})
	m := s.member("Mia Member", "mia@example.org")
	signupPost(m, path, action, url.Values{"quantity": {"1"}, "note": {"Sourdough"}, "also_going": {"yes"}})
	sent := len(s.outbox.All())
	s.remindAt("2026-11-30T18:00")
	got := s.reminders(sent)
	if len(got) != 2 {
		t.Fatalf("reminded %v", keys(got))
	}
	g := got[guest]
	signupContains(t, g.Text, "A reminder about what you signed up to bring", "You signed up to bring:", "Bread ×2 — Rolls", "Bread — Baguette", "Manage your sign-ups")
	signupContains(t, g.HTML, "Bread ×2 — Rolls", "Bread — Baguette")
	signupOmits(t, g.Text+g.HTML, "You're going", "meet.example.org", "Sourdough")
	signupContains(t, s.browser().get(managePattern.FindString(g.Text)).body, "Bread ×2 · Rolls", "Bread · Baguette")
	if token := strings.TrimPrefix(g.Unsubscribe, s.srv.URL+"/u/"); token == "" || token == g.Unsubscribe {
		t.Fatal("missing unsubscribe link")
	} else if o, err := notices.LookUpOptOut(t.Context(), s.Writer, token, s.Clock.Now()); err != nil || !o.Works {
		t.Fatalf("claim-only guest cannot turn off reminders: %v", err)
	}
	member := got["mia@example.org"]
	signupContains(t, member.Text, "You're going", "Bread — Sourdough", "meet.example.org")
	signupOmits(t, member.Text, "Rolls", "Baguette")
}
