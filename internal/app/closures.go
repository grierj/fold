package app

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"fold/internal/accounts"
	"fold/internal/events"
	"fold/internal/rooms"
	"fold/internal/write"
)

const closurePath = "/admin/rooms/closures"

type impact struct {
	Title, When, Room, CleanupUntil string
	Started, Hold, Immediate        bool
	Answers                         int
	Pending                         bool
	Replacement                     Select
}
type closureView struct {
	Review                                  Button
	Day, From, To, Until, Hours             Field
	Repeat                                  Select
	Rooms                                   []Choice
	All, Cancel, Acknowledge                Choice
	Preview, Release, Zone, Problem, Status string
	Impact                                  []impact
	Existing                                []Dialog
}

func (a *App) closures(w http.ResponseWriter, r *http.Request) {
	var d closureView
	d.Review = Button{Name: "review", Value: "yes", Label: "Preview affected dates", Kind: "secondary"}
	var list []rooms.Room
	now := a.clock.Now()
	f, ok := a.adminPage(w, r, func(q *sql.Tx, f *pageFacts) error {
		var err error
		list, err = rooms.Choices(r.Context(), q, viewerFacts(f.session))
		if err != nil {
			return err
		}
		rows, err := q.QueryContext(r.Context(), `SELECT c.uid,coalesce(group_concat(r.name,', '),'Whole church'),c.starts_local,c.minutes,c.repeat,c.until,c.zone FROM room_closures c LEFT JOIN rooms r ON r.uid=c.room_uid WHERE EXISTS(SELECT 1 FROM closure_dates WHERE closure_id=c.id AND ends_at>?) GROUP BY c.uid ORDER BY c.starts_local`, now.Unix())
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var uid, names string
			var e events.Event
			if err := rows.Scan(&uid, &names, &e.StartsLocal, &e.Minutes, &e.Repeat, &e.Until, &e.Zone); err != nil {
				return err
			}
			d.Existing = append(d.Existing, Dialog{ID: "open-" + uid, OpenLabel: "Reopen " + names + " · " + pattern(e, now) + " (" + e.Zone + ")", OpenKind: "secondary", Title: "End this closure?", Text: "The rooms will be available for new bookings. Existing events stay as they are.", CancelLabel: "Keep closed", ConfirmLabel: "End closure", ConfirmKind: "primary", Action: closurePath, CSRF: a.csrfToken(r), Hidden: []Hidden{{Name: "reopen", Value: uid}}})
		}
		return rows.Err()
	})
	if !ok {
		return
	}
	loc := churchZone(f)
	d.Zone = loc.String()
	field := func(k, label, typ string) Field {
		return Field{ID: k, Name: k, Type: typ, Label: label, Value: r.PostFormValue(k)}
	}
	d.Hours = field("hours", "Hours before the event", "number")
	d.Hours.Value = strconv.Itoa(rooms.Deadline(f.setup))
	d.Day = field("date", "First day", "date")
	d.From = field("from", "From", "time")
	d.To = field("to", "To", "time")
	d.Until = field("until", "Repeat through (optional)", "date")
	d.Repeat = Select{ID: "repeat", Name: "repeat", Label: "Repeats"}
	for _, v := range []Option{{Value: "once", Label: "Once"}, {Value: "weekly", Label: "Weekly"}, {Value: "biweekly", Label: "Every two weeks"}} {
		v.Selected = v.Value == r.PostFormValue("repeat")
		d.Repeat.Options = append(d.Repeat.Options, v)
	}
	d.All = Choice{ID: "all", Name: "all", Value: "yes", Type: "checkbox", Label: "Whole church, including rooms added later", Checked: r.PostFormValue("all") == "yes"}
	for _, room := range list {
		d.Rooms = append(d.Rooms, Choice{ID: "room-" + room.UID, Name: "room", Type: "checkbox", Label: room.Name, Value: room.UID, Checked: slices.Contains(r.PostForm["room"], room.UID)})
	}
	d.Release = r.FormValue("release")
	if r.URL.Query().Get("done") == "saved" {
		d.Status = "Saved."
	}
	status := http.StatusOK
	if r.Method == "POST" || d.Release != "" {
		var err error
		session := write.Session(accounts.Hash(a.sessionToken(r)))
		switch {
		case r.Method == "POST" && r.PostForm.Has("hours"):
			n, _ := strconv.Atoi(r.PostFormValue("hours"))
			err = a.exec.Run(r.Context(), session, events.SaveDeadline{Hours: n})
		case r.Method == "POST" && r.PostForm.Has("reopen"):
			err = a.exec.Run(r.Context(), session, events.Reopen{UID: r.PostFormValue("reopen")})
		default:
			err = a.previewClosure(r, f, &d, list, now)
		}
		switch {
		case err == nil && r.Method == "POST" && (r.PostForm.Has("hours") || r.PostForm.Has("reopen") || r.PostFormValue("confirm") != "" && !r.PostForm.Has("review")):
			http.Redirect(w, r, closurePath+"?done=saved", http.StatusSeeOther)
			return
		case err == nil:
		case errors.Is(err, write.ErrNotAllowed), errors.Is(err, write.ErrSignedOut):
			a.notFound(w, r)
			return
		case errors.Is(err, events.ErrOverlapConsent):
			d.Problem = "Confirm you’ll coordinate directly with the organizers of meetings already underway or in cleanup."
		case errors.Is(err, events.ErrCancelConsent):
			d.Problem = "Reassign each date inside the deadline or confirm cancellation for those left without a room."
		case errors.Is(err, events.ErrClosure):
			d.Problem = "Check the date, times and rooms. For the cancellation deadline, enter a positive number of hours."
		case errors.Is(err, write.ErrConflict):
			d.Problem = "The affected dates changed. Review the preview again before confirming."
		case roomProblem(err) != "":
			d.Problem = roomProblem(err)
		default:
			a.serverError(w, r, err)
			return
		}
		if d.Problem != "" {
			status = http.StatusUnprocessableEntity
		}
	}
	f.Data = d
	a.render(w, r, status, "closures", "", f.page)
}
func (a *App) previewClosure(r *http.Request, f pageFacts, d *closureView, list []rooms.Room, now time.Time) error {
	c := events.Closure{Release: d.Release, Rooms: r.PostForm["room"], All: d.All.Checked}
	if c.Release == "" {
		if c.All {
			c.Rooms = nil
		}
		start, err := time.Parse("15:04", d.From.Value)
		if err != nil {
			return events.ErrClosure
		}
		end, err := time.Parse("15:04", d.To.Value)
		if err != nil || start.Equal(end) {
			return events.ErrClosure
		}
		if end.Before(start) {
			end = end.Add(24 * time.Hour)
		}
		c.Pattern = events.Pattern{Start: d.Day.Value + "T" + d.From.Value, Minutes: int(end.Sub(start) / time.Minute), Repeat: r.PostFormValue("repeat"), Until: d.Until.Value}
	}
	cmd := events.CloseRooms{Closure: c, Confirm: r.PostFormValue("confirm"), Replace: map[string]string{}, Cancel: r.PostFormValue("cancel") == "yes", Acknowledge: r.PostFormValue("acknowledge") == "yes"}
	load := func(q *sql.Tx) error {
		d.Preview = ""
		d.Impact = nil
		d.Cancel, d.Acknowledge = Choice{}, Choice{}
		v, err := c.Preview(r.Context(), q, viewerFacts(f.session), now)
		if err != nil {
			return err
		}
		d.Preview = v.Token
		for _, b := range v.Affected {
			row := impact{Started: b.Started, Pending: b.Move != "", Answers: b.Answers, Title: b.Title, When: span(time.Unix(b.Start, 0), time.Unix(b.End, 0), churchZone(f), now), Room: b.Room, Hold: b.Hold, Immediate: b.Immediate}
			if b.Started && !b.Hold {
				if b.BusyUntil > b.End {
					row.CleanupUntil = stamp(time.Unix(b.BusyUntil, 0), churchZone(f))
				}
				d.Acknowledge = Choice{ID: "acknowledge", Checked: v.Token == cmd.Confirm && cmd.Acknowledge, Name: "acknowledge", Type: "checkbox", Value: "yes", Label: "I’ll coordinate directly with the organizers of meetings already underway or in cleanup."}
			}
			if !b.Hold && !b.Started {
				k := "replace-" + b.UID
				row.Replacement = Select{ID: k, Name: k, Label: "Replacement room", Options: []Option{{Label: "No replacement yet"}}}
				cmd.Replace[b.UID] = r.PostFormValue(k)
				for _, room := range list {
					if room.UID != b.RoomUID && !c.All && !slices.Contains(c.Rooms, room.UID) {
						row.Replacement.Options = append(row.Replacement.Options, Option{Label: roomLabel(room), Value: room.UID, Selected: cmd.Replace[b.UID] == room.UID})
					}
				}
				if b.Immediate {
					d.Cancel = Choice{ID: "cancel", Checked: v.Token == cmd.Confirm && cmd.Cancel, Name: "cancel", Type: "checkbox", Value: "yes", Label: "Cancel dates inside the deadline that have no replacement and notify attendees"}
				}
			}
			d.Impact = append(d.Impact, row)
		}
		return nil
	}
	err := a.reader.Read(r.Context(), load)
	if err != nil || r.PostForm.Has("review") || cmd.Confirm == "" || r.Method != "POST" {
		return err
	}
	err = a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), cmd)
	if errors.Is(err, write.ErrConflict) {
		if loadErr := a.reader.Read(r.Context(), load); loadErr != nil {
			return loadErr
		}
	}
	return err
}
