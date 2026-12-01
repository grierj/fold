package policy

// TeenConsent is the relationship as it stands in this read or write.
type TeenConsent struct {
	GuardianID                   int64
	Verified, Granted, SoleAdmin bool
}

func AdultMember(p *Person) bool { return p != nil && !p.Inactive && !p.Teen }

func (c TeenConsent) MayReview(p *Person) bool {
	return IsAdmin(p) || (AdultMember(p) && p.ID == c.GuardianID && c.Verified)
}

func (c TeenConsent) MayVerify(p *Person) bool {
	return IsAdmin(p) && c.GuardianID != 0 && !c.Verified && (p.ID != c.GuardianID || c.SoleAdmin)
}

func (c TeenConsent) MayGrant(p *Person) bool {
	return AdultMember(p) && p.ID == c.GuardianID && c.Verified && !c.Granted
}

func (c TeenConsent) MayWithdraw(p *Person) bool {
	return c.Verified && c.MayReview(p)
}
