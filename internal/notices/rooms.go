package notices

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"fold/internal/clock"
	"fold/internal/db"
	"fold/internal/people"
)

func roomQueue(ctx context.Context, q db.Querier, r Reader, n Notice) (Notice, bool, error) {
	if !r.Admin || r.Guest {
		return n, false, nil
	}
	var requests, lost int
	err := q.QueryRowContext(ctx, `SELECT count(*)-coalesce(sum(lost),0),coalesce(sum(lost),0) FROM room_attention WHERE starts_at>?`, r.Now.Unix()).Scan(&requests, &lost)
	n.Subject = "Rooms need your attention"
	n.Text = fmt.Sprintf("Pending room requests (%d) · Published dates needing a room (%d)", requests, lost)
	n.Href = "/admin/rooms/requests"
	return n, requests+lost > 0, err
}
func roomDecision(ctx context.Context, q db.Querier, r Reader, x row, n Notice, title string) (Notice, bool, error) {
	var allowed bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events e LEFT JOIN groups g ON g.id=e.group_id WHERE e.id=? AND (g.id IS NULL OR g.status='active') AND
 (? OR (g.id IS NULL AND EXISTS(SELECT 1 FROM event_hosts WHERE event_id=e.id AND person_id=?))
 OR EXISTS(SELECT 1 FROM active_memberships WHERE group_id=g.id AND person_id=? AND role='leader')))`, x.event.Int64, r.Admin, r.ID, r.ID).Scan(&allowed)
	if err != nil || !allowed || r.Guest {
		return n, false, err
	}
	switch x.kind {
	case RoomApproved:
		n.Text, n.Subject = "Your room request for "+title+" was approved.", "Room approved"
	case RoomDeclined:
		n.Text, n.Subject = "Your room request for "+title+" was declined. See the reason and other available rooms.", "Room request declined"
	case RoomShared:
		var start, end int64
		var room, zone, name string
		err := q.QueryRowContext(ctx, `SELECT max(d.starts_at-60*d.room_setup,o.starts_at-60*o.room_setup),min(d.ends_at+60*d.room_teardown,o.ends_at+60*o.room_teardown),r.name,e.zone,
 coalesce((SELECT p.name FROM people p WHERE p.status='active' AND (EXISTS(SELECT 1 FROM active_memberships m WHERE m.group_id=e.group_id AND m.role='leader' AND m.person_id=p.id) OR EXISTS(SELECT 1 FROM event_hosts h WHERE h.event_id=e.id AND h.person_id=p.id) OR p.is_admin=1 AND p.id=e.created_by) ORDER BY p.id LIMIT 1),'')
 FROM dates d JOIN dates o ON o.id=d.shared_with AND o.shared_with=d.id JOIN events e ON e.id=o.event_id JOIN rooms r ON r.uid=d.room_uid
 WHERE d.id=? AND d.event_id=? AND e.status='active'`, x.date.Int64, x.event.Int64).Scan(&start, &end, &room, &zone, &name)
		if errors.Is(err, sql.ErrNoRows) {
			return n, false, nil
		}
		if err != nil {
			return n, false, err
		}
		loc, err := clock.LoadZone(zone)
		if err != nil {
			return n, false, err
		}
		n.Text = fmt.Sprintf("You’re sharing %s with %s for %s from %s to %s (%s).", room, people.Shown(name), title, time.Unix(start, 0).In(loc).Format("Jan 2, 3:04 pm"), time.Unix(end, 0).In(loc).Format("Jan 2, 3:04 pm"), zone)
		n.Subject = "Room sharing approved"
	}
	return n, true, nil
}
