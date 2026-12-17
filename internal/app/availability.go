package app

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"fold/internal/events"
	"fold/internal/policy"
	"fold/internal/rooms"
)

type roomBlock struct {
	X, Width          int
	When, Title, Link string
}
type roomRow struct {
	Label, Features string
	Blocks          []roomBlock
}
type availability struct {
	Day, From, To, Capacity Field
	Features                []Choice
	Zone, Problem, Heading  string
	Ticks, MobileTicks      []string
	Rows                    []roomRow
	Followup                []LinkButton
}

func roomFeatures(list []rooms.Room, wanted []string) []Choice {
	var names []string
	for _, room := range list {
		for _, name := range strings.Split(room.Features, "; ") {
			if name != "" && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	slices.Sort(names)
	var out []Choice
	for i, name := range names {
		out = append(out, Choice{ID: fmt.Sprintf("feature-%d", i), Name: "feature", Label: name, Value: name, Type: "checkbox", Checked: slices.Contains(wanted, name)})
	}
	return out
}
func lacking(r rooms.Room, wanted []string) []string {
	var missing []string
	for _, name := range wanted {
		if !slices.Contains(strings.Split(r.Features, "; "), name) {
			missing = append(missing, name)
		}
	}
	return missing
}
func (a *App) getAvailability(w http.ResponseWriter, r *http.Request) {
	var f pageFacts
	var d availability
	var allowed bool
	ctx := r.Context()
	err := a.reader.Read(ctx, func(q *sql.Tx) error {
		var err error
		f, err = a.load(ctx, r, q)
		if err != nil || f.session == nil {
			return err
		}
		id := f.session.Person.ID
		var manages bool
		if err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_memberships m JOIN groups g ON g.id=m.group_id WHERE g.status='active' AND m.role='leader' AND m.person_id=?
 UNION ALL SELECT 1 FROM event_hosts h JOIN events e ON e.id=h.event_id WHERE h.person_id=? AND e.status='active' AND e.group_id IS NULL)`, id, id).Scan(&manages); err != nil {
			return err
		}
		p := viewerFacts(f.session)
		allowed = policy.CanBrowseRooms(p, manages)
		if !allowed {
			return nil
		}
		list, err := rooms.Choices(ctx, q, p)
		if err != nil {
			return err
		}
		d.Followup, err = roomFollowup(ctx, q, p, a.clock.Now())
		if err != nil {
			return err
		}
		loc := churchZone(f)
		params := r.URL.Query()
		d.Zone = loc.String()
		field := func(k, label, kind string) Field {
			return Field{ID: k, Name: k, Label: label, Type: kind, Value: params.Get(k)}
		}
		d.Day = field("date", "Date", "date")
		d.From = field("from", "From", "time")
		d.To = field("to", "To", "time")
		d.Capacity = field("capacity", "Minimum capacity", "number")
		d.Features = roomFeatures(list, params["feature"])
		if d.Day.Value == "" {
			d.Day.Value = a.clock.Now().In(loc).Format(events.DayLayout)
		}
		day, err := time.ParseInLocation(events.DayLayout, d.Day.Value, loc)
		if err != nil {
			d.Problem = "Choose a date."
			return nil
		}
		tomorrow := day.AddDate(0, 0, 1)
		d.Heading = longDay(day)
		for i := range 8 {
			label := day.Add(tomorrow.Sub(day) * time.Duration(i) / 8).Format("3:04pm")
			d.Ticks = append(d.Ticks, label)
			if i%2 == 0 {
				d.MobileTicks = append(d.MobileTicks, label)
			}
		}
		seats, err := strconv.Atoi(d.Capacity.Value)
		if d.Capacity.Value != "" && (err != nil || seats < 0) {
			d.Problem = "Enter a minimum capacity of zero or more."
			return nil
		}
		var start, end time.Time
		if d.From.Value != "" || d.To.Value != "" {
			parse := func(s string) time.Time {
				if len(s) == 8 {
					s = s[:5]
				}
				hm, err := time.Parse("15:04", s)
				if err != nil {
					return time.Time{}
				}
				v, _, _ := events.Resolve(day.Year(), day.Month(), day.Day(), hm.Hour(), hm.Minute(), loc)
				return v
			}
			start, end = parse(d.From.Value), parse(d.To.Value)
			if start.IsZero() || !end.After(start) {
				d.Problem = "Choose a start and a later end time on this day."
				return nil
			}
		}
		for _, room := range list {
			if room.Capacity < seats || len(lacking(room, params["feature"])) != 0 {
				continue
			}
			if !start.IsZero() {
				t, err := room.Reserve(start, end, 0, 0)
				if err != nil {
					return err
				}
				busy, err := rooms.Busy(ctx, q, t, 0)
				if err != nil {
					return err
				}
				if busy {
					continue
				}
			}
			blocks, err := scheduleBlocks(ctx, q, p, id, room.UID, day, tomorrow)
			if err != nil {
				return err
			}
			d.Rows = append(d.Rows, roomRow{roomLabel(room), room.Features, blocks})
		}
		return nil
	})
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if !allowed {
		a.hidden(w, r, f)
		return
	}
	f.Data = d
	a.render(w, r, http.StatusOK, "availability", "", f.page)
}

func scheduleBlocks(ctx context.Context, q *sql.Tx, p *policy.Person, id int64, room string, day, tomorrow time.Time) ([]roomBlock, error) {
	rows, err := q.QueryContext(ctx, `SELECT s.busy_from,s.busy_until,coalesce(e.uid,''),coalesce(e.title,''),e.group_id IS NULL,
 EXISTS(SELECT 1 FROM active_memberships m WHERE m.person_id=? AND m.group_id=e.group_id AND m.role='leader'),
 EXISTS(SELECT 1 FROM event_hosts h WHERE h.person_id=? AND h.event_id=e.id),s.kind
 FROM room_slots s LEFT JOIN events e ON e.id=s.event_id WHERE s.room_uid=? AND s.busy_from<? AND s.busy_until>? ORDER BY s.busy_from`, id, id, room, tomorrow.Unix(), day.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type block struct {
		roomBlock
		from, to int64
	}
	var spans []block
	for rows.Next() {
		var b block
		var uid, title, kind string
		var leader, host, wide bool
		if err := rows.Scan(&b.from, &b.to, &uid, &title, &wide, &leader, &host, &kind); err != nil {
			return nil, err
		}
		b.Title = "Busy"
		if kind == "closed" {
			if policy.CanManageRooms(p) {
				b.Title = "Closed"
			}
		} else if managesBooking(p, wide, leader, host) {
			b.Title = title
			if kind == "hold" {
				b.Title += " · Waiting for approval"
			}
			if kind == "shared" && policy.IsAdmin(p) {
				b.Title += " · Shared"
			}
			b.Link = "/events/" + uid
		}
		if n := len(spans); n > 0 && b.Link == "" && spans[n-1].Link == "" && spans[n-1].to >= b.from {
			spans[n-1].to = max(spans[n-1].to, b.to)
			continue
		}
		spans = append(spans, b)
	}
	var out []roomBlock
	pos := func(at int64) int { return int((at - day.Unix()) * 1440 / (tomorrow.Unix() - day.Unix())) }
	for _, b := range spans {
		b.X = max(0, pos(b.from))
		b.Width = max(1, min(1440, pos(b.to))-b.X)
		when := func(at int64) string {
			v := time.Unix(at, 0).In(day.Location())
			if at < day.Unix() || at >= tomorrow.Unix() {
				return v.Format("Jan 2, 3:04 pm")
			}
			return clockWords(v)
		}
		b.When = when(b.from) + " to " + when(b.to)
		out = append(out, b.roomBlock)
	}
	return out, rows.Err()
}

// A new request has no published date, so it cannot appear in the normal
// calendar. Give its managers a way back even when browsing another day.
func roomFollowup(ctx context.Context, q *sql.Tx, p *policy.Person, now time.Time) ([]LinkButton, error) {
	rows, err := q.QueryContext(ctx, `SELECT DISTINCT e.uid,e.title,e.group_id IS NULL,
 EXISTS(SELECT 1 FROM active_memberships m WHERE m.person_id=?1 AND m.group_id=e.group_id AND m.role='leader'),
 EXISTS(SELECT 1 FROM event_hosts h WHERE h.person_id=?1 AND h.event_id=e.id)
 FROM events e LEFT JOIN groups g ON g.id=e.group_id
 WHERE e.status='active' AND (g.id IS NULL OR g.status='active')
 AND EXISTS(SELECT 1 FROM room_attention a WHERE a.event_id=e.id AND a.starts_at>?2
 UNION ALL SELECT 1 FROM room_conflicts c WHERE c.event_id=e.id AND c.starts_at>?2)
 ORDER BY e.title,e.uid`, p.ID, now.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var links []LinkButton
	for rows.Next() {
		var uid, title string
		var wide, leader, host bool
		if err := rows.Scan(&uid, &title, &wide, &leader, &host); err != nil {
			return nil, err
		}
		if managesBooking(p, wide, leader, host) {
			links = append(links, LinkButton{Label: title, Href: "/events/" + uid})
		}
	}
	return links, rows.Err()
}
func managesBooking(p *policy.Person, wide, leader, host bool) bool {
	rel := policy.NoMembership
	if leader {
		rel = policy.GroupLeader
	}
	return policy.CanManageEvent(p, policy.Event{Status: policy.EventActive, ChurchWide: wide, Host: host}, policy.Group{Status: policy.GroupActive}, rel)
}
