package app_test

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"fold/internal/events"
	"fold/internal/write"
)

const closures = "/admin/rooms/closures"

func previewClosure(t *testing.T, a *browser, v url.Values) string {
	t.Helper()
	r := a.post(closures, closures, v)
	m := regexp.MustCompile(`name="confirm" value="([^"]+)"`).FindStringSubmatch(r.body)
	if r.status != 200 || len(m) != 2 {
		t.Fatal("missing preview", r.status)
	}
	v.Set("confirm", m[1])
	return r.body
}
func TestRoomClosureAndDeadline(t *testing.T) {
	s := newSite(t)
	a := s.finishSetup()
	g := s.start(a, "Study", "public")
	h := s.addRoom(a, "Hall")
	other := s.addRoom(a, "Cafe")
	attendee := s.member("Jo Member", "jo@example.org")
	if attendee.get(closures).status != 404 {
		t.Fatal("member can close rooms")
	}
	f := eventForm("Lunch", "2026-12-01", "12:00", "weekly")
	f.Set("until", "2026-12-08")
	f.Set("location", "room-"+h)
	ev := "/events/" + s.schedule(a, g, f)
	ds := dateUIDs(a.get(ev).body)
	for _, id := range ds {
		path := "/dates/" + id
		attendee.post(path, path+"/answer", url.Values{"scope": {"date"}, "answer": {"going"}})
	}
	v := url.Values{"room": {h}, "date": {"2026-12-01"}, "from": {"11:30"}, "to": {"11:50"}, "repeat": {"weekly"}, "until": {"2026-12-08"}}
	if body := previewClosure(t, a, v); !strings.Contains(body, "Lunch") || s.Count(t, "SELECT count(*) FROM dates WHERE needs_room=1") != 0 {
		t.Fatal("preview missed setup or released early")
	}
	v.Set("replace-"+ds[1], other)
	if r := a.post(closures, closures, v); r.status != 303 || s.Count(t, "SELECT count(*) FROM dates WHERE needs_room=1") != 1 || s.Count(t, "SELECT count(*) FROM notices WHERE kind='date.location'") != 1 {
		t.Fatal("closure failed", r.status)
	}
	if !strings.Contains(attendee.get("/notices").body, "Cafe") || !strings.Contains(a.get("/admin/rooms/requests").body, "Lunch") || !strings.Contains(attendee.get("/dates/"+ds[0]).body, "Room to be confirmed") {
		t.Fatal("replacement or missing room not shown")
	}
	f.Set("repeat", "once")
	f.Del("until")
	path := "/groups/" + g + "/events/new"
	if r := a.post(path, path, f); r.status != 422 || strings.Contains(r.body, "Request sharing") {
		t.Fatal("closure is bookable or shareable", r.status)
	}
	s.Clock.Set(time.Date(2026, 11, 30, 19, 0, 0, 0, time.UTC))
	for range 2 {
		if err := events.RoomDeadlines(s.Exec)(t.Context(), write.Job{}); err != nil {
			t.Fatal(err)
		}
	}
	if s.Count(t, "SELECT count(*) FROM notices WHERE kind='date.cancelled'") != 1 || s.Count(t, "SELECT count(*) FROM dates WHERE status='cancelled'") != 1 {
		t.Fatal("deadline failed")
	}
}
func TestRoomEmergencyClosure(t *testing.T) {
	s := newSite(t)
	a := s.finishSetup()
	g := s.start(a, "Study", "public")
	h := s.addRoom(a, "Hall")
	f := eventForm("Today", "2026-11-25", "10:45", "once")
	f.Set("location", "room-"+h)
	s.schedule(a, g, f)
	v := url.Values{"all": {"yes"}, "date": {"2026-11-25"}, "from": {"10:00"}, "to": {"12:00"}, "repeat": {"once"}}
	if !strings.Contains(previewClosure(t, a, v), "Cancel") {
		t.Fatal("no cancellation warning")
	}
	if r := a.post(closures, closures, v); r.status != 422 || s.Count(t, "SELECT count(*) FROM dates WHERE status='cancelled'") != 0 {
		t.Fatal("surprise cancellation", r.status)
	}
	v.Set("cancel", "yes")
	if r := a.post(closures, closures, v); r.status != 303 || s.Count(t, "SELECT count(*) FROM dates WHERE status='cancelled'") != 1 {
		t.Fatal("emergency closure", r.status)
	}
}

func TestRemoveRoomRechecksPreviewAndDeadline(t *testing.T) {
	s := newSite(t)
	a := s.finishSetup()
	g := s.start(a, "Study", "public")
	room := s.addRoom(a, "Upper room")
	f := eventForm("Breakfast", "2026-12-01", "08:00", "once")
	f.Set("location", "room-"+room)
	ev := "/events/" + s.schedule(a, g, f)
	day := firstDate(a.get(ev).body)
	data := url.Values{"release": {day}}
	previewClosure(t, a, data)
	if r := a.post(closures, closures, url.Values{"hours": {"8"}}); r.status != 303 {
		t.Fatal(r.status)
	}
	if r := a.post(closures, closures, data); r.status != 422 || s.Count(t, "SELECT count(*) FROM room_slots") != 1 {
		t.Fatal("accepted stale preview", r.status)
	}
	data.Del("confirm")
	previewClosure(t, a, data)
	if r := a.post(closures, closures, data); r.status != 303 || !strings.Contains(s.browser().get(ev).body, "Room to be confirmed") {
		t.Fatal("booking removal", r.status)
	}
	s.Clock.Set(time.Date(2026, 12, 1, 6, 59, 0, 0, time.UTC))
	sweep := func() {
		t.Helper()
		if err := events.RoomDeadlines(s.Exec)(t.Context(), write.Job{}); err != nil {
			t.Fatal(err)
		}
	}
	sweep()
	if s.Count(t, "SELECT count(*) FROM dates WHERE status='scheduled'") != 1 {
		t.Fatal("cancelled before church deadline")
	}
	s.Clock.Advance(time.Minute)
	sweep()
	if s.Count(t, "SELECT count(*) FROM dates WHERE status='cancelled'") != 1 {
		t.Fatal("missed church deadline")
	}
}

func TestRoomLossKeepsGuestWithdrawal(t *testing.T) {
	s := newSite(t)
	a := s.finishSetup()
	g := s.start(a, "Study", "public")
	h := s.addRoom(a, "Chapel")
	form := eventForm("Lunch", "2026-12-01", "12:00", "once")
	form.Set("location", "room-"+h)
	form.Set("seats", "1")
	ev := "/events/" + s.schedule(a, g, form)
	date := firstDate(a.get(ev).body)
	answer(a, date, "going", "date")
	guest := s.browser()
	guest.rsvp(date, "Gina Guest", "gina@example.org")
	s.work()
	guest.get("/l/" + s.confirmLink("gina@example.org"))
	s.work()
	m, _ := s.outbox.LatestTo("gina@example.org")
	link := managePattern.FindString(m.Text)
	if link == "" {
		t.Fatal("no guest link")
	}
	data := url.Values{"release": {date}}
	previewClosure(t, a, data)
	if r := a.post(closures, closures, data); r.status != 303 {
		t.Fatal(r.status)
	}
	answer(a, date, "cant", "date")
	if s.Count(t, "SELECT count(*) FROM answers WHERE status='waiting'") != 1 {
		t.Fatal("guest was promoted while paused")
	}
	if r := s.browser().get(link); !strings.Contains(r.body, "RSVPs are paused") {
		t.Fatal("guest link didn't explain the pause", r.status)
	}
	path := "/dates/" + date
	guest.post(path, path+"/withdraw", nil)
	if s.Count(t, "SELECT count(*) FROM answers WHERE status='waiting'") != 0 {
		t.Fatal("guest could not withdraw")
	}
}

func TestRoomReleasePreservesMoveAndHistoricalDates(t *testing.T) {
	s := newSite(t)
	a := s.finishSetup()
	l := s.member("Lee", "lee@example.org")
	g := s.start(l, "Study", "public")
	a.post("/admin/groups", "/admin/groups/"+g+"/approve", nil)
	h := s.addRoom(a, "Hall")
	other := s.addRoom(a, "Chapel", "approval")
	form := eventForm("Lunch", "2026-12-01", "12:00", "once")
	form.Set("location", "room-"+h)
	ev := "/events/" + s.schedule(l, g, form)
	day := firstDate(l.get(ev).body)
	data := url.Values{"time": {"12:00"}, "hours": {"1"}, "minutes": {"30"}, "location": {"room-" + other}}
	if r := l.submitDate("/dates/"+day+"/edit", data); r.status != 303 {
		t.Fatal("move", r.status)
	}
	v := url.Values{"release": {day}}
	previewClosure(t, a, v)
	if r := a.post(closures, closures, v); r.status != 303 || s.Count(t, "SELECT count(*) FROM room_slots WHERE kind='hold'") != 1 || s.Count(t, "SELECT count(*) FROM dates WHERE needs_room=1") != 1 {
		t.Fatal("lost a pending replacement", r.status)
	}
	s.Clock.Set(time.Date(2026, 12, 2, 16, 30, 0, 0, time.UTC))
	if err := events.RoomDeadlines(s.Exec)(t.Context(), write.Job{}); err != nil {
		t.Fatal(err)
	}
	if s.Count(t, "SELECT count(*) FROM dates WHERE status='cancelled'") != 0 {
		t.Fatal("cancelled a historical date")
	}
}

func TestClosureReleasesHoldAndAlertsForPublishedDate(t *testing.T) {
	s := newSite(t)
	a := s.finishSetup()
	l := s.member("Lee", "lee@example.org")
	g := s.start(l, "Study", "public")
	a.post("/admin/groups", "/admin/groups/"+g+"/approve", nil)
	h := s.addRoom(a, "Hall")
	other := s.addRoom(a, "Chapel", "approval")
	f := eventForm("Lunch", "2026-12-01", "12:00", "once")
	f.Set("location", "room-"+h)
	ev := "/events/" + s.schedule(l, g, f)
	day := firstDate(l.get(ev).body)
	data := url.Values{"time": {"12:00"}, "hours": {"1"}, "minutes": {"30"}, "location": {"room-" + other}}
	if r := l.submitDate("/dates/"+day+"/edit", data); r.status != 303 {
		t.Fatal("move", r.status)
	}
	v := url.Values{"room": {h, other}, "date": {"2026-12-01"}, "from": {"12:00"}, "to": {"14:00"}, "repeat": {"once"}}
	previewClosure(t, a, v)
	if r := a.post(closures, closures, v); r.status != 303 || s.Count(t, "SELECT count(*) FROM room_slots WHERE kind='hold'") != 0 || s.Count(t, "SELECT count(*) FROM notices WHERE kind='event.room_needed'") != 1 || !strings.Contains(l.get(ev).body, "The room is closed") {
		t.Fatal("closure lost the reason or the organizer warning", r.status)
	}
}

func TestClosurePreviewIncludesCleanupInProgress(t *testing.T) {
	s := newSite(t)
	a := s.finishSetup()
	g := s.start(a, "Study", "public")
	h := s.addRoom(a, "Hall")
	f := eventForm("Breakfast", "2026-12-01", "08:00", "once")
	f.Set("location", "room-"+h)
	s.schedule(a, g, f)
	s.Clock.Set(time.Date(2026, 12, 1, 16, 32, 0, 0, time.UTC))
	v := url.Values{"room": {h}, "date": {"2026-12-01"}, "from": {"09:35"}, "to": {"10:00"}, "repeat": {"once"}}
	if page := previewClosure(t, a, v); !strings.Contains(page, "Breakfast") || !strings.Contains(page, "already started") || strings.Contains(page, "Inside the deadline") {
		t.Fatal("active cleanup missing from preview or marked for cancellation")
	}
}

func TestClosureAcknowledgmentProtectsStartedMeetings(t *testing.T) {
	for _, tc := range []struct {
		name         string
		hour, minute int
		from         string
	}{
		{"meeting", 15, 30, "08:35"},
		{"cleanup", 16, 32, "09:35"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSite(t)
			a := s.finishSetup()
			g := s.start(a, "Study", "public")
			h := s.addRoom(a, "Hall")
			form := eventForm("Breakfast", "2026-12-01", "08:00", "once")
			form.Set("location", "room-"+h)
			ev := "/events/" + s.schedule(a, g, form)
			date := firstDate(a.get(ev).body)
			attendee := s.member("Lee", "lee@example.org")
			answer(attendee, date, "going", "date")
			s.Clock.Set(time.Date(2026, 12, 1, tc.hour, tc.minute, 0, 0, time.UTC))
			v := url.Values{"room": {h}, "date": {"2026-12-01"}, "from": {tc.from}, "to": {"11:00"}, "repeat": {"once"}}
			if body := previewClosure(t, a, v); !strings.Contains(body, `name="acknowledge"`) ||
				!strings.Contains(body, "Breakfast") ||
				!strings.Contains(body, "9:40 am") ||
				strings.Contains(body, "replace-"+date) {
				t.Fatal("missing acknowledgment or offered to move a started meeting")
			}
			v.Set("cancel", "yes")
			if r := a.post(closures, closures, v); r.status != 422 ||
				!strings.Contains(r.body, "coordinate directly") ||
				s.Count(t, "SELECT count(*) FROM room_closures") != 0 {
				t.Fatal("closure without acknowledgment", r.status)
			}
			v.Set("acknowledge", "yes")
			if r := a.post(closures, closures, v); r.status != 303 || s.Count(t, "SELECT count(*) FROM room_slots WHERE kind='closed'") != 1 {
				t.Fatal("acknowledged closure", r.status)
			}
			if s.Count(t, "SELECT count(*) FROM dates WHERE status='scheduled' AND room_uid IS NOT NULL AND needs_room=0") != 1 ||
				s.Count(t, "SELECT count(*) FROM answers WHERE status='going'") != 1 ||
				s.Count(t, "SELECT count(*) FROM notices WHERE kind IN ('date.cancelled','date.location','event.room_needed')") != 0 {
				t.Fatal("changed a started meeting, its attendance, or sent a late notice")
			}
			form.Set("time", "10:15")
			path := "/groups/" + g + "/events/new"
			if r := a.post(path, path, form); r.status != 422 {
				t.Fatal("new booking in closed room", r.status)
			}
		})
	}
}

func TestReactivateGroupResolvesUrgentDatesTogether(t *testing.T) {
	s := newSite(t)
	a := s.finishSetup()
	attendee := s.member("Lee", "lee@example.org")
	g := s.start(a, "Study", "public")
	path := "/groups/" + g
	h := s.addRoom(a, "Hall")
	other := s.addRoom(a, "Chapel", "approval")
	var dates []string
	for _, at := range []string{"08:00", "11:00"} {
		f := eventForm("Breakfast", "2026-12-01", at, "once")
		f.Set("location", "room-"+h)
		ev := "/events/" + s.schedule(a, g, f)
		date := firstDate(a.get(ev).body)
		dates = append(dates, date)
		answer(attendee, date, "going", "date")
	}
	// One date already needed a replacement before archiving. A new closure
	// prevents restoring the other one.
	v := url.Values{"release": {dates[0]}}
	previewClosure(t, a, v)
	if r := a.post(closures, closures, v); r.status != 303 {
		t.Fatal("release", r.status)
	}
	if r := a.post(path, path+"/archive", url.Values{"release": {"yes"}}); r.status != 303 {
		t.Fatal("archive", r.status)
	}
	v = url.Values{"room": {h}, "date": {"2026-12-01"}, "from": {"07:00"}, "to": {"14:00"}, "repeat": {"once"}}
	previewClosure(t, a, v)
	if r := a.post(closures, closures, v); r.status != 303 {
		t.Fatal("close", r.status)
	}
	s.Clock.Set(time.Date(2026, 11, 30, 18, 0, 0, 0, time.UTC))
	body := a.get(path).body
	token := regexp.MustCompile(`name="confirm" value="([^"]+)"`).FindStringSubmatch(body)
	if len(token) != 2 ||
		strings.Count(body, "Inside the cancellation deadline") != 2 ||
		!strings.Contains(body, "Chapel") ||
		strings.Contains(body, `value="`+h+`"`) ||
		!strings.Contains(body, "Current RSVPs (1)") {
		t.Fatal("preview missing urgent choices or suggesting a closed room")
	}
	submit := func(v url.Values) resp { return a.post(path, path+"/unarchive", v) }
	v = url.Values{"confirm": {token[1]}, "resolve-" + dates[0]: {other}}
	if r := submit(v); r.status != 422 ||
		!strings.Contains(r.body, "Choose a replacement room") ||
		s.Count(t, "SELECT count(*) FROM groups WHERE status='archived'") != 1 ||
		s.Count(t, "SELECT count(*) FROM notices WHERE kind='date.location'") != 0 {
		t.Fatal("partial change", r.status)
	}
	v.Set("resolve-"+dates[1], h)
	if r := submit(v); r.status != 422 || s.Count(t, "SELECT count(*) FROM groups WHERE status='archived'") != 1 {
		t.Fatal("allowed a closed replacement", r.status)
	}
	v.Set("resolve-"+dates[1], "cancel")
	if r := submit(v); r.status != 303 || !strings.Contains(r.header.Get("Location"), "done=unarchived") {
		t.Fatal("reactivation", r.status)
	}
	if s.Count(t, "SELECT count(*) FROM dates WHERE status='cancelled'") != 1 ||
		s.Count(t, "SELECT count(*) FROM dates d JOIN rooms r ON r.uid=d.room_uid WHERE d.status='scheduled' AND r.name='Chapel' AND d.needs_room=0") != 1 ||
		s.Count(t, "SELECT count(*) FROM notices WHERE kind='date.cancelled'") != 1 ||
		s.Count(t, "SELECT count(*) FROM notices WHERE kind='date.location'") != 1 ||
		s.Count(t, "SELECT count(*) FROM answers WHERE status='going'") != 2 {
		t.Fatal("incorrect decisions, notices or RSVPs")
	}
}

func TestReactivateGroupRequiresCurrentPreview(t *testing.T) {
	s := newSite(t)
	a := s.finishSetup()
	g := s.start(a, "Study", "public")
	path := "/groups/" + g
	h := s.addRoom(a, "Hall")
	f := eventForm("Lunch", "2026-12-01", "12:00", "once")
	f.Set("location", "room-"+h)
	ev := "/events/" + s.schedule(a, g, f)
	date := firstDate(a.get(ev).body)
	a.post(path, path+"/archive", url.Values{"release": {"yes"}})
	other := s.start(a, "Other", "public")
	s.schedule(a, other, f)
	if strings.Contains(a.get(path).body, "resolve-"+date) {
		t.Fatal("premature cancellation choice")
	}
	s.Clock.Set(time.Date(2026, 11, 30, 19, 0, 0, 0, time.UTC))
	v := url.Values{"resolve-" + date: {"cancel"}}
	r := a.post(path, path+"/unarchive", v)
	token := regexp.MustCompile(`name="confirm" value="([^"]+)"`).FindStringSubmatch(r.body)
	if r.status != 422 ||
		len(token) != 2 ||
		!strings.Contains(r.body, "The affected dates changed") ||
		!strings.Contains(r.body, "No room is available") {
		t.Fatal("missed deadline crossing", r.status)
	}
	v.Set("confirm", token[1])
	if r := a.post(closures, closures, url.Values{"hours": {"12"}}); r.status != 303 {
		t.Fatal("deadline change", r.status)
	}
	if r := a.post(path, path+"/unarchive", v); r.status != 422 ||
		s.Count(t, "SELECT count(*) FROM groups WHERE status='archived'") != 1 ||
		s.Count(t, "SELECT count(*) FROM dates WHERE status='cancelled'") != 0 {
		t.Fatal("accepted stale cancellation", r.status)
	}
}

func TestReactivateRoomChoicesRespectRestoredHolds(t *testing.T) {
	s := newSite(t)
	a := s.finishSetup()
	l := s.member("Lee", "lee@example.org")
	g := s.start(l, "Choir", "public")
	path := "/groups/" + g
	a.post("/admin/groups", "/admin/groups/"+g+"/approve", nil)
	hall := s.addRoom(a, "Hall")
	chapel := s.addRoom(a, "Chapel", "approval")
	spare := s.addRoom(a, "Library")
	f := eventForm("Practice", "2026-12-01", "12:00", "once")
	f.Set("location", "room-"+hall)
	date := firstDate(l.get("/events/" + s.schedule(l, g, f)).body)
	f.Set("location", "room-"+chapel)
	s.schedule(l, g, f)
	a.post(path, path+"/archive", url.Values{"release": {"yes"}})
	other := s.start(a, "Other", "public")
	f.Set("location", "room-"+hall)
	s.schedule(a, other, f)
	s.Clock.Set(time.Date(2026, 11, 30, 19, 0, 0, 0, time.UTC))
	body := a.get(path).body
	token := regexp.MustCompile(`name="confirm" value="([^"]+)"`).FindStringSubmatch(body)
	if len(token) != 2 || strings.Contains(body, `value="`+chapel+`"`) || !strings.Contains(body, `value="`+spare+`"`) {
		t.Fatal("did not account for the group's own pending hold")
	}
	v := url.Values{"confirm": {token[1]}, "resolve-" + date: {chapel}}
	if r := a.post(path, path+"/unarchive", v); r.status != 422 {
		t.Fatal("overrode hold", r.status)
	}
	v.Set("resolve-"+date, spare)
	if r := a.post(path, path+"/unarchive", v); r.status != 303 ||
		s.Count(t, "SELECT count(*) FROM room_slots WHERE kind='hold'") != 1 ||
		s.Count(t, "SELECT count(*) FROM room_slots WHERE kind='booking'") != 2 {
		t.Fatal("lost a reservation", r.status)
	}
}

func TestClosureKeepsConsentOnlyForSamePreview(t *testing.T) {
	s := newSite(t)
	a := s.finishSetup()
	g := s.start(a, "Study", "public")
	room := s.addRoom(a, "Hall")
	for _, at := range []string{"08:00", "11:00"} {
		f := eventForm("Breakfast", "2026-12-01", at, "once")
		f.Set("location", "room-"+room)
		s.schedule(a, g, f)
	}
	s.Clock.Set(time.Date(2026, 12, 1, 15, 30, 0, 0, time.UTC))
	v := url.Values{"all": {"yes"}, "date": {"2026-12-01"}, "from": {"08:45"}, "to": {"13:00"}, "repeat": {"once"}}
	previewClosure(t, a, v)
	for _, key := range []string{"acknowledge", "cancel"} {
		v.Set(key, "yes")
		checked := regexp.MustCompile(`name="` + key + `"[^>]* checked`)
		if r := a.post(closures, closures, v); r.status != 422 || !checked.MatchString(r.body) {
			t.Fatal("lost consent", key, r.status)
		}
		v.Del(key)
	}
	v.Set("acknowledge", "yes")
	v.Set("cancel", "yes")
	v.Set("to", "14:00")
	if r := a.post(closures, closures, v); r.status != 422 || regexp.MustCompile(`name="(acknowledge|cancel)"[^>]* checked`).MatchString(r.body) {
		t.Fatal("reused consent on changed preview", r.status)
	}
}

func TestRoomReplacementHonorsGoingAboveLoweredLimit(t *testing.T) {
	s := newSite(t)
	a := s.finishSetup()
	g := s.start(a, "Study", "public")
	hall := s.addRoom(a, "Hall")
	spare := s.addRoom(a, "Library")
	f := eventForm("Lunch", "2026-12-01", "12:00", "once")
	f.Set("location", "room-"+hall)
	ev := "/events/" + s.schedule(a, g, f)
	date := firstDate(a.get(ev).body)
	answer(a, date, "going", "date")
	answer(s.member("Lee", "lee@example.org"), date, "going", "date")
	f.Set("seats", "1")
	f.Set("version", "1")
	if r := a.post(ev+"/edit", ev+"/edit", f); r.status != 303 || s.Count(t, "SELECT count(*) FROM events WHERE seats=1") != 1 {
		t.Fatal("lower limit", r.status)
	}
	v := url.Values{"release": {date}}
	previewClosure(t, a, v)
	v.Set("replace-"+date, spare)
	if r := a.post(closures, closures, v); r.status != 303 || s.Count(t, "SELECT count(*) FROM answers WHERE status='going'") != 2 ||
		!strings.Contains(a.get("/dates/"+date).body, "Library") {
		t.Fatal("could not move everyone who was already going", r.status)
	}
}

func TestReactivationDoesNotReviveOverlapsOrExpiredHolds(t *testing.T) {
	for _, at := range []int{15, 16} {
		s := newSite(t)
		a := s.finishSetup()
		l := s.member("Lee", "lee@example.org")
		g := s.start(l, "Choir", "public")
		path := "/groups/" + g
		a.post("/admin/groups", "/admin/groups/"+g+"/approve", nil)
		hall := s.addRoom(a, "Hall")
		chapel := s.addRoom(a, "Chapel", "approval")
		f := eventForm("Practice", "2026-12-01", "08:00", "once")
		f.Set("location", "room-"+hall)
		date := firstDate(l.get("/events/" + s.schedule(l, g, f)).body)
		answer(l, date, "going", "date")
		f.Set("location", "room-"+chapel)
		s.schedule(l, g, f)
		a.post(path, path+"/archive", url.Values{"release": {"yes"}})
		other := s.start(a, "Other", "public")
		f.Set("location", "room-"+hall)
		s.schedule(a, other, f)
		s.Clock.Set(time.Date(2026, 12, 1, at, 32, 0, 0, time.UTC))
		if body := a.get(path).body; !strings.Contains(body, "Coordinate directly") || strings.Contains(body, "resolve-"+date) {
			t.Fatal("no warning about overlap in progress")
		}
		if r := a.post(path, path+"/unarchive", nil); r.status != 303 ||
			s.Count(t, "SELECT count(*) FROM room_slots") != 1 ||
			s.Count(t, "SELECT count(*) FROM dates WHERE status='scheduled' AND needs_room=0") != 2 ||
			s.Count(t, "SELECT count(*) FROM answers WHERE status='going'") != 1 ||
			s.Count(t, "SELECT count(*) FROM notices WHERE kind='date.cancelled'") != 0 {
			t.Fatal("restored an overlap, revived a hold or cancelled a started meeting", r.status)
		}
	}
}
