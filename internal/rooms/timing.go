package rooms

import (
	"errors"
	"time"
)

// Timing is a snapshot for one date, whether held or confirmed. Only a new
// reservation or a change to its times uses the room's current minimums.
// Approving a hold uses the saved timing as-is.
type Timing struct {
	RoomUID          string
	StartsAt, EndsAt time.Time // advertised event times
	Setup, Teardown  int       // total reserved minutes on each side
}

// MaxMinutes bounds conversion to a time.Duration without wrapping.
const MaxMinutes = int((1<<63 - 1) / time.Minute)

func validMinutes(n int) bool { return n >= 0 && n <= MaxMinutes }

// Reserve adds the organizer's extra time to each room minimum. The resulting
// totals stay fixed even when the room is edited later.
func (r Room) Reserve(start, end time.Time, extraSetup, extraTeardown int) (Timing, error) {
	if !start.Before(end) || !validMinutes(r.Setup) || !validMinutes(r.Teardown) ||
		extraSetup < 0 || extraTeardown < 0 || extraSetup > MaxMinutes-r.Setup || extraTeardown > MaxMinutes-r.Teardown {
		return Timing{}, errors.New("invalid room reservation times")
	}
	return Timing{RoomUID: r.UID, StartsAt: start, EndsAt: end, Setup: r.Setup + extraSetup, Teardown: r.Teardown + extraTeardown}, nil
}

func (t Timing) BusyFrom() time.Time  { return t.StartsAt.Add(-time.Duration(t.Setup) * time.Minute) }
func (t Timing) BusyUntil() time.Time { return t.EndsAt.Add(time.Duration(t.Teardown) * time.Minute) }

// Overlaps permits the next group to start setup when cleanup ends.
func (t Timing) Overlaps(other Timing) bool {
	return t.RoomUID == other.RoomUID && t.BusyFrom().Before(other.BusyUntil()) && other.BusyFrom().Before(t.BusyUntil())
}

// Covers reports whether a prior approval covers the whole new reservation.
// Availability and capacity still need checking.
func (t Timing) Covers(next Timing) bool {
	return t.RoomUID == next.RoomUID && !next.BusyFrom().Before(t.BusyFrom()) && !next.BusyUntil().After(t.BusyUntil())
}
