package app_test

import (
	"net/url"
	"strings"
	"testing"
)

func TestRoomHoldAndDecision(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	lee := s.member("Lee Leader", "lee@example.org")
	g := s.start(lee, "Study", "public")
	admin.post("/admin/groups", "/admin/groups/"+g+"/approve", nil)
	room := s.addRoom(admin, "Sanctuary", "approval")
	f := eventForm("Study", "2026-12-01", "19:00", "weekly")
	f.Set("until", "2026-12-08")
	f.Set("location", "room-"+room)
	path := "/events/" + s.schedule(lee, g, f)
	if s.browser().get(path).status != 404 || !strings.Contains(lee.get(path).body, "Waiting for approval") || s.Count(t, "SELECT count(*) FROM dates") != 0 {
		t.Fatal("request exposed a date or event")
	}
	f.Set("repeat", "once")
	newPath := "/groups/" + g + "/events/new"
	if r := admin.post(newPath, newPath, f); r.status != 422 || !strings.Contains(r.body, "already booked") {
		t.Fatal("pending request did not hold room", r.status)
	}
	queue := "/admin/rooms/requests"
	if !strings.Contains(admin.get("/admin/rooms").body, "Room requests (2 waiting)") || lee.get(queue).status != 404 || !strings.Contains(admin.get(queue).body, "Sanctuary") {
		t.Fatal("wrong admin queue")
	}
	var req string
	if err := s.Writer.QueryRow("SELECT uid FROM room_requests WHERE day='2026-12-08'").Scan(&req); err != nil {
		t.Fatal(err)
	}
	decision := url.Values{"request": {req}, "decision": {"decline"}}
	if r := admin.post(queue, queue, decision); r.status != 422 {
		t.Fatal("declined without a reason", r.status)
	}
	decision.Set("reason", "Choir rehearsal")
	if r := admin.post(queue, queue, decision); r.status != 303 || !strings.Contains(lee.get(path).body, "Choir rehearsal") || !strings.Contains(lee.get(path).body, "/rooms?date=2026-12-08&amp;from=19%3A00") {
		t.Fatal("missing decline reason", r.status)
	}
	if _, err := s.Writer.Exec("UPDATE rooms SET setup_minutes=30"); err != nil {
		t.Fatal(err)
	}
	if err := s.Writer.QueryRow("SELECT uid FROM room_requests WHERE day='2026-12-01'").Scan(&req); err != nil {
		t.Fatal(err)
	}
	if r := admin.post(queue, queue, url.Values{"request": {req}, "decision": {"approve"}}); r.status != 303 || s.Count(t, "SELECT count(*) FROM dates WHERE room_setup=15") != 1 {
		t.Fatal("approval changed the held time", r.status)
	}
	public := s.browser().get(path)
	if public.status != 200 || len(dateUIDs(public.body)) != 1 || strings.Contains(public.body, "Choir rehearsal") {
		t.Fatal("wrong public dates")
	}
}

func TestRoomSharingIsExplicit(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	first := s.member("Lee Leader", "lee@example.org")
	second := s.member("Jo Leader", "jo@example.org")
	g := s.start(first, "First group", "public")
	other := s.start(second, "Other group", "public")
	for _, uid := range []string{g, other} {
		admin.post("/admin/groups", "/admin/groups/"+uid+"/approve", nil)
	}
	hall := s.addRoom(admin, "Hall")
	form := eventForm("Christmas lunch", "2026-12-01", "12:00", "once")
	form.Set("location", "room-"+hall)
	s.schedule(first, g, form)
	form.Set("title", "Second group")
	path := "/groups/" + other + "/events/new"
	if r := second.post(path, path, form); r.status != 422 || !strings.Contains(r.body, "Request sharing") || strings.Contains(r.body, "Christmas lunch") {
		t.Fatal("sharing offer or privacy", r.status)
	}
	form.Set("share", "yes")
	ev := "/events/" + s.schedule(second, other, form)
	if s.browser().get(ev).status != 404 {
		t.Fatal("shared event published before approval")
	}
	var id string
	if err := s.Writer.QueryRow("SELECT uid FROM room_requests").Scan(&id); err != nil {
		t.Fatal(err)
	}
	q := "/admin/rooms/requests"
	data := url.Values{"decision": {"approve"}, "request": {id}, "first_limit": {"1"}, "second_limit": {"1"}}
	if r := admin.post(q, q, data); r.status != 422 {
		t.Fatal("missing reason", r.status)
	}
	data.Set("reason", "Joint Christmas party")
	data.Set("first_limit", "2")
	if r := admin.post(q, q, data); r.status != 422 {
		t.Fatal("too many seats", r.status)
	}
	data.Set("first_limit", "1")
	if r := admin.post(q, q, data); r.status != 303 || s.Count(t, "SELECT count(*) FROM dates WHERE seat_limit=1") != 2 {
		t.Fatal("did not set separate limits", r.status)
	}
	if !strings.Contains(first.get("/notices").body, "Jo Leader") || !strings.Contains(second.get("/notices").body, "Lee Leader") {
		t.Fatal("missing public names")
	}
	if !strings.Contains(admin.get("/rooms?date=2026-12-01").body, "Shared") {
		t.Fatal("missing indicator")
	}
	if r := second.post(ev, ev+"/delete", nil); r.status != 303 || s.Count(t, "SELECT count(*) FROM dates WHERE shared_with IS NOT NULL") != 0 || s.Count(t, "SELECT count(*) FROM room_slots WHERE kind='booking'") != 1 {
		t.Fatal("deletion left the room shared", r.status)
	}
}

func TestRoomMoveWaitsForApproval(t *testing.T) {
	s := newSite(t)
	a := s.finishSetup()
	l := s.member("Lee", "lee@example.org")
	g := s.start(l, "Study", "public")
	a.post("/admin/groups", "/admin/groups/"+g+"/approve", nil)
	h := s.addRoom(a, "Hall")
	sanc := s.addRoom(a, "Sanctuary", "approval")
	f := eventForm("Lunch", "2026-12-01", "12:00", "once")
	f.Set("location", "room-"+h)
	ev := "/events/" + s.schedule(l, g, f)
	day := "/dates/" + firstDate(l.get(ev).body)
	data := url.Values{"time": {"12:00"}, "hours": {"1"}, "minutes": {"30"}, "location": {"room-" + sanc}}
	if r := l.submitDate(day+"/edit", data); r.status != 303 || !strings.Contains(l.get(ev).body, "Waiting for approval") || s.Count(t, "SELECT count(*) FROM room_slots") != 2 || !strings.Contains(s.browser().get(day).body, "Hall") {
		t.Fatal("move lost original", r.status)
	}
	var uid string
	if err := s.Writer.QueryRow("SELECT uid FROM room_requests").Scan(&uid); err != nil {
		t.Fatal(err)
	}
	q := "/admin/rooms/requests"
	if r := a.post(q, q, url.Values{"decision": {"approve"}, "request": {uid}}); r.status != 303 || s.Count(t, "SELECT count(*) FROM room_slots") != 1 || !strings.Contains(s.browser().get(ev).body, "Sanctuary") {
		t.Fatal("approval did not switch", r.status)
	}
}

func TestArchiveRechecksUnpublishedRoomHold(t *testing.T) {
	s := newSite(t)
	a := s.finishSetup()
	l := s.member("Lee", "lee@example.org")
	g := s.start(l, "Choir", "public")
	a.post("/admin/groups", "/admin/groups/"+g+"/approve", nil)
	room := s.addRoom(a, "Hall", "approval")
	form := eventForm("Practice", "2026-12-01", "12:00", "once")
	form.Set("location", "room-"+room)
	ev := "/events/" + s.schedule(l, g, form)
	path := "/groups/" + g
	archive := func() {
		t.Helper()
		if r := a.post(path, path+"/archive", url.Values{"release": {"yes"}}); r.status != 303 || s.Count(t, "SELECT count(*) FROM room_slots") != 0 || s.Count(t, "SELECT count(*) FROM room_attention") != 0 {
			t.Fatal("archived hold still active", r.status)
		}
	}
	archive()
	if r := a.post(path, path+"/unarchive", nil); r.status != 303 || s.Count(t, "SELECT count(*) FROM room_slots WHERE kind='hold'") != 1 {
		t.Fatal("hold was not rechecked", r.status)
	}
	archive()
	other := s.start(a, "Other", "public")
	s.schedule(a, other, form)
	if r := a.post(path, path+"/unarchive", nil); r.status != 303 || s.Count(t, "SELECT count(*) FROM room_slots") != 1 || !strings.Contains(l.get(ev).body, "Dates that need a room") {
		t.Fatal("overlap on reactivation", r.status)
	}
}

func TestRoomCapacityProtectsHolds(t *testing.T) {
	s := newSite(t)
	a := s.finishSetup()
	l := s.member("Lee", "lee@example.org")
	g := s.start(l, "Music", "public")
	a.post("/admin/groups", "/admin/groups/"+g+"/approve", nil)
	room := s.addRoom(a, "Hall", "approval")
	form := eventForm("Choir", "2026-12-01", "12:00", "once")
	form.Set("location", "room-"+room)
	form.Set("seats", "2")
	ev := "/events/" + s.schedule(l, g, form)
	edit := roomList + "/" + room + "/edit"
	v := url.Values{"version": {"1"}, "name": {"Hall"}, "approval": {"yes"}, "capacity": {"1"}, "setup": {"0"}, "teardown": {"0"}}
	if r := a.post(edit, edit, v); r.status != 422 || !strings.Contains(r.body, ev) || s.Count(t, "SELECT count(*) FROM rooms WHERE capacity=2") != 1 {
		t.Fatal("capacity reduction stranded hold", r.status)
	}
}

func TestLeaderCanFindUnpublishedRequestAgain(t *testing.T) {
	s := newSite(t)
	a := s.finishSetup()
	l := s.member("Lee Leader", "lee@example.org")
	g := s.start(l, "Study", "public")
	a.post("/admin/groups", "/admin/groups/"+g+"/approve", nil)
	other := s.member("Other Leader", "other@example.org")
	group := s.start(other, "Other", "public")
	a.post("/admin/groups", "/admin/groups/"+group+"/approve", nil)
	room := s.addRoom(a, "Hall", "approval")
	v := eventForm("Wednesday practice", "2026-12-02", "12:00", "once")
	v.Set("location", "room-"+room)
	ev := "/events/" + s.schedule(l, g, v)
	if !strings.Contains(l.get("/rooms").body, ev) || strings.Contains(other.get("/rooms").body, ev) || other.get(ev).status != 404 {
		t.Fatal("unpublished request isn't restricted to its managers")
	}
}
