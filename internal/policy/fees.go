package policy

const (
	FeeUnpaid       = "unpaid"
	FeePaid         = "paid"
	FeeWaived       = "waived"
	MaxFeeCents     = 1_000_000
	MaxFeeNote      = 200
	MaxFeeEntryNote = 200
)

func ValidFeeStatus(status string) bool {
	return status == FeeUnpaid || status == FeePaid || status == FeeWaived
}

// Zero means the event has no fee. An amount entered must be positive.
func ValidFeeCents(cents int) bool { return cents >= 0 && cents <= MaxFeeCents }

// Fees belong to the event, with no date or time restriction.
func CanManageFees(p *Person, e Event, g Group, r Rel) bool {
	return RunsAttendance(p, e, g, r)
}

func CanMarkFee(personStatus string) bool {
	return personStatus == "active" || personStatus == "guest"
}

// The viewer already has access to the invitation or a working manage link.
func CanSeeOwnFee(going bool, status string) bool {
	return going || status == FeePaid || status == FeeWaived
}
