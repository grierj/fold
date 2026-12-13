package app_test

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

// The clock starts Wednesday at 10 am in Boise. Tonight's commitment comes
// before earlier invitations, even on a day with more than four dates.
func TestHomeTonight(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	group := s.start(admin, "Choir", "public")
	mia := s.member("Mia Member", "mia@example.org")
	mia.post("/groups/"+group, "/groups/"+group+"/join", nil)
	schedule := func(title, day, at string) string {
		t.Helper()
		event := s.schedule(admin, group, eventForm(title, "2026-"+day, at, "once"))
		return firstDate(admin.get("/events/" + event).body)
	}
	declined := schedule("Cleanup", "11-25", "11:00")
	answer(mia, declined, "cant", "date")
	noon := schedule("Lunch", "11-25", "12:00")
	answer(mia, noon, "maybe", "date")
	one := schedule("Quartet", "11-25", "13:00")
	two := schedule("Practice", "11-25", "14:00")
	schedule("Tea", "11-25", "15:00")
	rehearsal := schedule("Cantata rehearsal", "11-25", "18:00")
	answer(mia, rehearsal, "going", "date")
	if r := admin.submitDate("/dates/"+rehearsal+"/edit", url.Values{
		"time": {"19:00"}, "hours": {"1"}, "minutes": {"30"}, "place": {"Sanctuary"}, "note": {"Use the front doors & <ring>."},
	}); r.status != http.StatusSeeOther {
		t.Fatalf("editing rehearsal: %d", r.status)
	}
	sat := schedule("Sound check", "11-28", "23:30")
	sun := schedule("Sing together", "11-29", "09:00")
	late := schedule("Late prayer", "12-01", "23:30")
	home := mia.get("/").body
	if got := dateUIDs(home); !slices.Equal(got, []string{rehearsal, noon, one, two}) || strings.Count(home, `href="/dates/`) != 4 {
		t.Fatalf("unexpected personal plans: %v", got)
	}
	lead := between(home, `href="/dates/`+rehearsal+`"`, "</a>")
	if strings.Count(home, `class="invitation-cover"`) != 1 {
		t.Fatal("only the first plan should have artwork")
	}
	for _, want := range []string{`src="/static/covers/music.png?v=`, "Tonight · 7:00 to 8:30 pm", "Going", "Time and place changed", "Sanctuary", "Use the front doors &amp; &lt;ring&gt;."} {
		if !strings.Contains(lead, want) {
			t.Errorf("missing %q in %s", want, lead)
		}
	}
	if strings.Contains(home, "Cleanup") || strings.Contains(lead, "Room 4") || !strings.Contains(home, "Maybe") || !strings.Contains(home, "Not answered") {
		t.Fatal("declined invitation, stale room, or missing answers")
	}

	s.Clock.Advance(9*time.Hour + 10*time.Minute)
	home = mia.get("/").body
	week := between(home, "Next 7 days", "See calendar")
	if !strings.Contains(home, "In progress") || !strings.Contains(week, sat) || !strings.Contains(week, sun) ||
		!strings.Contains(week, late) || strings.Contains(home, "Further ahead") {
		t.Fatal("in-progress date or upcoming week missing")
	}
	setZone(s, "mia@example.org", "America/New_York")
	home = mia.get("/").body
	if !strings.Contains(between(home, "Next 7 days", "Further ahead"), sat) || !strings.Contains(between(home, "Further ahead", "See calendar"), late) ||
		!strings.Contains(home, "Sun, Nov 29") || !strings.Contains(home, "1:30 to 3:00 am New York time") {
		t.Fatal("the week should end at the viewer's local midnight")
	}
	s.Clock.Advance(2 * time.Hour)
	if home = mia.get("/").body; strings.Contains(home, rehearsal) || strings.Contains(home, "front doors") {
		t.Fatal("a finished date stayed on Home")
	}
	setZone(s, "mia@example.org", "America/Boise")
	s.Clock.Set(time.Date(2026, 11, 28, 18, 0, 0, 0, time.UTC))
	home = mia.get("/").body
	if !strings.Contains(between(home, "Next 7 days", "See calendar"), sun) || strings.Contains(home, "Further ahead") {
		t.Fatal("on Saturday, tomorrow's service should be in the next seven days")
	}
}

func TestHomeNextGathering(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	group := s.start(admin, "Choir", "public")
	date := func(title, when string) string {
		event := s.schedule(admin, group, eventForm(title, "2026-11-26", when, "once"))
		return firstDate(admin.get("/events/" + event).body)
	}
	supper := date("Supper", "17:00")
	practice := date("Rehearsal", "19:00")
	answer(admin, practice, "going", "date")
	edit := "/dates/" + practice + "/edit"
	if r := admin.submitDate(edit, url.Values{"time": {"19:00"}, "hours": {"1"}, "minutes": {"30"}, "place": {"Chapel"}}); r.status != http.StatusSeeOther {
		t.Fatal("couldn't change the meeting place")
	}
	home := admin.get("/").body
	lead := between(home, `href="/dates/`+practice+`"`, "</a>")
	if !slices.Equal(dateUIDs(home), []string{practice, supper}) || !strings.Contains(lead, "Tomorrow · 7:00") ||
		!strings.Contains(lead, "Place changed") || !strings.Contains(lead, "Chapel") {
		t.Fatalf("tomorrow's commitment: %s", lead)
	}
	if r := admin.submitDate(edit, url.Values{"reset": {"1"}}); r.status != http.StatusSeeOther {
		t.Fatal("couldn't restore the meeting place")
	}
	home = admin.get("/").body
	if strings.Contains(home, "Place changed") || strings.Contains(home, "Chapel") || !strings.Contains(home, "Room 4") {
		t.Fatal("the room change stayed on Home after it was undone")
	}
}

func TestHomeAnnouncements(t *testing.T) {
	s := newSite(t)
	admin, mel, ann, group := studyGroup(t, s)
	ann.post("/email", "/email", url.Values{"set": {"leaders.off"}})
	church := sentUID(t, admin.write("to=church", announceForm("send", "Church picnic", "Bring a picnic.")))
	s.work()
	for _, subject := range []string{"First", "Second", "Third"} {
		sentUID(t, mel.write("group="+group, announceForm("send", subject, "Message body")))
		s.work()
	}
	home := ann.get("/").body
	news := between(home, `id="news-h"`, "</section>")
	if !strings.Contains(news, "Tuesday Study") || strings.Count(news, `href="/announcements/`) != 3 ||
		!strings.Contains(between(news, "Third", "First"), "Second") || strings.Contains(news, church) || strings.Contains(news, "Message body") {
		t.Fatalf("expected the three newest subjects and their source: %s", news)
	}
	ann.post("/groups/"+group, "/groups/"+group+"/leave", nil)
	home = ann.get("/").body
	if !strings.Contains(home, `href="/announcements/`+church+`"`) || strings.Contains(home, "Third") || strings.Contains(home, "Tuesday Study") {
		t.Fatal("inaccessible messages appeared or crowded out church news")
	}
	// An admin can read all announcements, but only gets their own on Home.
	if strings.Contains(admin.get("/").body, "Third") || strings.Contains(s.browser().get("/").body, "Church picnic") {
		t.Fatal("news appeared for someone outside the audience")
	}
}

func TestHomeCalendarSubscription(t *testing.T) {
	s, admin, _, date := publicDate(t, "1")
	guest := s.guestGoing(date, "Gina Guest", "gina@example.org")
	answer(admin, date, "going", "date")
	for _, path := range []string{"/", "/dates/" + date} {
		body := admin.get(path).body
		if !strings.Contains(body, `href="/profile#feed"`) || strings.Contains(body, "webcal://") {
			t.Errorf("missing feed shortcut or exposed feed on %s", path)
		}
		if strings.Contains(guest.get(path).body, "/profile#feed") || strings.Contains(s.browser().get(path).body, "/profile#feed") {
			t.Errorf("offered a member feed to a guest or visitor on %s", path)
		}
	}
	if !strings.Contains(admin.get("/").body, "On the waitlist") {
		t.Error("a waitlisted member needs to know they have no seat yet")
	}
}
