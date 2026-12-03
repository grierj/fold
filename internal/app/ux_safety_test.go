package app_test

import (
	"net/url"
	"strings"
	"testing"
)

func TestOpenGraphOnlyOnPublicPages(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	pubGroup := s.start(admin, "Welcome Crew", "public")
	churchGroup := s.start(admin, "Deacons", "church")
	inviteGroup := s.start(admin, "Prayer Circle", "invite_only")

	pubEv := s.schedule(admin, pubGroup, eventForm("Sunday Lunch", "2026-12-01", "12:00", "once"))
	pubDate := firstDate(admin.get("/events/" + pubEv).body)

	churchForm := eventForm("Members Meeting", "2026-12-02", "18:00", "once")
	churchForm.Set("visibility", "church")
	churchEv := s.schedule(admin, churchGroup, churchForm)
	churchDate := firstDate(admin.get("/events/" + churchEv).body)

	invForm := eventForm("Private Study", "2026-12-03", "19:00", "once")
	invForm.Set("visibility", "invite_only")
	inviteEv := s.schedule(admin, inviteGroup, invForm)
	inviteDate := firstDate(admin.get("/events/" + inviteEv).body)

	for _, path := range []string{"/groups/" + pubGroup, "/events/" + pubEv, "/dates/" + pubDate} {
		r := s.browser().get(path)
		if r.status != 200 {
			t.Fatalf("%s: status %d", path, r.status)
		}
		if !strings.Contains(r.body, `property="og:title"`) || !strings.Contains(r.body, `property="og:url"`) {
			t.Errorf("%s missing Open Graph tags", path)
		}
	}
	for _, path := range []string{
		"/groups/" + churchGroup, "/groups/" + inviteGroup,
		"/events/" + churchEv, "/events/" + inviteEv,
		"/dates/" + churchDate, "/dates/" + inviteDate,
	} {
		r := admin.get(path)
		if r.status != 200 {
			t.Fatalf("%s: status %d", path, r.status)
		}
		if strings.Contains(r.body, `property="og:`) {
			t.Errorf("non-public %s leaked Open Graph tags", path)
		}
	}
}

func TestAttendanceVisitorDeltaAndClamping(t *testing.T) {
	s, _, lee, d := attendanceSite(t)
	path := "/dates/" + d + "/attendance"
	post := path + "/visitors"

	// Rapid +1 deltas accumulate cleanly instead of overwriting each other.
	for range 3 {
		r := lee.post(path, post, url.Values{"delta": {"1"}})
		if r.status != 303 {
			t.Fatalf("delta +1: status %d", r.status)
		}
	}
	var count int
	s.Writer.QueryRow(`SELECT visitors FROM dates WHERE uid = ?`, d).Scan(&count)
	if count != 3 {
		t.Fatalf("visitors = %d, want 3", count)
	}
	// Delta -1 decrements; extra -1 below zero clamps cleanly at 0.
	for range 5 {
		lee.post(path, post, url.Values{"delta": {"-1"}})
	}
	s.Writer.QueryRow(`SELECT visitors FROM dates WHERE uid = ?`, d).Scan(&count)
	if count != 0 {
		t.Fatalf("visitors after clamping = %d, want 0", count)
	}
}

func TestProgressiveScriptsIncluded(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	g := s.start(admin, "Choir", "public")
	r := admin.get("/groups/" + g + "/events/new")
	for _, want := range []string{"dialog.js", "dirty.js", "event_form.js", "data-dirty"} {
		if !strings.Contains(r.body, want) {
			t.Errorf("event form missing %q", want)
		}
	}
}
