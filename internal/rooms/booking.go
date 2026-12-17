package rooms

import (
	"context"

	"fold/internal/db"
	"fold/internal/policy"
)

// Choices is for an authorized event editor. It never returns hidden rooms
// to a non-admin, including in conflict suggestions.
func Choices(ctx context.Context, q db.Querier, p *policy.Person) ([]Room, error) {
	if !policy.CanChooseRoom(p, false) {
		return nil, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT uid,name,capacity,features,hidden,approval,setup_minutes,teardown_minutes,version
 FROM rooms WHERE retired=0 AND (hidden=0 OR ?) ORDER BY approval,capacity,name COLLATE NOCASE`, policy.CanChooseRoom(p, true))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Room
	for rows.Next() {
		var r Room
		if err := rows.Scan(&r.UID, &r.Name, &r.Capacity, &r.Features, &r.Hidden, &r.Approval, &r.Setup, &r.Teardown, &r.Version); err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

// Busy checks half-open intervals. Cancelled dates and deleted events no
// longer occupy space. Exclude only the date being changed.
func Busy(ctx context.Context, q db.Querier, t Timing, except int64) (bool, error) {
	var busy bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (
 SELECT 1 FROM room_slots WHERE room_uid=? AND (date_id IS NULL OR date_id<>?) AND busy_from < ? AND busy_until > ?)`,
		t.RoomUID, except, t.BusyUntil().Unix(), t.BusyFrom().Unix()).Scan(&busy)
	return busy, err
}
