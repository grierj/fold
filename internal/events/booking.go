package events

import (
	"cmp"
	"database/sql"
	"errors"
	"slices"
	"time"

	"fold/internal/policy"
	"fold/internal/rooms"
	"fold/internal/write"
)

type Booking struct {
	RoomUID                   string
	ExtraSetup, ExtraTeardown int
}

var (
	ErrSharedLimit  = errors.New("admin must adjust shared limits")
	ErrRoomClosed   = errors.New("room unavailable")
	ErrRoomBusy     = errors.New("room already booked")
	ErrRoomSmall    = errors.New("room capacity exceeded")
	ErrRoomApproval = errors.New("room needs admin approval")
	ErrRoomTime     = errors.New("invalid reservation window")
	ErrRoomGone     = errors.New("room no longer available")
)

func roomFor(tx *write.Tx, uid string) (rooms.Room, error) {
	var r rooms.Room
	err := tx.QueryRow(`SELECT uid,name,capacity,hidden,approval,setup_minutes,teardown_minutes,retired FROM rooms WHERE uid=?`, uid).
		Scan(&r.UID, &r.Name, &r.Capacity, &r.Hidden, &r.Approval, &r.Setup, &r.Teardown, &r.Retired)
	if errors.Is(err, sql.ErrNoRows) {
		return r, write.ErrNotAllowed
	}
	if err == nil && r.Retired {
		return r, ErrRoomGone
	}
	return r, err
}

func (in *Input) prepareRoom(tx *write.Tx, e Event) (rooms.Room, error) {
	b := in.Booking
	if b.RoomUID == "" {
		in.Booking = Booking{}
		if in.Online {
			in.Place = "Online"
		}
		return rooms.Room{}, nil
	}
	if _, err := extendClosures(tx); err != nil {
		return rooms.Room{}, err
	}
	r, err := roomFor(tx, b.RoomUID)
	same := e.Booking.RoomUID == b.RoomUID
	if !same && !policy.CanChooseRoom(actor(tx), r.Hidden) {
		return rooms.Room{}, write.ErrNotAllowed
	}
	if err != nil && !(same && errors.Is(err, ErrRoomGone)) {
		return rooms.Room{}, err
	}

	if in.Seats > r.Capacity && (!same || in.Seats != e.Seats) {
		return rooms.Room{}, ErrRoomSmall
	}
	in.Online = false
	in.Place = r.Name
	if same {
		in.Place = e.Place
	}
	return r, nil
}

func (in Input) saveRoom(tx *write.Tx, id int64) error {
	b := in.Booking
	if b.RoomUID != "" {
		tx.Subject(b.RoomUID)
	}
	_, err := tx.Exec("UPDATE events SET room_uid=?,extra_setup=?,extra_teardown=?,online=? WHERE id=?", nullable(b.RoomUID), b.ExtraSetup, b.ExtraTeardown, in.Online, id)
	return err
}

func (d Row) Reservation() rooms.Timing {
	return rooms.Timing{RoomUID: d.RoomUID, StartsAt: d.StartsAt, EndsAt: d.EndsAt, Setup: d.RoomSetup, Teardown: d.RoomTeardown}
}

func (d Row) covers(t rooms.Timing) bool {
	return !d.Cancelled() && d.RoomUID == t.RoomUID && t.BusyFrom().Unix() >= d.ApprovedFrom && t.BusyUntil().Unix() <= d.ApprovedUntil
}

// checkRoom runs inside the writer, including on restore, series extension,
// and when only the setup or teardown changed. An unchanged approved series
// authorizes its normal new dates, never an overlap.
func checkRoom(tx *write.Tx, r rooms.Room, b Booking, seats int, start, end time.Time, old Row, carry bool) (rooms.Timing, error) {
	if r.Retired {
		return rooms.Timing{}, ErrRoomGone
	}
	t, err := r.Reserve(start, end, b.ExtraSetup, b.ExtraTeardown)
	if err != nil {
		return t, ErrRoomTime
	}
	if !carry && !policy.IsAdmin(actor(tx)) {
		if r.Hidden && (old.Cancelled() || !old.Reservation().Covers(t)) {
			return t, write.ErrNotAllowed
		}

	}
	if seats > r.Capacity {
		return t, ErrRoomSmall
	}
	if old.ID != 0 {
		var going int
		if err := tx.QueryRow("SELECT count(*) FROM counted_answers WHERE date_id=? AND status='going'", old.ID).Scan(&going); err != nil {
			return t, err
		}
		if going > r.Capacity {
			return t, ErrRoomSmall
		}
	}
	busy, err := rooms.Busy(tx.Context(), tx, t, old.ID)
	if err != nil {
		return t, err
	}
	if busy {
		var count int
		var shareable bool
		if err := tx.QueryRow("SELECT count(*),coalesce(max(kind IN ('booking','hold')),0) FROM room_slots WHERE room_uid=? AND (date_id IS NULL OR date_id<>?) AND busy_from<? AND busy_until>?", r.UID, old.ID, t.BusyUntil().Unix(), t.BusyFrom().Unix()).Scan(&count, &shareable); err != nil {
			return t, err
		}
		if count != 1 || !shareable {
			return t, ErrRoomClosed
		}
		return t, ErrRoomBusy
	}
	if r.Approval && !carry && !policy.IsAdmin(actor(tx)) && !old.covers(t) {
		return t, ErrRoomApproval
	}
	return t, nil
}

func setRoom(tx *write.Tx, old Row, t rooms.Timing, capacity int) error {
	if err := clearShare(tx, old.ID); err != nil {
		return err
	}
	var from, until any
	if t.RoomUID != "" {
		from, until = t.BusyFrom().Unix(), t.BusyUntil().Unix()
		if old.covers(t) {
			from, until = old.ApprovedFrom, old.ApprovedUntil
		}
	}
	_, err := tx.Exec("UPDATE dates SET needs_room=0,room_uid=?,room_setup=?,room_teardown=?,room_capacity=?,approved_from=?,approved_until=? WHERE id=?", nullable(t.RoomUID), t.Setup, t.Teardown, nullable(capacity), from, until, old.ID)
	return err
}

func restoreRoom(tx *write.Tx, e Event, d Row, next Date) error {
	uid := e.Booking.RoomUID
	if d.NeedsRoom {
		if _, err := tx.Exec("UPDATE dates SET place_override=NULL WHERE id=?", d.ID); err != nil {
			return err
		}
	} else if d.HasPlaceOverride {
		uid = d.RoomUID
	}
	if uid == "" {
		return setRoom(tx, d, rooms.Timing{}, 0)
	}
	r, err := roomFor(tx, uid)
	if err != nil {
		return err
	}
	t, err := checkRoom(tx, r, e.Booking, cmp.Or(d.SeatLimit, e.Seats), next.StartsAt, next.EndsAt, d, false)
	if err != nil {
		return err
	}
	return setRoom(tx, d, t, r.Capacity)
}

// Existing published dates move together or the edit rolls back. A date
// with its own place follows the series clock but keeps its own room.
func changeRooms(tx *write.Tx, e Event, have []Row, in Input, room rooms.Room) error {
	if e.Booking.RoomUID == "" && in.Booking.RoomUID == "" && !slices.ContainsFunc(have, func(d Row) bool { return d.RoomUID != "" || d.NeedsRoom }) {
		return nil
	}

	after, err := stored(tx.Context(), tx, e.ID)
	if err != nil {
		return err
	}
	for i, d := range after {
		old := have[i]
		if d.Cancelled() || !old.StartsAt.After(tx.Now) {
			continue
		}
		uid := room.UID
		if d.NeedsRoom {
			if in.Place == e.Place && in.Online == e.Online && in.Booking.RoomUID == e.Booking.RoomUID {
				continue
			}
			if _, err := tx.Exec("UPDATE dates SET place_override=NULL WHERE id=?", d.ID); err != nil {
				return err
			}
		} else if d.HasPlaceOverride {
			uid = d.RoomUID
		}
		if uid == "" {
			if d.RoomUID != "" || d.NeedsRoom {
				if err := setRoom(tx, d, rooms.Timing{}, 0); err != nil {
					return err
				}
			}
			continue
		}
		sameTime := old.StartsAt.Equal(d.StartsAt) && old.EndsAt.Equal(d.EndsAt)
		sameExtras := in.Booking.ExtraSetup == e.Booking.ExtraSetup && in.Booking.ExtraTeardown == e.Booking.ExtraTeardown
		if !old.Cancelled() && old.RoomUID == uid && sameTime && (sameExtras || d.HasPlaceOverride) {
			if cmp.Or(d.SeatLimit, in.Seats) > d.RoomCapacity && in.Seats != e.Seats {
				return ErrRoomSmall
			}
			continue
		}
		r := room
		if uid != room.UID {
			r, err = roomFor(tx, uid)
			if err != nil {
				return err
			}
		}
		t, err := checkRoom(tx, r, in.Booking, cmp.Or(d.SeatLimit, in.Seats), d.StartsAt, d.EndsAt, old, false)
		if err != nil {
			return err
		}
		if err := setRoom(tx, old, t, r.Capacity); err != nil {
			return err
		}
	}
	return nil
}

func editDateRoom(tx *write.Tx, e Event, d Row, uid string, start, end time.Time, place string) (string, error) {
	if uid == "" {
		return place, setRoom(tx, d, rooms.Timing{}, 0)
	}
	if uid == d.RoomUID && start.Equal(d.StartsAt) && end.Equal(d.EndsAt) {
		if cmp.Or(d.SeatLimit, e.Seats) > d.RoomCapacity {
			return "", ErrRoomSmall
		}
		return d.EffectivePlace(e), nil
	}
	r, err := roomFor(tx, uid)
	if uid != d.RoomUID && !policy.CanChooseRoom(actor(tx), r.Hidden) {
		return "", write.ErrNotAllowed
	}
	if err != nil {
		return "", err
	}
	t, err := checkRoom(tx, r, e.Booking, cmp.Or(d.SeatLimit, e.Seats), start, end, d, false)
	if err != nil {
		return "", err
	}
	tx.Subject(uid)
	if uid == e.Booking.RoomUID {
		place = e.Place
	} else {
		place = r.Name
	}
	return place, setRoom(tx, d, t, r.Capacity)
}
