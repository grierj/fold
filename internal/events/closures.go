package events

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"fold/internal/clock"
	"fold/internal/db"
	"fold/internal/notices"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/rooms"
	"fold/internal/settings"
	"fold/internal/write"
)

var ErrClosure = errors.New("check closure details")
var ErrOverlapConsent = errors.New("started meeting needs acknowledgment")
var ErrCancelConsent = errors.New("cancellation needs confirmation")

type Closure struct {
	Pattern Pattern
	Rooms   []string
	All     bool
	Release string // remove this one booking without blocking the room
}
type Affected struct {
	UID, Event, Title, Room, RoomUID, Day string
	Start, End, BusyUntil                 int64
	Sequence, Answers                     int
	Move                                  string
	Started, Hold, Immediate              bool
}
type Preview struct {
	Affected    []Affected
	Token, Zone string
	Hours       int
	dates       []Date
}

// Materialize through the furthest date a new series can currently create,
// including time beyond its last occurrence for setup and cleanup.
func closureDates(p Pattern, loc *time.Location, now time.Time) ([]Date, error) {
	return Expand(p, loc, now.In(loc).AddDate(2, HorizonMonths, 14))
}
func (c Closure) Preview(ctx context.Context, q db.Querier, p *policy.Person, now time.Time) (Preview, error) {
	var v Preview
	if !policy.CanManageRooms(p) {
		return v, write.ErrNotAllowed
	}
	s, err := settings.Load(ctx, q)
	if err != nil {
		return v, err
	}
	v.Hours = rooms.Deadline(s)
	v.Zone = s[settings.ChurchZone]
	loc, err := clock.LoadZone(v.Zone)
	if err != nil {
		return v, err
	}
	if c.Release == "" {
		if c.All == (len(c.Rooms) > 0) || CheckStart(c.Pattern, loc, now) != nil {
			return v, ErrClosure
		}
		for _, uid := range c.Rooms {
			var exists bool
			if err := q.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM rooms WHERE uid=? AND retired=0)", uid).Scan(&exists); err != nil {
				return v, err
			}
			if !exists {
				return v, write.ErrNotAllowed
			}
		}
		ds, err := closureDates(c.Pattern, loc, now)
		if err != nil {
			return v, ErrClosure
		}
		for _, d := range ds {
			if d.EndsAt.After(now) {
				v.dates = append(v.dates, d)
			}
		}
		if len(v.dates) == 0 {
			return v, ErrClosure
		}
	}
	rows, err := q.QueryContext(ctx, `SELECT d.uid,e.uid,e.title,r.name,r.uid,d.day,d.starts_at,d.ends_at,d.room_setup,d.room_teardown,d.sequence,0,(SELECT count(*) FROM counted_answers WHERE date_id=d.id AND status IN ('going','maybe','waiting')),coalesce((SELECT uid FROM room_requests WHERE date_id=d.id AND reason=''),'')
 FROM dates d JOIN events e ON e.id=d.event_id JOIN rooms r ON r.uid=d.room_uid LEFT JOIN groups g ON g.id=e.group_id
 WHERE d.status='scheduled' AND d.ends_at+60*d.room_teardown>?1 AND e.status='active' AND (g.id IS NULL OR g.status='active')
 UNION ALL SELECT h.uid,e.uid,e.title,r.name,r.uid,h.day,h.starts_at,h.ends_at,h.setup,h.teardown,0,1,0,''
 FROM room_requests h JOIN events e ON e.id=h.event_id JOIN rooms r ON r.uid=h.room_uid LEFT JOIN groups g ON g.id=e.group_id
 WHERE h.reason='' AND h.ends_at+60*h.teardown>?1 AND e.status='active' AND (g.id IS NULL OR g.status='active') ORDER BY 7,12 DESC,1`, now.Unix())
	if err != nil {
		return v, err
	}
	defer rows.Close()
	for rows.Next() {
		var a Affected
		var setup, teardown int64
		if err := rows.Scan(&a.UID, &a.Event, &a.Title, &a.Room, &a.RoomUID, &a.Day, &a.Start, &a.End, &setup, &teardown, &a.Sequence, &a.Hold, &a.Answers, &a.Move); err != nil {
			return v, err
		}
		a.BusyUntil = a.End + 60*teardown
		a.Started = a.Start <= now.Unix()
		if c.Release != "" {
			if a.Started || a.Hold || a.UID != c.Release {
				continue
			}
		} else if !c.All && !slices.Contains(c.Rooms, a.RoomUID) || !slices.ContainsFunc(v.dates, func(d Date) bool { return d.StartsAt.Unix() < a.BusyUntil && d.EndsAt.Unix() > a.Start-60*setup }) {
			continue
		}
		a.Immediate = !a.Started && !a.Hold && a.Start <= now.Unix()+int64(v.Hours)*3600
		v.Affected = append(v.Affected, a)
	}
	if err := rows.Err(); err != nil {
		return v, err
	}
	if c.Release != "" && len(v.Affected) == 0 {
		return v, write.ErrNotAllowed
	}
	v.Token = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%#v/%#v/%d/%s", c, v.Affected, v.Hours, v.Zone))))
	return v, nil
}

type CloseRooms struct {
	Closure
	Confirm             string
	Replace             map[string]string
	Cancel, Acknowledge bool
}

func (CloseRooms) Action() string { return "room.close" }
func (c CloseRooms) Apply(tx *write.Tx) error {
	v, err := c.Preview(tx.Context(), tx, actor(tx), tx.Now)
	if err != nil {
		return err
	}
	if v.Token != c.Confirm {
		return write.ErrConflict
	}
	if slices.ContainsFunc(v.Affected, func(a Affected) bool { return a.Started && !a.Hold }) {
		if !c.Acknowledge {
			return ErrOverlapConsent
		}
		tx.Detail("acknowledged_overlap", "yes")
	}
	if c.Release == "" {
		uid := people.NewUID()
		tx.Subject(uid)
		list := c.Rooms
		if c.All {
			list = []string{""}
		}
		for _, room := range list {
			id, err := tx.InsertID("INSERT INTO room_closures(uid,room_uid,starts_local,minutes,repeat,until,zone) VALUES(?,?,?,?,?,?,?)", uid, nullable(room), c.Pattern.Start, c.Pattern.Minutes, c.Pattern.Repeat, c.Pattern.Until, v.Zone)
			if err != nil {
				return err
			}
			if _, err := saveIntervals(tx, id, v.dates, 0); err != nil {
				return err
			}
		}
	}
	alert := map[int64]bool{}
	// Release holds first so moving a published date cannot leave an orphan.
	for _, a := range v.Affected {
		if !a.Hold {
			continue
		}
		var event int64
		if err := tx.QueryRow("UPDATE room_requests SET reason='The room is closed at this time.' WHERE uid=? RETURNING event_id", a.UID).Scan(&event); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO room_conflicts(event_id,day,starts_at,ends_at) SELECT event_id,day,starts_at,ends_at FROM room_requests WHERE uid=? AND date_id IS NULL`, a.UID); err != nil {
			return err
		}
		if !alert[event] {
			if err := rooms.NotifyManagers(tx, notices.New{EventID: event, Kind: notices.RoomDeclined}); err != nil {
				return err
			}
			alert[event] = true
		}
	}
	clear(alert)
	for _, a := range v.Affected {
		if a.Hold || a.Started {
			continue
		}
		d, e, _, err := dateTarget(tx, a.UID)
		if err != nil {
			return err
		}
		tx.Subject(d.UID)
		if uid := c.Replace[a.UID]; uid != "" {
			if uid == a.RoomUID {
				return ErrRoomBusy
			}
			if err := replaceRoom(tx, d, e, uid); err != nil {
				return err
			}
		} else if a.Immediate {
			if !c.Cancel {
				return ErrCancelConsent
			}
			if err := cancelUnplaced(tx, d, e); err != nil {
				return err
			}
		} else {
			if err := rooms.Release(tx, d.ID); err != nil {
				return err
			}
			if !alert[e.ID] {
				if err := rooms.AlertManagers(tx, e.ID); err != nil {
					return err
				}
				alert[e.ID] = true
			}
		}
	}
	tx.Detail("affected", strconv.Itoa(len(v.Affected)))
	return nil
}

func replaceRoom(tx *write.Tx, d Row, e Event, uid string) error {
	r, err := roomFor(tx, uid)
	if err != nil {
		return err
	}
	t, err := checkRoom(tx, r, e.Booking, cmp.Or(d.SeatLimit, e.Seats), d.StartsAt, d.EndsAt, d, false)
	if err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM room_requests WHERE date_id=? AND reason=''", d.ID); err != nil {
		return err
	}
	return confirmMove(tx, e, d.ID, t, r, d.SeatLimit)
}

func saveIntervals(tx *write.Tx, id int64, dates []Date, after int64) (int64, error) {
	var added int64
	for _, d := range dates {
		if d.StartsAt.Unix() <= after || !d.EndsAt.After(tx.Now) {
			continue
		}
		if _, err := tx.Exec("INSERT INTO closure_dates(closure_id,starts_at,ends_at) VALUES(?,?,?)", id, d.StartsAt.Unix(), d.EndsAt.Unix()); err != nil {
			return 0, err
		}
		added++
	}
	return added, nil
}
func extendClosures(tx *write.Tx) (int64, error) {
	ids, err := db.Column[int64](tx.Query("SELECT id FROM room_closures WHERE repeat<>'once'"))
	if err != nil {
		return 0, err
	}
	var added int64
	for _, id := range ids {
		var p Pattern
		var zone string
		var last int64
		if err := tx.QueryRow("SELECT starts_local,minutes,repeat,until,zone,(SELECT max(starts_at) FROM closure_dates WHERE closure_id=c.id) FROM room_closures c WHERE id=?", id).Scan(&p.Start, &p.Minutes, &p.Repeat, &p.Until, &zone, &last); err != nil {
			return 0, err
		}
		loc, err := clock.LoadZone(zone)
		if err != nil {
			continue
		}
		if p.Until != "" && p.Until < tx.Now.In(loc).Format(DayLayout) {
			continue
		}
		// Resume on the last materialized day, retaining the original wall time
		// even if clocks skipped that hour on the most recent occurrence.
		if len(p.Start) != len(WallLayout) {
			continue
		}
		p.Start = time.Unix(last, 0).In(loc).Format(DayLayout) + p.Start[10:]
		ds, err := closureDates(p, loc, tx.Now)
		if err != nil {
			continue
		}
		n, err := saveIntervals(tx, id, ds, last)
		if err != nil {
			return 0, err
		}
		added += n
	}
	return added, nil
}

type Reopen struct{ UID string }

func (Reopen) Action() string { return "room.reopen" }
func (c Reopen) Apply(tx *write.Tx) error {
	if !policy.CanManageRooms(actor(tx)) {
		return write.ErrNotAllowed
	}
	n, err := tx.ExecCount("DELETE FROM room_closures WHERE uid=?", c.UID)
	if err != nil {
		return err
	}
	if n == 0 {
		return write.ErrNotAllowed
	}
	tx.Subject(c.UID)
	return nil
}
