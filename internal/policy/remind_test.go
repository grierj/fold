package policy

import (
	"testing"
	"time"
)

func TestReminderDue(t *testing.T) {
	now := time.Date(2026, 12, 7, 19, 0, 0, 0, time.UTC)
	on := RemindDate{EventActive: true, GroupActive: true}
	for _, c := range []struct {
		name string
		d    RemindDate
		on   bool
		due  time.Time
		want bool
	}{
		{"at its time", on, true, now, true},
		{"after its time, before the date", on, true, now.Add(-30 * time.Hour), true},
		{"before its time", on, true, now.Add(time.Minute), false},
		{"its choice off", on, false, now, false},
		{"cancelled", RemindDate{Cancelled: true, EventActive: true, GroupActive: true}, true, now, false},
		{"begun", RemindDate{Started: true, EventActive: true, GroupActive: true}, true, now, false},
		{"its event deleted", RemindDate{GroupActive: true}, true, now, false},
		{"its group archived or deleted", RemindDate{EventActive: true}, true, now, false},
	} {
		if got := ReminderDue(c.d, c.on, c.due, now); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

// R58, R57, R41: Going and Maybe get the reminder, the waitlist the note,
// everyone else nothing, and nobody who may no longer see the date or once
// it no longer reminds.
func TestReminderFor(t *testing.T) {
	on := RemindDate{EventActive: true, GroupActive: true}
	for _, c := range []struct {
		answer string
		sees   bool
		d      RemindDate
		want   string
	}{
		{AnswerGoing, true, on, ReminderComing},
		{AnswerMaybe, true, on, ReminderComing},
		{AnswerWaiting, true, on, ReminderWaiting},
		{AnswerCant, true, on, ReminderNone},
		{AnswerCancelled, true, on, ReminderNone},
		{AnswerNone, true, on, ReminderNone},
		{AnswerGoing, false, on, ReminderNone},
		{AnswerWaiting, false, on, ReminderNone},
		{AnswerGoing, true, RemindDate{Started: true, EventActive: true, GroupActive: true}, ReminderNone},
		{AnswerGoing, true, RemindDate{Cancelled: true, EventActive: true, GroupActive: true}, ReminderNone},
		{AnswerGoing, true, RemindDate{EventActive: true}, ReminderNone},
	} {
		if got := ReminderFor(c.answer, c.sees, c.d); got != c.want {
			t.Errorf("%q sees=%v %+v: %q, want %q", c.answer, c.sees, c.d, got, c.want)
		}
	}
	// The video link goes with the reminder, never the note (R41, R49).
	if !CanSeeVideo(false, AnswerGoing) || !CanSeeVideo(false, AnswerMaybe) || CanSeeVideo(false, AnswerWaiting) {
		t.Error("the video link's rule")
	}
}
