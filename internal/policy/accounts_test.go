package policy

import (
	"testing"
	"time"
)

func TestLinkActsWhenOpenedByPurpose(t *testing.T) {
	for _, c := range []struct {
		purpose          string
		usable, same, ok bool
	}{
		{"signin", true, true, true},
		{"setup", true, true, true},
		{"guest", true, true, true},
		{LinkEmailCurrent, true, true, true}, // the browser that asked, at the address it asked from
		{LinkEmailCurrent, true, false, false},
		{LinkEmailNew, true, true, false},  // another inbox: always the button
		{LinkEmailUndo, true, true, false}, // its GET never acts
	} {
		if got := LinkActsWhenOpened(c.purpose, c.usable, c.same); got != c.ok {
			t.Errorf("LinkActsWhenOpened(%s, %v, %v) = %v", c.purpose, c.usable, c.same, got)
		}
	}
}

func TestEmailChange(t *testing.T) {
	l := Link{Found: true, Purpose: LinkEmailNew, ExpiresAt: now.Add(time.Hour)}
	for _, c := range []struct {
		name string
		p    *Person
		l    Link
		want bool
	}{
		{"an active member", adult, l, true},
		{"an admin", admin, l, true},
		{"a guest is nobody here", nil, l, false},
		{"turned off since", &Person{ID: 2, Inactive: true}, l, false},
		{"used", adult, with(l, func(l *Link) { l.Used = true }), false},
		{"expired", adult, with(l, func(l *Link) { l.ExpiresAt = now }), false},
		{"another step's link", adult, with(l, func(l *Link) { l.Purpose = LinkEmailCurrent }), false},
	} {
		if got := EmailStep(c.p, c.l, LinkEmailNew, now); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
	if !CanChangeEmail(adult) || CanChangeEmail(nil) || CanChangeEmail(&Person{ID: 2, Inactive: true}) {
		t.Error("CanChangeEmail: active members only")
	}
	for _, c := range []struct {
		name      string
		p, target *Person
		want      bool
	}{
		{"an admin, for an active member (R85)", admin, adult, true},
		{"never for another admin (R86)", admin, &Person{ID: 6, Admin: true}, false},
		{"never for themselves", admin, admin, false},
		{"a member can't", adult, adult2, false},
		{"a turned-off admin can't", &Person{ID: 1, Admin: true, Inactive: true}, adult, false},
		{"not for a guest", admin, nil, false},
		{"not for a turned-off or waiting account", admin, &Person{ID: 5, Inactive: true}, false},
	} {
		if got := CanStartEmailChange(c.p, c.target); got != c.want {
			t.Errorf("CanStartEmailChange: %s: %v", c.name, got)
		}
	}
}

func TestAdmins(t *testing.T) {
	inactive := &Person{ID: 5, Inactive: true}
	otherAdmin := &Person{ID: 6, Admin: true}
	for _, c := range []struct {
		name      string
		p, target *Person
		want      bool
	}{
		{"an admin makes an adult member an admin", admin, adult, true},
		{"a member can't", adult, adult2, false},
		{"a guest can't be made one", admin, nil, false},
		{"nor a turned-off or waiting account", admin, inactive, false},
		{"nor a teen", admin, teen, false},
		{"nor someone who already is", admin, otherAdmin, false},
		{"a turned-off admin can't", &Person{ID: 1, Admin: true, Inactive: true}, adult, false},
	} {
		if got := CanMakeAdmin(c.p, c.target); got != c.want {
			t.Errorf("CanMakeAdmin: %s: %v", c.name, got)
		}
	}
	for _, c := range []struct {
		name      string
		p, target *Person
		others    int
		want      bool
	}{
		{"an admin removes another", admin, otherAdmin, 1, true},
		{"or themselves, while another is left", admin, admin, 1, true},
		{"never the last", admin, admin, 0, false},
		{"a turned-off admin's role, while others are left", admin, &Person{ID: 7, Admin: true, Inactive: true}, 1, true},
		{"only from an admin", admin, adult, 1, false},
		{"a member can't", adult, otherAdmin, 1, false},
		{"nobody", admin, nil, 1, false},
	} {
		if got := CanRemoveAdmin(c.p, c.target, c.others); got != c.want {
			t.Errorf("CanRemoveAdmin: %s: %v", c.name, got)
		}
	}
}

func TestErase(t *testing.T) {
	ready := Erasure{Fresh: true, Account: true, OtherAdmins: 1}
	with := func(f func(*Erasure)) Erasure { e := ready; f(&e); return e }
	self := with(func(e *Erasure) { e.Self = true })
	for _, c := range []struct {
		name   string
		p      *Person
		target int64
		e      Erasure
		want   bool
	}{
		{"a member deletes their own account", adult, adult.ID, self, true},
		{"only their own", adult, adult2.ID, self, false},
		{"not without a fresh sign-in", adult, adult.ID, with(func(e *Erasure) { e.Self, e.Fresh = true, false }), false},
		{"not while they alone lead a group", adult, adult.ID, with(func(e *Erasure) { e.Self, e.SoleLed = true, 1 }), false},
		{"an admin, while another admin is left", admin, admin.ID, with(func(e *Erasure) { e.Self, e.Admin = true, true }), true},
		{"never the last admin", admin, admin.ID, with(func(e *Erasure) { e.Self, e.Admin, e.OtherAdmins = true, true, 0 }), false},
		{"a turned-off account can't delete itself", &Person{ID: adult.ID, Inactive: true}, adult.ID, self, false},
		{"a guest has no profile to do it from", nil, adult.ID, self, false},
		{"an admin deletes a member", admin, adult.ID, ready, true},
		{"or a guest, or a turned-off account", admin, 77, ready, true},
		{"not without a fresh code", admin, adult.ID, with(func(e *Erasure) { e.Fresh = false }), false},
		{"not their own account from someone else's page", admin, admin.ID, ready, false},
		{"not a sole leader", admin, adult.ID, with(func(e *Erasure) { e.SoleLed = 2 }), false},
		{"not the last admin", admin, 6, with(func(e *Erasure) { e.Admin, e.OtherAdmins = true, 0 }), false},
		{"nor another admin, who is removed as one first", admin, 6, with(func(e *Erasure) { e.Admin = true }), false},
		{"not a waiting request or a tombstone", admin, adult.ID, with(func(e *Erasure) { e.Account = false }), false},
		{"a member can't delete someone else", adult, adult2.ID, ready, false},
		{"nor can nobody", nil, adult.ID, ready, false},
	} {
		if got := CanErase(c.p, c.target, c.e); got != c.want {
			t.Errorf("CanErase: %s: %v", c.name, got)
		}
	}
	for _, c := range []struct {
		typed, name string
		want        bool
	}{
		{"Sam Member", "Sam Member", true},
		{"  sam   member ", "Sam Member", true},
		{"Sam", "Sam Member", false},
		{"", "", false},
		{"a former member", "", false},
	} {
		if got := NameConfirms(c.typed, c.name); got != c.want {
			t.Errorf("NameConfirms(%q, %q) = %v", c.typed, c.name, got)
		}
	}
}
