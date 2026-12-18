package policy

import "testing"

func TestCanManageFees(t *testing.T) {
	ev := event(InviteOnly)
	host := Event{Status: EventActive, ChurchWide: true, Host: true, Visibility: Public}
	for _, c := range []struct {
		name  string
		who   *Person
		event Event
		group Group
		rel   Rel
		want  bool
	}{
		{"leader", adult, ev, active(InviteOnly), leader, true},
		{"host", adult, host, Group{}, none, true},
		{"member", adult, ev, active(InviteOnly), member, false},
		{"outsider", adult, ev, active(InviteOnly), none, false},
		{"guest", nil, host, Group{}, none, false},
		{"inactive", &Person{Inactive: true, Admin: true}, host, Group{}, none, false},
		{"archived leader", adult, ev, archived, leader, false},
		{"archived admin", admin, ev, archived, none, true},
		{"deleted group", admin, ev, deleted, none, false},
		{"deleted event", admin, Event{Status: EventDeleted}, active(Public), none, false},
	} {
		if got := CanManageFees(c.who, c.event, c.group, c.rel); got != c.want {
			t.Errorf("%s: got %t", c.name, got)
		}
	}
}

func TestFeeRules(t *testing.T) {
	if !ValidFeeCents(0) || !ValidFeeCents(1) || !ValidFeeCents(1_000_000) || ValidFeeCents(-1) || ValidFeeCents(1_000_001) {
		t.Error("fee bounds")
	}
	for _, s := range []string{"paid", "waived", "unpaid"} {
		if !ValidFeeStatus(s) || !CanSeeOwnFee(true, s) || CanSeeOwnFee(false, s) != (s != "unpaid") {
			t.Errorf("status %q", s)
		}
	}
	if ValidFeeStatus("") || ValidFeeStatus("refunded") || CanSeeOwnFee(false, "") || !CanSeeOwnFee(true, "") {
		t.Error("missing or invalid status")
	}
	for s, want := range map[string]bool{"active": true, "guest": true, "disabled": false, "erased": false, "pending": false} {
		if CanMarkFee(s) != want {
			t.Errorf("mark %s", s)
		}
	}
}
