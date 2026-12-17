package rooms

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"fold/internal/db"
	"fold/internal/notices"
	"fold/internal/policy"
	"fold/internal/settings"
	"fold/internal/write"
)

var ErrOccupied = errors.New("room has reservations")

const Unconfirmed = "Room to be confirmed"

type booking struct {
	UID, Title                  string
	id, event, start, end       int64
	sequence, replies           int
	move                        string
	started, immediate          bool
	room                        Room
	before, after, limit, going int
}

func groupBookings(ctx context.Context, q db.Querier, groupID int64, now time.Time) ([]booking, error) {
	rows, err := q.QueryContext(ctx, `SELECT d.uid,e.title,d.id,e.id,d.starts_at,d.ends_at,coalesce(d.room_uid,''),coalesce(r.setup_minutes,0),coalesce(r.teardown_minutes,0),coalesce(r.retired,1),coalesce(r.capacity,0),
 d.sequence,(SELECT count(*) FROM counted_answers a WHERE a.date_id=d.id AND a.status IN ('going','maybe','waiting')),
 coalesce((SELECT uid FROM room_requests WHERE date_id=d.id AND reason=''),''),
 e.extra_setup,e.extra_teardown,coalesce(d.seat_limit,e.seats,0),d.room_setup,d.room_teardown,
 (SELECT count(*) FROM counted_answers a WHERE a.date_id=d.id AND a.status='going')
 FROM dates d JOIN events e ON e.id=d.event_id LEFT JOIN rooms r ON r.uid=d.room_uid
 WHERE e.group_id=? AND e.status='active' AND d.status='scheduled' AND ((d.room_uid IS NOT NULL AND d.ends_at+60*d.room_teardown>?2) OR (d.needs_room AND d.starts_at>?2)) ORDER BY d.starts_at,d.id`, groupID, now.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []booking
	for rows.Next() {
		var b booking
		var setup, teardown int
		if err := rows.Scan(&b.UID, &b.Title, &b.id, &b.event, &b.start, &b.end, &b.room.UID, &b.room.Setup, &b.room.Teardown, &b.room.Retired, &b.room.Capacity, &b.sequence, &b.replies, &b.move, &b.before, &b.after, &b.limit, &setup, &teardown, &b.going); err != nil {
			return nil, err
		}
		// Already-started dates retain their original reservation window.
		if b.start <= now.Unix() {
			b.started = true
			b.room.Setup, b.room.Teardown = setup, teardown
			b.before, b.after = 0, 0
		}
		list = append(list, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return list, nil
}
func (b booking) recheck(ctx context.Context, q db.Querier, kept map[int64]Timing) (Timing, bool, error) {
	t, err := b.room.Reserve(time.Unix(b.start, 0), time.Unix(b.end, 0), b.before, b.after)
	unavailable := err != nil || b.room.Retired || !b.started && max(b.going, b.limit) > b.room.Capacity
	for _, prior := range kept {
		if t.Overlaps(prior) {
			unavailable = true
		}
	}
	if !unavailable {
		unavailable, err = Busy(ctx, q, t, b.id)
		if err != nil {
			return t, false, err
		}
	}
	return t, unavailable, nil
}

type Missing struct {
	UID, Title                  string
	Start, End                  time.Time
	Replies                     int
	Started, Pending, Immediate bool
	Options                     []Room
	index                       int
}

type Reactivation struct {
	Missing  []Missing
	Token    string
	bookings []booking
	kept     map[int64]Timing
	holds    []restoredHold
}

func Deadline(s settings.Settings) int {
	n, err := strconv.Atoi(s[settings.RoomDeadline])
	if err != nil || n < 1 {
		return 24
	}
	return n
}

// Recheck the archived group's reservations in order. A later booking must
// yield to one already kept, even though neither blocks the public grid yet.
func ReactivationPreview(ctx context.Context, q db.Querier, p *policy.Person, groupID int64, now time.Time) (Reactivation, error) {
	v := Reactivation{kept: map[int64]Timing{}}
	if !policy.CanManageRooms(p) {
		return v, write.ErrNotAllowed
	}
	s, err := settings.Load(ctx, q)
	if err != nil {
		return v, err
	}
	v.bookings, err = groupBookings(ctx, q, groupID, now)
	if err != nil {
		return v, err
	}
	var urgent []booking
	superseded := map[string]bool{}
	hours := Deadline(s)
	for i, b := range v.bookings {
		t, unavailable, err := b.recheck(ctx, q, v.kept)
		if err != nil {
			return v, err
		}
		if !unavailable {
			v.kept[b.id] = t
			continue
		}
		m := Missing{index: i, UID: b.UID, Title: b.Title, Start: time.Unix(b.start, 0), End: time.Unix(b.end, 0), Replies: b.replies, Started: b.started, Pending: b.move != "", Immediate: !b.started && b.start <= now.Unix()+int64(hours)*3600}
		if m.Immediate {
			v.bookings[i].immediate = true
			superseded[b.move] = true
			urgent = append(urgent, b)
		}
		v.Missing = append(v.Missing, m)
	}
	if len(urgent) > 0 {
		v.Token = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d/%#v/%d/%s", groupID, urgent, hours, s[settings.ChurchZone]))))
	}
	err = v.planHolds(ctx, q, groupID, now, superseded)
	return v, err
}

// Offer only rooms that fit, taking the group's own restored dates into account.
func (v *Reactivation) Alternatives(ctx context.Context, q db.Querier, p *policy.Person) error {
	if v.Token == "" {
		return nil
	}
	if !policy.CanManageRooms(p) {
		return write.ErrNotAllowed
	}
	list, err := Choices(ctx, q, p)
	if err != nil {
		return err
	}
	for i, m := range v.Missing {
		if !m.Immediate {
			continue
		}
		b := v.bookings[m.index]
		for _, r := range list {
			b.room = r
			t, busy, err := b.recheck(ctx, q, v.kept)
			if err != nil {
				return err
			}
			if !busy && !v.held(t) {
				v.Missing[i].Options = append(v.Missing[i].Options, r)
			}
		}
	}
	return nil
}

// Archived dates keep their prior room for rechecking but no longer block it.
func Archive(tx *write.Tx, groupID int64, confirmed bool) error {
	ids, err := db.Column[int64](tx.Query(`SELECT d.id FROM dates d JOIN events e ON e.id=d.event_id WHERE e.group_id=? AND e.status='active' AND d.status='scheduled' AND d.room_uid IS NOT NULL AND d.starts_at>?`, groupID, tx.Now.Unix()))
	if err != nil {
		return err
	}
	var pending bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM room_requests h JOIN events e ON e.id=h.event_id WHERE e.group_id=? AND e.status='active' AND h.starts_at>? AND h.reason='')", groupID, tx.Now.Unix()).Scan(&pending); err != nil {
		return err
	}
	if (len(ids) > 0 || pending) && !confirmed {
		return write.ErrNotAllowed
	}
	for _, id := range ids {
		if _, err := tx.Exec("UPDATE dates SET shared_with=NULL WHERE id=? OR shared_with=?", id, id); err != nil {
			return err
		}
	}
	return nil
}

// Restore while the group is still archived. The caller resolves urgent dates
// in the same write, after the group is active so normal booking checks apply.
func (v Reactivation) Restore(tx *write.Tx, groupID int64) ([]int64, error) {
	// A request that reached its start while archived can no longer be
	// approved. It must not block the room for the rest of its window.
	if _, err := tx.Exec(`UPDATE room_requests SET reason='The meeting started while the group was archived.'
 WHERE reason='' AND starts_at<=?1 AND ends_at+60*teardown>?1
 AND event_id IN (SELECT id FROM events WHERE group_id=?2 AND status='active')`, tx.Now.Unix(), groupID); err != nil {
		return nil, err
	}
	var settle, affected []int64
	for _, b := range v.bookings {
		if b.started {
			// Never revive an overlapping slot or change a meeting in progress.
			// Keep its location text, attendance and original calendar sequence.
			if _, kept := v.kept[b.id]; !kept {
				if _, err := tx.Exec("UPDATE dates SET room_uid=NULL,approved_from=NULL,approved_until=NULL WHERE id=?", b.id); err != nil {
					return nil, err
				}
			}
			continue
		}
		if t, ok := v.kept[b.id]; ok {
			if _, err := tx.Exec("UPDATE dates SET room_capacity=?,room_setup=?,room_teardown=?,approved_from=?,approved_until=? WHERE id=?", b.room.Capacity, t.Setup, t.Teardown, t.BusyFrom().Unix(), t.BusyUntil().Unix(), b.id); err != nil {
				return nil, err
			}
			if b.limit == 0 {
				settle = append(settle, b.id)
			}
			continue
		}
		if b.room.UID != "" {
			if err := Release(tx, b.id); err != nil {
				return nil, err
			}
		}
		if b.immediate {
			// Either decision supersedes a pending move. Don't revive it as a hold.
			if _, err := tx.Exec("DELETE FROM room_requests WHERE date_id=? AND reason=''", b.id); err != nil {
				return nil, err
			}
		} else if !slices.Contains(affected, b.event) {
			affected = append(affected, b.event)
		}
	}
	for _, id := range affected {
		if err := AlertManagers(tx, id); err != nil {
			return nil, err
		}
	}
	return settle, v.resumeHolds(tx)
}

// Release keeps the invitation and replies intact while a replacement is sought.
func Release(tx *write.Tx, id int64) error {
	if _, err := tx.Exec("UPDATE dates SET shared_with=NULL WHERE id=? OR shared_with=?", id, id); err != nil {
		return err
	}

	var uid string
	err := tx.QueryRow(`UPDATE dates SET room_uid=NULL,room_capacity=NULL,room_setup=0,room_teardown=0,approved_from=NULL,approved_until=NULL,
 needs_room=1,place_override=?,sequence=sequence+1,updated_at=? WHERE id=? RETURNING uid`, Unconfirmed, tx.Now.Unix(), id).Scan(&uid)
	if err == nil {
		tx.Notify("date:" + uid)
	}
	return err
}
func AlertManagers(tx *write.Tx, eventID int64) error {
	return NotifyManagers(tx, notices.New{Kind: notices.RoomNeeded, EventID: eventID})
}
func NotifyManagers(tx *write.Tx, n notices.New) error {
	eventID := n.EventID
	ids, err := db.Column[int64](tx.Query(`SELECT p.id FROM people p JOIN events e ON e.id=? WHERE p.status='active' AND
 (EXISTS (SELECT 1 FROM active_memberships m WHERE m.group_id=e.group_id AND m.person_id=p.id AND m.role='leader')
 OR (e.group_id IS NULL AND EXISTS (SELECT 1 FROM event_hosts h WHERE h.event_id=e.id AND h.person_id=p.id)))`, eventID))
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		ids, err = db.Column[int64](tx.Query("SELECT id FROM people WHERE status='active' AND is_admin=1"))
		if err != nil {
			return err
		}
	}
	for _, id := range ids {
		n.PersonID = id
		if err := notices.Add(tx, n); err != nil {
			return err
		}
	}
	return nil
}

type restoredHold struct {
	uid         string
	date, event int64
	timing      Timing
	unavailable bool
}

func (v Reactivation) held(t Timing) bool {
	return slices.ContainsFunc(v.holds, func(h restoredHold) bool { return !h.unavailable && t.Overlaps(h.timing) })
}

// Recheck pending requests in order after confirmed dates. Share requests
// don't reserve a slot. A move can overlap its own original booking.
func (v *Reactivation) planHolds(ctx context.Context, q db.Querier, groupID int64, now time.Time, superseded map[string]bool) error {
	rows, err := q.QueryContext(ctx, `SELECT h.uid,coalesce(h.date_id,0),h.event_id,h.starts_at,h.ends_at,h.room_uid,max(h.setup,r.setup_minutes),max(h.teardown,r.teardown_minutes),
 r.retired OR coalesce(h.seat_limit,e.seats,0)>r.capacity,h.partner IS NOT NULL
 FROM room_requests h JOIN events e ON e.id=h.event_id JOIN rooms r ON r.uid=h.room_uid
 WHERE e.group_id=? AND e.status='active' AND h.reason='' AND h.starts_at>? ORDER BY h.starts_at,h.uid`, groupID, now.Unix())
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var h restoredHold
		var start, end int64
		var share bool
		t := &h.timing
		if err := rows.Scan(&h.uid, &h.date, &h.event, &start, &end, &t.RoomUID, &t.Setup, &t.Teardown, &h.unavailable, &share); err != nil {
			return err
		}
		if superseded[h.uid] || share && !h.unavailable {
			continue
		}
		t.StartsAt, t.EndsAt = time.Unix(start, 0), time.Unix(end, 0)
		if !h.unavailable {
			h.unavailable, err = Busy(ctx, q, *t, h.date)
			if err != nil {
				return err
			}
			for id, other := range v.kept {
				if id != h.date && t.Overlaps(other) {
					h.unavailable = true
				}
			}
			h.unavailable = h.unavailable || v.held(*t)
		}
		v.holds = append(v.holds, h)
	}
	return rows.Err()
}

func (v Reactivation) resumeHolds(tx *write.Tx) error {
	for _, h := range v.holds {
		if h.unavailable {
			if _, err := tx.Exec("UPDATE room_requests SET reason='The room is no longer available.' WHERE uid=?", h.uid); err != nil {
				return err
			}
			if h.date == 0 {
				if _, err := tx.Exec("INSERT OR IGNORE INTO room_conflicts(event_id,day,starts_at,ends_at) SELECT event_id,day,starts_at,ends_at FROM room_requests WHERE uid=?", h.uid); err != nil {
					return err
				}
			}
			if err := NotifyManagers(tx, notices.New{EventID: h.event, Kind: notices.RoomDeclined}); err != nil {
				return err
			}
		} else if _, err := tx.Exec("UPDATE room_requests SET setup=?,teardown=? WHERE uid=?", h.timing.Setup, h.timing.Teardown, h.uid); err != nil {
			return err
		}
	}
	return nil
}

// EndSharing frees both halves when an event or its group is deleted. Leave
// each date's separate RSVP limit unchanged.
func EndSharing(tx *write.Tx, event, group int64) error {
	_, err := tx.Exec(`WITH gone AS (SELECT d.id FROM dates d JOIN events e ON e.id=d.event_id WHERE e.id=? OR e.group_id=?)
 UPDATE dates SET shared_with=NULL WHERE shared_with IS NOT NULL AND (id IN gone OR shared_with IN gone)`, event, group)
	return err
}
