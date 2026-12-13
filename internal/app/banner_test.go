package app

import (
	"testing"
	"time"
)

func TestBannerForIsStableAndInRange(t *testing.T) {
	for _, uid := range []string{"a", "group-1", "church-wide", "0123456789abcdef"} {
		b := bannerFor(uid)
		if b != bannerFor(uid) {
			t.Fatalf("banner for %q is not stable", uid)
		}
		if b.Hue < 0 || b.Hue > 5 || b.Pattern < 0 || b.Pattern > 2 {
			t.Fatalf("banner for %q out of range: %+v", uid, b)
		}
		if !b.Small || heroBanner(uid).Small {
			t.Fatalf("banner sizes for %q: %+v", uid, b)
		}
	}
	if bannerFor("") != (Banner{Hue: 0, Pattern: 1, Small: true}) {
		t.Fatal("empty UID should get the church banner")
	}
}

func TestMedalForNamesTonightAndTomorrow(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, loc)
	tonight := medalFor(time.Date(2026, 12, 8, 19, 0, 0, 0, loc), now)
	if tonight != (Medal{Weekday: "Tue", Num: "8", Month: "Dec", Note: "Tonight"}) {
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
}

func TestInitialsOf(t *testing.T) {
	for name, want := range map[string]string{"Sam Member": "SM", "Jo": "J", "": "?", "  Mia  Ann Lee ": "MA"} {
		if got := initialsOf(name); got != want {
			t.Errorf("initialsOf(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestInvitationCovers(t *testing.T) {
	tmpl, err := loadTemplates()
	if err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"Sunday service", "Memorial service", "Worship service"} {
		if eventCover(title) == "covers/volunteer.png" {
			t.Errorf("%q need not mean volunteering", title)
		}
	}
	for title, cover := range map[string]string{
		"Game night and chili supper": "games", "CHOIR rehearsal": "music",
		"Men’s Bible Study": "study", "Book club": "study", "Open house": "gathering",
		"Wednesday family supper": "meal", "Bring-a-dish POTLUCK!": "meal",
		"Volunteer breakfast": "volunteer", "Pantry distribution": "volunteer",
		"Donation drive": "volunteer", "Local trails": "outdoors", "Summer picnics": "outdoors",
		"Playdate at the park": "outdoors", "Trail hike": "outdoors", "Choir picnic": "music",
		"Couples night": "quilt", "Couples’ NIGHT!": "quilt", "Leaders meeting": "arches", "Bookkeeping": "arches",
	} {
		got := eventCover(title)
		if got != "covers/"+cover+".png" || tmpl.assets[got] == "" {
			t.Errorf("unexpected or missing artwork for %q: %s", title, got)
		}
	}
}
