package policy

import "time"

// Reminders. Before each date people bringing items, Going or Maybe get a reminder and the
// waitlist a "still waiting" note, once, under event updates; never at the bell.

type RemindDate struct {
	Off         bool // the event's reminder choice is off
	Cancelled   bool
	Started     bool
	EventActive bool // the event is not deleted
	GroupActive bool // its group is active; true for a church-wide event
}

// DateReminds: a date reminds while its event's choice is on, and it is on
// and has not begun, in an event not deleted, whose group is active. An
// archived or deleted group's dates send nothing, though its leaders still
// see them; nor does a date whose reminders were turned off after its list
// was taken.
func DateReminds(d RemindDate) bool {
	return !d.Off && !d.Cancelled && !d.Started && d.EventActive && d.GroupActive
}

// ReminderDue: a date not yet reminded has its reminders taken by the first
// sweep at or after their time, so a date made, brought back or turned on after
// that time but before it begins is taken at the next sweep.
func ReminderDue(d RemindDate, due, now time.Time) bool {
	return !now.Before(due) && DateReminds(d)
}

// RemindLatest is how close to its start a reminder may still go. A date
// taken later than that, made or turned on too late, sends none and counts
// as reminded.
const RemindLatest = 30 * time.Minute

// ReminderTooLate: the date begins less than RemindLatest from now.
func ReminderTooLate(starts, now time.Time) bool { return starts.Sub(now) < RemindLatest }

// What one person's reminder is.
const (
	ReminderNone    = ""
	ReminderSignup  = "signup"  // bringing something without an RSVP
	ReminderComing  = "coming"  // Going or Maybe: the reminder, with the video link
	ReminderWaiting = "waiting" // on the waitlist: the note, with their place and no video link
)

// ReminderFor checks current visibility and commitments at delivery.
func ReminderFor(answer string, sees, hasClaims bool, d RemindDate) string {
	if !sees || !DateReminds(d) {
		return ReminderNone
	}
	switch answer {
	case AnswerGoing, AnswerMaybe:
		return ReminderComing
	case AnswerWaiting:
		return ReminderWaiting
	}
	if hasClaims {
		return ReminderSignup
	}
	return ReminderNone
}
