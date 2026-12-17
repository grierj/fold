package events

import (
	"context"
	"strconv"

	"fold/internal/db"
	"fold/internal/notices"
	"fold/internal/policy"
	"fold/internal/rooms"
	"fold/internal/settings"
	"fold/internal/write"
)

const JobRoomSummary = "rooms.summary"

type roomSummary struct{}

func (roomSummary) Action() string { return JobRoomSummary }
func (roomSummary) Upkeep()        {}
func (roomSummary) Apply(tx *write.Tx) error {
	ids, err := db.Column[int64](tx.Query(`SELECT DISTINCT event_id FROM room_attention WHERE lost=1 AND starts_at>? ORDER BY event_id`, tx.Now.Unix()))
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := rooms.AlertManagers(tx, id); err != nil {
			return err
		}
	}
	var pending bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM room_attention WHERE lost=0 AND starts_at>?)", tx.Now.Unix()).Scan(&pending); err != nil {
		return err
	}
	if pending || len(ids) > 0 {
		return notices.ToAdmins(tx, notices.New{Kind: notices.RoomQueue})
	}
	return nil
}
func RoomSummary(e *write.Executor) write.Handler {
	return func(ctx context.Context, _ write.Job) error { return e.Run(ctx, write.System(), roomSummary{}) }
}

const JobRoomDeadlines = "rooms.deadlines"

type SaveDeadline struct{ Hours int }

func (SaveDeadline) Action() string { return "room.deadline" }
func (c SaveDeadline) Apply(tx *write.Tx) error {
	if !policy.CanManageRooms(actor(tx)) {
		return write.ErrNotAllowed
	}
	if c.Hours <= 0 || c.Hours > rooms.MaxMinutes/60 {
		return ErrClosure
	}
	return settings.Save(tx, settings.RoomDeadline, strconv.Itoa(c.Hours))
}

type deadlines struct{}

func (deadlines) Action() string { return JobRoomDeadlines }
func (deadlines) Upkeep()        {}
func (deadlines) Apply(tx *write.Tx) error {
	if !tx.Actor.IsSystem() {
		return write.ErrNotAllowed
	}
	s, err := settings.Load(tx.Context(), tx)
	if err != nil {
		return err
	}
	ids, err := db.Column[string](tx.Query(`SELECT d.uid FROM dates d JOIN events e ON e.id=d.event_id LEFT JOIN groups g ON g.id=e.group_id WHERE d.needs_room AND d.status='scheduled' AND d.starts_at>? AND d.starts_at<=? AND e.status='active' AND (g.id IS NULL OR g.status='active') ORDER BY d.id`, tx.Now.Unix(), tx.Now.Unix()+int64(rooms.Deadline(s))*3600))
	if err != nil {
		return err
	}
	for _, uid := range ids {
		d, e, err := DateByUID(tx.Context(), tx, uid)
		if err != nil {
			return err
		}
		if err := cancelUnplaced(tx, d, e); err != nil {
			return err
		}
	}
	return nil
}
func cancelUnplaced(tx *write.Tx, d Row, e Event) error {
	if !policy.CanCancelDate(tx.Actor.IsSystem() || policy.CanManageRooms(actor(tx)), d.State(tx.Now)) {
		return ErrDateGone
	}
	g, _, err := groupOf(tx, e.GroupID)
	if err != nil {
		return err
	}
	if err := cancelDate(tx, d.ID, policy.DateCancelledByPerson); err != nil {
		return err
	}
	tx.Notify("date:"+d.UID, "attendance:"+d.UID)
	list, err := signedUp(tx.Context(), tx, e, g, "d.id=?", d.ID)
	if err != nil {
		return err
	}
	return tell(tx, audience(list, e, g, e.Visibility, 0, notices.DateCancelled))
}
func RoomDeadlines(e *write.Executor) write.Handler {
	return func(ctx context.Context, _ write.Job) error { return e.Run(ctx, write.System(), deadlines{}) }
}
