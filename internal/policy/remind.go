package policy

import "time"

// Reminders (DEC-133, R58, R57, R41). Before each date the people Going and
// Maybe get a reminder and the waitlist a "still waiting" note, once, under
// event updates; never at the bell (DEC-44).

// RemindDate is a date as its reminder sees it.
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
// sweep at or after their time (R68), so a date made, brought back or turned
// on after that time but before it begins is taken at the next sweep.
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
