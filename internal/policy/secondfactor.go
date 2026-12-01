package policy

import "time"

type SecondFactor uint8

const (
	SecondFactorNotAdmin SecondFactor = iota
	SecondFactorNeedsSetup
	SecondFactorNeedsCode
	SecondFactorVerified
)

func SecondFactorFor(admin, live, verified bool) SecondFactor {
	switch {
	case !admin:
		return SecondFactorNotAdmin
	case !live:
		return SecondFactorNeedsSetup
	case !verified:
		return SecondFactorNeedsCode
	default:
		return SecondFactorVerified
	}
}

// CanGiveCode includes an already verified admin re-entering their code.
func (f SecondFactor) CanGiveCode() bool {
	return f == SecondFactorNeedsCode || f == SecondFactorVerified
}

// FreshCodeFor is how long a code counts as just given, for the actions
// that ask for it again: new recovery codes, resetting another admin's
// second factor, and later the audit log's request and the church's export.
const FreshCodeFor = 10 * time.Minute

// FreshCode: the code was given within FreshCodeFor of now.
func FreshCode(given, now time.Time) bool {
	return !given.IsZero() && !now.Before(given) && now.Sub(given) < FreshCodeFor
}

// CanResetSecondFactor: an admin resets another active admin's second
// factor, for one who lost their phone (R84). Their own goes through
// another admin, or the server, so an admin's lost inbox and phone are
// never recovered by whoever holds that inbox.
func CanResetSecondFactor(p, target *Person) bool {
	return IsAdmin(p) && target != nil && target.Admin && !target.Inactive && target.ID != p.ID
}
