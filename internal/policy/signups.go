package policy

const (
	MaxSlotNeeded    = 1000
	MaxClaimQuantity = 100
	MaxSlotsPerDate  = 50
	MaxSignupTitle   = 120
	MaxSignupNote    = 500
	MaxSlotTitle     = 100
	MaxSlotNote      = 200
	MaxClaimNote     = 200
	MaxOfflineName   = 100
)

func ValidSlotNeeded(n int) bool    { return n >= 0 && n <= MaxSlotNeeded }
func ValidClaimQuantity(n int) bool { return n >= 1 && n <= MaxClaimQuantity }

// SlotHasRoom counts items. A zero limit leaves the slot open to any quantity
// a person can claim. For an edit, claimed excludes the claim being changed.
func SlotHasRoom(needed, claimed, qty int) bool {
	return ValidClaimQuantity(qty) && (needed == 0 || claimed+qty <= needed)
}

func CanManageSignups(manages bool, d DateState) bool {
	return manages && !d.Started && d.Cancellation == DateScheduled
}

func CanClaimSignup(p *Person, e Event, dateVisibility string, g Group, r Rel, cancelled, ended bool) bool {
	return CanAnswer(p, e, dateVisibility, g, r, cancelled, ended)
}

func GuestCanClaimSignup(e Event, dateVisibility string, g Group, cancelled, ended bool) bool {
	return GuestCanAnswer(e, dateVisibility, g, cancelled, ended)
}

func CanEditOwnClaim(p *Person, isGuest, owns bool, e Event, dateVisibility string, g Group, r Rel, cancelled, ended bool) bool {
	if isGuest {
		return owns && GuestCanClaimSignup(e, dateVisibility, g, cancelled, ended)
	}
	return owns && CanClaimSignup(p, e, dateVisibility, g, r, cancelled, ended)
}

func CanRemoveSignupClaim(manages, started bool) bool { return manages && !started }

func CanSeeClaimNames(p *Person, e Event, dateVisibility string, g Group, r Rel) bool {
	return CanSeeAttendeeNames(p, e, dateVisibility, g, r)
}

// Visitors who can see a date may read dish notes even when names are hidden.
func CanSeeAnonymousClaimNotes(p *Person, e Event, dateVisibility string, g Group, r Rel) bool {
	return CanSeeDate(p, e, dateVisibility, g, r)
}

func CanFindSignupPeople(p *Person, e Event, g Group, r Rel, d DateState) bool {
	return CanManageSignups(CanManageEvent(p, e, g, r), d)
}
