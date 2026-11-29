package app_test

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// DEC-58: the browser's zone is kept the first time, never over a choice;
// the profile changes it and says Saved; the audit row keeps no zone.
func TestPersonTimeZone(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	if r := mia.get("/profile"); !strings.Contains(r.body, "zone.js") || !strings.Contains(r.body, `<option value="America/Boise" selected>`) {
		t.Fatal("a person with no zone isn't asked, or the church's isn't shown")
	}
	if r := mia.post("/profile", "/profile/zone", url.Values{"zone": {"America/Chicago"}, "first": {"1"}}); r.status != http.StatusNoContent {
		t.Fatalf("first zone: %d", r.status)
	}
	mia.post("/profile", "/profile/zone", url.Values{"zone": {"Europe/London"}, "first": {"1"}})
	var zone string
	s.Writer.QueryRow(`SELECT zone FROM people WHERE email = 'mia@example.org'`).Scan(&zone)
	if zone != "America/Chicago" {
		t.Fatalf("zone %q; a second guess overrode the first", zone)
	}
	r := mia.get("/profile")
	if strings.Contains(r.body, "zone.js") || !strings.Contains(r.body, `<option value="America/Chicago" selected>`) {
		t.Fatal("the profile doesn't show the zone, or still asks the browser")
	}
	page := mia.get("/profile")
	tok := csrfPattern.FindStringSubmatch(page.body)[1]
	r = mia.postRaw("/profile/zone", url.Values{"zone": {"America/Denver"}, "csrf": {tok}}, http.Header{"Hx-Request": {"true"}})
	if r.status != http.StatusOK || !strings.Contains(r.body, "Saved.") || strings.Contains(r.body, "<html") {
		t.Fatalf("changing it: %d", r.status)
	}
	if r := mia.post("/profile", "/profile/zone", url.Values{"zone": {"Local"}}); r.status != http.StatusUnprocessableEntity || !strings.Contains(r.body, "Choose a time zone from the list.") {
		t.Fatalf("a bogus zone: %d", r.status)
	}
	var details string
	s.Writer.QueryRow(`SELECT details FROM audit_log WHERE action = 'profile.zone' ORDER BY seq DESC LIMIT 1`).Scan(&details)
	if strings.Contains(details, "America") || s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'profile.zone'`) != 2 {
		t.Fatalf("audit: %s", details)
	}
	// An alias a browser may send loads, and the select still shows it.
	s.Writer.Exec(`UPDATE people SET zone = 'US/Mountain' WHERE email = 'mia@example.org'`)
	if r := mia.get("/profile"); !strings.Contains(r.body, `<option value="US/Mountain" selected>`) {
		t.Fatal("an alias zone isn't shown")
	}
}

// A person's own profile changes are limited, so one account cannot keep
// the one writer busy; the browser's guess never writes over a zone.
func TestProfileChangesAreLimited(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	mia.post("/profile", "/profile/zone", url.Values{"zone": {"America/Chicago"}})
	var before int
	s.Writer.QueryRow(`SELECT count(*) FROM audit_log`).Scan(&before)
	if r := mia.post("/profile", "/profile/zone", url.Values{"zone": {"Europe/London"}, "first": {"1"}}); r.status != http.StatusNoContent {
		t.Fatalf("guess over a zone: %d", r.status)
	}
	var after int
	s.Writer.QueryRow(`SELECT count(*) FROM audit_log`).Scan(&after)
	if after != before {
		t.Fatal("a guess over a chosen zone still ran a write")
	}
	var last resp
	for range 30 {
		last = mia.post("/profile", "/profile/zone", url.Values{"zone": {"America/Denver"}})
	}
	if last.status != http.StatusUnprocessableEntity || !strings.Contains(last.body, "could not be saved") {
		t.Fatalf("change past the limit: %d", last.status)
	}
	if r := mia.post("/profile", "/profile/name", url.Values{"name": {"Mia M"}, "version": {"1"}}); !strings.Contains(r.body, "could not be saved") {
		t.Fatal("the name isn't limited with the rest of the profile")
	}
}

// Setup and the church's settings choose the church's zone with the same
// control as a profile: one select over the full list, which on a fresh
// setup starts on an empty choice rather than a zone nobody picked.
func TestOneTimeZoneControl(t *testing.T) {
	s := newSite(t)
	b := s.browser()
	b.unlock()
	r := b.get("/setup")
	if !strings.Contains(r.body, `<select class="input" id="zone" name="zone"`) || !strings.Contains(r.body, `<option value="" selected>Choose a time zone</option>`) || strings.Contains(r.body, "<datalist") {
		t.Fatal("setup's zone isn't the select, starting on no zone")
	}
	// A zone left unchosen takes focus, after the church's name in order.
	focused := regexp.MustCompile(`id="([\w-]+)" name="\w+"[^>]* autofocus`)
	form := setupForm("pat@cloverdale.example")
	form.Set("zone", "")
	r = b.post("/setup", "/setup", form)
	if r.status != http.StatusUnprocessableEntity || !strings.Contains(r.body, "Choose your church&#39;s time zone.") {
		t.Fatalf("no zone chosen: %d", r.status)
	}
	if got := focused.FindAllStringSubmatch(r.body, -1); len(got) != 1 || got[0][1] != "zone" {
		t.Fatalf("focus goes to %v", got)
	}
	form.Set("church_name", "")
	if got := focused.FindAllStringSubmatch(b.post("/setup", "/setup", form).body, -1); len(got) != 1 || got[0][1] != "church_name" {
		t.Fatalf("with the name missing too, focus goes to %v", got)
	}
	b.post("/setup", "/setup", setupForm("pat@cloverdale.example"))
	if r := b.get("/setup?edit=1"); !strings.Contains(r.body, `<option value="America/Boise" selected>`) || strings.Contains(r.body, "Choose a time zone") {
		t.Fatal("Change the settings doesn't show the zone chosen")
	}
	s.work()
	b.post("/signin", "/l/"+s.linkIn("pat@cloverdale.example"), nil)
	b.setUpSecondFactor("pat@cloverdale.example")
	if r := b.get("/admin/settings"); !strings.Contains(r.body, `<select class="input" id="church-zone" name="zone"`) || !strings.Contains(r.body, `<option value="America/Boise" selected>`) {
		t.Fatal("the church's settings don't use the same select")
	}
	r = b.post("/admin/settings", "/admin/settings/church", url.Values{"church_name": {"Cloverdale"}, "zone": {"Local"}})
	if got := focused.FindAllStringSubmatch(r.body, -1); r.status != http.StatusUnprocessableEntity || len(got) != 1 || got[0][1] != "church-zone" {
		t.Fatalf("a bad zone in the church's settings: %d, focus %v", r.status, got)
	}
}
