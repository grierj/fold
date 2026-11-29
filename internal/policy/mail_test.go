package policy

import "testing"

func TestMailOn(t *testing.T) {
	member, admin, guest := Mailee{}, Mailee{Admin: true}, Mailee{Guest: true}
	off := func(m Mailee, s ...Switch) Mailee {
		m.Off = map[Switch]bool{}
		for _, x := range s {
			m.Off[x] = true
		}
		return m
	}
	cases := []struct {
		name string
		s    Switch
		m    Mailee
		want bool
	}{
		{"always sent", Always, member, true},
		{"always sent, everything off", Always, off(member, AllOptional, GroupUpdates, EventUpdates), true},
		{"always sent to a guest", Always, guest, true},
		{"a switch that is on", GroupUpdates, member, true},
		{"that switch off", GroupUpdates, off(member, GroupUpdates), false},
		{"another switch off", GroupUpdates, off(member, EventUpdates), true},
		{"all optional email off", EventUpdates, off(member, AllOptional), false},
		{"admin notices to an admin", AdminNotices, admin, true},
		{"admin notices to someone not an admin", AdminNotices, member, false},
		{"admin notices off", AdminNotices, off(admin, AdminNotices), false},
		{"event updates to a guest", EventUpdates, guest, true},
		{"messages from leaders to a guest", LeaderMessages, guest, true},
		{"group updates to a guest (R57)", GroupUpdates, guest, false},
		{"a guest's event updates off", EventUpdates, off(guest, EventUpdates), false},
		{"a guest's all off", LeaderMessages, off(guest, AllOptional), false},
		{"no such switch", Switch("other"), member, false},
		{"the bell alone (R92)", Bell, member, false},
		{"the bell alone, to an admin", Bell, admin, false},
	}
	for _, c := range cases {
		if got := MailOn(c.s, Transactional, c.m); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}

func TestMayChoose(t *testing.T) {
	cases := []struct {
		m    Mailee
		s    Switch
		want bool
	}{
		{Mailee{}, GroupUpdates, true},
		{Mailee{}, AllOptional, true},
		{Mailee{}, AdminNotices, false},
		{Mailee{Admin: true}, AdminNotices, true},
		{Mailee{Guest: true}, EventUpdates, true},
		{Mailee{Guest: true}, LeaderMessages, true},
		{Mailee{Guest: true}, AllOptional, true},
		{Mailee{Guest: true}, GroupUpdates, false},
		{Mailee{}, Always, false},
		{Mailee{}, Switch(""), false},
		{Mailee{}, Bell, false},
	}
	for _, c := range cases {
		if got := MayChoose(c.m, c.s); got != c.want {
			t.Errorf("%+v %q: got %v", c.m, c.s, got)
		}
	}
}

func TestUnsubscribeWorks(t *testing.T) {
	cases := []struct {
		name string
		u    Unsubscribe
		want bool
	}{
		{"a member's link", Unsubscribe{Found: true, Status: "active", Switch: GroupUpdates}, true},
		{"never made", Unsubscribe{Status: "active", Switch: GroupUpdates}, false},
		{"turned off", Unsubscribe{Found: true, Status: "disabled", Switch: GroupUpdates}, false},
		{"waiting for approval", Unsubscribe{Found: true, Status: "pending", Switch: GroupUpdates}, false},
		{"a guest with a date to come", Unsubscribe{Found: true, Status: "guest", Upcoming: true, Switch: EventUpdates}, true},
		{"a guest with none", Unsubscribe{Found: true, Status: "guest", Switch: EventUpdates}, false},
		{"a guest's group updates", Unsubscribe{Found: true, Status: "guest", Upcoming: true, Switch: GroupUpdates}, false},
		{"an admin's admin notices", Unsubscribe{Found: true, Status: "active", Admin: true, Switch: AdminNotices}, true},
		{"admin notices after stepping down", Unsubscribe{Found: true, Status: "active", Switch: AdminNotices}, false},
		{"never all", Unsubscribe{Found: true, Status: "active", Switch: AllOptional}, false},
	}
	for _, c := range cases {
		if got := UnsubscribeWorks(c.u); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}

// DEC-112, DEC-113: a hard bounce stops every email, sign-in links
// included; a spam complaint stops optional email only; R103: the
// person's own unsubscribe from the broadcast stream stops what goes on it,
// announcements and reminders, and nothing on the transactional stream.
// Each says why.
func TestWhyNoMail(t *testing.T) {
	bouncing, complained := Mailee{Bouncing: true}, Mailee{Complained: true}
	both := Mailee{Bouncing: true, Complained: true}
	off := Mailee{Off: map[Switch]bool{LeaderMessages: true}}
	stopped := Mailee{BroadcastStopped: true}
	cases := []struct {
		name string
		s    Switch
		on   Stream
		m    Mailee
		want NoMail
	}{
		{"always sent", Always, Transactional, Mailee{}, Sends},
		{"a switch that is on", LeaderMessages, Transactional, Mailee{}, Sends},
		{"a switch that is off", LeaderMessages, Transactional, off, SwitchedOff},
		{"not their switch", AdminNotices, Transactional, Mailee{}, SwitchedOff},
		{"bouncing: account mail", Always, Transactional, bouncing, Bouncing},
		{"bouncing: optional mail", EventUpdates, Transactional, bouncing, Bouncing},
		{"bouncing a guest", LeaderMessages, Broadcast, Mailee{Guest: true, Bouncing: true}, Bouncing},
		{"complained: account mail still goes", Always, Transactional, complained, Sends},
		{"complained: announcements stop", LeaderMessages, Broadcast, complained, Complained},
		{"complained: reminders stop", EventUpdates, Broadcast, complained, Complained},
		{"complained: admin notices stop", AdminNotices, Transactional, Mailee{Admin: true, Complained: true}, Complained},
		{"complained with a switch off", LeaderMessages, Broadcast, Mailee{Complained: true, Off: off.Off}, Complained},
		{"both: the bounce is the reason", Always, Transactional, both, Bouncing},
		{"bouncing with a switch off", LeaderMessages, Broadcast, Mailee{Bouncing: true, Off: off.Off}, Bouncing},
		{"an announcement to someone on the broadcast stream", LeaderMessages, Broadcast, Mailee{}, Sends},
		{"a reminder to someone on the broadcast stream", EventUpdates, Broadcast, Mailee{}, Sends},
		{"unsubscribed from the broadcast stream: announcements stop", LeaderMessages, Broadcast, stopped, BroadcastStopped},
		{"unsubscribed from the broadcast stream: reminders stop", EventUpdates, Broadcast, stopped, BroadcastStopped},
		{"unsubscribed from the broadcast stream, a guest", EventUpdates, Broadcast, Mailee{Guest: true, BroadcastStopped: true}, BroadcastStopped},
		{"unsubscribed from the broadcast stream: notices still go", EventUpdates, Transactional, stopped, Sends},
		{"unsubscribed from the broadcast stream: account mail still goes", Always, Transactional, stopped, Sends},
		{"unsubscribed from the broadcast stream and complained", LeaderMessages, Broadcast, Mailee{BroadcastStopped: true, Complained: true}, BroadcastStopped},
		{"unsubscribed from the broadcast stream with the switch off", LeaderMessages, Broadcast, Mailee{BroadcastStopped: true, Off: off.Off}, BroadcastStopped},
		{"unsubscribed from the broadcast stream and bouncing", LeaderMessages, Broadcast, Mailee{BroadcastStopped: true, Bouncing: true}, Bouncing},
	}
	for _, c := range cases {
		got := WhyNoMail(c.s, c.on, c.m)
		if got != c.want || MailOn(c.s, c.on, c.m) != (c.want == Sends) {
			t.Errorf("%s: got %q", c.name, got)
		}
	}
}
