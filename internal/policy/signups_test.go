package policy

import "testing"

func TestSignupCapacity(t *testing.T) {
	for _, c := range []struct {
		n                int
		needed, quantity bool
	}{
		{-1, false, false}, {0, true, false}, {1, true, true}, {100, true, true},
		{101, true, false}, {1000, true, false}, {1001, false, false},
	} {
		if ValidSlotNeeded(c.n) != c.needed || ValidClaimQuantity(c.n) != c.quantity {
			t.Errorf("wrong bounds for %d", c.n)
		}
	}
	for _, c := range []struct {
		needed, claimed, qty int
		want                 bool
	}{
		{0, 1001, 100, true}, {0, 1, 101, false}, {0, 1, 0, false},
		{6, 4, 2, true}, {6, 4, 3, false}, {6, 6, 1, false}, {4, 6, 1, false},
	} {
		if SlotHasRoom(c.needed, c.claimed, c.qty) != c.want {
			t.Errorf("room for %+v", c)
		}
	}
}

func TestSignupAccess(t *testing.T) {
	g := Group{Status: GroupActive, Visibility: InviteOnly}
	e := Event{Status: EventActive, Visibility: InviteOnly}
	member := &Person{ID: 1}
	for _, c := range []struct {
		name                      string
		p                         *Person
		rel                       Rel
		visibility                string
		claim, names, notes, find bool
	}{
		{"private visitor", nil, NoMembership, "", false, false, false, false},
		{"public visitor", nil, NoMembership, Public, false, false, true, false},
		{"member", member, GroupMember, "", true, true, true, false},
		{"teen", &Person{Teen: true}, GroupMember, "", true, true, true, false},
		{"leader", member, GroupLeader, "", true, true, true, true},
		{"admin", &Person{Admin: true}, NoMembership, "", true, true, true, true},
		{"outsider", member, NoMembership, "", false, false, false, false},
		{"opened", member, NoMembership, Church, true, false, true, false},
		{"removed", member, RemovedFromGroup, Public, false, false, true, false},
		{"disabled", &Person{Inactive: true}, NoMembership, "", false, false, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if CanClaimSignup(c.p, e, c.visibility, g, c.rel, false, false) != c.claim ||
				CanEditOwnClaim(c.p, false, true, e, c.visibility, g, c.rel, false, false) != c.claim ||
				CanEditOwnClaim(c.p, false, false, e, c.visibility, g, c.rel, false, false) {
				t.Error("wrong claim or ownership decision")
			}
			if CanSeeClaimNames(c.p, e, c.visibility, g, c.rel) != c.names || CanSeeAnonymousClaimNotes(c.p, e, c.visibility, g, c.rel) != c.notes {
				t.Error("wrong disclosure of claim names or notes")
			}
			if CanFindSignupPeople(c.p, e, g, c.rel, DateState{}) != c.find {
				t.Error("wrong search permission")
			}
		})
	}
	for _, v := range []string{"", Church, Public} {
		if GuestCanClaimSignup(e, v, g, false, false) != (v == Public) ||
			CanEditOwnClaim(nil, true, true, e, v, g, NoMembership, false, false) != (v == Public) ||
			CanEditOwnClaim(nil, true, false, e, v, g, NoMembership, false, false) {
			t.Errorf("guest on date opened to %q", v)
		}
	}
}

func TestSignupTiming(t *testing.T) {
	host := &Person{ID: 1}
	e := Event{Status: EventActive, ChurchWide: true, Host: true, Visibility: Public}
	if !CanFindSignupPeople(host, e, Group{}, NoMembership, DateState{}) ||
		CanFindSignupPeople(&Person{Teen: true}, e, Group{}, NoMembership, DateState{}) {
		t.Error("only an adult host manages the list as host")
	}
	for _, d := range []DateState{{Started: true}, {Cancellation: DateCancelledByPerson}, {Cancellation: DateCancelledBySeries}} {
		if CanManageSignups(true, d) || CanFindSignupPeople(host, e, Group{}, NoMembership, d) {
			t.Errorf("can change list or search on %+v", d)
		}
	}
	if CanManageSignups(false, DateState{}) || CanRemoveSignupClaim(false, false) || CanRemoveSignupClaim(true, true) || !CanRemoveSignupClaim(true, false) {
		t.Error("only organizers may remove claims before the start")
	}
	for _, c := range []struct{ cancelled, ended bool }{{true, false}, {false, true}} {
		if CanClaimSignup(host, e, "", Group{}, NoMembership, c.cancelled, c.ended) ||
			GuestCanClaimSignup(e, "", Group{}, c.cancelled, c.ended) ||
			CanEditOwnClaim(host, false, true, e, "", Group{}, NoMembership, c.cancelled, c.ended) ||
			CanEditOwnClaim(nil, true, true, e, "", Group{}, NoMembership, c.cancelled, c.ended) {
			t.Errorf("claim or edit allowed on %+v", c)
		}
	}
}
