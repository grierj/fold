package app

import (
	"testing"
	"time"
)

func TestMedalForNamesTonightAndTomorrow(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, loc)
	tonight := medalFor(time.Date(2026, 12, 8, 19, 0, 0, 0, loc), now)
	if tonight != (Medal{Weekday: "Tue", Num: "8", Month: "Dec", Day: "Tue, Dec 8", Note: "Tonight"}) {
		t.Fatalf("tonight: %+v", tonight)
	}
	tomorrow := medalFor(time.Date(2026, 12, 9, 10, 0, 0, 0, loc), now)
	if tomorrow.Note != "Tomorrow" || tomorrow.Num != "9" {
		t.Fatalf("tomorrow: %+v", tomorrow)
	}
	later := medalFor(time.Date(2026, 12, 13, 10, 0, 0, 0, loc), now)
	if later.Note != "" {
		t.Fatalf("later should have no note: %+v", later)
	}
	newYear := medalFor(time.Date(2027, 1, 1, 10, 0, 0, 0, loc), now)
	if newYear.Year != "2027" || newYear.Day != "Fri, Jan 1, 2027" {
		t.Fatalf("missing year: %+v", newYear)
	}
	// It is already January in UTC, but the viewer is still on December 31.
	zone := time.FixedZone("MST", -7*60*60)
	start := time.Date(2027, 1, 1, 10, 0, 0, 0, zone)
	if m := medalFor(start, time.Date(2027, 1, 1, 2, 0, 0, 0, time.UTC)); m.Year != "2027" || m.Day != newYear.Day || m.Note != "Tomorrow" {
		t.Fatalf("tile and spoken date should share the viewer's clock: %+v", m)
	}
}

func TestInitialsOf(t *testing.T) {
	for name, want := range map[string]string{"Sam Member": "SM", "Jo": "J", "": "?", "  Mia  Ann Lee ": "MA"} {
		if got := initialsOf(name); got != want {
			t.Errorf("initialsOf(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestGroupAndEventCovers(t *testing.T) {
	tmpl, err := loadTemplates()
	if err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"Sunday service", "Memorial service", "Worship service"} {
		if coverFor(title) == "covers/volunteer.png" {
			t.Errorf("%q need not mean volunteering", title)
		}
	}
	for title, cover := range map[string]string{
		"Choir": "music", "Food Pantry Team": "volunteer", "Saturday Morning Hikers": "outdoors",
		"Game night and chili supper": "games", "CHOIR rehearsal": "music",
		"Men’s Bible Study": "study", "Book club": "study", "Open house": "gathering",
		"Wednesday family supper": "meal", "Bring-a-dish POTLUCK!": "meal",
		"Volunteer breakfast": "volunteer", "Pantry distribution": "volunteer",
		"Donation drive": "volunteer", "Local trails": "outdoors", "Summer picnics": "outdoors",
		"Playdate at the park": "outdoors", "Trail hike": "outdoors", "Choir picnic": "music",
		"Couples Small": "quilt", "Couples Small Group": "quilt",
		"Couples night": "quilt", "Couples’ NIGHT!": "quilt", "Leaders meeting": "arches", "Bookkeeping": "arches",
	} {
		got := coverFor(title)
		if got != "covers/"+cover+".png" || tmpl.assets[got] == "" {
			t.Errorf("unexpected or missing artwork for %q: %s", title, got)
		}
	}
}
