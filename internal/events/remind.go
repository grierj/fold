package events

import (
	"slices"
	"time"
)

// Reminder choices (DEC-133): how long before each date its reminder goes.
const (
	RemindOff = "off"
	Remind2h  = "2h"
	Remind1d  = "1d" // the default
	Remind2d  = "2d"
	Remind1w  = "1w"
)

// Reminds are the choices, in the form's order.
var Reminds = []string{RemindOff, Remind2h, Remind1d, Remind2d, Remind1w}

func ValidRemind(s string) bool { return slices.Contains(Reminds, s) }

// RemindLead is the longest any reminder goes before its date: a week of
// wall clock, and the hour or so a daylight-saving change adds between.
const RemindLead = 7*24*time.Hour + 3*time.Hour

// RemindAt is when a date's reminder is due, or false when the choice is
// off. "2h" is two hours before the start instant; a day choice is the
// date's own wall clock that many days earlier in the event's zone, found
// by R34's rules, so a 7:00 pm meeting is reminded at 7:00 pm the day
// before even when the clocks change between.
func RemindAt(choice string, startsAt time.Time, startsLocal string, loc *time.Location) (time.Time, bool) {
	if choice == Remind2h {
		return startsAt.Add(-2 * time.Hour), true
	}
	days := map[string]int{Remind1d: 1, Remind2d: 2, Remind1w: 7}[choice]
	wall, err := time.Parse(WallLayout, startsLocal)
	if days == 0 || err != nil {
		return time.Time{}, false
	}
	day := civil(wall.Date()).AddDate(0, 0, -days)
	at, _, _ := Resolve(day.Year(), day.Month(), day.Day(), wall.Hour(), wall.Minute(), loc)
	return at, true
}
