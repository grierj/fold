package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"fold/internal/accounts"
	"fold/internal/events"
	"fold/internal/policy"
	"fold/internal/rooms"
	"fold/internal/write"
)

func locationOf(e events.Event) string {
	switch {
	case e.Booking.RoomUID != "":
		return "room-" + e.Booking.RoomUID
	case e.Online:
		return "online"
	case e.Place == "":
		return "undecided"
	default:
		return "offsite"
	}
}

func (v eventForm) booking(errs map[string]string) events.Booking {
	switch v.Location {
	case "", "offsite", "undecided", "online":
		return events.Booking{}
	}
	uid, ok := strings.CutPrefix(v.Location, "room-")
	if !ok || uid == "" {
		errs["location"] = "Choose where you’ll meet."
		return events.Booking{}
	}
	minutes := func(key, value string) int {
		n, err := strconv.Atoi(orZero(value))
		if err != nil || n < 0 || n > rooms.MaxMinutes {
			errs[key] = "Enter whole minutes, or 0 for the room minimum."
		}
		return n
	}
	return events.Booking{RoomUID: uid, ExtraSetup: minutes("extra_setup", v.ExtraSetup), ExtraTeardown: minutes("extra_teardown", v.ExtraTeardown)}
}

func roomProblem(err error) string {
	switch {
	case errors.Is(err, events.ErrRoomBusy), errors.Is(err, events.ErrRoomClosed):
		return "That room is already booked during the time you need. Choose another room or change the time."
	case errors.Is(err, events.ErrSharedLimit):
		return "An admin needs to adjust the limits on shared dates before you lower the event limit."
	case errors.Is(err, events.ErrRoomSmall):
		return "That room’s capacity is too small for the seat limit or the people already going. Choose a larger room."
	case errors.Is(err, events.ErrRoomApproval):
		return "This room or time needs approval. Request only the room or time change, or choose another room."
	case errors.Is(err, events.ErrRoomGone):
		return "That room is no longer available. Choose another room."
	case errors.Is(err, events.ErrRoomTime):
		return "Check the time you need for setup and teardown."
	}
	return ""
}

func roomLabel(r rooms.Room) string {
	label := fmt.Sprintf("%s · %d seats", r.Name, r.Capacity)
	if r.Setup+r.Teardown > 0 {
		label += fmt.Sprintf(" · %d min setup, %d min teardown", r.Setup, r.Teardown)
	}
	if r.Approval {
		label += " · Approval required"
	}
	if r.Hidden {
		label += " · Hidden"
	}
	return label
}

func (a *App) roomOptions(w http.ResponseWriter, r *http.Request, f pageFacts, e events.Event, d *eventFormData) bool {
	v := d.draft
	p := viewerFacts(f.session)
	err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
		list, err := rooms.Choices(r.Context(), q, p)
		if err != nil {
			return err
		}
		if len(list) == 0 && e.Booking.RoomUID == "" && v.Location == "" {
			return nil
		}
		wanted := r.PostForm["feature"]
		d.RoomFeatures = roomFeatures(list, wanted)
		d.FindRooms = Button{Name: "find_rooms", Value: "yes", Kind: "secondary", Label: "Suggest rooms"}
		slices.SortStableFunc(list, func(a, b rooms.Room) int { return len(lacking(a, wanted)) - len(lacking(b, wanted)) })
		selected := v.Location
		if selected == "" {
			selected = "offsite"
		}
		d.Location.Hint = "Only choosing a church room reserves space."
		d.Seats.Hint = "Leave blank to use the room’s capacity, or no limit elsewhere. " + events.WaitlistRule
		d.Place.Label = "Where (off-site)"
		add := func(value, label string) {
			d.Location.Options = append(d.Location.Options, Option{Value: value, Label: label, Selected: selected == value})
		}
		add("offsite", "Off-site location")
		add("online", "Online")
		add("undecided", "To be decided")
		found := false
		for _, room := range list {
			label := roomLabel(room)
			if missing := lacking(room, wanted); len(missing) > 0 {
				label += " · Missing " + strings.Join(missing, ", ")
			}
			add("room-"+room.UID, label)
			if e.Booking.RoomUID == room.UID {
				found = true
			}
		}
		if e.Booking.RoomUID != "" && !found {
			if selected == locationOf(e) {
				selected = "keep"
			}
			add("keep", "Keep the current room · "+e.Place)
		}
		if d.Location.Error != "" || r.PostForm.Get("find_rooms") == "yes" {
			loc := churchZone(f)
			if e.Zone != "" {
				loc = mustZone(e.Zone)
			}
			in, errs := v.check(loc, a.clock.Now(), false)
			delete(errs, "title")
			if len(errs) > 0 {
				return nil
			}
			ds, err := events.Ahead(in.Pattern, loc, a.clock.Now())
			for len(ds) > 0 && !ds[0].StartsAt.After(a.clock.Now()) {
				ds = ds[1:]
			}
			if err != nil || len(ds) == 0 {
				return err
			}
			var except int64
			var going int
			if e.ID != 0 {
				if err := q.QueryRowContext(r.Context(), `SELECT coalesce(max(d.id),0),count(c.person_id) FROM dates d LEFT JOIN counted_answers c ON c.date_id=d.id AND c.status='going' WHERE d.event_id=? AND d.status='scheduled' AND d.day=?`, e.ID, ds[0].Day).Scan(&except, &going); err != nil {
					return err
				}
			}
			choices, err := availableRooms(r.Context(), q, p, list, ds[0], in.Booking, max(going, in.Seats), except)
			if err != nil {
				return err
			}
			var names []string
			for _, c := range choices {
				name := c.Name
				if missing := lacking(c, wanted); len(missing) > 0 {
					name += " (missing " + strings.Join(missing, ", ") + ")"
				}
				names = append(names, name)
			}
			d.Alternatives = "No suitable rooms are free at this time."
			if len(names) > 0 {
				d.Alternatives = "Available at this time — " + strings.Join(names, ", ") + "."
			}
			if v.Repeat != events.Once {
				d.Alternatives = "Next date only. " + d.Alternatives
			}
		}
		return nil
	})
	if err != nil {
		a.serverError(w, r, err)
		return false
	}
	return true
}

func availableRooms(ctx context.Context, q *sql.Tx, p *policy.Person, list []rooms.Room, d events.Date, b events.Booking, seats int, except int64) ([]rooms.Room, error) {
	var free []rooms.Room
	for _, r := range list {
		if r.Capacity < seats || !policy.CanChooseRoom(p, r.Hidden) {
			continue
		}
		t, err := r.Reserve(d.StartsAt, d.EndsAt, b.ExtraSetup, b.ExtraTeardown)
		if err != nil {
			continue
		}
		busy, err := rooms.Busy(ctx, q, t, except)
		if err != nil {
			return nil, err
		}
		if !busy {
			free = append(free, r)
		}
	}
	return free, nil
}

type missingRoom struct {
	Day, When, Edit string
	Room            Select
}

func missingRooms(ctx context.Context, q *sql.Tx, f *eventFacts, now time.Time) ([]missingRoom, error) {
	ds, err := events.RoomConflicts(ctx, q, f.event.ID, now)
	if err != nil {
		return nil, err
	}
	list, err := rooms.Choices(ctx, q, f.viewer())
	if err != nil {
		return nil, err
	}
	var missing []missingRoom
	rows, err := q.QueryContext(ctx, "SELECT uid,starts_at,ends_at FROM dates WHERE event_id=? AND status='scheduled' AND needs_room=1 AND starts_at>? ORDER BY starts_at", f.event.ID, now.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var uid string
		var start, end int64
		if err := rows.Scan(&uid, &start, &end); err != nil {
			return nil, err
		}
		missing = append(missing, missingRoom{Edit: "/dates/" + uid + "/edit", When: span(time.Unix(start, 0), time.Unix(end, 0), mustZone(f.event.Zone), now)})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, d := range ds {
		choices, err := availableRooms(ctx, q, f.viewer(), list, d, f.event.Booking, f.event.Seats, 0)
		if err != nil {
			return nil, err
		}
		m := missingRoom{Day: d.Day, When: span(d.StartsAt, d.EndsAt, mustZone(f.event.Zone), now) + " (" + f.event.Zone + ")", Room: Select{ID: "room-" + d.Day, Name: "room", Label: "Available room"}}
		for _, r := range choices {
			m.Room.Options = append(m.Room.Options, Option{Value: r.UID, Label: roomLabel(r)})
		}
		missing = append(missing, m)
	}
	return missing, nil
}

func (a *App) postResolveRoom(w http.ResponseWriter, r *http.Request) {
	f, ok := a.loadEvent(w, r, false, nil)
	if !ok {
		return
	}
	if !f.canManage() {
		a.notFound(w, r)
		return
	}
	back := "/events/" + f.event.UID + "?done="
	if !a.limits.eventChanges.Allow(f.session.Person.UID) {
		http.Redirect(w, r, back+"many", http.StatusSeeOther)
		return
	}
	version, _ := strconv.ParseInt(r.PostFormValue("version"), 10, 64)
	var requested bool
	cmd := events.ResolveRoom{Requested: &requested, EventUID: f.event.UID, Day: r.PostFormValue("day"), RoomUID: r.PostFormValue("room"), Version: version}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), cmd)
	done := "booked"
	if requested {
		done = "waiting"
	}
	switch {
	case errors.Is(err, write.ErrNotAllowed), errors.Is(err, write.ErrSignedOut):
		a.notFound(w, r)
		return
	case roomProblem(err) != "" || errors.Is(err, events.ErrDateGone) || errors.Is(err, write.ErrConflict):
		done = "room-changed"
	case err != nil:
		a.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, back+done, http.StatusSeeOther)
}

func (a *App) dateRoomOptions(w http.ResponseWriter, r *http.Request, f eventFacts, d *editDateData, selected string) bool {
	err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
		list, err := rooms.Choices(r.Context(), q, f.viewer())
		if err != nil || len(list) == 0 && f.date.RoomUID == "" && selected == "" {
			return err
		}
		d.Location = Select{ID: "location", Name: "location", Label: "Location for this date", Hint: "Choosing another location releases this date’s room only after you save."}
		d.Place.Label = "Off-site place"
		d.Place.Hint = "Use this only for an off-site location. Leave it blank if you haven't decided where to meet."
		d.Location.Options = append(d.Location.Options, Option{Label: "Off-site or to be decided", Value: "offsite", Selected: selected == "offsite"})
		found := false
		for _, room := range list {
			value := "room-" + room.UID
			if room.UID == f.date.RoomUID {
				found = true
			}
			d.Location.Options = append(d.Location.Options, Option{Value: value, Label: roomLabel(room), Selected: selected == value || selected == "" && room.UID == f.date.RoomUID})
		}
		if f.date.NeedsRoom {
			d.Location.Options = append(d.Location.Options, Option{Value: "keep", Label: "Room to be confirmed", Selected: selected == "" || selected == "keep"})
		}
		if !found && f.date.RoomUID != "" {
			d.Location.Options = append(d.Location.Options, Option{Value: "keep", Label: "Keep the current room · " + f.date.EffectivePlace(f.event), Selected: selected == "" || selected == "keep" || selected == "room-"+f.date.RoomUID})
		}
		return nil
	})
	if err != nil {
		a.serverError(w, r, err)
		return false
	}
	return true
}
