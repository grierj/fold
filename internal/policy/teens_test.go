package policy

import "testing"

func TestGuardianDecisions(t *testing.T) {
	admin := &Person{ID: 1, Admin: true}
	guardian := &Person{ID: 2}
	r := TeenConsent{GuardianID: 2}
	if r.MayReview(guardian) || r.MayGrant(guardian) || !r.MayVerify(admin) {
		t.Fatal("unverified guardian may not act")
	}
	guardian.Admin = true
	if r.MayVerify(guardian) {
		t.Fatal("an admin approved their own relationship")
	}
	r.SoleAdmin = true
	if !r.MayVerify(guardian) {
		t.Fatal("sole admin cannot verify")
	}
	r.Verified = true
	if !r.MayGrant(guardian) || r.MayGrant(admin) || r.MayWithdraw(admin) || !r.MayWithdraw(guardian) {
		t.Fatal("wrong guardian authority")
	}
	for _, p := range []*Person{nil, {ID: 2, Inactive: true}, {ID: 2, Teen: true}} {
		if r.MayGrant(p) || r.MayWithdraw(p) {
			t.Fatal("ineligible guardian could act")
		}
	}
}
