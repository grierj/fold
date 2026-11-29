package policy

import "time"

// The admins' second factor (R73, R84): a code from an authenticator app,
// given once in each session before it acts as an admin.

// SecondFactor is what a session says about its person's second factor.
type SecondFactor struct {
	Admin bool // the person's role
	Live  bool // a second factor is set up
	Given bool // its code was given in this session since it was set up
}

// AdminPowers: a session acts as an admin only once its code is given.
// Until then the person is a member everywhere, so no page or command can
// forget to ask.
func AdminPowers(f SecondFactor) bool { return f.Admin && f.Live && f.Given }

// SetUpSecondFactor: an admin with no second factor yet sets one up with
// only the sign-in link. Once one is live, only a reset makes way for a new
// one, so whoever holds the inbox cannot replace it.
func SetUpSecondFactor(f SecondFactor) bool { return f.Admin && !f.Live }

// GiveCode: an admin with a second factor gives its code, to begin acting as
// an admin or for an action that needs it fresh.
func GiveCode(f SecondFactor) bool { return f.Admin && f.Live }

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
