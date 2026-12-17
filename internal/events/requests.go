package events

import (
	"cmp"
	"database/sql"
	"errors"
	"strings"
	"time"

	"fold/internal/answers"
	"fold/internal/clock"
	"fold/internal/db"
	"fold/internal/notices"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/rooms"
	"fold/internal/write"
)

func requestNotice(tx *write.Tx, id int64) error {
	return notices.ToAdmins(tx, notices.New{Kind: notices.RoomQueue, EventID: id})
}

// A sharing request names the one booking or hold it would overlap.
// Checking again at approval prevents an override transferring to a stranger.
func partner(tx *write.Tx, t rooms.Timing, confirmed bool) (int64, int64, error) {
	var count, event, date int64
	var kind string
	err := tx.QueryRow(`SELECT count(*),coalesce(max(event_id),0),coalesce(max(date_id),0),coalesce(max(kind),'')
 FROM room_slots WHERE room_uid=? AND busy_from<? AND busy_until>?`, t.RoomUID, t.BusyUntil().Unix(), t.BusyFrom().Unix()).Scan(&count, &event, &date, &kind)
	if err != nil {
		return 0, 0, err
	}
	if count != 1 || kind != "booking" && (confirmed || kind != "hold") {
		return 0, 0, ErrRoomBusy
	}
	return event, date, nil
}
func hold(tx *write.Tx, id int64, day string, d Row, t rooms.Timing, share bool) error {
	if !t.StartsAt.After(tx.Now) {
		return ErrPastStart
	}
	var other int64
	if share {
		var err error
		other, _, err = partner(tx, t, false)
		if err != nil {
			return err
		}
		if other == id {
			return ErrRoomBusy
		}
	}
	tx.Subject(t.RoomUID)
	_, err := tx.Exec(`INSERT INTO room_requests(uid,event_id,day,date_id,room_uid,starts_at,ends_at,setup,teardown,seat_limit,partner)
 VALUES(?,?,?,?,?,?,?,?,?,?,?)`, people.NewUID(), id, day, nullable(d.ID), t.RoomUID, t.StartsAt.Unix(), t.EndsAt.Unix(), t.Setup, t.Teardown, nullable(d.SeatLimit), nullable(other))
	return err
}
func requestMove(tx *write.Tx, e Event, d Row, t rooms.Timing) error {
	if _, err := tx.Exec("DELETE FROM room_requests WHERE date_id=?", d.ID); err != nil {
		return err
	}
	if err := hold(tx, e.ID, d.Day, d, t, false); err != nil {
		return err
	}
	tx.Subject(e.UID)
	return requestNotice(tx, e.ID)
}

// Unchanged requests survive unrelated edits. A changed schedule replaces
// unpublished requests in the same transaction as its availability checks.
func reconcileRequests(tx *write.Tx, e Event, in Input, plan *Plan) error {
	if e.Booking != in.Booking || e.Pattern() != in.Pattern {
		_, err := tx.Exec("DELETE FROM room_requests WHERE event_id=?", e.ID)
		return err
	}
	if e.Seats != in.Seats {
		var over bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM room_requests h JOIN rooms r ON r.uid=h.room_uid WHERE h.event_id=? AND h.reason='' AND h.starts_at>? AND coalesce(h.seat_limit,?)>r.capacity)", e.ID, tx.Now.Unix(), in.Seats).Scan(&over); err != nil {
			return err
		}
		if over {
			return ErrRoomSmall
		}
	}
	days, err := db.Column[string](tx.Query("SELECT day FROM room_requests WHERE event_id=? AND reason='' AND date_id IS NULL", e.ID))
	if err != nil {
		return err
	}
	skip := map[string]bool{}
	for _, day := range days {
		skip[day] = true
	}
	kept := plan.Add[:0]
	for _, d := range plan.Add {
		if !skip[d.Day] {
			kept = append(kept, d)
		}
	}
	plan.Add = kept
	return nil
}

var ErrRoomDecision = errors.New("check room request details")

type DecideRoom struct {
	Requests         []string
	Decision, Reason string
	First, Second    int
}

func (DecideRoom) Action() string { return "room.decide" }
func (c DecideRoom) Apply(tx *write.Tx) error {
	if !policy.CanManageRooms(actor(tx)) {
		return write.ErrNotAllowed
	}
	c.Reason = strings.TrimSpace(c.Reason)
	if len(c.Requests) == 0 || len([]rune(c.Reason)) > MaxReason || c.Decision != "approve" && (c.Decision != "decline" || c.Reason == "") {
		return ErrRoomDecision
	}
	tx.Detail("decision", c.Decision)
	if c.Reason != "" {
		tx.Text(c.Reason)
	}
	var seen = map[int64]bool{}
	for _, uid := range c.Requests {
		var event, date, other, start, end int64
		var day string
		var series string
		var limit, minutes, before, after int
		var t rooms.Timing
		err := tx.QueryRow(`SELECT event_id,day,coalesce(date_id,0),room_uid,starts_at,ends_at,setup,teardown,coalesce(partner,0),coalesce(seat_limit,0),coalesce(series_start,''),coalesce(series_minutes,0),coalesce(extra_setup,0),coalesce(extra_teardown,0)
 FROM room_requests WHERE uid=? AND reason='' AND starts_at>?`, uid, tx.Now.Unix()).Scan(&event, &day, &date, &t.RoomUID, &start, &end, &t.Setup, &t.Teardown, &other, &limit, &series, &minutes, &before, &after)
		if errors.Is(err, sql.ErrNoRows) {
			return write.ErrConflict
		}
		if err != nil {
			return err
		}
		t.StartsAt, t.EndsAt = time.Unix(start, 0), time.Unix(end, 0)
		e, err := ByID(tx.Context(), tx, event)
		if err != nil {
			return err
		}
		if _, _, err := check(tx, e); err != nil {
			return err
		}
		tx.Subject(e.UID)
		tx.Subject(t.RoomUID)
		tx.Subject(uid)
		kind := notices.RoomApproved
		if c.Decision == "decline" {
			if _, err := tx.Exec("UPDATE room_requests SET reason=? WHERE uid=?", c.Reason, uid); err != nil {
				return err
			}
			if date == 0 {
				if _, err := tx.Exec("INSERT OR IGNORE INTO room_conflicts(event_id,day,starts_at,ends_at) VALUES(?,?,?,?)", event, day, start, end); err != nil {
					return err
				}
			}
			kind = notices.RoomDeclined
		} else {
			if _, err := tx.Exec("DELETE FROM room_requests WHERE uid=?", uid); err != nil {
				return err
			}
			if err := c.confirm(tx, e, day, date, other, t, limit); err != nil {
				return err
			}
			if series != "" {
				r, err := roomFor(tx, t.RoomUID)
				if err != nil {
					return err
				}
				if err := finishWindows(tx, e, r, series, minutes, before, after); err != nil {
					return err
				}
			}
			if other != 0 {
				continue
			}
		}
		if !seen[event] {
			if err := rooms.NotifyManagers(tx, notices.New{EventID: event, Kind: kind}); err != nil {
				return err
			}
			seen[event] = true
		}
	}
	return nil
}
func (c DecideRoom) confirm(tx *write.Tx, e Event, day string, date, other int64, t rooms.Timing, limit int) error {
	r, err := roomFor(tx, t.RoomUID)
	if err != nil {
		return err
	}
	var first int64
	if other != 0 {
		if c.Reason == "" || len(c.Requests) != 1 || date != 0 {
			return ErrRoomDecision
		}
		id, d, err := partner(tx, t, true)
		if err != nil {
			return err
		}
		if id != other {
			return write.ErrConflict
		}
		if !validSplit(c.First, c.Second, r.Capacity) {
			return ErrRoomDecision
		}
		first, limit = d, c.Second
	} else if busy, err := rooms.Busy(tx.Context(), tx, t, date); err != nil {
		return err
	} else if busy {
		return ErrRoomBusy
	}
	if cmp.Or(limit, e.Seats) > r.Capacity {
		return ErrRoomSmall
	}
	if date != 0 {
		return confirmMove(tx, e, date, t, r, limit)
	}
	d, found, err := e.FutureDateOn(day, tx.Now)
	if err != nil {
		return err
	}
	if !found || !d.StartsAt.Equal(t.StartsAt) || !d.EndsAt.Equal(t.EndsAt) {
		return write.ErrConflict
	}
	var place *string
	if r.UID != e.Booking.RoomUID {
		place = &r.Name
	}
	if err := insertRoomDate(tx, e.ID, d, t, r.Capacity, place); err != nil {
		return err
	}
	if first != 0 {
		return shareDates(tx, first, e.ID, day, c.First, c.Second)
	}
	if place == nil {
		_, err = tx.Exec("UPDATE events SET room_approved=1 WHERE id=?", e.ID)
	}
	return err
}

func confirmMove(tx *write.Tx, e Event, id int64, t rooms.Timing, r rooms.Room, limit int) error {
	d, err := DateByID(tx.Context(), tx, id)
	if err != nil {
		return err
	}
	if d.Cancelled() || !d.StartsAt.After(tx.Now) {
		return write.ErrConflict
	}
	var going int
	if err := tx.QueryRow("SELECT count(*) FROM counted_answers WHERE date_id=? AND status='going'", id).Scan(&going); err != nil {
		return err
	}
	// A lower event limit never displaces existing replies. Only a newly
	// imposed date limit or the physical capacity can prevent this move.
	if going > r.Capacity || limit > 0 && limit != d.SeatLimit && going > limit {
		return ErrRoomSmall
	}
	loc, err := clock.LoadZone(e.Zone)
	if err != nil {
		return err
	}
	if err := setRoom(tx, d, t, r.Capacity); err != nil {
		return err
	}
	var place any
	if e.Booking.RoomUID != r.UID {
		place = r.Name
	}
	local := t.StartsAt.In(loc).Format(WallLayout)
	custom := local[11:] != e.StartsLocal[11:] || t.EndsAt.Sub(t.StartsAt) != time.Duration(e.Minutes)*time.Minute
	if _, err := tx.Exec(`UPDATE dates SET starts_at=?,ends_at=?,starts_local=?,custom_time=?,place_override=?,seat_limit=?,`+touched+` WHERE id=?`, t.StartsAt.Unix(), t.EndsAt.Unix(), local, custom, place, nullable(limit), tx.Now.Unix(), id); err != nil {
		return err
	}
	tx.Notify("date:" + d.UID)
	tx.Subject(d.UID)
	_, g, err := check(tx, e)
	if err != nil {
		return err
	}
	kind := notices.LocationChanged
	moved := !t.StartsAt.Equal(d.StartsAt) || !t.EndsAt.Equal(d.EndsAt)
	if moved {
		kind = notices.TimeAndPlaceChanged
	}
	if moved || d.RoomUID != r.UID {
		list, err := signedUp(tx.Context(), tx, e, g, "d.id=?", id)
		if err != nil {
			return err
		}
		if err := tell(tx, audience(list, e, g, e.Visibility, tx.Actor.Person.ID, kind)); err != nil {
			return err
		}
	}
	return answers.Settle(tx, []int64{id})
}
