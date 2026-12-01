package policy

import (
	"testing"
	"time"
)

func TestCanTakeAttendance(t *testing.T) {
	ends := now.Add(-2 * time.Hour) // a date that started three hours ago and ended two ago
	on, before, off := DateState{Started: true}, DateState{}, DateState{Started: true, Cancellation: DateCancelledByPerson}
	ev, wide := event(InviteOnly), Event{Status: EventActive, Visibility: Church, ChurchWide: true}
	host := wide
	host.Host = true
	week := ends.Add(AttendanceFor)
	cases := []struct {
		name string
		p    *Person
		e    Event
		g    Group
		r    Rel
		d    DateState
		at   time.Time
		want bool
	}{
		{"leader once it starts", adult, ev, active(InviteOnly), leader, on, now, true},
		{"leader before it starts", adult, ev, active(InviteOnly), leader, before, now, false},
		{"leader just inside the week after it ends", adult, ev, active(InviteOnly), leader, on, week.Add(-time.Second), true},
		{"leader once the week is up", adult, ev, active(InviteOnly), leader, on, week, false},
		{"admin long after", admin, ev, active(InviteOnly), none, on, ends.AddDate(1, 0, 0), true},
		{"admin before it starts", admin, ev, active(InviteOnly), none, before, now, false},
		{"leader on a cancelled date", adult, ev, active(InviteOnly), leader, off, now, false},
		{"admin on a cancelled date", admin, ev, active(InviteOnly), none, off, now, false},
		{"member", adult, ev, active(InviteOnly), member, on, now, false},
		{"guest or signed out", guest, ev, active(Public), none, on, now, false},
		{"leader of another group", adult, ev, active(InviteOnly), none, on, now, false},
		{"removed leader", adult, ev, active(InviteOnly), RemovedFromGroup, on, now, false},
		{"leader of an archived group", adult, ev, archived, leader, on, now, false},
		{"admin on an archived group's date", admin, ev, archived, none, on, now, true},
		{"a disabled admin", &Person{ID: 9, Admin: true, Inactive: true}, ev, active(InviteOnly), none, on, now, false},
		{"admin on a deleted event", admin, Event{Status: EventDeleted, Visibility: Public}, active(Public), none, on, now, false},
		{"admin on a deleted group's date", admin, ev, deleted, none, on, now, false},
		{"host of a church-wide event", adult, host, Group{}, none, on, now, true},
		{"host once the week is up", adult, host, Group{}, none, on, week, false},
		{"not a host of it", adult, wide, Group{}, none, on, now, false},
	}
	for _, c := range cases {
		if got := CanTakeAttendance(c.p, c.e, c.g, c.r, c.d, ends, c.at); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestCanSeeAttendance(t *testing.T) {
	ev, on := event(Public), DateState{Started: true}
	cases := []struct {
		name string
		p    *Person
		g    Group
		r    Rel
		d    DateState
		want bool
	}{
		{"leader", adult, active(Public), leader, on, true},
		{"leader before it starts", adult, active(Public), leader, DateState{}, false},
		{"leader on a cancelled date", adult, active(Public), leader, DateState{Started: true, Cancellation: DateCancelledByPerson}, false},
		{"admin", admin, active(Public), none, on, true},
		{"admin on an archived group's event", admin, archived, none, on, true},
		{"member", adult, active(Public), member, on, false},
		{"outsider", adult, active(Public), none, on, false},
		{"guest", guest, active(Public), none, on, false},
	}
	for _, c := range cases {
		if got := CanSeeAttendance(c.p, ev, c.g, c.r, c.d); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestCanMarkPresent(t *testing.T) {
	cases := []struct {
		active bool
		answer string
		want   bool
	}{
		{true, AnswerNone, true},
		{false, AnswerGoing, true}, // a guest who said Going
		{false, AnswerMaybe, true},
		{false, AnswerWaiting, true}, // a guest on the waitlist
		{false, AnswerCant, false},
		{false, AnswerNone, false}, // turned off, or waiting for approval
	}
	for _, c := range cases {
		if got := CanMarkPresent(c.active, c.answer); got != c.want {
			t.Errorf("active %v, answer %q: got %v, want %v", c.active, c.answer, got, c.want)
		}
	}
}
