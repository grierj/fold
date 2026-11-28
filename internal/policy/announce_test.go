package policy

import "testing"

func TestCanAnnounce(t *testing.T) {
	member, leader, admin := &Person{ID: 2}, &Person{ID: 3}, &Person{ID: 1, Admin: true}
	off := &Person{ID: 4, Inactive: true}
	host, teenHost := &Person{ID: 5}, &Person{ID: 6, Teen: true}
	act := Group{Status: GroupActive, Visibility: Public}
	archived := Group{Status: GroupArchived, Visibility: Public}
	lead, mem := Rel{Member: true, Leader: true}, Rel{Member: true}
	ev := Event{Status: EventActive, Visibility: Public}
	wide := Event{Status: EventActive, Visibility: Church, ChurchWide: true}
	hosted := Event{Status: EventActive, Visibility: Church, ChurchWide: true, Host: true}
	gone := Event{Status: EventDeleted, Visibility: Public}
	cases := []struct {
		name string
		p    *Person
		a    Announce
		want bool
	}{
		{"a leader to their active group", leader, Announce{Kind: AudienceGroup, Group: act, Rel: lead}, true},
		{"a member to their group", member, Announce{Kind: AudienceGroup, Group: act, Rel: mem}, false},
		{"a leader to an archived group", leader, Announce{Kind: AudienceGroup, Group: archived, Rel: lead}, false},
		{"an admin to any active group", admin, Announce{Kind: AudienceGroup, Group: act}, true},
		{"a leader turned off", off, Announce{Kind: AudienceGroup, Group: act, Rel: lead}, false},
		{"a signed-out visitor or guest", nil, Announce{Kind: AudienceGroup, Group: act, Rel: lead}, false},
		{"a leader to their event's sign-ups", leader, Announce{Kind: AudienceEvent, Group: act, Rel: lead, Event: ev}, true},
		{"a leader to one date's", leader, Announce{Kind: AudienceDate, Group: act, Rel: lead, Event: ev}, true},
		{"a leader to a cancelled date", leader, Announce{Kind: AudienceDate, Group: act, Rel: lead, Event: ev, DateCancelled: true}, false},
		{"a leader to a date over by then", leader, Announce{Kind: AudienceDate, Group: act, Rel: lead, Event: ev, DateEnded: true}, false},
		{"an admin to a date over by then", admin, Announce{Kind: AudienceDate, Event: ev, DateEnded: true}, false},
		{"a leader to a deleted event", leader, Announce{Kind: AudienceEvent, Group: act, Rel: lead, Event: gone}, false},
		{"a member to an event", member, Announce{Kind: AudienceEvent, Group: act, Rel: mem, Event: ev}, false},
		{"a leader to an archived group's event", leader, Announce{Kind: AudienceEvent, Group: archived, Rel: lead, Event: ev}, false},
		{"a host to their church-wide event", host, Announce{Kind: AudienceEvent, Event: hosted}, true},
		{"a host to one of its dates", host, Announce{Kind: AudienceDate, Event: hosted}, true},
		{"someone else to a church-wide event", host, Announce{Kind: AudienceEvent, Event: wide}, false},
		{"a teen host (DEC-18)", teenHost, Announce{Kind: AudienceEvent, Event: hosted}, false},
		{"an admin to a church-wide event", admin, Announce{Kind: AudienceEvent, Event: wide}, true},
		{"an admin to the church", admin, Announce{Kind: AudienceChurch}, true},
		{"a leader to the church", leader, Announce{Kind: AudienceChurch, Group: act, Rel: lead}, false},
		{"an unknown audience", admin, Announce{Kind: "everyone"}, false},
	}
	for _, c := range cases {
		if got := CanAnnounce(c.p, c.a); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}

func TestWithinAnnounceLimit(t *testing.T) {
	if !WithinAnnounceLimit(&Person{}, AnnouncementsPerDay-1) || WithinAnnounceLimit(&Person{}, AnnouncementsPerDay) {
		t.Error("R61's limit for a leader")
	}
	if !WithinAnnounceLimit(&Person{Admin: true}, 50) {
		t.Error("admins have no limit")
	}
}

func TestCanReadAnnouncement(t *testing.T) {
	member, admin, off := &Person{ID: 2}, &Person{ID: 1, Admin: true}, &Person{ID: 4, Inactive: true}
	cases := []struct {
		name string
		p    *Person
		r    AnnouncementRead
		want bool
	}{
		{"a current member", member, AnnouncementRead{Kind: AudienceGroup, Sent: true, Member: true, Sees: true}, true},
		{"someone who left, or a stranger on a public group", member, AnnouncementRead{Kind: AudienceGroup, Sent: true, Sees: true}, false},
		{"a member of a group they can no longer see", member, AnnouncementRead{Kind: AudienceGroup, Sent: true, Member: true}, false},
		{"signed out", nil, AnnouncementRead{Kind: AudienceGroup, Sent: true, Member: true, Sees: true}, false},
		{"not sent yet, to a member", member, AnnouncementRead{Kind: AudienceGroup, Member: true, Sees: true}, false},
		{"not sent yet, to its author", member, AnnouncementRead{Kind: AudienceGroup, Author: true}, true},
		{"not sent yet, to an admin", admin, AnnouncementRead{Kind: AudienceGroup}, true},
		{"signed up to the date", member, AnnouncementRead{Kind: AudienceDate, Sent: true, SignedUp: true, Sees: true}, true},
		{"signed up, but can't see it now", member, AnnouncementRead{Kind: AudienceDate, Sent: true, SignedUp: true}, false},
		{"not signed up", member, AnnouncementRead{Kind: AudienceEvent, Sent: true, Sees: true}, false},
		{"running the event", member, AnnouncementRead{Kind: AudienceEvent, Sent: true, Runs: true, Sees: true}, true},
		{"a guest signed up", nil, AnnouncementRead{Kind: AudienceEvent, Sent: true, Guest: true, SignedUp: true, Sees: true}, true},
		{"a guest, a group's", nil, AnnouncementRead{Kind: AudienceGroup, Sent: true, Guest: true, Member: true, Sees: true}, false},
		{"a guest, the church's", nil, AnnouncementRead{Kind: AudienceChurch, Sent: true, Guest: true}, false},
		{"a member, the church's", member, AnnouncementRead{Kind: AudienceChurch, Sent: true}, true},
		{"a turned-off account, the church's", off, AnnouncementRead{Kind: AudienceChurch, Sent: true}, false},
	}
	for _, c := range cases {
		if got := CanReadAnnouncement(c.p, c.r); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}
