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

// A leader edits a single date's time, place, and note; RSVPs stay, Going/Maybe
// are notified, ICS and Calendar reflect the override, other dates in the series
// stay untouched, series retimes preserve the customized date, and Reset
// restores the event's usual time and place.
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
	r := lee.submitDate(editURL, url.Values{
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

	if page := mia.get("/notices"); strings.Count(page.body, "The time and location of") != 1 {
		t.Fatal("expected one notice about both the new time and the new location")
	}

	// Overnight duration crossing into the next local day is refused.
	overnight := url.Values{
		"time":    {"23:00"},
		"hours":   {"2"},
		"minutes": {"0"},
		"place":   {"Julia Davis Park"},
		"note":    {""},
	}
	if ro := lee.submitDate(editURL, overnight); ro.status != http.StatusUnprocessableEntity || !strings.Contains(ro.body, "Keep the end time on the same day") {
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
	rr := lee.submitDate(editURL, url.Values{"reset": {"1"}})
	if rr.status != http.StatusSeeOther || rr.header.Get("Location") != "/dates/"+d1+"?done=reset" {
		t.Fatalf("reset date: %d %q", rr.status, rr.header.Get("Location"))
	}
	afterReset := mia.get("/dates/" + d1)
	if strings.Contains(afterReset.body, "Different this date") || strings.Contains(afterReset.body, "Julia Davis Park") || !strings.Contains(afterReset.body, "Fellowship Hall") || !strings.Contains(afterReset.body, "8:00") {
		t.Fatalf("date not reset cleanly: %s", between(afterReset.body, "<main", "</main>"))
	}

	// Cancelling and restoring a date that had a custom time clears custom_time = 0
	// so future series edits move it cleanly.
	lee.submitDate(editURL, url.Values{"time": {"17:30"}, "hours": {"1"}, "minutes": {"0"}, "place": {"Fellowship Hall"}, "note": {""}})
	lee.post("/dates/"+d1, "/dates/"+d1+"/cancel", nil)
	lee.post("/dates/"+d1, "/dates/"+d1+"/restore", nil)
	if n := s.Count(t, `SELECT count(*) FROM dates WHERE uid = ? AND custom_time = 0`, d1); n != 1 {
		t.Fatalf("restoring cancelled date left custom_time != 0")
	}
}

// Regression test: when a seat opens inside the 2-hour waitlist cutoff and a
// manager retimes either a single date or the series outside the cutoff, waiting
// people are promoted instead of staying stranded on the waitlist.
func TestRetimeOutsideCutoffSettlesWaitlist(t *testing.T) {
	for _, viaSeries := range []bool{false, true} {
		name := "single-date"
		if viaSeries {
			name = "series"
		}
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			admin := s.finishSetup()
			lee := s.member("Lee Leader", "lee@example.org")
			m1 := s.member("One Member", "one@example.org")
			m2 := s.member("Two Wait", "two@example.org")
			g := s.start(lee, "Study", "public")
			admin.post("/admin/groups", "/admin/groups/"+g+"/approve", nil)

			f := eventForm("Evening Study", "2026-12-01", "18:00", "once")
			f.Set("seats", "1")
			ev := s.schedule(lee, g, f)
			d1 := firstDate(lee.get("/events/" + ev).body)

			answer(m1, d1, "going", "date")
			answer(m2, d1, "going", "date")
			if got := answerOf(s, "two@example.org"); got != "waiting" {
				t.Fatalf("m2 = %q, want waiting", got)
			}

			var startsAt int64
			if err := s.Writer.QueryRow(`SELECT starts_at FROM dates WHERE uid = ?`, d1).Scan(&startsAt); err != nil {
				t.Fatal(err)
			}
			// Move clock inside 2-hour cutoff and free m1's seat; m2 stays waiting.
			s.Clock.Set(time.Unix(startsAt, 0).UTC().Add(-1 * time.Hour))
			answer(m1, d1, "cant", "date")
			if got := answerOf(s, "two@example.org"); got != "waiting" {
				t.Fatalf("m2 promoted inside cutoff: %q", got)
			}

			// Move start from 18:00 to 21:00 (4 hours away, outside cutoff) -> m2 must promote!
			if viaSeries {
				ef := editForm(eventForm("Evening Study", "2026-12-01", "21:00", "once"), "1")
				ef.Set("seats", "1")
				if r := lee.post("/events/"+ev+"/edit", "/events/"+ev+"/edit", ef); r.status != http.StatusSeeOther {
					t.Fatalf("series retime: %d %s", r.status, r.body)
				}
			} else {
				editURL := "/dates/" + d1 + "/edit"
				if r := lee.submitDate(editURL, url.Values{
					"time": {"21:00"}, "hours": {"1"}, "minutes": {"0"}, "place": {""}, "note": {""},
				}); r.status != http.StatusSeeOther {
					t.Fatalf("single-date retime: %d %s", r.status, r.body)
				}
			}
			if got := answerOf(s, "two@example.org"); got != "going" {
				t.Fatalf("m2 after %s retime outside cutoff = %q, want going", name, got)
			}
		})
	}
}

// Regression test: place/note-only single-date edits preserve DST-shifted moved
// flags and succeed on existing overnight events without re-rejecting unchanged times.
func TestEditDatePreservesDSTFlagAndOvernightSchedule(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	lee := s.member("Lee Leader", "lee@example.org")
	g := s.start(lee, "Prayer", "public")
	admin.post("/admin/groups", "/admin/groups/"+g+"/approve", nil)

	// 1. Existing overnight event (23:00 for 2 hours) allows place-only edit.
	ov := eventForm("New Year Watch", "2026-12-31", "23:00", "once")
	ov.Set("hours", "2")
	ov.Set("minutes", "0")
	ov.Set("place", "Sanctuary")
	evOv := s.schedule(lee, g, ov)
	dOv := firstDate(lee.get("/events/" + evOv).body)
	editOv := "/dates/" + dOv + "/edit"
	if r := lee.submitDate(editOv, url.Values{
		"time": {"23:00"}, "hours": {"2"}, "minutes": {"0"}, "place": {"Chapel"}, "note": {"Bring coffee"},
	}); r.status != http.StatusSeeOther {
		t.Fatalf("place-only edit on overnight date failed: %d %s", r.status, r.body)
	}

	// 2. DST spring-forward date (America/Boise 2027-03-14 02:30 -> shifted to 03:30, moved=1)
	// keeps moved=1 when only place/note is edited.
	dst := eventForm("Early Prayer", "2027-03-14", "02:30", "once")
	dst.Set("place", "Room 1")
	dst.Set("timing", "2027-03-14|02:30|once||")
	evDST := s.schedule(lee, g, dst)
	dDST := firstDate(lee.get("/events/" + evDST).body)
	if n := s.Count(t, `SELECT count(*) FROM dates WHERE uid = ? AND moved = 1`, dDST); n != 1 {
		t.Fatalf("expected DST date to start with moved=1")
	}
	editDST := "/dates/" + dDST + "/edit"
	if r := lee.submitDate(editDST, url.Values{
		"time": {"03:30"}, "hours": {"1"}, "minutes": {"30"}, "place": {"Room 2"}, "note": {""},
	}); r.status != http.StatusSeeOther {
		t.Fatalf("place-only edit on DST-shifted date failed: %d %s", r.status, r.body)
	}
	if n := s.Count(t, `SELECT count(*) FROM dates WHERE uid = ? AND moved = 1`, dDST); n != 1 {
		t.Fatalf("place-only edit wiped DST moved=1 flag")
	}
}

func TestStaleDateEditAndReset(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	lee := s.member("Lee Leader", "lee@example.org")
	g := s.start(lee, "Study", "public")
	admin.post("/admin/groups", "/admin/groups/"+g+"/approve", nil)
	form := eventForm("Study", "2026-12-01", "19:00", "once")
	form.Set("place", "Room A")
	ev := s.schedule(lee, g, form)
	date := "/dates/" + firstDate(lee.get("/events/"+ev).body)
	edit := date + "/edit"
	draft := url.Values{"time": {"19:00"}, "hours": {"1"}, "minutes": {"30"}, "place": {"Room A"}, "note": {"Bring a book"}}
	if r := admin.post(edit, edit, draft); r.status != http.StatusConflict {
		t.Fatalf("missing sequence on an untouched date: %d", r.status)
	}
	draft.Set("seq", dateSequence(t, admin.get(edit).body))
	if r := lee.submitDate(edit, url.Values{"time": {"19:00"}, "hours": {"1"}, "minutes": {"30"}, "place": {"Room B"}}); r.status != http.StatusSeeOther {
		t.Fatalf("first edit: %d", r.status)
	}
	r := admin.post(edit, edit, draft)
	if r.status != http.StatusConflict || !strings.Contains(r.body, "Bring a book") || !strings.Contains(r.body, `value="Room B"`) {
		t.Fatalf("expected the draft beside the latest details: %d", r.status)
	}
	if page := lee.get(date); !strings.Contains(page.body, "Room B") || strings.Contains(page.body, "Bring a book") {
		t.Fatal("stale edit overwrote saved details")
	}
	draft.Set("seq", dateSequence(t, r.body))
	draft.Set("place", "Room B")
	if r := admin.post(edit, edit, draft); r.status != http.StatusSeeOther {
		t.Fatalf("saving reconciled draft: %d", r.status)
	}
	reset := url.Values{"reset": {"1"}, "seq": {draft.Get("seq")}}
	if r := lee.post(edit, edit, reset); r.status != http.StatusConflict || !strings.Contains(r.body, "Bring a book") {
		t.Fatalf("stale reset: %d", r.status)
	}
	if page := lee.get(date); !strings.Contains(page.body, "Room B") || !strings.Contains(page.body, "Bring a book") {
		t.Fatal("reset erased the newer details")
	}
}

func (b *browser) submitDate(path string, form url.Values) resp {
	b.s.t.Helper()
	page := b.get(path)
	form.Set("seq", dateSequence(b.s.t, page.body))
	token := csrfPattern.FindStringSubmatch(page.body)
	if token == nil {
		b.s.t.Fatalf("no CSRF token on %s", path)
	}
	form.Set("csrf", token[1])
	return b.postRaw(path, form, nil)
}

func dateSequence(t *testing.T, body string) string {
	t.Helper()
	m := regexp.MustCompile(`name="seq" value="([0-9]+)"`).FindStringSubmatch(body)
	if m == nil {
		t.Fatal("missing date sequence")
	}
	return m[1]
}
