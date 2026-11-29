package app_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func churchForm(name, zone, office string) url.Values {
	return url.Values{"church_name": {name}, "zone": {zone}, "office": {office}}
}

func (s *site) setting(key string) string {
	var v string
	s.Writer.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	return v
}

// R77, R79, docs/HAZARDS.md section 6: admins edit the church's name, its
// zone and the office's address. The name is one line, since it reaches
// email headers; the office is one plain address or none. Audited without
// values.
func TestChurchSettings(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	if r := mia.post("/profile", "/admin/settings/church", churchForm("Taken Over", "America/Boise", "")); r.status != http.StatusNotFound {
		t.Fatalf("a member saved the church: %d", r.status)
	}
	page := admin.get("/admin/settings")
	if !strings.Contains(page.body, `value="Cloverdale Church of God"`) || !strings.Contains(page.body, `<option value="America/Boise" selected>`) ||
		!strings.Contains(page.body, "Office email") || !strings.Contains(page.body, "keep their own time zone") {
		t.Fatal("the church section is missing")
	}
	for _, bad := range []string{"Cloverdale\r\nBcc: x@example.org", "Clover\ndale", "Clover dale", "Clover\u0085dale", "Clover\x00dale", strings.Repeat("x", 101), " "} {
		if r := admin.post("/admin/settings", "/admin/settings/church", churchForm(bad, "America/Boise", "")); r.status != http.StatusUnprocessableEntity {
			t.Errorf("name %q: %d", bad, r.status)
		}
	}
	if r := admin.post("/admin/settings", "/admin/settings/church", churchForm("Cloverdale", "Mars/Olympus", "")); r.status != http.StatusUnprocessableEntity ||
		!strings.Contains(r.body, "Choose a time zone from the list.") {
		t.Errorf("a zone not in the list: %d", r.status)
	}
	for _, bad := range []string{"not an address", "office@example.org\r\nBcc: x@example.org", "Office <office@example.org>"} {
		if r := admin.post("/admin/settings", "/admin/settings/church", churchForm("Cloverdale", "America/Boise", bad)); r.status != http.StatusUnprocessableEntity ||
			!strings.Contains(r.body, "Enter an email address like office@example.org") {
			t.Errorf("office %q: %d", bad, r.status)
		}
	}
	if s.setting("church.name") != "Cloverdale Church of God" || s.setting("church.office_email") != "" {
		t.Fatal("a refused save changed something")
	}

	r := admin.post("/admin/settings", "/admin/settings/church", churchForm("  Cloverdale Church  ", "America/Chicago", " Office@Cloverdale.example "))
	if r.status != http.StatusSeeOther || r.header.Get("Location") != "/admin/settings?done=church-saved" {
		t.Fatalf("save: %d %s", r.status, between(r.body, "<main", "</main>"))
	}
	if s.setting("church.name") != "Cloverdale Church" || s.setting("church.zone") != "America/Chicago" || s.setting("church.office_email") != "office@cloverdale.example" {
		t.Fatal("not saved as typed")
	}
	if r := admin.get("/admin/settings?done=church-saved"); !strings.Contains(r.body, "Saved.") || !strings.Contains(r.body, `value="office@cloverdale.example"`) {
		t.Fatal("the page doesn't show what was saved")
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'settings.church' AND details = '{"changed":"church.name+church.zone+church.office_email"}'`); n != 1 {
		t.Fatalf("the audit row: %s", s.dump("audit_log"))
	}
	// Emptying the office clears it; the same values again write nothing.
	admin.post("/admin/settings", "/admin/settings/church", churchForm("Cloverdale Church", "America/Chicago", ""))
	admin.post("/admin/settings", "/admin/settings/church", churchForm("Cloverdale Church", "America/Chicago", ""))
	if s.setting("church.office_email") != "" || s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'settings.church'`) != 2 {
		t.Fatal("clearing the office")
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'settings.church' AND (details LIKE '%Cloverdale%' OR details LIKE '%Chicago%' OR details LIKE '%@%')`); n != 0 {
		t.Fatal("a value is in the audit log")
	}
	// Email leads with the new name.
	s.signInAs("mia@example.org")
	if m, _ := s.outbox.LatestTo("mia@example.org"); m.Subject != "Your sign-in link for Cloverdale Church" {
		t.Fatalf("the email: %q", m.Subject)
	}
}

// R37: changing the church's zone moves no existing event; a new one starts
// in the new zone.
func TestChurchZoneMovesNoEvent(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	group := s.start(admin, "Study", "church")
	uid := s.schedule(admin, group, eventForm("Bible Study", "2026-12-01", "19:00", "weekly"))
	dates := func(uid string) string {
		var zone, starts string
		s.Writer.QueryRow(`SELECT e.zone, group_concat(d.starts_at) FROM events e JOIN dates d ON d.event_id = e.id WHERE e.uid = ?`, uid).Scan(&zone, &starts)
		return zone + " " + starts
	}
	before := dates(uid)
	if !strings.HasPrefix(before, "America/Boise ") {
		t.Fatalf("the event: %s", before)
	}
	if r := admin.post("/admin/settings", "/admin/settings/church", churchForm("Cloverdale Church of God", "America/New_York", "")); r.status != http.StatusSeeOther {
		t.Fatalf("save: %d", r.status)
	}
	if after := dates(uid); after != before {
		t.Fatal("an existing event moved")
	}
	later := s.schedule(admin, group, eventForm("Supper", "2026-12-02", "18:00", "once"))
	if !strings.HasPrefix(dates(later), "America/New_York ") {
		t.Fatal("a new event doesn't start in the new zone")
	}
}
