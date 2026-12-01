package policy

import (
	"testing"
	"time"
)

func TestImportOutcome(t *testing.T) {
	for _, c := range []struct {
		name string
		a    ImportAccount
		want string
	}{
		{"a new address", ImportAccount{}, ImportCreate},
		{"an active member with a group to join", ImportAccount{Exists: true, Active: true, NewGroups: 2}, ImportJoin},
		{"an active member in every group listed", ImportAccount{Exists: true, Active: true}, ImportSame},
		{"turned off", ImportAccount{Exists: true, NewGroups: 1}, ImportLeave},
		{"an active member whose email bounces", ImportAccount{Exists: true, Active: true, Bouncing: true, NewGroups: 1}, ImportLeave},
		{"a teen waiting for consent", ImportAccount{Exists: true, Waiting: true, Teen: true}, ImportLeave},
		{"a teen member with a group to join", ImportAccount{Exists: true, Active: true, Teen: true, NewGroups: 1}, ImportLeave},
		{"a waiting request", ImportAccount{Exists: true, Waiting: true}, ImportApprove},
		{"a waiting request whose email bounces", ImportAccount{Exists: true, Waiting: true, Bouncing: true, NewGroups: 1}, ImportApprove},
		{"a guest", ImportAccount{Exists: true, Guest: true, NewGroups: 1}, ImportAdmit},
		{"a guest whose email bounces", ImportAccount{Exists: true, Guest: true, Bouncing: true}, ImportAdmit},
	} {
		if got := ImportOutcome(c.a); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

func TestImportStillDoes(t *testing.T) {
	free := ImportAccount{}
	member := ImportAccount{Exists: true, Active: true, NewGroups: 1}
	for _, c := range []struct {
		name      string
		previewed string
		now       ImportAccount
		want      bool
	}{
		{"still free", ImportCreate, free, true},
		{"taken since, by an active member: skipped, not joined", ImportCreate, member, false},
		{"taken since, by a request", ImportCreate, ImportAccount{Exists: true}, false},
		{"still a member with a group to join", ImportJoin, member, true},
		{"joined the groups since", ImportJoin, ImportAccount{Exists: true, Active: true}, false},
		{"turned off since", ImportJoin, ImportAccount{Exists: true, NewGroups: 1}, false},
		{"started bouncing since", ImportJoin, ImportAccount{Exists: true, Active: true, Bouncing: true, NewGroups: 1}, false},
		{"gone since", ImportJoin, free, false},
		{"still waiting", ImportApprove, ImportAccount{Exists: true, Waiting: true}, true},
		{"approved by hand since: not joined to groups instead", ImportApprove, member, false},
		{"declined since, and the address free", ImportApprove, free, false},
		{"still a guest", ImportAdmit, ImportAccount{Exists: true, Guest: true}, true},
		{"a member by invitation since", ImportAdmit, member, false},
		{"turned off since", ImportAdmit, ImportAccount{Exists: true}, false},
		{"left alone stays alone", ImportLeave, ImportAccount{Exists: true, Active: true, NewGroups: 1}, false},
		{"nothing to change stays so", ImportSame, member, false},
		{"a refused row never acts", ImportRefuse, free, false},
	} {
		if got := ImportStillDoes(c.previewed, c.now); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestImportWelcomes(t *testing.T) {
	for do, want := range map[string]bool{ImportCreate: true, ImportApprove: true, ImportAdmit: true, ImportJoin: false, ImportSame: false, ImportLeave: false, ImportRefuse: false} {
		if ImportWelcomes(do) != want {
			t.Errorf("%s: %v", do, !want)
		}
	}
}

func TestImportInto(t *testing.T) {
	admin := &Person{ID: 1, Admin: true}
	for _, c := range []struct {
		name string
		p    *Person
		g    Group
		want bool
	}{
		{"an open group", admin, Group{Status: GroupActive}, true},
		{"waiting for approval", admin, Group{Status: GroupPending}, false},
		{"archived", admin, Group{Status: GroupArchived}, false},
		{"deleted", admin, Group{Status: GroupDeleted}, false},
		{"not an admin", &Person{ID: 2}, Group{Status: GroupActive}, false},
		{"an admin turned off", &Person{ID: 1, Admin: true, Inactive: true}, Group{Status: GroupActive}, false},
	} {
		if got := ImportInto(c.p, c.g); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestUseImportPreview(t *testing.T) {
	admin := &Person{ID: 1, Admin: true}
	v := ImportPreview{Found: true, OwnerID: 1, ExpiresAt: now.Add(time.Hour)}
	for _, c := range []struct {
		name string
		p    *Person
		v    ImportPreview
		want bool
	}{
		{"its admin, within the hour", admin, v, true},
		{"another admin", &Person{ID: 2, Admin: true}, v, false},
		{"its admin, no longer an admin", &Person{ID: 1}, v, false},
		{"signed out", nil, v, false},
		{"missing", admin, ImportPreview{}, false},
		{"confirmed already", admin, ImportPreview{Found: true, OwnerID: 1, Confirmed: true, ExpiresAt: now.Add(time.Hour)}, false},
		{"the hour is up", admin, ImportPreview{Found: true, OwnerID: 1, ExpiresAt: now}, false},
	} {
		if got := UseImportPreview(c.p, c.v, now); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
