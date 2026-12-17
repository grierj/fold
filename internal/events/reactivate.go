package events

import (
	"strconv"

	"fold/internal/groups"
	"fold/internal/write"
)

// ReactivateGroup resolves each imminent date explicitly. A failed choice
// rolls back the status change, reservations and notices together.
type ReactivateGroup struct {
	UID, Confirm string
	Decisions    map[string]string
}

func (ReactivateGroup) Action() string { return "group.unarchive" }
func (c ReactivateGroup) Apply(tx *write.Tx) error {
	missing, err := groups.Reactivate(tx, c.UID, c.Confirm)
	if err != nil {
		return err
	}
	var cancelled, moved int
	for _, m := range missing {
		if !m.Immediate {
			continue
		}
		d, e, _, err := dateTarget(tx, m.UID)
		if err != nil {
			return err
		}
		switch uid := c.Decisions[m.UID]; uid {
		case "":
			return ErrCancelConsent
		case "cancel":
			if err := cancelUnplaced(tx, d, e); err != nil {
				return err
			}
			cancelled++
		default:
			if err := replaceRoom(tx, d, e, uid); err != nil {
				return err
			}
			moved++
		}
	}
	if cancelled+moved > 0 {
		tx.Detail("cancelled", strconv.Itoa(cancelled))
		tx.Detail("reassigned", strconv.Itoa(moved))
	}
	return nil
}
