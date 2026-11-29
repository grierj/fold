package app_test

import (
	"net/url"
	"strings"
	"testing"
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
