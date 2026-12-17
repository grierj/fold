package rooms

import (
	"time"

	"fold/internal/answers"
	"fold/internal/write"
)

// CapacityConflict names only the dates the room admin needs to review.
// No attendee identities are needed.
type CapacityConflict struct {
	UID, Title   string
	Hold         bool
	Start        time.Time
	Going, Limit int
}

type CapacityError struct{ Dates []CapacityConflict }

func (*CapacityError) Error() string { return "future bookings exceed room capacity" }

const futureBookings = ` FROM dates d JOIN events e ON e.id=d.event_id
 LEFT JOIN groups g ON g.id=e.group_id
 WHERE d.room_uid=? AND d.status='scheduled' AND d.starts_at>?
 AND e.status='active' AND (g.id IS NULL OR g.status='active')`

// resize runs under Save's admin check and in the same transaction as
// the room edit. Keep explicit limits and the original reservation times.
func resize(tx *write.Tx, r Room, oldCapacity int) error {
	rows, err := tx.Query(`SELECT d.id,d.uid,e.title,d.starts_at,coalesce(d.seat_limit,e.seats,0)+coalesce((SELECT seat_limit FROM dates WHERE id=d.shared_with),0),
 (SELECT count(*) FROM counted_answers a WHERE (a.date_id=d.id OR a.date_id=d.shared_with) AND a.status='going'),0`+futureBookings+`
 UNION ALL SELECT 0,e.uid,e.title,h.starts_at,coalesce(h.seat_limit,e.seats,0),
 (SELECT count(*) FROM counted_answers WHERE date_id=h.date_id AND status='going'),1
 FROM room_requests h JOIN events e ON e.id=h.event_id LEFT JOIN groups g ON g.id=e.group_id
 WHERE h.room_uid=? AND h.starts_at>? AND h.reason='' AND h.partner IS NULL AND e.status='active' AND (g.id IS NULL OR g.status='active')
 ORDER BY 4`, r.UID, tx.Now.Unix(), r.UID, tx.Now.Unix())
	if err != nil {
		return err
	}
	defer rows.Close()
	var blocked CapacityError
	var settle []int64
	for rows.Next() {
		var id, at int64
		var d CapacityConflict
		if err := rows.Scan(&id, &d.UID, &d.Title, &at, &d.Limit, &d.Going, &d.Hold); err != nil {
			return err
		}
		if d.Going > r.Capacity || d.Limit > r.Capacity {
			d.Start = time.Unix(at, 0)
			blocked.Dates = append(blocked.Dates, d)
		}
		if !d.Hold && d.Limit == 0 {
			if r.Capacity > oldCapacity {
				settle = append(settle, id)
			}
			tx.Notify("date:" + d.UID)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(blocked.Dates) > 0 {
		return &blocked
	}
	if _, err := tx.Exec("UPDATE dates SET room_capacity=? WHERE id IN (SELECT d.id"+futureBookings+")", r.Capacity, r.UID, tx.Now.Unix()); err != nil {
		return err
	}
	return answers.Settle(tx, settle)
}
