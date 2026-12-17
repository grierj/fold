package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"fold/internal/accounts"
	"fold/internal/events"
	"fold/internal/people"
	"fold/internal/write"
)

const queuePath = "/admin/rooms/requests"

type roomBatch struct {
	Event, Title, Partner string
	Dates                 []Choice
	Reason, First, Second Field
	Approve, Decline      Button
}
type queueData struct {
	Requests              []roomBatch
	Lost                  []LinkButton
	Problem, Status, Zone string
}

func (a *App) roomQueue(w http.ResponseWriter, r *http.Request) {
	var d queueData
	now := a.clock.Now()
	f, ok := a.adminPage(w, r, func(q *sql.Tx, f *pageFacts) error {
		loc := churchZone(*f)
		d.Zone = loc.String()
		rows, err := q.QueryContext(r.Context(), `SELECT h.uid,e.uid,e.title,h.starts_at-h.setup*60,h.ends_at+h.teardown*60,r.name,r.capacity,coalesce(p.title,''),coalesce(who.name,''),org.name,
 coalesce(h.seat_limit,e.seats,0),coalesce((SELECT count(*) FROM counted_answers WHERE date_id=h.date_id AND status='going'),0)
 FROM room_requests h JOIN events e ON e.id=h.event_id JOIN people org ON org.id=e.created_by JOIN rooms r ON r.uid=h.room_uid LEFT JOIN events p ON p.id=h.partner LEFT JOIN people who ON who.id=p.created_by
 LEFT JOIN groups g ON g.id=e.group_id WHERE h.reason='' AND h.starts_at>? AND e.status='active' AND (g.id IS NULL OR g.status='active') ORDER BY e.id,h.partner,h.starts_at`, now.Unix())
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var uid, event, title, room, partner, other, organizer string
			var start, end int64
			var cap, limit, going int
			if err := rows.Scan(&uid, &event, &title, &start, &end, &room, &cap, &partner, &other, &organizer, &limit, &going); err != nil {
				return err
			}
			if n := len(d.Requests); n == 0 || d.Requests[n-1].Event != event || partner != "" || d.Requests[n-1].Partner != "" {
				if partner != "" {
					partner += " · " + people.Shown(other)
				}
				d.Requests = append(d.Requests, roomBatch{Event: event, Title: title + " · " + people.Shown(organizer), Partner: partner,
					Reason:  Field{ID: "reason-" + uid, Name: "reason", Label: "Reason", Hint: "Required for a decline or for approving sharing.", MaxLength: events.MaxReason, Rows: 2},
					First:   Field{ID: "first-" + uid, Name: "first_limit", Type: "number", Label: "Seats for the original event"},
					Second:  Field{ID: "second-" + uid, Name: "second_limit", Type: "number", Label: "Seats for the new event"},
					Approve: Button{Name: "decision", Value: "approve", Kind: "primary", Label: "Approve selected"},
					Decline: Button{Name: "decision", Value: "decline", Kind: "danger-outline", Label: "Decline selected"}})
			}
			b := &d.Requests[len(d.Requests)-1]
			hint := fmt.Sprintf("%s · %d seats · %d going", room, cap, going)
			if limit > 0 {
				hint += fmt.Sprintf(" · RSVP limit %d", limit)
			}
			b.Dates = append(b.Dates, Choice{ID: "req-" + uid, Name: "request", Type: "checkbox", Value: uid, Label: span(time.Unix(start, 0), time.Unix(end, 0), loc, now), Hint: hint, Checked: r.Method == "GET" || slices.Contains(r.PostForm["request"], uid)})
		}
		if err := rows.Err(); err != nil {
			return err
		}
		lost, err := q.QueryContext(r.Context(), `SELECT d.uid,e.title,d.starts_at FROM dates d JOIN events e ON e.id=d.event_id LEFT JOIN groups g ON g.id=e.group_id WHERE d.needs_room AND d.status='scheduled' AND e.status='active' AND (g.id IS NULL OR g.status='active') AND d.starts_at>? ORDER BY d.starts_at`, now.Unix())
		if err != nil {
			return err
		}
		defer lost.Close()
		for lost.Next() {
			var uid, title string
			var start int64
			if err := lost.Scan(&uid, &title, &start); err != nil {
				return err
			}
			d.Lost = append(d.Lost, LinkButton{Label: title + " · " + time.Unix(start, 0).In(loc).Format("Jan 2, 3:04 pm"), Href: "/dates/" + uid + "/edit", Kind: "secondary"})
		}
		return lost.Err()
	})
	if !ok {
		return
	}
	status := http.StatusOK
	if r.URL.Query().Get("done") == "saved" {
		d.Status = "Saved."
	}
	if r.Method == "POST" {
		first, _ := strconv.Atoi(r.PostFormValue("first_limit"))
		second, _ := strconv.Atoi(r.PostFormValue("second_limit"))
		cmd := events.DecideRoom{Requests: r.PostForm["request"], Decision: r.PostFormValue("decision"), Reason: r.PostFormValue("reason"), First: first, Second: second}
		err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), cmd)
		switch {
		case err == nil:
			http.Redirect(w, r, queuePath+"?done=saved", http.StatusSeeOther)
			return
		case errors.Is(err, write.ErrNotAllowed), errors.Is(err, write.ErrSignedOut):
			a.notFound(w, r)
			return
		case errors.Is(err, events.ErrRoomDecision):
			d.Problem = "Select dates and give a reason for declining or sharing. For sharing, set two limits that fit the room, existing RSVPs and each event’s limit."
		case errors.Is(err, write.ErrConflict), roomProblem(err) != "":
			d.Problem = "Check availability, capacity and the original booking before deciding. Approve the original request first if it’s still pending."
		default:
			a.serverError(w, r, err)
			return
		}
		for i := range d.Requests {
			b := &d.Requests[i]
			for _, v := range b.Dates {
				if v.Checked {
					b.First.Value = r.PostFormValue("first_limit")
					b.Second.Value = r.PostFormValue("second_limit")
					b.Reason.Value = cmd.Reason
				}
			}
		}
		status = http.StatusUnprocessableEntity
	}
	f.Data = d
	a.render(w, r, status, "room_requests", "", f.page)
}

type requestStatus struct {
	When, Room, Reason, Edit, Alternatives string
	NeedsRoom                              bool
}

func requestedRooms(ctx context.Context, q *sql.Tx, f *eventFacts, now time.Time) ([]requestStatus, error) {
	rows, err := q.QueryContext(ctx, `SELECT h.starts_at,h.ends_at,r.name,h.reason,coalesce(d.uid,''),coalesce(d.needs_room,0),coalesce(h.seat_limit,0) FROM room_requests h JOIN rooms r ON r.uid=h.room_uid LEFT JOIN dates d ON d.id=h.date_id WHERE h.event_id=? AND h.starts_at>? ORDER BY h.starts_at`, f.event.ID, now.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []requestStatus
	for rows.Next() {
		var v requestStatus
		var start, end int64
		var limit int
		if err := rows.Scan(&start, &end, &v.Room, &v.Reason, &v.Edit, &v.NeedsRoom, &limit); err != nil {
			return nil, err
		}
		v.When = span(time.Unix(start, 0), time.Unix(end, 0), mustZone(f.event.Zone), now)
		if v.Reason != "" {
			loc := churchZone(f.pageFacts)
			from, to := time.Unix(start, 0).In(loc), time.Unix(end, 0).In(loc)
			params := url.Values{"date": {from.Format(events.DayLayout)}}
			if from.Format(events.DayLayout) == to.Format(events.DayLayout) {
				params.Set("from", from.Format("15:04"))
				params.Set("to", to.Format("15:04"))
			}
			if limit == 0 {
				limit = f.event.Seats
			}
			if limit > 0 {
				params.Set("capacity", strconv.Itoa(limit))
			}
			v.Alternatives = "/rooms?" + params.Encode()
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
