package events

import (
	"context"
	"errors"
	"time"

	"fold/internal/db"
	"fold/internal/policy"
	"fold/internal/rooms"
	"fold/internal/write"
)

// Unresolved dates have no invitation. Only the event manager's page and
// the scheduler use this list. They stay here until a person resolves them.
func RoomConflicts(ctx context.Context, q db.Querier, eventID int64, now time.Time) ([]Date, error) {
	rows, err := q.QueryContext(ctx, "SELECT day,starts_at,ends_at FROM room_conflicts WHERE event_id=? AND starts_at>? ORDER BY day", eventID, now.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ds []Date
	for rows.Next() {
		var day string
		var start, end int64
		if err := rows.Scan(&day, &start, &end); err != nil {
			return nil, err
		}
		ds = append(ds, Date{Day: day, StartsAt: time.Unix(start, 0), EndsAt: time.Unix(end, 0)})
	}
	return ds, rows.Err()
}

// Unpublished exceptions are absent from PlanSeries. Keep existing exceptions
// out of both the added-date count and the cancellation notice decision.
func reconcileConflicts(tx *write.Tx, e Event, in Input, plan *Plan) error {
	if e.Booking.RoomUID == "" {
		return nil
	}
	rows, err := RoomConflicts(tx.Context(), tx, e.ID, time.Time{})
	if err != nil || len(rows) == 0 {
		return err
	}
	pending := map[string]Date{}
	for _, d := range rows {
		pending[d.Day] = d
	}
	keep := map[string]bool{}
	added := plan.Add[:0]
	for _, d := range plan.Add {
		old, ok := pending[d.Day]
		if ok && e.Booking == in.Booking && old.StartsAt.Equal(d.StartsAt) && !d.EndsAt.After(old.EndsAt) {
			keep[d.Day] = true
			if _, err := tx.Exec("UPDATE room_conflicts SET ends_at=? WHERE event_id=? AND day=?", d.EndsAt.Unix(), e.ID, d.Day); err != nil {
				return err
			}
		} else {
			added = append(added, d)
		}
	}
	plan.Add = added
	for day := range pending {
		if !keep[day] {
			if _, err := tx.Exec("DELETE FROM room_conflicts WHERE event_id=? AND day=?", e.ID, day); err != nil {
				return err
			}
		}
	}
	return nil
}

func addDates(tx *write.Tx, id int64, ds []Date, r rooms.Room, b Booking, seats int, repeat, carry, share bool) error {
	if b.RoomUID == "" {
		return insertDates(tx, id, ds)
	}
	conflicts, held := 0, 0
	for _, d := range ds {
		if !d.EndsAt.After(tx.Now) {
			if err := insertDates(tx, id, []Date{d}); err != nil {
				return err
			}
			continue
		}
		t, err := checkRoom(tx, r, b, seats, d.StartsAt, d.EndsAt, Row{Day: d.Day}, carry)
		if errors.Is(err, ErrRoomApproval) || share && !repeat && errors.Is(err, ErrRoomBusy) {
			if err := hold(tx, id, d.Day, Row{}, t, share && errors.Is(err, ErrRoomBusy)); err != nil {
				return err
			}
			held++
			continue
		}
		if repeat && (errors.Is(err, ErrRoomBusy) || errors.Is(err, ErrRoomClosed) || tx.Actor.IsSystem() && (errors.Is(err, ErrRoomSmall) || errors.Is(err, ErrRoomTime) || errors.Is(err, ErrRoomGone))) {
			if _, err := tx.Exec("INSERT INTO room_conflicts(event_id,day,starts_at,ends_at) VALUES(?,?,?,?)", id, d.Day, d.StartsAt.Unix(), d.EndsAt.Unix()); err != nil {
				return err
			}
			conflicts++
			continue
		}
		if err != nil {
			return err
		}
		if err := insertRoomDate(tx, id, d, t, r.Capacity, nil); err != nil {
			return err
		}
	}
	if held > 0 {
		if _, err := tx.Exec("UPDATE events SET room_approved=0 WHERE id=?", id); err != nil {
			return err
		}
		if err := requestNotice(tx, id); err != nil {
			return err
		}
	}
	if held == 0 && len(ds) > 0 && policy.IsAdmin(actor(tx)) {
		if _, err := tx.Exec("UPDATE events SET room_approved=1 WHERE id=?", id); err != nil {
			return err
		}
	}
	if conflicts > 0 {
		var published bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM dates WHERE event_id=? AND status='scheduled' AND starts_at>?)", id, tx.Now.Unix()).Scan(&published); err != nil {
			return err
		}
		if !published && held == 0 && !tx.Actor.IsSystem() {
			return ErrRoomBusy
		}
		return rooms.AlertManagers(tx, id)
	}
	return nil
}

func insertRoomDate(tx *write.Tx, id int64, d Date, t rooms.Timing, capacity int, place *string) error {
	if err := insertDates(tx, id, []Date{d}); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE dates SET room_uid=?,room_setup=?,room_teardown=?,room_capacity=?,approved_from=?,approved_until=?,place_override=? WHERE event_id=? AND day=?`,
		t.RoomUID, t.Setup, t.Teardown, capacity, t.BusyFrom().Unix(), t.BusyUntil().Unix(), place, id, d.Day)
	return err
}

func extendRooms(tx *write.Tx, e Event, ds []Date) (int64, error) {
	var add []Date
	for _, d := range ds {
		if !d.StartsAt.After(tx.Now) {
			continue
		}
		var exists bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM dates WHERE event_id=?1 AND day=?2 UNION ALL
 SELECT 1 FROM room_conflicts WHERE event_id=?1 AND day=?2 UNION ALL SELECT 1 FROM room_requests WHERE event_id=?1 AND day=?2)`, e.ID, d.Day).Scan(&exists); err != nil {
			return 0, err
		}
		if !exists {
			add = append(add, d)
		}
	}
	if len(add) == 0 {
		return 0, nil
	}
	r, err := roomFor(tx, e.Booking.RoomUID)
	if err != nil && !errors.Is(err, ErrRoomGone) {
		return 0, err
	}
	return int64(len(add)), addDates(tx, e.ID, add, r, e.Booking, e.Seats, true, e.RoomApproved, false)
}

// ResolveRoom publishes just the selected missing occurrence. Recreate its
// local time from the current pattern, never from client-supplied timestamps.
type ResolveRoom struct {
	Requested              *bool
	EventUID, Day, RoomUID string
	Version                int64
}

func (ResolveRoom) Action() string { return "event.room" }
func (c ResolveRoom) Apply(tx *write.Tx) error {
	e, _, err := target(tx, c.EventUID)
	if err != nil {
		return err
	}
	if c.Version != e.Version {
		return write.ErrConflict
	}
	d, found, err := e.FutureDateOn(c.Day, tx.Now)
	if err != nil {
		return err
	}
	if !found {
		return ErrDateGone
	}
	n, err := tx.ExecCount("DELETE FROM room_conflicts WHERE event_id=? AND day=?", e.ID, d.Day)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrDateGone
	}
	r, err := roomFor(tx, c.RoomUID)
	if !policy.CanChooseRoom(actor(tx), r.Hidden) {
		return write.ErrNotAllowed
	}
	if err != nil {
		return err
	}
	t, err := checkRoom(tx, r, e.Booking, e.Seats, d.StartsAt, d.EndsAt, Row{Day: d.Day}, false)
	if _, delErr := tx.Exec("DELETE FROM room_requests WHERE event_id=? AND day=? AND reason<>''", e.ID, d.Day); delErr != nil {
		return delErr
	}
	if errors.Is(err, ErrRoomApproval) {
		if c.Requested != nil {
			*c.Requested = true
		}
		if err := hold(tx, e.ID, d.Day, Row{}, t, false); err != nil {
			return err
		}
		return requestNotice(tx, e.ID)
	}
	if err != nil {
		return err
	}
	var place *string
	if r.UID != e.Booking.RoomUID {
		place = &r.Name
	}
	tx.Subject(e.UID)
	tx.Subject(r.UID)
	tx.Detail("day", d.Day)
	return insertRoomDate(tx, e.ID, d, t, r.Capacity, place)
}
