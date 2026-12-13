package app

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"fold/internal/accounts"
	"fold/internal/events"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/write"
)

// Taking attendance on a date: the people running its event, and admins, tick
// who came one tap at a time and count visitors without an account. Names show
// only here; anyone else gets the not-found page.

// takesAttendance: the viewer may take this date's attendance now.
func (f eventFacts) takesAttendance(now time.Time) bool {
	return policy.CanTakeAttendance(f.viewer(), f.ev(), f.group.Policy(), f.rel, f.date.State(now), f.date.EndsAt, now)
}

// attendRow is one person on the list: a whole-row switch that saves when
// pressed, with its own "Saved" beside it.
type attendRow struct {
	UID, DateUID, CSRF string
	Chip               Chip
	Status             string
}

type visitorsBlock struct {
	Action      string
	Minus, Plus Button
	Count       Field
	Status      string
}

type attendanceData struct {
	Event         events.Event
	Day, UID      string
	Rows          []attendRow
	Total, Marked int
	Filter        Field
	Clear         Button
	Find          Field
	Searched      bool
	Found         []people.Named
	Visitors      visitorsBlock
	Saved         bool
	Warning       string
	Row           attendRow // the one a press swaps
	LiveVer       uint64
}

var attendanceWarnings = map[string]string{
	"refused": "That could not be done. The list shows how things stand now.",
	"number":  "Enter how many visitors came, from 0 to 500.",
	"many":    tooMany,
}

func (a *App) attendRow(r *http.Request, dateUID string, p events.Attendee) attendRow {
	// Pressing the switch posts the state it changes to.
	c := Chip{ID: "present-" + p.UID, Label: p.Name, Name: "present", Value: map[bool]string{true: "0", false: "1"}[p.Present], Type: "submit",
		Pressed: p.Present, Row: true}
	if p.Guest {
		c.Tags = append(c.Tags, "Guest")
	}
	if p.Teen {
		c.Tags = append(c.Tags, "Teen")
	}
	if p.Waiting {
		c.Tags = append(c.Tags, "On the waitlist")
	}
	return attendRow{UID: p.UID, DateUID: dateUID, CSRF: a.csrfToken(r), Chip: c}
}

func visitorsView(dateUID string, n int, status string) visitorsBlock {
	return visitorsBlock{Action: "/dates/" + dateUID + "/attendance/visitors", Status: status,
		Minus: Button{Kind: "secondary", Label: "−", ID: "visitors-less", AriaLabel: "One fewer visitor", Disabled: n == 0},
		Plus:  Button{Kind: "secondary", Label: "+", ID: "visitors-more", AriaLabel: "One more visitor", Disabled: n >= policy.MaxVisitors},
		Count: Field{ID: "visitor-count", Name: "visitors", Label: "Visitors", Type: "number", Inputmode: "numeric", Value: strconv.Itoa(n), MaxLength: 3}}
}

func (a *App) getAttendance(w http.ResponseWriter, r *http.Request) {
	liveVer := a.live.Version("attendance:" + r.PathValue("uid"))
	find := searchTerm(r.URL.Query().Get("find"))
	var list []events.Attendee
	var found []people.Named
	var marked, visitors int
	allowed, searched, busy := false, false, false
	f, ok := a.loadEvent(w, r, true, func(q *sql.Tx, f *eventFacts) error {
		if allowed = f.takesAttendance(a.clock.Now()); !allowed {
			return nil
		}
		var err error
		if list, err = events.Attendees(r.Context(), q, f.date.ID); err != nil {
			return err
		}
		if marked, visitors, err = events.Attended(r.Context(), q, f.date.ID); err != nil {
			return err
		}
		if len([]rune(find)) >= 2 {
			// Searching names is limited per person, before the query runs.
			if busy = !a.limits.nameSearch.Allow(f.session.Person.UID); !busy {
				searched = true
				found, err = events.FindAttendees(r.Context(), q, f.date.ID, find, 20)
			}
		}
		return err
	})
	if !ok {
		return
	}
	htmx := r.Header.Get("HX-Request") == "true"
	if !allowed {
		if htmx {
			w.Header().Set("HX-Refresh", "true")
		}
		a.hidden(w, r, f.pageFacts)
		return
	}
	done := r.URL.Query().Get("done")
	d := attendanceData{Event: f.event, Day: longDay(f.date.StartsAt.In(viewerZone(f.pageFacts))), UID: f.date.UID,
		Total: marked + visitors, Marked: marked,
		Filter:   Field{ID: "roster-filter", Name: "filter", Label: "Filter this list by name", Type: "search", Autocomplete: "off", MaxLength: 100},
		Clear:    Button{Kind: "secondary", Label: "Clear", Type: "button", ID: "clear-filter"},
		Find:     Field{ID: "find", Name: "find", Label: "Find someone by name", Hint: "Type at least two letters of their name.", Type: "search", Value: find, MaxLength: 100},
		Searched: searched, Found: found, Visitors: visitorsView(f.date.UID, visitors, ""), Saved: done == "saved", Warning: attendanceWarnings[done], LiveVer: liveVer}
	if busy {
		d.Find.Error = "That's a lot of searches in a short time. Try again in a little while."
	} else if find != "" && !searched {
		d.Find.Error = "Enter at least two letters to search."
	}
	for _, p := range list {
		d.Rows = append(d.Rows, a.attendRow(r, f.date.UID, p))
	}
	f.Data = d
	block := ""
	if htmx {
		if r.Header.Get("HX-Target") == "visitors" {
			block = "visitors"
		} else {
			block = "attendees"
		}
	}
	a.render(w, r, http.StatusOK, "attendance", block, f.page)
}

// runAttendance runs an attendance change, c, for someone who may take it,
// or nil for a value that can't be saved, which bad then words. With htmx
// it answers with block, built by view; without, and whenever it could not
// save, it goes back to the page, which reads again and says why, keeping
// any search the change came from.
func (a *App) runAttendance(w http.ResponseWriter, r *http.Request, c write.Command, bad, block string, changed func() bool, view func() attendanceData) {
	f, ok := a.loadEvent(w, r, true, nil)
	if !ok {
		return
	}
	htmx := r.Header.Get("HX-Request") == "true"
	if !f.takesAttendance(a.clock.Now()) {
		if htmx {
			w.Header().Set("HX-Refresh", "true") // a page left open reads again
		}
		a.hidden(w, r, f.pageFacts)
		return
	}
	back := func(done string) {
		q := url.Values{"done": {done}}
		if find := searchTerm(r.PostFormValue("find")); find != "" && done != "saved" {
			q.Set("find", find)
		}
		to := "/dates/" + f.date.UID + "/attendance?" + q.Encode()
		if htmx {
			w.Header().Set("HX-Redirect", to)
			return
		}
		http.Redirect(w, r, to, http.StatusSeeOther)
	}
	if !a.limits.attendance.Allow(f.session.Person.UID) {
		back("many")
		return
	}
	if c == nil {
		back(bad)
		return
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), c)
	switch {
	case errors.Is(err, write.ErrNotAllowed), errors.Is(err, write.ErrSignedOut):
		back("refused")
		return
	case err != nil:
		a.serverError(w, r, err)
		return
	}
	if !htmx {
		back("saved")
		return
	}
	if changed != nil && changed() {
		w.Header().Set("X-Live-V", strconv.FormatUint(a.live.Version("attendance:"+f.date.UID), 10))
	}
	f.Data = view()
	a.render(w, r, http.StatusOK, "attendance", block, f.page)
}

func (a *App) postPresent(w http.ResponseWriter, r *http.Request) {
	p := r.PostFormValue("present")
	mark := &events.MarkPresent{DateUID: r.PathValue("uid"), PersonUID: r.PostFormValue("person"), Present: p == "1"}
	var c write.Command
	if p == "0" || p == "1" {
		c = mark
	}
	a.runAttendance(w, r, c, "refused", "marked", func() bool { return mark.Changed }, func() attendanceData {
		row := a.attendRow(r, mark.DateUID, mark.Who)
		row.Status = "Saved."
		return attendanceData{Row: row}
	})
}

// postVisitors saves the number of visitors, from 0 to 500. Stepper buttons
// post delta (-1 or +1) so rapid taps never overwrite each other; the direct
// number field posts an absolute visitors count.
func (a *App) postVisitors(w http.ResponseWriter, r *http.Request) {
	var c write.Command
	var cmd *events.SetVisitors
	if dStr := strings.TrimSpace(r.PostFormValue("delta")); dStr != "" {
		if d, err := strconv.Atoi(dStr); err == nil && (d == -1 || d == 1) {
			cmd = &events.SetVisitors{DateUID: r.PathValue("uid"), Delta: d}
			c = cmd
		}
	} else if n, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue("visitors"))); err == nil && n >= 0 && n <= policy.MaxVisitors {
		cmd = &events.SetVisitors{DateUID: r.PathValue("uid"), Count: n}
		c = cmd
	}
	a.runAttendance(w, r, c, "number", "visitors", func() bool { return cmd != nil && cmd.Changed }, func() attendanceData {
		uid := r.PathValue("uid")
		return attendanceData{UID: uid, Visitors: visitorsView(uid, cmd.Result, "Saved."), LiveVer: a.live.Version("attendance:" + uid)}
	})
}

// attendedLine is how many came, as the date page shows it to those
// policy.CanSeeAttendance allows.
func attendedLine(came, visitors int) string {
	var parts []string
	if came > 0 {
		parts = append(parts, strconv.Itoa(came)+" came")
	}
	if visitors > 0 {
		parts = append(parts, plural(visitors, "visitor", "visitors"))
	}
	if parts == nil {
		return "Attendance hasn't been taken yet."
	}
	return strings.Join(parts, " · ")
}

// searchTerm is a name search's words, at most 100 characters.
func searchTerm(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > 100 {
		return string(r[:100])
	}
	return s
}
