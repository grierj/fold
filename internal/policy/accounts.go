package policy

import "time"

// A person's own account: changing their email (R81, P3), and who is an
// admin (R77).

// The links of an email change, one per step (R81).
const (
	LinkEmailCurrent = "email_current" // to the address the account has: proves it is them
	LinkEmailNew     = "email_new"     // to the new address: confirms it
	LinkEmailUndo    = "email_undo"    // to the old address once changed: puts it back
)

// CanChangeEmail: a signed-in member changes their own address. A guest has
// no profile (R15), and nobody changes another person's (R77).
func CanChangeEmail(p *Person) bool { return p != nil && !p.Inactive }

// EmailStep: a link of an email change takes it a step on while its person
// is still an active member and the link is usable.
func EmailStep(p *Person, l Link, purpose string, now time.Time) bool {
	return CanChangeEmail(p) && LinkUsable(l, purpose, now)
}

// CanStartEmailChange: when someone's old inbox is gone, an admin who has
// checked who they are starts their change of email (R85): for an active
// member who is not an admin (R86). An admin's own, or another admin's,
// would let one admin take over an admin account; those go through the
// server (fold change-email).
func CanStartEmailChange(p, target *Person) bool {
	return IsAdmin(p) && CanChangeEmail(target) && !target.Admin && target.ID != p.ID
}

// CanMakeAdmin: an admin makes an active adult member an admin (R77). A
// guest is nobody here (nil).
func CanMakeAdmin(p, target *Person) bool {
	return IsAdmin(p) && target != nil && !target.Inactive && !target.Teen && !target.Admin
}

// CanRemoveAdmin: an admin removes an admin, themselves included, but never
// the last one (R77). others counts the active admins besides target.
func CanRemoveAdmin(p, target *Person, others int) bool {
	return IsAdmin(p) && target != nil && target.Admin && others > 0
}
