package policy

import "time"

// Attendance (R75, DEC-63): who came to a date, and how many visitors
// without an account.

// AttendanceFor is how long after a date ends the people running its event
// may still take attendance. Admins may correct it at any time.
const AttendanceFor = 7 * 24 * time.Hour

// MaxVisitors is the most visitors one date counts.
const MaxVisitors = 500

// RunsAttendance: the people running an event, and admins who may see it,
// take attendance on its dates, see how many came, and find its recent
// dates on its page.
func RunsAttendance(p *Person, e Event, g Group, r Rel) bool {
	return CanManageEvent(p, e, g, r) || (IsAdmin(p) && CanSeeEvent(p, e, g, r))
}

// CanTakeAttendance: those RunsAttendance allows take attendance on a date
// that is on, once it starts: the people running the event until
// AttendanceFor after it ends, admins at any time. It opens the attendance
// page, and every change on it, which is where names show.
func CanTakeAttendance(p *Person, e Event, g Group, r Rel, d DateState, ends, now time.Time) bool {
	return CanSeeAttendance(p, e, g, r, d) && (IsAdmin(p) || now.Before(ends.Add(AttendanceFor)))
}

// CanSeeAttendance: how many came shows on the page of a date that is on
// and has begun, to those RunsAttendance allows, after the week too.
// Everyone else gets nothing about it at all (DEC-63, DEC-64).
func CanSeeAttendance(p *Person, e Event, g Group, r Rel, d DateState) bool {
	return d.Started && d.Cancellation == DateScheduled && RunsAttendance(p, e, g, r)
}

// CanMarkPresent: anyone who said Going or Maybe to the date or waits on
// its list, guests included, or any active member found by name, may be
// marked present. Anyone marked may be unmarked.
func CanMarkPresent(active bool, answer string) bool {
	return active || answer == AnswerGoing || answer == AnswerMaybe || answer == AnswerWaiting
}
