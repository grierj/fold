package app_test

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"fold/internal/remind"
)

var dateHrefRe = regexp.MustCompile(`/dates/([a-z0-9]+)`)

func dateUIDs(body string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range dateHrefRe.FindAllStringSubmatch(body, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	return out
}

// R112: a leader edits a single date's time, place, and note; RSVPs stay,
// Going/Maybe are notified, ICS and Calendar reflect the override, other dates
// in the series stay untouched, series retimes preserve the customized date,
// and Reset restores the event's usual time and place.
func TestSingleDateOverrides(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	lee := s.member("Lee Leader", "lee@example.org")
	mia := s.member("Mia Member", "mia@example.org")
	g := s.start(lee, "Tuesday Study", "public")
	admin.post("/admin/groups", "/admin/groups/"+g+"/approve", nil)
	mia.post("/groups/"+g, "/groups/"+g+"/join", nil)

	form := eventForm("Weekly Study", "2026-12-01", "19:00", "weekly")
	form.Set("place", "Fellowship Hall")
	ev := s.schedule(lee, g, form)
	dates := dateUIDs(lee.get("/events/" + ev).body)
	if len(dates) < 2 {
		t.Fatalf("expected at least 2 dates, got %d", len(dates))
	}
	d1, d2 := dates[0], dates[1]

	// Mia says Going to d1.
	mia.post("/dates/"+d1, "/dates/"+d1+"/answer", url.Values{"answer": {"going"}, "scope": {"date"}})

	// Non-manager cannot open or submit /dates/{uid}/edit.
	if r := mia.get("/dates/" + d1 + "/edit"); r.status != http.StatusNotFound {
		t.Fatalf("member opened edit date: %d", r.status)
	}

	// Leader overrides d1's time, place, and note (including HTML characters to verify escaping).
	editURL := "/dates/" + d1 + "/edit"
	if r := lee.get(editURL); r.status != http.StatusOK || !strings.Contains(r.body, "Fellowship Hall") {
		t.Fatalf("leader couldn't open edit date: %d", r.status)
	}
	r := lee.post(editURL, editURL, url.Values{
		"time":    {"18:30"},
		"hours":   {"2"},
		"minutes": {"0"},
		"place":   {"Julia Davis Park"},
		"note":    {"Bring lawn chairs & <script>alert(1)</script>"},
	})
	if r.status != http.StatusSeeOther || r.header.Get("Location") != "/dates/"+d1+"?done=edited" {
		t.Fatalf("edit date post: %d %q %s", r.status, r.header.Get("Location"), r.body)
	}

	// Date page shows the override, escaped note, new place, and Mia's RSVP is preserved!
	page := mia.get("/dates/" + d1)
	if strings.Contains(page.body, "<script>alert(1)</script>") {
		t.Fatal("date note was not escaped")
	}
	for _, want := range []string{"Different this date", "Julia Davis Park", "Bring lawn chairs", "6:30", "8:30", `value="going" aria-pressed="true"`} {
		if !strings.Contains(page.body, want) {
			t.Errorf("overridden date page missing %q", want)
		}
	}

	// Second date in the series is completely untouched.
	page2 := mia.get("/dates/" + d2)
	if strings.Contains(page2.body, "Julia Davis Park") || !strings.Contains(page2.body, "Fellowship Hall") {
		t.Fatal("override bled into second date of series")
	}

	// ICS download reflects overridden place and note.
	ics := mia.get("/dates/" + d1 + "/calendar.ics")
	if !strings.Contains(ics.body, "LOCATION:Julia Davis Park") || !strings.Contains(ics.body, "Bring lawn chairs") {
		t.Fatalf("ICS missing override:\n%s", ics.body)
	}

	// Mia got a date.changed notice at the bell.
	if n := s.Count(t, `SELECT count(*) FROM notices WHERE kind = 'date.changed'`); n != 1 {
		t.Fatalf("date.changed notices = %d, want 1", n)
	}
	if noticesPage := mia.get("/notices"); !strings.Contains(noticesPage.body, "has updated details") {
		t.Fatalf("Mia's notices page missing date.changed wording: %s", noticesPage.body)
	}

	// Overnight duration crossing into the next local day is refused (R112 same-day rule).
	overnight := url.Values{
		"time":    {"23:00"},
		"hours":   {"2"},
		"minutes": {"0"},
		"place":   {"Julia Davis Park"},
		"note":    {""},
	}
	if ro := lee.post(editURL, editURL, overnight); ro.status != http.StatusUnprocessableEntity || !strings.Contains(ro.body, "Keep the end time on the same day") {
		t.Fatalf("overnight edit should fail 422, got %d", ro.status)
	}

	// Reminder email for d1 uses the overridden place (Julia Davis Park), not the series place.
	var d1Starts int64
	if err := s.Writer.QueryRow(`SELECT starts_at FROM dates WHERE uid = ?`, d1).Scan(&d1Starts); err != nil {
		t.Fatal(err)
	}
	s.Clock.Set(time.Unix(d1Starts, 0).Add(-12 * time.Hour))
	if err := remind.Sweep(context.Background(), s.Exec); err != nil {
		t.Fatalf("remind sweep: %v", err)
	}
	s.work()
	remMail, ok := s.outbox.LatestTo("mia@example.org")
	if !ok || !strings.Contains(remMail.Text, "Julia Davis Park") || strings.Contains(remMail.Text, "Fellowship Hall") {
		t.Fatalf("reminder email did not use overridden place: ok=%v\n%s", ok, remMail.Text)
	}
	s.Clock.Set(time.Unix(d1Starts, 0).Add(-48 * time.Hour))

	// Editing the series's usual time moves d2 (non-custom) to 20:00 while
	// preserving d1's deliberate 18:30 custom time.
	seriesEdit := eventForm("Weekly Study", "2026-12-01", "20:00", "weekly")
	seriesEdit.Set("place", "Fellowship Hall")
	seriesEdit.Set("version", "1")
	if sr := lee.post("/events/"+ev+"/edit", "/events/"+ev+"/edit", seriesEdit); sr.status != http.StatusSeeOther {
		t.Fatalf("series edit: %d %s", sr.status, sr.body)
	}
	if !strings.Contains(mia.get("/dates/"+d1).body, "6:30") {
		t.Fatal("series edit wiped custom single-date time on d1")
	}
	if !strings.Contains(mia.get("/dates/"+d2).body, "8:00") {
		t.Fatal("series edit did not move non-custom d2 to 8:00 pm")
	}

	// Reset restores d1 to the series's current usual time (8:00 pm) and place, and clears the note.
	rr := lee.post(editURL, editURL, url.Values{"reset": {"1"}})
	if rr.status != http.StatusSeeOther || rr.header.Get("Location") != "/dates/"+d1+"?done=reset" {
		t.Fatalf("reset date: %d %q", rr.status, rr.header.Get("Location"))
	}
	afterReset := mia.get("/dates/" + d1)
	if strings.Contains(afterReset.body, "Different this date") || strings.Contains(afterReset.body, "Julia Davis Park") || !strings.Contains(afterReset.body, "Fellowship Hall") || !strings.Contains(afterReset.body, "8:00") {
		t.Fatalf("date not reset cleanly: %s", between(afterReset.body, "<main", "</main>"))
	}

	// Cancelling and restoring a date that had a custom time clears custom_time = 0
	// so future series edits move it cleanly.
	lee.post(editURL, editURL, url.Values{"time": {"17:30"}, "hours": {"1"}, "minutes": {"0"}, "place": {"Fellowship Hall"}, "note": {""}})
	lee.post("/dates/"+d1, "/dates/"+d1+"/cancel", nil)
	lee.post("/dates/"+d1, "/dates/"+d1+"/restore", nil)
	if n := s.Count(t, `SELECT count(*) FROM dates WHERE uid = ? AND custom_time = 0`, d1); n != 1 {
		t.Fatalf("restoring cancelled date left custom_time != 0")
	}
}
