package policy

import (
	"testing"
	"time"
)

func TestSecondFactorGate(t *testing.T) {
	for _, c := range []struct {
		name                  string
		admin, live, verified bool
		want                  SecondFactor
		canGiveCode           bool
	}{
		{"member", false, false, false, SecondFactorNotAdmin, false},
		{"member with a code", false, false, true, SecondFactorNotAdmin, false},
		{"member with a live factor", false, true, false, SecondFactorNotAdmin, false},
		{"member with both", false, true, true, SecondFactorNotAdmin, false},
		{"admin before setup", true, false, false, SecondFactorNeedsSetup, false},
		{"admin with a code before setup", true, false, true, SecondFactorNeedsSetup, false},
		{"admin with a live factor", true, true, false, SecondFactorNeedsCode, true},
		{"admin with a live factor and code", true, true, true, SecondFactorVerified, true},
	} {
		f := SecondFactorFor(c.admin, c.live, c.verified)
		if f != c.want {
			t.Errorf("%s: state %v, want %v", c.name, f, c.want)
		}
		if got := f.CanGiveCode(); got != c.canGiveCode {
			t.Errorf("%s: CanGiveCode %v", c.name, got)
		}
	}
}

func TestFreshCode(t *testing.T) {
	for _, c := range []struct {
		name  string
		given time.Time
		want  bool
	}{
		{"never given", time.Time{}, false},
		{"just now", now, true},
		{"nine minutes ago", now.Add(-9 * time.Minute), true},
		{"ten minutes ago", now.Add(-FreshCodeFor), false},
		{"an hour ago", now.Add(-time.Hour), false},
		{"after now: a clock gone back", now.Add(time.Minute), false},
	} {
		if got := FreshCode(c.given, now); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestCanResetSecondFactor(t *testing.T) {
	other := &Person{ID: 6, Admin: true}
	for _, c := range []struct {
		name      string
		p, target *Person
		want      bool
	}{
		{"an admin, for another admin (R84)", admin, other, true},
		{"never their own", admin, admin, false},
		{"not for a member, who has none", admin, adult, false},
		{"not for a turned-off admin", admin, &Person{ID: 6, Admin: true, Inactive: true}, false},
		{"a member can't", adult, other, false},
		{"a turned-off admin can't", &Person{ID: 1, Admin: true, Inactive: true}, other, false},
		{"not for a guest", admin, nil, false},
	} {
		if got := CanResetSecondFactor(c.p, c.target); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
