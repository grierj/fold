package events

import (
	"testing"
	"time"
)

// DEC-133, R34: "2 hours" is two hours of real time before the start; a
// day choice is the date's own wall clock that many days earlier in the
// event's zone, so it is 23 or 25 hours before when the clocks change
// between, and a time the clocks skip or repeat that day is read by R34.
// Boise's clocks went forward on Sun, Mar 8, 2026 and back on Sun, Nov 1.
func TestRemindAt(t *testing.T) {
	boise := zone(t, "America/Boise")
	at := func(wall string) time.Time {
		t.Helper()
		w, err := time.Parse(WallLayout, wall)
		if err != nil {
			t.Fatal(err)
		}
		got, _, _ := Resolve(w.Year(), w.Month(), w.Day(), w.Hour(), w.Minute(), boise)
		return got
	}
	for _, c := range []struct {
		name, choice, starts string
		due                  time.Time // zero when off
		lead                 time.Duration
	}{
		{"two hours", Remind2h, "2026-12-08T19:00", at("2026-12-08T17:00"), 2 * time.Hour},
		{"a day", Remind1d, "2026-12-08T19:00", at("2026-12-07T19:00"), 24 * time.Hour},
		{"two days", Remind2d, "2026-12-08T19:00", at("2026-12-06T19:00"), 48 * time.Hour},
		{"a week", Remind1w, "2026-12-08T19:00", at("2026-12-01T19:00"), 7 * 24 * time.Hour},
		{"off", RemindOff, "2026-12-08T19:00", time.Time{}, 0},
		{"an unknown choice", "3d", "2026-12-08T19:00", time.Time{}, 0},
		// The clocks change between the reminder and the date.
		{"a day, spring", Remind1d, "2026-03-08T19:00", at("2026-03-07T19:00"), 23 * time.Hour},
		{"a day, fall", Remind1d, "2026-11-01T19:00", at("2026-10-31T19:00"), 25 * time.Hour},
		{"a week, spring", Remind1w, "2026-03-10T19:00", at("2026-03-03T19:00"), 7*24*time.Hour - time.Hour},
		{"two hours across the change", Remind2h, "2026-03-08T03:30", time.Date(2026, 3, 8, 7, 30, 0, 0, time.UTC), 2 * time.Hour},
		// The reminder's own time is skipped, or happens twice.
		{"a day, its time skipped", Remind1d, "2026-03-09T02:30", time.Date(2026, 3, 8, 9, 30, 0, 0, time.UTC), 23 * time.Hour},
		{"a day, its time twice", Remind1d, "2026-11-02T01:30", time.Date(2026, 11, 1, 7, 30, 0, 0, time.UTC), 25 * time.Hour},
	} {
		starts := at(c.starts)
		got, on := RemindAt(c.choice, starts, c.starts, boise)
		if on != !c.due.IsZero() || !got.Equal(c.due) {
			t.Errorf("%s: due %v (%v), want %v", c.name, got.In(boise), on, c.due.In(boise))
		}
		if on && starts.Sub(got) != c.lead {
			t.Errorf("%s: %v before, want %v", c.name, starts.Sub(got), c.lead)
		}
		if on && starts.Sub(got) > RemindLead {
			t.Errorf("%s: past RemindLead", c.name)
		}
	}
}
