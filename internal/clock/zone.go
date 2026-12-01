package clock

import (
	"errors"
	"time"
	_ "time/tzdata" // Include IANA zones in the static binary.
)

var ErrBadZone = errors.New("events: unknown time zone")

// LoadZone reads an IANA zone name. It refuses "" and "Local", which
// time.LoadLocation reads as UTC and as the server's own zone.
func LoadZone(name string) (*time.Location, error) {
	if name == "" || name == "Local" || len(name) > 64 {
		return nil, ErrBadZone
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, ErrBadZone
	}
	return loc, nil
}
