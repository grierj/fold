package app

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"fold/internal/accounts"
	"fold/internal/policy"
	"fold/internal/rooms"
	"fold/internal/write"
)

const roomPath = "/admin/rooms"

func (a *App) roomPage(w http.ResponseWriter, r *http.Request) (pageFacts, rooms.Catalog, bool) {
	var c rooms.Catalog
	f, ok := a.adminPage(w, r, func(q *sql.Tx, f *pageFacts) error {
		var err error
		c, err = rooms.Load(r.Context(), q, f.session.Person.Policy())
		return err
	})
	return f, c, ok
}

func (a *App) getRooms(w http.ResponseWriter, r *http.Request) {
	f, c, ok := a.roomPage(w, r)
	if !ok {
		return
	}
	status := map[string]string{"occupied": "Move or release future bookings and holds before retiring this room.", "saved": "Saved.", "imported": "Rooms imported.", "retired": "Room retired.", "changed": "Someone else changed this room. Check its details before trying again."}
	f.Data = struct {
		rooms.Catalog
		Status string
	}{c, status[r.URL.Query().Get("done")]}
	a.render(w, r, http.StatusOK, "admin_rooms", "", f.page)
}

type roomFields struct {
	Name, Capacity, Features, Setup, Teardown Field
	Hidden, Approval                          Choice
	Known                                     []Choice
}

func newRoomFields(prefix string, room rooms.Room, known []string) roomFields {
	field := func(k, label, v string) Field {
		return Field{ID: prefix + k, Name: prefix + k, Label: label, Value: v, Required: true}
	}
	choice := func(k, label string, on bool) Choice {
		return Choice{ID: prefix + k, Name: prefix + k, Label: label, Checked: on, Value: "yes", Type: "checkbox"}
	}
	capacity := ""
	if room.Capacity > 0 {
		capacity = strconv.Itoa(room.Capacity)
	}
	v := roomFields{
		Name:     field("name", "Room name", room.Name),
		Capacity: field("capacity", "Maximum occupancy", capacity),
		Setup:    field("setup", "Minimum setup (minutes)", strconv.Itoa(room.Setup)),
		Teardown: field("teardown", "Minimum teardown (minutes)", strconv.Itoa(room.Teardown)),
		Hidden:   choice("hidden", "Only admins can find and book this room", room.Hidden),
		Approval: choice("approval", "Require admin approval to book", room.Approval),
		Features: field("features", "Features", room.Features),
	}
	v.Hidden.Hint = "Anyone who can see an event here can see the room name."
	v.Name.MaxLength = rooms.MaxName
	v.Capacity.Inputmode = "numeric"
	v.Setup.Inputmode = "numeric"
	v.Teardown.Inputmode = "numeric"
	v.Features.MaxLength = rooms.MaxFeatures
	v.Features.Required = false
	v.Features.Hint = "Separate features with semicolons."
	if len(known) > 0 {
		v.Features.Label = "Other features"
		v.Features.Value = ""
		v.Features.Hint = "Separate new features with semicolons. You can use them again in other rooms."
		selected := strings.Split(room.Features, "; ")
		for i, feature := range known {
			v.Known = append(v.Known, Choice{ID: "feature-" + strconv.Itoa(i), Name: "feature", Label: feature, Value: feature, Type: "checkbox", Checked: slices.Contains(selected, feature)})
		}
	}
	return v
}

func (v *roomFields) read(r *http.Request) {
	for _, field := range []*Field{&v.Name, &v.Capacity, &v.Setup, &v.Teardown, &v.Features} {
		field.Value = strings.TrimSpace(r.PostFormValue(field.Name))
	}
	v.Hidden.Checked = r.PostFormValue(v.Hidden.Name) == "yes"
	v.Approval.Checked = r.PostFormValue(v.Approval.Name) == "yes"
	for i, ch := range v.Known {
		v.Known[i].Checked = slices.Contains(r.PostForm[ch.Name], ch.Value)
	}
}

func (v *roomFields) check() (rooms.Room, []FieldError) {
	out := rooms.Room{Name: v.Name.Value, Hidden: v.Hidden.Checked, Approval: v.Approval.Checked}
	if out.Name == "" || !rooms.Line(out.Name, rooms.MaxName) {
		v.Name.Error = "Enter a room name on one line, up to 100 characters."
	}
	n, err := strconv.Atoi(v.Capacity.Value)
	if err != nil || n < 1 || !policy.ValidSeats(n) {
		v.Capacity.Error = "Enter a whole number from 1 to " + strconv.Itoa(policy.MaxSeats) + "."
	}
	out.Capacity = n
	minutes := func(field *Field) int {
		x, err := strconv.ParseUint(field.Value, 10, 31)
		if err != nil || x > uint64(rooms.MaxMinutes) {
			field.Error = "Enter whole minutes, or 0 if no extra time is needed."
		}
		return int(x)
	}
	out.Setup = minutes(&v.Setup)
	out.Teardown = minutes(&v.Teardown)
	var features []string
	for _, ch := range v.Known {
		if ch.Checked {
			features = append(features, ch.Value)
		}
	}
	if v.Features.Value != "" {
		features = append(features, v.Features.Value)
	}
	out.Features = strings.Join(features, "; ")
	if !rooms.ValidFeatures(out.Features) {
		v.Features.Error = "Keep all features on one line, up to 500 characters in total."
	}
	return out, errorSummary(v.Name, v.Capacity, v.Setup, v.Teardown, v.Features)
}

type capacityDate struct {
	Href, Title, When string
	Going, Limit      int
}
type roomForm struct {
	Blocked         []capacityDate
	Fields          roomFields
	Heading, Action string
	Version         int64
	First, Conflict bool
	Errors          []FieldError
	Retire          Dialog
}

func (a *App) editRoom(w http.ResponseWriter, r *http.Request) {
	f, c, ok := a.roomPage(w, r)
	if !ok {
		return
	}
	uid := r.PathValue("uid")
	room, found := c.Find(uid)
	if uid != "" && !found {
		a.notFound(w, r)
		return
	}
	v := roomForm{Heading: "Add a room", Action: r.URL.Path, Fields: newRoomFields("", room, c.Features), Version: room.Version, First: c.CanImport}
	if found {
		v.Heading = "Edit room"
		v.Retire = Dialog{
			ID: "retire", OpenLabel: "Retire room", OpenKind: "danger-outline",
			Title: "Retire " + room.Name + "?", Text: "This removes the room from the list. Import will stay closed.",
			ConfirmLabel: "Retire room", CancelLabel: "Keep room", ConfirmKind: "danger",
			Action: roomPath + "/" + uid + "/retire", CSRF: a.csrfToken(r),
			Hidden: []Hidden{{Name: "version", Value: strconv.FormatInt(room.Version, 10)}},
		}
	}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		v.Fields.read(r)
		next, errs := v.Fields.check()
		v.Errors = errs
		next.UID = uid
		next.Version, _ = strconv.ParseInt(r.PostFormValue("version"), 10, 64)
		status = http.StatusUnprocessableEntity
		if found && next.Version != room.Version {
			v.Fields = newRoomFields("", room, c.Features)
			v.Errors = nil
			v.Conflict = true
			status = http.StatusConflict
		} else if len(v.Errors) == 0 {
			err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), rooms.Save{Rooms: []rooms.Room{next}})
			var capacity *rooms.CapacityError
			switch {
			case errors.Is(err, rooms.ErrDuplicate):
				v.Fields.Name.Error = "A room already has that name. Choose another name."
			case errors.As(err, &capacity):
				v.Fields.Capacity.Error = "Some dates need more space. Move them or adjust their seat limits before lowering the capacity."
				zone := churchZone(f)
				for _, d := range capacity.Dates {
					start := d.Start.In(zone)
					href := "/dates/" + d.UID
					if d.Hold {
						href = "/events/" + d.UID
					}
					v.Blocked = append(v.Blocked, capacityDate{Href: href, Title: d.Title, When: longDay(start) + ", " + clockWords(start) + " (" + zone.String() + ")", Going: d.Going, Limit: d.Limit})
				}
			default:
				a.roomDone(w, r, err, "saved")
				return
			}
			v.Errors = errorSummary(v.Fields.Name, v.Fields.Capacity)
		}
		focusFirstError(&v.Fields.Name, &v.Fields.Capacity, &v.Fields.Setup, &v.Fields.Teardown, &v.Fields.Features)
	}
	f.Data = v
	a.render(w, r, status, "room_form", "", f.page)
}

func (a *App) retireRoom(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.adminPage(w, r, nil); !ok {
		return
	}
	version, _ := strconv.ParseInt(r.PostFormValue("version"), 10, 64)
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), rooms.Retire{UID: r.PathValue("uid"), Version: version})
	a.roomDone(w, r, err, "retired")
}

func (a *App) roomDone(w http.ResponseWriter, r *http.Request, err error, done string) {
	switch {
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
	case errors.Is(err, write.ErrNotAllowed):
		a.notFound(w, r)
	case errors.Is(err, rooms.ErrOccupied):
		http.Redirect(w, r, roomPath+"?done=occupied", http.StatusSeeOther)
	case errors.Is(err, write.ErrConflict):
		http.Redirect(w, r, roomPath+"?done=changed", http.StatusSeeOther)
	case err != nil:
		a.serverError(w, r, err)
	default:
		http.Redirect(w, r, roomPath+"?done="+done, http.StatusSeeOther)
	}
}
