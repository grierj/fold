package app_test

import (
	"net/url"
	"strings"
	"testing"
)

func (s *site) addRoom(admin *browser, name string, flags ...string) string {
	s.t.Helper()
	data := url.Values{"name": {name}, "capacity": {"2"}, "setup": {"15"}, "teardown": {"10"}}
	for _, flag := range flags {
		data.Set(flag, "yes")
	}
	if r := admin.post(roomList+"/new", roomList+"/new", data); r.status != 303 {
		s.t.Fatal(r.status)
	}
	var uid string
	if err := s.Writer.QueryRow("SELECT uid FROM rooms WHERE name=?", name).Scan(&uid); err != nil {
		s.t.Fatal(err)
	}
	return uid
}
func TestBookRoomFromEvent(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	lee := s.member("Lee Leader", "lee@example.org")
	group := s.start(lee, "Lunch group", "public")
	admin.post("/admin/groups", "/admin/groups/"+group+"/approve", nil)
	hall := s.addRoom(admin, "Great Hall")
	s.addRoom(admin, "Chapel")
	hidden := s.addRoom(admin, "Private room", "hidden")
	approval := s.addRoom(admin, "Sanctuary", "approval")
	path := "/groups/" + group + "/events/new"
	page := lee.get(path)
	if !strings.Contains(page.body, "Great Hall") || strings.Contains(page.body, "Private room") {
		t.Fatal("wrong room choices")
	}
	form := eventForm("Lunch", "2026-12-01", "12:00", "once")
	form.Set("minutes", "0")
	form.Set("location", "room-"+hidden)
	if r := lee.post(path, path, form); r.status != 404 {
		t.Fatal("forged hidden room", r.status)
	}
	form.Set("location", "room-"+approval)
	if r := lee.post(path, path, form); r.status != 303 || s.Count(t, "SELECT count(*) FROM dates") != 0 {
		t.Fatal("unapproved event published", r.status)
	}
	form.Set("location", "room-"+hall)
	form.Set("extra_setup", "15")
	form.Set("extra_teardown", "5")
	form.Set("seats", "3")
	if r := lee.post(path, path, form); r.status != 422 || !strings.Contains(r.body, "capacity") {
		t.Fatal("over capacity", r.status)
	}
	form.Del("seats")
	uid := s.schedule(lee, group, form)
	public := s.browser().get("/events/" + uid).body
	if !strings.Contains(public, "Great Hall") || !strings.Contains(public, "12:00 to 1:00 pm") || strings.Contains(public, "11:30") {
		t.Fatal("wrong attendee details")
	}
	invitation := "/dates/" + firstDate(public)
	if !strings.Contains(lee.get(invitation).body, "11:30 am to 1:15 pm (America/Boise)") || strings.Contains(s.browser().get(invitation).body, "11:30 am") {
		t.Fatal("reservation window should be visible only to managers")
	}
	if s.Count(t, "SELECT count(*) FROM dates WHERE room_setup=30 AND room_teardown=15 AND room_capacity=2") != 1 {
		t.Fatal("missing room snapshot")
	}
	form.Set("title", "Second group")
	form.Set("time", "13:44")
	if r := lee.post(path, path, form); r.status != 422 || !strings.Contains(r.body, "already booked") || !strings.Contains(r.body, "Second group") || !strings.Contains(r.body, "Chapel") || strings.Contains(r.body, "Lunch</") || s.Count(t, "SELECT count(*) FROM events") != 2 {
		t.Fatal("lost the draft or saved a conflicting date", r.status)
	}
	form.Set("time", "13:45")
	s.schedule(lee, group, form)
}

func TestRoomSeriesConflictAndDateEdits(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	g := s.start(admin, "Study", "public")
	hall := s.addRoom(admin, "Main Hall")
	chapel := s.addRoom(admin, "Chapel")
	form := eventForm("Private supper", "2026-12-08", "19:00", "once")
	form.Set("location", "room-"+hall)
	first := s.schedule(admin, g, form)
	form = eventForm("Study", "2026-12-01", "19:00", "weekly")
	form.Set("location", "room-"+hall)
	form.Set("until", "2026-12-15")
	event := "/events/" + s.schedule(admin, g, form)
	manage := admin.get(event).body
	public := s.browser().get(event).body
	if len(dateUIDs(public)) != 2 || strings.Contains(public, "Dec 8") || strings.Contains(public, "Dates that need") || !strings.Contains(manage, "Dates that need a room") || !strings.Contains(manage, "Chapel") {
		t.Fatal("week two was not kept private and actionable")
	}
	if s.Count(t, "SELECT count(*) FROM notices WHERE kind='event.room_needed'") != 1 {
		t.Fatal("missing room alert")
	}
	data := url.Values{"version": {"1"}, "day": {"2026-12-08"}, "room": {hall}}
	if r := admin.post(event, event+"/room", data); r.status != 303 || s.Count(t, "SELECT count(*) FROM room_conflicts") != 1 {
		t.Fatal("double booked")
	}
	data.Set("room", chapel)
	if r := admin.post(event, event+"/room", data); r.status != 303 {
		t.Fatal(r.status)
	}
	dates := dateUIDs(s.browser().get(event).body)
	if len(dates) != 3 || !strings.Contains(admin.get("/dates/"+dates[1]).body, "Chapel") || strings.Contains(admin.get(event).body, "Dates that need") {
		t.Fatal("failed to publish week two in the chapel")
	}
	path := "/dates/" + dates[1] + "/edit"
	if r := admin.submitDate(path, url.Values{"reset": {"1"}}); r.status != 303 || !strings.Contains(r.header.Get("Location"), "room") || !strings.Contains(admin.get("/dates/"+dates[1]).body, "Chapel") {
		t.Fatal("reset stole a booked room", r.status)
	}
	firstPath := "/dates/" + firstDate(admin.get("/events/"+first).body)
	admin.post(firstPath, firstPath+"/cancel", nil)
	if r := admin.submitDate(path, url.Values{"reset": {"1"}}); r.status != 303 || !strings.Contains(admin.get("/dates/"+dates[1]).body, "Main Hall") {
		t.Fatal("cancel did not release room")
	}
	if r := admin.post(firstPath, firstPath+"/restore", nil); r.status != 303 || !strings.Contains(r.header.Get("Location"), "room") {
		t.Fatal("restore conflict", r.status)
	}
}

func TestRoomLimitAndEdits(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	g := s.start(admin, "Lunch", "public")
	hall := s.addRoom(admin, "Main Hall")
	form := eventForm("Lunch", "2026-12-01", "12:00", "once")
	form.Set("location", "room-"+hall)
	uid := s.schedule(admin, g, form)
	path := "/events/" + uid
	date := "/dates/" + firstDate(admin.get(path).body)
	for _, name := range []string{"Mia", "Ali", "Eli"} {
		b := s.member(name+" Member", strings.ToLower(name)+"@example.org")
		b.post(date, date+"/answer", url.Values{"scope": {"date"}, "answer": {"going"}})
	}
	if s.Count(t, "SELECT count(*) FROM answers WHERE status='waiting'") != 1 || !strings.Contains(admin.get(date).body, "All 2 seats are taken") {
		t.Fatal("room limit did not start waitlist")
	}
	if _, err := s.Writer.Exec("UPDATE rooms SET setup_minutes=30"); err != nil {
		t.Fatal(err)
	}
	form.Set("title", "New title")
	form.Set("version", "1")
	if r := admin.post(path+"/edit", path+"/edit", form); r.status != 303 || s.Count(t, "SELECT count(*) FROM dates WHERE room_setup=15") != 1 {
		t.Fatal("title edit changed the reservation", r.status)
	}
	if r := admin.submitDate(date+"/edit", url.Values{"time": {"13:00"}, "hours": {"1"}, "minutes": {"0"}, "place": {"Main Hall"}}); r.status != 303 || s.Count(t, "SELECT count(*) FROM dates WHERE room_setup=30") != 1 {
		t.Fatal("retime skipped new minimum", r.status)
	}
}

func TestChangingRoomCapacity(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	group := s.start(admin, "Study", "public")
	hall := s.addRoom(admin, "Hall")
	book := func(title, day, seats string) string {
		form := eventForm(title, day, "12:00", "once")
		form.Set("location", "room-"+hall)
		form.Set("seats", seats)
		event := "/events/" + s.schedule(admin, group, form)
		return "/dates/" + firstDate(admin.get(event).body)
	}
	lunch := book("Lunch", "2026-12-01", "")
	other := book("Prayer", "2026-12-03", "2")
	small := book("Small gathering", "2026-12-04", "")
	for _, name := range []string{"Mia", "Ali", "Eli"} {
		b := s.member(name+" Member", strings.ToLower(name)+"@example.org")
		b.post(lunch, lunch+"/answer", url.Values{"scope": {"date"}, "answer": {"going"}})
	}
	edit := roomList + "/" + hall + "/edit"
	change := url.Values{"name": {"Hall"}, "version": {"1"}, "capacity": {"1"}, "setup": {"35"}, "teardown": {"0"}}
	r := admin.post(edit, edit, change)
	if r.status != 422 || !strings.Contains(r.body, lunch) || !strings.Contains(r.body, other) || strings.Contains(r.body, small) || !strings.Contains(r.body, "2 Going") || !strings.Contains(r.body, "limit of 2") {
		t.Fatal("did not list only the affected dates", r.status)
	}
	if s.Count(t, "SELECT count(*) FROM rooms WHERE capacity=2 AND version=1") != 1 || s.Count(t, "SELECT count(*) FROM dates WHERE room_capacity=2") != 3 {
		t.Fatal("partial capacity update")
	}
	change.Set("capacity", "3")
	if r := admin.post(edit, edit, change); r.status != 303 || s.Count(t, "SELECT count(*) FROM answers WHERE status='going'") != 3 || s.Count(t, "SELECT count(*) FROM dates WHERE room_capacity=3 AND room_setup=15") != 3 {
		t.Fatal("increase did not settle waitlist or changed timing", r.status)
	}
	admin.post(lunch, lunch+"/cancel", nil)
	change.Set("capacity", "2")
	change.Set("version", "2")
	if r := admin.post(edit, edit, change); r.status != 303 || s.Count(t, "SELECT count(*) FROM dates WHERE room_capacity=2 AND room_setup=15") != 2 || s.Count(t, "SELECT count(*) FROM answers WHERE status='going'") != 3 {
		t.Fatal("reduction dropped replies or changed cancelled dates", r.status)
	}
}

func TestOnlyChoosingARoomBooksIt(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	group := s.start(admin, "Study", "public")
	hall := s.addRoom(admin, "Main Hall", "hidden", "approval")
	form := eventForm("Meeting", "2026-12-08", "18:30", "once")
	form.Set("place", "Main Hall")
	for _, location := range []string{"offsite", "online", "undecided"} {
		form.Set("location", location)
		s.schedule(admin, group, form)
	}
	if s.Count(t, "SELECT count(*) FROM dates WHERE room_uid IS NOT NULL") != 0 || s.Count(t, "SELECT count(*) FROM events WHERE place='Online' AND online=1") != 1 || s.Count(t, "SELECT count(*) FROM events WHERE place=''") != 1 {
		t.Fatal("plain locations should not reserve space")
	}
	form.Set("location", "room-"+hall)
	path := "/events/" + s.schedule(admin, group, form)
	if !strings.Contains(s.browser().get(path).body, "Main Hall") || s.Count(t, "SELECT count(*) FROM dates WHERE room_uid IS NOT NULL") != 1 {
		t.Fatal("an admin can assign a hidden room and attendees can see the name")
	}
	form.Set("version", "1")
	form.Set("location", "online")
	if r := admin.post(path+"/edit", path+"/edit", form); r.status != 303 || s.Count(t, "SELECT count(*) FROM dates WHERE room_uid IS NOT NULL OR room_capacity IS NOT NULL") != 0 {
		t.Fatal("moving online should release the room and its seat limit", r.status)
	}
}

func TestOneTimeInvitationUsesBookedRoom(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	g := s.start(admin, "Study", "public")
	hall := s.addRoom(admin, "Old Hall")
	chapel := s.addRoom(admin, "New Chapel")
	form := eventForm("Study", "2026-12-01", "19:00", "once")
	form.Set("location", "room-"+hall)
	path := "/events/" + s.schedule(admin, g, form)
	edit := "/dates/" + firstDate(admin.get(path).body) + "/edit"
	if r := admin.submitDate(edit, url.Values{"location": {"room-" + chapel}, "time": {"19:00"}, "hours": {"1"}, "minutes": {"30"}}); r.status != 303 {
		t.Fatal(r.status)
	}
	body := s.browser().get(path).body
	if strings.Contains(body, "Old Hall") || !strings.Contains(body, "New Chapel") {
		t.Fatal("invitation shows the room that was released")
	}
}

func TestRoomRetireAndArchive(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	g := s.start(admin, "Study", "public")
	hall := s.addRoom(admin, "Main Hall")
	form := eventForm("Study", "2026-12-01", "19:00", "once")
	form.Set("location", "room-"+hall)
	event := "/events/" + s.schedule(admin, g, form)
	group := "/groups/" + g
	day := "/dates/" + firstDate(admin.get(event).body)
	joined := s.member("Mia Member", "mia@example.org")
	answer := url.Values{"scope": {"date"}, "answer": {"going"}}
	joined.post(day, day+"/answer", answer)
	if r := admin.post(roomList+"/"+hall+"/edit", roomList+"/"+hall+"/retire", url.Values{"version": {"1"}}); r.status != 303 || !strings.Contains(r.header.Get("Location"), "done=occupied") || admin.get(roomList+"/"+hall+"/edit").status != 200 {
		t.Fatal("retired occupied room")
	}
	if !strings.Contains(admin.get(group).body, "release") {
		t.Fatal("no archive warning")
	}
	if r := admin.post(group, group+"/archive", nil); r.status == 303 && s.Count(t, "SELECT count(*) FROM groups WHERE status='archived'") != 0 {
		t.Fatal("archived without confirmation")
	}
	if r := admin.post(group, group+"/archive", url.Values{"release": {"yes"}}); r.status != 303 {
		t.Fatal("archive", r.status)
	}
	other := s.start(admin, "Other group", "public")
	s.schedule(admin, other, form)
	if r := admin.post(group, group+"/unarchive", nil); r.status != 303 || !strings.Contains(admin.get(event).body, "Room to be confirmed") {
		t.Fatal("reactivation did not recheck", r.status)
	}
	otherMember := s.member("Jo Member", "jo@example.org")
	otherMember.post(day, day+"/answer", answer)
	if s.Count(t, "SELECT count(*) FROM answers WHERE status='going'") != 1 || !strings.Contains(otherMember.get(day).body, "New RSVPs are paused") {
		t.Fatal("reopening changed attendance or accepted a new reply")
	}
	joined.post(day, day+"/answer", url.Values{"answer": {"cant"}, "scope": {"date"}})
	if s.Count(t, "SELECT count(*) FROM answers WHERE status='cant'") != 1 {
		t.Fatal("withdrawal blocked")
	}
	data := url.Values{"location": {"keep"}, "time": {"19:00"}, "hours": {"1"}, "minutes": {"30"}, "note": {"See you soon"}}
	if r := admin.submitDate(day+"/edit", data); r.status != 303 || !strings.Contains(admin.get(day).body, "Room to be confirmed") {
		t.Fatal("note cleared room status", r.status)
	}
	data.Set("location", "offsite")
	data.Set("place", "Cafe")
	if r := admin.submitDate(day+"/edit", data); r.status != 303 || strings.Contains(admin.get(day).body, "New RSVPs are paused") {
		t.Fatal("offsite did not resume replies", r.status)
	}
}

func TestRenamingBookedRoom(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	g := s.start(admin, "Study", "public")
	hall := s.addRoom(admin, "Old Hall")
	form := eventForm("Study", "2026-12-01", "19:00", "once")
	form.Set("location", "room-"+hall)
	path := "/events/" + s.schedule(admin, g, form)
	edit := roomList + "/" + hall + "/edit"
	if r := admin.post(edit, edit, url.Values{"name": {"New Hall"}, "setup": {"15"}, "teardown": {"10"}, "capacity": {"2"}, "version": {"1"}}); r.status != 303 {
		t.Fatal(r.status)
	}
	if body := s.browser().get(path).body; !strings.Contains(body, "New Hall") || strings.Contains(body, "Old Hall") {
		t.Fatal("old room name still shown")
	}
}

func TestRoomArchiveChecksEarlierDateFirst(t *testing.T) {
	s := newSite(t)
	a := s.finishSetup()
	g := s.start(a, "Study", "public")
	room := s.addRoom(a, "Hall")
	if _, err := s.Writer.Exec("UPDATE rooms SET setup_minutes=0,teardown_minutes=0"); err != nil {
		t.Fatal(err)
	}
	form := eventForm("Morning", "2026-12-10", "10:00", "once")
	form.Set("location", "room-"+room)
	form.Set("minutes", "0")
	earlier := "/events/" + s.schedule(a, g, form)
	form.Set("time", "11:00")
	later := "/events/" + s.schedule(a, g, form)
	path := "/groups/" + g
	a.post(path, path+"/archive", url.Values{"release": {"yes"}})
	if _, err := s.Writer.Exec("UPDATE rooms SET teardown_minutes=15"); err != nil {
		t.Fatal(err)
	}
	other := s.start(a, "Other", "public")
	form.Set("time", "11:30")
	s.schedule(a, other, form)
	if body := a.get(path).body; !strings.Contains(body, "Dates that need a room before reactivation") || !strings.Contains(body, "11:00 am") {
		t.Fatal("no reactivation preview")
	}
	a.post(path, path+"/unarchive", nil)
	if !strings.Contains(a.get(earlier).body, "Hall") || !strings.Contains(a.get(later).body, "Room to be confirmed") || s.Count(t, "SELECT count(*) FROM dates WHERE needs_room=1") != 1 {
		t.Fatal("released both dates during reactivation")
	}
}

func TestRoomToolsAndWarningNotices(t *testing.T) {
	s := newSite(t)
	a := s.finishSetup()
	g := s.start(a, "Study", "public")
	room := s.addRoom(a, "Hall")
	form := eventForm("Study", "2026-12-10", "19:00", "once")
	form.Set("location", "room-"+room)
	ev := "/events/" + s.schedule(a, g, form)
	day := "/dates/" + firstDate(a.get(ev).body)

	groupTools := between(a.get("/groups/"+g).body, `aria-label="Group tools"`, "</nav>")
	if !strings.Contains(groupTools, `class="btn-secondary no-underline" href="/rooms">Room availability</a>`) {
		t.Fatalf("group tools room availability should be a secondary button: %s", groupTools)
	}
	if strings.Index(groupTools, "Write to the group") > strings.Index(groupTools, "Room availability") {
		t.Fatalf("group tools order should put Write to the group before Room availability: %s", groupTools)
	}

	evBody := a.get(ev + "?done=room-changed").body
	eventTools := between(evBody, `aria-label="Event tools"`, "</nav>")
	if !strings.Contains(eventTools, `class="btn-secondary no-underline" href="/rooms">Room availability</a>`) {
		t.Fatalf("event tools room availability should be a secondary button: %s", eventTools)
	}
	if !strings.Contains(evBody, `class="notice notice-warning"`) || strings.Contains(evBody, `class="status-line"`) && strings.Contains(between(evBody, `class="status-line"`, "</p>"), "could not be saved") {
		t.Fatal("failed room booking on event page should render a warning notice, not a success status")
	}

	dayWarn := a.get(day + "?done=room").body
	if !strings.Contains(dayWarn, `class="notice notice-warning"`) || strings.Contains(dayWarn, `class="status-line"`) && strings.Contains(between(dayWarn, `class="status-line"`, "</p>"), "could not be booked") {
		t.Fatal("failed room booking on date page should render a warning notice, not a success status")
	}

	if _, err := s.Writer.Exec("UPDATE dates SET needs_room=1"); err != nil {
		t.Fatal(err)
	}
	dayPaused := a.get(day).body
	if !strings.Contains(dayPaused, `<div class="notice notice-info" role="status">`) || !strings.Contains(dayPaused, "New RSVPs are paused until a room is confirmed.") {
		t.Fatal("paused RSVPs should render an info notice")
	}
	if strings.Contains(dayPaused, `<span>New RSVPs are paused until a room is confirmed.</span>`) {
		t.Fatal("paused RSVPs should not render a green success status line")
	}
}
