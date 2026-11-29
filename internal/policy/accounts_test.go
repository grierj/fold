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
