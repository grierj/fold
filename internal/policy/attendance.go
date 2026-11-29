package policy

import "time"

// Attendance (R75, DEC-63): who came to a date, and how many visitors
// without an account.

// AttendanceFor is how long after a date ends the people running its event
// may still take attendance. Admins may correct it at any time.
const AttendanceFor = 7 * 24 * time.Hour

// MaxVisitors is the most visitors one date counts.
const MaxVisitors = 500

// CanTakeAttendance: the people running an event take attendance on one of
// its dates that is on, from its start until AttendanceFor after it ends;
// admins at any time after it starts. Nobody takes it on a cancelled date.
// It opens the attendance page, and every change on it, which is where
// names show.
func CanTakeAttendance(p *Person, e Event, g Group, r Rel, d DateState, ends, now time.Time) bool {
	if !d.Started || d.Cancelled {
		return false
	}
	if IsAdmin(p) {
		return CanSeeEvent(p, e, g, r)
	}
	return CanManageEvent(p, e, g, r) && now.Before(ends.Add(AttendanceFor))
}

// CanSeeAttendance: how many came shows on the page of a date that is on
// and has begun, to the people running its event and to admins, after the
// week too. Everyone else gets nothing about it at all (DEC-63, DEC-64).
func CanSeeAttendance(p *Person, e Event, g Group, r Rel, d DateState) bool {
	return d.Started && !d.Cancelled && (CanManageEvent(p, e, g, r) || (IsAdmin(p) && CanSeeEvent(p, e, g, r)))
}

// CanMarkPresent: anyone who said Going or Maybe to the date, guests
// included, or any active member found by name, may be marked present.
// Anyone marked may be unmarked.
func CanMarkPresent(active bool, answer string) bool {
	return active || answer == AnswerGoing || answer == AnswerMaybe
}
