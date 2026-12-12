package policy

import (
	"strings"
	"time"
)

// A person's own account: changing their email, and who is an admin.

// The links of an email change, one per step.
const (
	LinkEmailCurrent = "email_current" // to the address the account has: proves it is them
	LinkEmailNew     = "email_new"     // to the new address: confirms it
	LinkEmailUndo    = "email_undo"    // to the old address once changed: puts it back
)

// CanChangeEmail: a signed-in member changes their own address. A guest has no
// profile, and nobody changes another person's.
func CanChangeEmail(p *Person) bool { return p != nil && !p.Inactive }

// EmailStep: a link of an email change takes it a step on while its person
// is still an active member and the link is usable.
func EmailStep(p *Person, l Link, purpose string, now time.Time) bool {
	return CanChangeEmail(p) && LinkUsable(l, purpose, now)
}

// CanStartEmailChange: when someone's old inbox is gone, an admin who has
// checked who they are starts their change of email: for an active member who is
// not an admin. An admin's own, or another admin's, would let one admin take
// over an admin account; those go through the server (fold change-email).
func CanStartEmailChange(p, target *Person) bool {
	return IsAdmin(p) && CanChangeEmail(target) && !target.Admin && target.ID != p.ID
}

// CanMakeAdmin: an admin makes an active adult member an admin. A guest is
// nobody here (nil).
func CanMakeAdmin(p, target *Person) bool {
	return IsAdmin(p) && AdultMember(target) && !target.Admin
}

// CanRemoveAdmin: an admin removes an admin, themselves included, but never the
// last one. others counts the active admins besides target.
func CanRemoveAdmin(p, target *Person, others int) bool {
	return IsAdmin(p) && target != nil && target.Admin && others > 0
}

type Erasure struct {
	Self    bool // the person deleting their own account
	Fresh   bool // signed in just now, or for an admin their code given just now
	Account bool // the target is a member or a guest, turned off or not
	Admin   bool // the target's role
	// OtherAdmins counts the active admins besides the target; SoleLed the active
	// groups only the target leads.
	OtherAdmins, SoleLed int
}

// CanErase: a member deletes their own account, and an admin deletes a member's
// or a guest's, each just after proving it is them (Fresh). Never the last
// admin, and never while a group has nobody else to lead it. Another admin is
// removed as one first, which tells them.
func CanErase(p *Person, targetID int64, e Erasure) bool {
	if !e.Account || !e.Fresh || e.SoleLed > 0 || (e.Admin && e.OtherAdmins == 0) {
		return false
	}
	if e.Self {
		return p != nil && !p.Inactive && p.ID == targetID
	}
	return IsAdmin(p) && p.ID != targetID && !e.Admin
}

// NameConfirms: deleting your own account is confirmed by typing your name
// as the site has it, in any case.
func NameConfirms(typed, name string) bool {
	words := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	return words(name) != "" && strings.EqualFold(words(typed), words(name))
}
