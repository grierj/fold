package events

import (
	"time"

	"fold/internal/clock"
	"fold/internal/policy"
)

func (e Event) FutureDateOn(day string, now time.Time) (Date, bool, error) {
	loc, err := clock.LoadZone(e.Zone)
	if err != nil {
		return Date{}, false, err
	}
	dates, err := Ahead(e.Pattern(), loc, now)
	if err != nil {
		return Date{}, false, err
	}
	for _, d := range dates {
		if d.Day == day && d.StartsAt.After(now) {
			return d, true, nil
		}
	}
	return Date{}, false, nil
}

// Change puts a stored date onto new times.
type Change struct {
	ID   int64
	Date Date
}

// Plan is what a series edit does to the stored dates.
type Plan struct {
	Move    []Change // scheduled dates onto their new times
	Cancel  []int64  // scheduled dates the new repeat no longer makes
	Restore []Change // dates the series cancelled that it makes again
	Add     []Date   // days no row has yet
}

// PlanSeries edits a series onto its future dates (DEC-91, DEC-161). A date
// that has started is history and is never touched. Dates are matched by the
// day the repeat puts them on, so a date keeps its row, and in time its
// answers, while its clock moves. A day gets a new row only when no row has
// it at all, past or cancelled.
func PlanSeries(stored []Row, next []Date, now time.Time) Plan {
	byDay := make(map[string]Date, len(next))
	for _, d := range next {
		byDay[d.Day] = d
	}
	have := make(map[string]bool, len(stored))
	var p Plan
	for _, s := range stored {
		have[s.Day] = true
		if !s.StartsAt.After(now) {
			continue
		}
		d, still := byDay[s.Day]
		switch s.Cancellation {
		case policy.DateScheduled:
			if !still {
				p.Cancel = append(p.Cancel, s.ID)
			} else if !s.CustomTime && (!s.StartsAt.Equal(d.StartsAt) || !s.EndsAt.Equal(d.EndsAt) || s.StartsLocal != d.StartsLocal || s.Moved != d.Moved) {
				p.Move = append(p.Move, Change{s.ID, d})
			}
		case policy.DateCancelledBySeries:
			if still {
				p.Restore = append(p.Restore, Change{s.ID, d})
			}
		case policy.DateCancelledByPerson:
			// Only the restore command brings back a date cancelled by hand (DEC-91).
		}
	}
	for _, d := range next {
		if !have[d.Day] && d.StartsAt.After(now) {
			p.Add = append(p.Add, d)
		}
	}
	return p
}
