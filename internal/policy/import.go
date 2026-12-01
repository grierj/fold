package policy

import "time"

// The people import (R74, R91): an admin brings the church's people in from
// a spreadsheet, sees what will happen to each row, and confirms.

// ImportsPerDay is how many people one admin may make members, each with a
// welcome email, by import in a day.
const ImportsPerDay = 2000

// CanImport: an admin imports people.
func CanImport(p *Person) bool { return IsAdmin(p) }

// What an import does with one row, decided when its preview is made.
const (
	ImportCreate  = "create"  // a new address: an active member
	ImportApprove = "approve" // a waiting account request: approved, an active member (R93)
	ImportAdmit   = "admit"   // a guest: an active member, keeping their answers (R93)
	ImportJoin    = "join"    // an active member: joins the listed groups they are not in
	ImportSame    = "same"    // an active member already in every listed group
	ImportLeave   = "leave"   // turned off, or an active member whose email bounces
	ImportRefuse  = "refuse"  // the row cannot be used
)

// ImportAccount is what the database says about a usable row's address.
type ImportAccount struct {
	Exists    bool
	Active    bool // an active member's account
	Teen      bool // the import is for adults only
	Waiting   bool // an account request waiting for approval
	Guest     bool
	Bouncing  bool // email to it hard bounced (R60)
	NewGroups int  // listed groups, still open, they are not an active member of
}

// ImportOutcome is what a usable row does: a new address becomes an
// account, a waiting request is approved and a guest becomes a member
// (R93), each whether or not their email bounces; an active member joins
// their groups; anyone else is left as they are. Nobody's name or address
// changes.
func ImportOutcome(a ImportAccount) string {
	switch {
	case !a.Exists:
		return ImportCreate
	case a.Teen:
		return ImportLeave
	case a.Waiting:
		return ImportApprove
	case a.Guest:
		return ImportAdmit
	case !a.Active || a.Bouncing:
		return ImportLeave
	case a.NewGroups == 0:
		return ImportSame
	}
	return ImportJoin
}

// ImportWelcomes: the outcomes that make someone an active member, each
// with one welcome email that names their groups (R92).
func ImportWelcomes(do string) bool {
	return do == ImportCreate || do == ImportApprove || do == ImportAdmit
}

// ImportStillDoes: confirming, and each batch after it, does what the
// preview listed for a row only while its address still calls for exactly
// that. Anything else is skipped, never turned into what nobody saw: an
// address taken since the preview is not then joined to groups.
func ImportStillDoes(previewed string, now ImportAccount) bool {
	return (ImportWelcomes(previewed) || previewed == ImportJoin) && ImportOutcome(now) == previewed
}

// ImportInto: a row joins a group only while it is open, as an admin's
// direct add (R32).
func ImportInto(p *Person, g Group) bool { return CanAddDirectly(p, g) && g.Status == GroupActive }

// ImportPreview is what a stored preview says about itself.
type ImportPreview struct {
	Found     bool
	OwnerID   int64
	Confirmed bool
	ExpiresAt time.Time
}

// UseImportPreview: only the admin who made a preview sees or confirms it,
// within its hour and until it is confirmed. To anyone else it does not
// exist.
func UseImportPreview(p *Person, v ImportPreview, now time.Time) bool {
	return CanImport(p) && v.Found && v.OwnerID == p.ID && !v.Confirmed && now.Before(v.ExpiresAt)
}
