package app_test

import (
	"net/url"
	"strings"
	"testing"
)

func TestRoomAvailabilityPrivacy(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	lee := s.member("Lee Leader", "lee@example.org")
	member := s.member("Jo Member", "jo@example.org")
	g := s.start(lee, "Private group", "public")
	admin.post("/admin/groups", "/admin/groups/"+g+"/approve", nil)
	hall := s.addRoom(admin, "Main Hall")
	s.addRoom(admin, "Secret chapel", "hidden")
	kitchen := s.addRoom(admin, "Cafe")
	if _, err := s.Writer.Exec("UPDATE rooms SET features='Kitchen',capacity=60 WHERE uid=?", kitchen); err != nil {
		t.Fatal(err)
	}
	study := s.start(admin, "Other group", "public")
	form := eventForm("Private lunch", "2026-12-01", "12:00", "once")
	form.Set("location", "room-"+hall)
	id := s.schedule(admin, study, form)
	path := "/rooms?date=2026-12-01"
	if member.get(path).status != 404 || s.browser().get(path).status != 404 {
		t.Fatal("non-manager accessed availability")
	}
	r := lee.get(path)
	if r.status != 200 || !strings.Contains(r.body, "Busy") || !strings.Contains(r.body, "11:45 am to 1:40 pm") || !strings.Contains(r.body, "America/Boise") {
		t.Fatal("missing reserved time", r.status)
	}
	for _, s := range []string{"Secret chapel", "Other group", "Private lunch", id} {
		if strings.Contains(r.body, s) {
			t.Fatal("leaked", s)
		}
	}
	a := admin.get(path).body
	if !strings.Contains(a, "Private lunch") || !strings.Contains(a, "Secret chapel") {
		t.Fatal("admin missing details")
	}
	for _, filter := range []string{"&capacity=15", "&feature=Kitchen", "&from=12:30&to=13:00", "&from=12:30:00&to=13:00:00"} {
		page := lee.get(path + filter).body
		if strings.Contains(page, "Main Hall") || !strings.Contains(page, "Cafe") {
			t.Fatal("room filter", filter)
		}
	}
}
func TestSmallerRoomForOneDate(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	g := s.start(admin, "Study", "public")
	hall := s.addRoom(admin, "Hall")
	form := eventForm("Study", "2026-12-01", "19:00", "weekly")
	form.Set("seats", "4")
	path := "/events/" + s.schedule(admin, g, form)
	day := "/dates/" + firstDate(admin.get(path).body)
	data := url.Values{"time": {"19:00"}, "hours": {"1"}, "minutes": {"30"}, "location": {"room-" + hall}}
	if r := admin.submitDate(day+"/edit", data); r.status != 422 || !strings.Contains(r.body, "limit for this date") {
		t.Fatal("did not ask about lower limit", r.status)
	}
	data.Set("date_limit", "2")
	if r := admin.submitDate(day+"/edit", data); r.status != 303 || !strings.Contains(admin.get(day).body, "of 2 seats") || s.Count(t, "SELECT count(*) FROM events WHERE seats=4") != 1 {
		t.Fatal("limit changed the series", r.status)
	}
	form.Set("seats", "1")
	form.Set("version", "1")
	if r := admin.post(path+"/edit", path+"/edit", form); r.status != 303 || s.Count(t, "SELECT count(*) FROM dates WHERE seat_limit>1") != 0 {
		t.Fatal("date bypasses new series limit", r.status)
	}
}

func TestRoomSuggestionsByFeatures(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	g := s.start(admin, "Youth", "public")
	s.addRoom(admin, "Small")
	a := s.addRoom(admin, "Chapel", "approval")
	b := s.addRoom(admin, "Hall")
	if _, err := s.Writer.Exec("UPDATE rooms SET features='Kitchen; AV',capacity=CASE WHEN uid=? THEN 24 ELSE 40 END WHERE uid IN (?,?)", a, a, b); err != nil {
		t.Fatal(err)
	}
	path := "/groups/" + g + "/events/new"
	f := eventForm("Lunch", "2026-12-01", "12:00", "once")
	f.Set("seats", "20")
	f["feature"] = []string{"Kitchen", "AV"}
	f.Set("find_rooms", "yes")
	r := admin.post(path, path, f)
	if r.status != 200 || !strings.Contains(r.body, "Available at this time — Hall, Chapel") || !strings.Contains(r.body, "Missing Kitchen, AV") || s.Count(t, "SELECT count(*) FROM events") != 0 {
		t.Fatal("suggestions", r.status)
	}
}

func TestRoomSuggestionsUseNextDate(t *testing.T) {
	s := newSite(t)
	a := s.finishSetup()
	g := s.start(a, "Study", "public")
	h := s.addRoom(a, "Full hall")
	s.addRoom(a, "Free chapel")
	f := eventForm("Lunch", "2026-12-01", "12:00", "once")
	f.Set("location", "room-"+h)
	s.schedule(a, g, f)
	p := "/groups/" + g + "/events/new"
	v := eventForm("Study", "2026-11-17", "12:00", "weekly")
	v.Set("find_rooms", "yes")
	if r := a.post(p, p, v); !strings.Contains(r.body, "Next date only. Available at this time — Free chapel.") {
		t.Fatal("suggested a historical room", r.status)
	}
}
