package policy

import "time"

// Reminders (DEC-133, R58, R57, R41). Before each date the people Going and
// Maybe get a reminder and the waitlist a "still waiting" note, once, under
// event updates; never at the bell (DEC-44).

// RemindDate is a date as its reminder sees it.
type RemindDate struct {
	Cancelled   bool
	Started     bool
	EventActive bool // the event is not deleted
	GroupActive bool // its group is active; true for a church-wide event
}

// DateReminds: a date reminds while it is on and has not begun, in an event
// not deleted, whose group is active. An archived or deleted group's dates
// send nothing, though its leaders still see them.
func DateReminds(d RemindDate) bool {
	return !d.Cancelled && !d.Started && d.EventActive && d.GroupActive
}

// ReminderDue: a date not yet reminded has its reminders taken by the first
// sweep at or after their time, so a date made, brought back or turned on
// after that time but before it begins is reminded at the next sweep. on is
// false when the event's choice is off.
func ReminderDue(d RemindDate, on bool, due, now time.Time) bool {
	return on && !now.Before(due) && DateReminds(d)
}

// What one person's reminder is.
const (
	ReminderNone    = ""
	ReminderComing  = "coming"  // Going or Maybe: the reminder, with the video link (R41)
	ReminderWaiting = "waiting" // on the waitlist: the note, with their place and no video link
)

// ReminderFor is what a person gets, asked again when it is sent from their
// answer then: the reminder for Going and Maybe, the note for the
// waitlist, and nothing for anyone else, or for someone who may no longer
// see the date (a guest asked about as signed out), or once it no longer
// reminds.
func ReminderFor(answer string, sees bool, d RemindDate) string {
	if !sees || !DateReminds(d) {
		return ReminderNone
	}
	switch answer {
	case AnswerGoing, AnswerMaybe:
		return ReminderComing
	case AnswerWaiting:
		return ReminderWaiting
	}
	return ReminderNone
}
