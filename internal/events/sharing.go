package events

import (
	"fold/internal/answers"
	"fold/internal/notices"
	"fold/internal/policy"
	"fold/internal/rooms"
	"fold/internal/write"
)

func clearShare(tx *write.Tx, id int64) error {
	_, err := tx.Exec("UPDATE dates SET shared_with=NULL WHERE shared_with=? OR (id=? AND shared_with IS NOT NULL)", id, id)
	return err
}
func validSplit(a, b, capacity int) bool {
	return a > 0 && b > 0 && policy.ValidSeats(a) && policy.ValidSeats(b) && a+b <= capacity
}
func checkSharedLimit(tx *write.Tx, d Row) error {
	var other int
	if err := tx.QueryRow("SELECT coalesce(max(seat_limit),0) FROM dates WHERE shared_with=?", d.ID).Scan(&other); err != nil {
		return err
	}
	if other > 0 && (!policy.CanManageRooms(actor(tx)) || !validSplit(d.SeatLimit, other, d.RoomCapacity)) {
		return ErrRoomSmall
	}
	return nil
}
func shareDates(tx *write.Tx, first, event int64, day string, a, b int) error {
	var second int64
	if err := tx.QueryRow("SELECT id FROM dates WHERE event_id=? AND day=?", event, day).Scan(&second); err != nil {
		return err
	}
	for _, s := range []struct {
		id, other int64
		limit     int
	}{{first, second, a}, {second, first, b}} {
		var going, cap int
		var uid string
		var eventID int64
		if err := tx.QueryRow(`SELECT d.uid,e.id,coalesce(e.seats,0),(SELECT count(*) FROM counted_answers WHERE date_id=d.id AND status='going') FROM dates d JOIN events e ON e.id=d.event_id WHERE d.id=?`, s.id).Scan(&uid, &eventID, &cap, &going); err != nil {
			return err
		}
		if s.limit < going || cap > 0 && s.limit > cap {
			return ErrRoomDecision
		}
		if _, err := tx.Exec("UPDATE dates SET shared_with=?,seat_limit=?,"+touched+" WHERE id=?", s.other, s.limit, tx.Now.Unix(), s.id); err != nil {
			return err
		}
		tx.Subject(uid)
		tx.Notify("date:" + uid)
		if err := rooms.NotifyManagers(tx, notices.New{EventID: eventID, DateID: s.id, Kind: notices.RoomShared}); err != nil {
			return err
		}
	}
	return answers.Settle(tx, []int64{first, second})
}
