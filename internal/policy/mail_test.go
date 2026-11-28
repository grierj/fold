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
	}
	for _, c := range cases {
		if got := MailOn(c.s, c.m); got != c.want {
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
