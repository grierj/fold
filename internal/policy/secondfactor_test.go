package policy

import (
	"testing"
	"time"
)

func TestSecondFactorGate(t *testing.T) {
	for _, c := range []struct {
		name                  string
		f                     SecondFactor
		powers, setUp, prompt bool
	}{
		{"a member", SecondFactor{}, false, false, false},
		{"a member's session with a stray flag", SecondFactor{Live: true, Given: true}, false, false, false},
		{"an admin before setup: setup is open", SecondFactor{Admin: true}, false, true, false},
		{"an admin set up, code not given: asked for it", SecondFactor{Admin: true, Live: true}, false, false, true},
		{"an admin who gave the code", SecondFactor{Admin: true, Live: true, Given: true}, true, false, true},
		{"a flag without a live second factor counts for nothing", SecondFactor{Admin: true, Given: true}, false, true, false},
	} {
		if got := AdminPowers(c.f); got != c.powers {
			t.Errorf("%s: AdminPowers %v", c.name, got)
		}
		if got := SetUpSecondFactor(c.f); got != c.setUp {
			t.Errorf("%s: SetUpSecondFactor %v", c.name, got)
		}
		if got := GiveCode(c.f); got != c.prompt {
			t.Errorf("%s: GiveCode %v", c.name, got)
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
