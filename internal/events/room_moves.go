package events

import (
	"cmp"
	"errors"

	"fold/internal/policy"
	"fold/internal/rooms"
	"fold/internal/write"
)

// Request the same calendar days in a new room or window. Keep the advertised
// schedule and bookings intact until an admin decides each occurrence.
func (c *Edit) requestWindows(tx *write.Tx, e Event, have []Row, plan Plan, r rooms.Room) error {
	sameDays := c.Pattern.Start[:10] == e.StartsLocal[:10] && c.Pattern.Repeat == e.Repeat &&
		c.Pattern.MonthWeek == e.MonthWeek && c.Pattern.Until == e.Until && len(plan.Cancel)+len(plan.Restore) == 0
	sameDetails := c.Title == e.Title && c.About == e.About && c.Seats == e.Seats && c.VideoURL == e.VideoURL &&
		c.FeeCents == e.FeeCents && c.FeeNote == e.FeeNote && c.Visibility == e.Visibility && (c.Remind == "" || c.Remind == e.Remind)
	if !r.Approval || r.Hidden || policy.IsAdmin(actor(tx)) || !sameDays || !sameDetails {
		return ErrRoomApproval
	}
	next := map[int64]Date{}
	for _, ch := range plan.Move {
		next[ch.ID] = ch.Date
	}
	requested := 0
	for _, d := range have {
		if d.Cancelled() || !d.StartsAt.After(tx.Now) || d.HasPlaceOverride && !d.NeedsRoom {
			continue
		}
		start, end := d.StartsAt, d.EndsAt
		if move, ok := next[d.ID]; ok {
			start, end = move.StartsAt, move.EndsAt
		}
		t, err := checkRoom(tx, r, c.Booking, cmp.Or(d.SeatLimit, e.Seats), start, end, d, false)
		if err != nil && !errors.Is(err, ErrRoomApproval) {
			return err
		}
		if err := hold(tx, e.ID, d.Day, d, t, false); err != nil {
			return err
		}
		requested++
	}
	if requested == 0 {
		return ErrRoomApproval
	}
	if _, err := tx.Exec("UPDATE room_requests SET series_start=?,series_minutes=?,extra_setup=?,extra_teardown=? WHERE event_id=? AND date_id IS NOT NULL AND reason=''", c.Pattern.Start, c.Pattern.Minutes, c.Booking.ExtraSetup, c.Booking.ExtraTeardown, e.ID); err != nil {
		return err
	}
	tx.Subject(e.UID)
	return requestNotice(tx, e.ID)
}

// A split decision remains a set of individual changes. A fully accepted
// series uses the new defaults for future dates as well.
func finishWindows(tx *write.Tx, e Event, r rooms.Room, start string, minutes, before, after int) error {
	var pending bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM room_requests WHERE event_id=? AND series_start IS NOT NULL AND starts_at>?)", e.ID, tx.Now.Unix()).Scan(&pending); err != nil || pending {
		return err
	}
	if _, err := tx.Exec(`UPDATE dates SET place_override=coalesce(place_override,?) WHERE event_id=? AND (starts_at<=? OR room_uid IS NOT ?)`, e.Place, e.ID, tx.Now.Unix(), r.UID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE events SET starts_local=?,minutes=?,room_uid=?,place=?,online=0,extra_setup=?,extra_teardown=?,room_approved=1,version=version+1,updated_at=? WHERE id=?`, start, minutes, r.UID, r.Name, before, after, tx.Now.Unix(), e.ID); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE dates SET place_override=NULL,custom_time=(substr(starts_local,12)<>? OR ends_at-starts_at<>?) WHERE event_id=? AND starts_at>? AND room_uid=? AND status='scheduled'`, start[11:], minutes*60, e.ID, tx.Now.Unix(), r.UID)
	return err
}
