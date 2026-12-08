package app

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"fold/internal/accounts"
	"fold/internal/announce"
	"fold/internal/answers"
	"fold/internal/events"
	"fold/internal/policy"
	"fold/internal/write"
)

// One date's page, and what the people running its event do to that date
// alone: cancel it, bring it back, or open it wider than its series (P7).

var dateStatuses = map[string]string{
	"cancelled": "This date is cancelled.",
	"restored":  "This date is back on.",
	"removed":   "Removed from this date.",
	"opened":    "Saved.",
	"closed":    "Saved. This date is back to who can see the rest of the event.",
	"edited":    "Saved.",
	"reset":     "Back to the event's usual time and place.",
	"gone":      "That could not be done. The page shows how things stand now.",
	"many":      "That's a lot of changes in a short time, so this one could not be saved. Try again in a little while.",
}

// answerFacts are what the date page shows about answers, read in the
// page's one read. Can't go is read only for those who may see it (DEC-64).
type answerFacts struct {
	mine                        string
	place                       int // on the waitlist, from 1
	counts                      answers.Counts
	going, maybe, cant, waiting []answers.Named
	telling                     int  // for those running it: whom cancelling tells
	open                        bool // who's coming stays open, after a removal
	news                        newsBlock
	attended                    *attendedBlock // only for those policy.CanSeeAttendance allows
	liveVer                     uint64
}

// attendedBlock is how many came, and the way to take attendance while the
// viewer may.
type attendedBlock struct {
	Line string
	Take bool
}

// loadDate loads a date page's facts and its answers.
func (a *App) loadDate(w http.ResponseWriter, r *http.Request) (eventFacts, answerFacts, bool) {
	af := answerFacts{liveVer: a.live.Version("date:" + r.PathValue("uid"))}
	f, ok := a.loadEvent(w, r, true, func(q *sql.Tx, f *eventFacts) error {
		ctx, p, ev, g := r.Context(), f.viewer(), f.ev(), f.group.Policy()
		var err error
		aud := announce.Audience{Kind: policy.AudienceDate, EventID: f.event.ID, DateID: f.date.ID}
		if af.news, err = a.newsFor(ctx, q, f.pageFacts, aud, f.date.UID, "Write to the people signed up"); err != nil {
			return err
		}
		if who := f.someone(); who != nil {
			if af.mine, err = answers.Mine(ctx, q, f.date.ID, who.Person.ID); err != nil {
				return err
			}
			if af.mine == policy.AnswerWaiting {
				if af.place, err = answers.Place(ctx, q, f.date.ID, who.Person.ID); err != nil {
					return err
				}
			}
		}
		if now := a.clock.Now(); policy.CanSeeAttendance(p, ev, g, f.rel, f.date.State(now)) {
			came, visitors, err := events.Attended(ctx, q, f.date.ID)
			if err != nil {
				return err
			}
			af.attended = &attendedBlock{Line: attendedLine(came, visitors), Take: f.takesAttendance(now)}
		}
		cants := policy.CanSeeCantGo(p, ev, g, f.rel)
		if af.counts, err = answers.CountsFor(ctx, q, f.date.ID, cants); err != nil {
			return err
		}
		if f.canManage() && !f.date.Cancelled() {
			if af.telling, err = events.Telling(ctx, q, f.event, f.group, f.date.ID, a.clock.Now(), f.session.Person.ID); err != nil {
				return err
			}
		}
		if !policy.CanSeeAttendeeNames(p, ev, f.date.Visibility, g, f.rel) {
			return nil
		}
		if af.going, err = answers.Names(ctx, q, f.date.ID, policy.AnswerGoing); err != nil {
			return err
		}
		// The line's order is for those running it; everyone else sees how
		// many wait, and their own place.
		if f.canManage() {
			if af.waiting, err = answers.Names(ctx, q, f.date.ID, policy.AnswerWaiting); err != nil {
				return err
			}
		}
		if af.maybe, err = answers.Names(ctx, q, f.date.ID, policy.AnswerMaybe); err != nil {
			return err
		}
		if cants {
			af.cant, err = answers.Names(ctx, q, f.date.ID, policy.AnswerCant)
		}
		return err
	})
	return f, af, ok
}

// answerBlock is the part of the date page that answering swaps: the
// control, the status line that stays (DEC-92), the person's place on the
// waitlist, who is coming, and the video link. Can't go is in it only for
// those running the event (DEC-64), and so is Remove beside each name.
type answerBlock struct {
	UID                         string
	CanAnswer, SignIn           bool
	Guest                       bool // a stranger may RSVP as a guest
	GuestGoing, GuestCancel     bool // a signed-in guest may say Going, or cancel their own
	Mine                        string
	Heading                     string
	Segment                     Segment
	Series                      bool
	Scopes                      []Choice
	Status                      string
	Waitlist                    string
	Counts, Seats               string
	Names, ShowCant, Open       bool
	Going, Maybe, Cant, Waiting []nameRow
	Coming                      People
	Video                       string
	Confirm                     *answerConfirm
	CSRF                        string
	LiveVer                     uint64
	Seq                         int
}

// nameRow is one name in who's coming, with Remove for those running the
// event (DEC-84).
type nameRow struct {
	Name   string
	Teen   bool
	Guest  bool // marked "Guest" (R46)
	Remove *Dialog
}

// answerConfirm asks before a Can't go for several dates (Fold's 5.4).
type answerConfirm struct {
	Count string
	Scope string
}

var answerLabels = map[string]string{policy.AnswerGoing: "Going", policy.AnswerMaybe: "Maybe", policy.AnswerCant: "Can't go"}

// answerStatus is the line that stays after an answer (DEC-92). dates is the
// count the answer itself wrote, and waiting how many of them were full; a
// redirect, which can't carry a count it can vouch for, words it for one
// date. A single date's place on the waitlist has its own line.
func answerStatus(answer string, dates, waiting int) string {
	switch answer {
	case policy.AnswerGoing:
		switch {
		case dates > 1 && waiting == dates:
			return "Those " + strconv.Itoa(dates) + " dates are full, so you're on their waitlists. If a seat opens, you'll move up and we'll tell you."
		case dates > 1 && waiting > 0:
			return "You're going to " + strconv.Itoa(dates-waiting) + " of " + strconv.Itoa(dates) + " dates. " + strconv.Itoa(waiting) +
				" are full, so you're on their waitlists; if a seat opens, you'll move up and we'll tell you."
		case dates > 1:
			return "You're going to " + strconv.Itoa(dates) + " dates. See you there!"
		case waiting > 0:
			return ""
		}
		return "You're going. See you there!"
	case policy.AnswerMaybe:
		if dates > 1 {
			return "You said maybe to " + strconv.Itoa(dates) + " dates. Change it anytime."
		}
		return "You said maybe. Change it anytime."
	case policy.AnswerCant:
		return "Got it. Only the people running the event see this."
	}
	return ""
}

func (a *App) answerView(f eventFacts, af answerFacts, r *http.Request, status string, confirm *answerConfirm) answerBlock {
	now := a.clock.Now()
	p, ev, g := f.viewer(), f.ev(), f.group.Policy()
	ended := !f.date.EndsAt.After(now)
	b := answerBlock{UID: f.date.UID, Status: status, CSRF: a.csrfToken(r), Confirm: confirm, LiveVer: af.liveVer, Seq: f.date.Sequence,
		CanAnswer: policy.CanAnswer(p, ev, f.date.Visibility, g, f.rel, f.date.Cancelled(), ended),
		Names:     policy.CanSeeAttendeeNames(p, ev, f.date.Visibility, g, f.rel),
		ShowCant:  policy.CanSeeCantGo(p, ev, g, f.rel), Open: af.open}
	remove := policy.CanRemoveAnswer(f.canManage(), f.date.State(now).Started)
	day := dayWords(f.date.StartsAt.In(viewerZone(f.pageFacts)), now)
	rows := func(list []answers.Named) []nameRow {
		out := make([]nameRow, 0, len(list))
		for _, n := range list {
			row := nameRow{Name: n.Name, Guest: n.Guest, Teen: n.Teen && policy.RunsAttendance(p, ev, g, f.rel)}
			if remove {
				row.Remove = &Dialog{ID: "remove-" + n.UID, OpenLabel: "Remove", OpenKind: "ghost", OpenName: "Remove " + n.Name,
					Title: "Take " + n.Name + " off " + day + "?", Text: "Their answer to this date is taken off. If that frees a seat, the next person waiting moves up and is told. They can answer again while they can see it.",
					CancelLabel: "Keep them", ConfirmLabel: "Remove", ConfirmKind: "danger",
					Action: "/dates/" + f.date.UID + "/people/" + n.UID + "/remove", CSRF: b.CSRF, Target: "#answer"}
			}
			out = append(out, row)
		}
		return out
	}
	b.Going, b.Waiting, b.Maybe, b.Cant = rows(af.going), rows(af.waiting), rows(af.maybe), rows(af.cant)
	if b.Names {
		var going []string
		for _, n := range b.Going {
			going = append(going, n.Name)
		}
		b.Coming = peopleOf(going, "")
	}
	full := !policy.HasSeat(f.event.Seats, af.counts.Going)
	b.SignIn = f.someone() == nil && !f.date.Cancelled() && !ended
	b.Guest = a.guestOpen(f)
	if f.guest != nil {
		b.GuestCancel = policy.GuestCanCancel(af.mine, ended) && !f.date.Cancelled()
		b.GuestGoing = !b.GuestCancel && policy.GuestCanAnswer(ev, f.date.Visibility, g, f.date.Cancelled(), ended)
		if af.mine == policy.AnswerGoing && status == "" {
			b.Mine = "You're going."
		}
	}
	b.Heading = "Who's coming"
	if af.mine == policy.AnswerWaiting && !f.date.Cancelled() {
		b.Waitlist = "You're on the waitlist, number " + strconv.Itoa(af.place) + ". If a seat opens, you'll move up and we'll tell you."
	}
	if b.CanAnswer {
		b.Heading = "Are you going?"
		b.Segment = Segment{Label: "Your answer", Name: "answer"}
		for _, v := range []string{policy.AnswerGoing, policy.AnswerMaybe, policy.AnswerCant} {
			o := SegmentOption{Label: answerLabels[v], Value: v, Pressed: af.mine == v}
			switch {
			case v == policy.AnswerGoing && af.mine == policy.AnswerWaiting:
				o.Label, o.Pressed = "On the waitlist", true
			case v == policy.AnswerGoing && full && af.mine != policy.AnswerGoing:
				o.Label = "Join the waitlist"
			}
			b.Segment.Options = append(b.Segment.Options, o)
		}
		if policy.CanAnswerSeries(p, ev, g, f.rel, f.event.Repeat != events.Once) {
			b.Series = true
			for _, sc := range []struct{ v, label string }{{policy.ScopeDate, "Just this date"}, {policy.ScopeFollowing, "This date and the ones after it"}, {policy.ScopeAll, "All event dates"}} {
				b.Scopes = append(b.Scopes, Choice{ID: "scope-" + sc.v, Name: "scope", Type: "radio", Value: sc.v, Label: sc.label, Checked: sc.v == policy.ScopeDate})
			}
		}
	}
	var parts []string
	if n := af.counts.Going; n > 0 {
		parts = append(parts, strconv.Itoa(n)+" going")
	}
	if n := af.counts.Waiting; n > 0 {
		parts = append(parts, strconv.Itoa(n)+" on the waitlist")
	}
	if n := af.counts.Maybe; n > 0 {
		parts = append(parts, strconv.Itoa(n)+" maybe")
	}
	if n := af.counts.Cant; n > 0 && b.ShowCant {
		parts = append(parts, strconv.Itoa(n)+" can't go")
	}
	b.Counts = strings.Join(parts, " · ")
	if b.Counts == "" {
		b.Counts = "No one has answered yet."
	}
	switch left := f.event.Seats - af.counts.Going; {
	case f.event.Seats == 0:
	case left <= 0:
		b.Seats = "All " + plural(f.event.Seats, "seat", "seats") + " are taken."
		if f.event.Seats == 1 {
			b.Seats = "The one seat is taken."
		}
	default:
		b.Seats = strconv.Itoa(left) + " of " + plural(f.event.Seats, "seat", "seats") + " left."
	}
	if f.event.VideoURL != "" && policy.CanSeeVideo(f.canManage(), af.mine) {
		b.Video = f.event.VideoURL
	}
	return b
}

func (a *App) getDate(w http.ResponseWriter, r *http.Request) {
	f, af, ok := a.loadDate(w, r)
	if !ok {
		return
	}
	block := ""
	if r.Header.Get("HX-Request") == "true" {
		if seq := r.URL.Query().Get("seq"); f.date.Cancelled() || (seq != "" && seq != strconv.Itoa(f.date.Sequence)) {
			w.Header().Set("HX-Refresh", "true")
		}
		block = "answer"
	}
	a.showDate(w, r, f, af, http.StatusOK, a.doneLine(f, af, r.URL.Query().Get("done")), block, nil)
}

// doneLine is the line a redirect asks for after a change. It shows only
// when what is stored bears it out, so a crafted address says nothing that
// isn't so.
func (a *App) doneLine(f eventFacts, af answerFacts, done string) string {
	switch {
	case policy.IsAnswer(done):
		if af.mine != done {
			return ""
		}
		return answerStatus(done, 1, 0)
	case done == "removed" && !f.canManage():
		return ""
	case done == "guest" && f.guest != nil && af.mine == policy.AnswerGoing:
		return "You're going. We've emailed you a link to see or cancel your RSVP."
	case done == "guest" && f.guest != nil && af.mine == policy.AnswerWaiting:
		return "We've emailed you a link to see or cancel your place on the waitlist."
	case done == "guest" && f.session != nil && af.mine == policy.AnswerGoing:
		return answerStatus(policy.AnswerGoing, 1, 0)
	case done == "guest-cancelled" && f.guest != nil && af.mine == policy.AnswerCancelled:
		return "Your RSVP is cancelled."
	case done == "guest", done == "guest-cancelled":
		return ""
	case done == "cancelled" && !f.date.Cancelled(),
		done == "restored" && f.date.Cancelled(),
		done == "opened" && !policy.MoreOpen(f.date.Visibility, f.event.Visibility),
		done == "closed" && f.date.Visibility != "":
		return ""
	}
	return dateStatuses[done]
}

// showDate renders the date page, or with block "answer" just the answer
// part, for htmx.
func (a *App) showDate(w http.ResponseWriter, r *http.Request, f eventFacts, af answerFacts, code int, status, block string, confirm *answerConfirm) {
	now := a.clock.Now()
	loc := viewerZone(f.pageFacts)
	start, end := f.date.StartsAt.In(loc), f.date.EndsAt.In(loc)
	when := timeSpan(start, end, now)
	moved := ""
	if f.date.Moved {
		if planned, err := time.Parse(events.WallLayout, f.date.Day+f.event.StartsLocal[10:]); err == nil {
			moved = "The clocks change that night and " + clockWords(planned) + " doesn't happen, so this date starts at " +
				clockWords(f.date.StartsAt.In(mustZone(f.event.Zone))) + " " + events.ZoneCity(f.event.Zone) + " time."
		}
	}
	manages := f.canManage()
	state := f.date.State(now)
	var stillOn bool
	if manages && !state.Started && state.Cancellation == policy.DateCancelledByPerson {
		_, stillOn, _ = f.event.FutureDateOn(f.date.Day, now)
	}
	groupName, groupHref := groupLink(f)
	opened := ""
	if f.date.Visibility != "" && policy.MoreOpen(f.date.Visibility, f.event.Visibility) && manages {
		opened = "This date is open wider than the rest of the event: " + visibilityLabels[f.date.Visibility] + ", where the event is " + visibilityLabels[f.event.Visibility] + "."
	}
	pageStatus, answerStatus := status, ""
	if block == "answer" || strings.HasPrefix(status, "You") || strings.HasPrefix(status, "Got it") {
		pageStatus, answerStatus = "", status
	}
	place := f.date.EffectivePlace(f.event)
	overrideTitle, overrideText := dateOverrideSummary(f.date, f.event)
	f.Data = struct {
		Event                        events.Event
		Day, When, ZoneLine          string
		Moved, Opened                string
		Visibility                   string
		Cancelled, BySeries          bool
		Past, SeesEvent              bool
		GroupName, GroupHref         string
		Place, Maps                  string
		HasOverride                  bool
		OverrideTitle, OverrideText  string
		DateNote                     string
		Status                       string
		CanCancel, CanOpen, CanEdit  bool
		CanRestore                   bool
		UID                          string
		Cancel, Restore              Dialog
		Answer                       answerBlock
		Share                        Field
		News                         newsBlock
		Attended                     *attendedBlock
		Banner                       Banner
		Medal                        Medal
	}{
		News: af.news, Attended: af.attended, Banner: heroBanner(f.event.UID), Medal: medalFor(start, now.In(loc)),
		Event: f.event, Day: longDay(start), When: when, ZoneLine: zoneLine(f.event.Zone, loc), Moved: moved, Opened: opened,
		Visibility: visibilityLabels[policy.Widest(f.event.Visibility, f.date.Visibility)],
		Cancelled:  f.date.Cancelled(), BySeries: state.Cancellation == policy.DateCancelledBySeries, Past: !f.date.EndsAt.After(now), SeesEvent: f.seesEvent(),
		GroupName: groupName, GroupHref: groupHref, Place: place, Maps: events.MapsLink(place),
		HasOverride: f.date.HasOverride(), OverrideTitle: overrideTitle, OverrideText: overrideText, DateNote: f.date.Note,
		Status:     pageStatus,
		CanCancel:  policy.CanCancelDate(manages, state),
		CanOpen:    policy.CanOpenDate(manages, state),
		CanEdit:    policy.CanEditDate(manages, state),
		CanRestore: policy.CanRestoreDate(manages, state, stillOn),
		UID:        f.date.UID,
		Cancel: Dialog{ID: "cancel-date", OpenLabel: "Cancel this date", OpenKind: "danger-outline",
			Title: "Cancel " + dayWords(start, now) + "?", Text: "Only this date is cancelled; the rest of the event stays as it is. " + willTell(af.telling) +
				" You can bring it back before it starts, while the event still meets that day.",
			CancelLabel: "Keep it", ConfirmLabel: "Cancel this date", ConfirmKind: "danger",
			Action: "/dates/" + f.date.UID + "/cancel", CSRF: a.csrfToken(r)},
		Restore: Dialog{ID: "restore-date", OpenLabel: "Bring this date back", OpenKind: "secondary",
			Title: "Bring back " + dayWords(start, now) + "?", Text: "It goes back on at the event's usual time.",
			CancelLabel: "Not now", ConfirmLabel: "Bring it back", ConfirmKind: "primary",
			Action: "/dates/" + f.date.UID + "/restore", CSRF: a.csrfToken(r)},
		Answer: a.answerView(f, af, r, answerStatus, confirm),
		Share:  Field{ID: "share-link", Name: "link", Label: "Link to this date", Value: a.origin + "/dates/" + f.date.UID, ReadOnly: true},
	}
	if block == "" && policy.CanSeeDate(nil, f.event.Policy(false), f.date.Visibility, f.group.Policy(), policy.NoMembership) {
		desc := longDay(start) + " · " + when
		if place != "" {
			desc += " · " + place
		}
		f.OG = &ogMeta{Title: f.event.Title, Description: ogSnippet(desc), URL: a.origin + "/dates/" + f.date.UID}
	}
	a.render(w, r, code, "date", block, f.page)
}

func dateOverrideSummary(d events.Row, e events.Event) (title, text string) {
	if !d.HasOverride() {
		return "", ""
	}
	var parts []string
	if d.CustomTime {
		parts = append(parts, "a different time")
	}
	if d.HasPlaceOverride {
		if d.PlaceOverride == "" {
			parts = append(parts, "no place listed")
		} else {
			parts = append(parts, "a different place")
		}
	}
	if len(parts) > 0 {
		return "Different this date", "This date has " + strings.Join(parts, " and ") + " than usual. Your RSVP still counts."
	}
	return "Note for this date", ""
}

// getDateICS downloads one date for a calendar app (DEC-93), to anyone who
// may see the date, with what its page shows: the event's description only
// to someone who may see the event (docs/HAZARDS.md section 2, #167), no
// group, and the video link as the page gives it (R41, R49).
func (a *App) getDateICS(w http.ResponseWriter, r *http.Request) {
	var mine string
	f, ok := a.loadEvent(w, r, true, func(q *sql.Tx, f *eventFacts) error {
		var err error
		if who := f.someone(); who != nil {
			mine, err = answers.Mine(r.Context(), q, f.date.ID, who.Person.ID)
		}
		return err
	})
	if !ok {
		return
	}
	var about, video string
	if f.seesEvent() {
		about = f.event.About
	}
	if f.date.Note != "" {
		if about != "" {
			about = f.date.Note + "\n\n" + about
		} else {
			about = f.date.Note
		}
	}
	// A cancelled date's page shows no answers, so no video link either.
	if !f.date.Cancelled() && policy.CanSeeVideo(f.canManage(), mine) {
		video = f.event.VideoURL
	}
	e := a.dateEvent(events.CalDate{UID: f.date.UID, Title: f.event.Title, Place: f.date.EffectivePlace(f.event), Zone: f.event.Zone, StartsAt: f.date.StartsAt,
		EndsAt: f.date.EndsAt, About: about, Video: video, Answer: mine, Cancelled: f.date.Cancelled(), Sequence: f.date.Sequence, UpdatedAt: f.date.UpdatedAt})
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="event.ics"`)
	w.Write(events.ICS("", 0, []events.ICSEvent{e}))
}

// dateEvent is one date as a calendar file gives it, the same in the
// one-date download and the feed: About and Video are already cleared for
// the viewer. Going is confirmed, Maybe and waiting tentative (DEC-71), and
// a cancelled date says so, so a calendar app takes it off.
func (a *App) dateEvent(c events.CalDate) events.ICSEvent {
	e := events.ICSEvent{UID: c.UID + "@" + a.cfg.SiteURL.Hostname(), Stamp: a.clock.Now(), Title: c.Title, Description: c.About,
		Link: a.origin + "/dates/" + c.UID, Video: c.Video, Location: c.Place, Zone: c.Zone, Start: c.StartsAt, End: c.EndsAt,
		Sequence: c.Sequence, Modified: c.UpdatedAt}
	switch {
	case c.Cancelled:
		e.Status = "CANCELLED"
	case c.Answer == policy.AnswerGoing:
		e.Status = "CONFIRMED"
	case c.Answer == policy.AnswerMaybe, c.Answer == policy.AnswerWaiting:
		e.Status = "TENTATIVE"
	}
	return e
}

// postAnswer saves a person's answer. A signed-out visitor who may see the
// date is sent to sign in; anyone who may not see it gets the not-found
// page, as for something missing.
func (a *App) postAnswer(w http.ResponseWriter, r *http.Request) {
	f, ok := a.loadEvent(w, r, true, nil)
	if !ok {
		return
	}
	who := f.someone() // a guest answers too, as guests may (R15)
	if who == nil {
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
		return
	}
	htmx := r.Header.Get("HX-Request") == "true"
	block := ""
	if htmx {
		block = "answer"
	}
	again := func(code int, status string, confirm *answerConfirm) {
		f, af, ok := a.loadDate(w, r)
		if !ok {
			return
		}
		if htmx {
			if seq := r.PostFormValue("seq"); seq != "" && seq != strconv.Itoa(f.date.Sequence) {
				w.Header().Set("HX-Refresh", "true")
			}
		}
		a.showDate(w, r, f, af, code, status, block, confirm)
	}
	if !a.limits.answers.Allow(who.Person.UID) {
		again(http.StatusTooManyRequests, "That's a lot of answers in a short time, so this one could not be saved. Try again in a little while.", nil)
		return
	}
	scope := r.PostFormValue("scope")
	if scope == "" {
		scope = policy.ScopeDate
	}
	c := &events.Answer{DateUID: f.date.UID, Status: r.PostFormValue("answer"), Scope: scope, Confirmed: r.PostFormValue("confirmed") == "yes"}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), c)
	switch {
	case errors.Is(err, events.ErrConfirmCantGo):
		again(http.StatusOK, "", &answerConfirm{Count: strconv.Itoa(c.Dates) + " dates", Scope: scope})
		return
	case errors.Is(err, events.ErrDateGone):
		again(http.StatusConflict, "This date can't be answered now. The page shows how things stand.", nil)
		return
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
		return
	case errors.Is(err, write.ErrNotAllowed):
		if !policy.IsAnswer(c.Status) || !policy.ValidScope(scope) {
			again(http.StatusUnprocessableEntity, "Choose Going, Maybe or Can't go.", nil)
			return
		}
		a.notFound(w, r)
		return
	case err != nil:
		a.serverError(w, r, err)
		return
	}
	if !htmx {
		http.Redirect(w, r, "/dates/"+f.date.UID+"?done="+c.Status, http.StatusSeeOther)
		return
	}
	again(http.StatusOK, answerStatus(c.Status, c.Dates, c.Waiting), nil)
}

// willTell says how many people a change will tell (DEC-175). The number is
// shown, not bound to the press.
func willTell(n int) string {
	switch n {
	case 0:
		return "No one else will be told."
	case 1:
		return "1 other person signed up will be told."
	}
	return strconv.Itoa(n) + " other people signed up will be told."
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// runDate runs a date command for someone who may see the date, and comes
// back to it. Anyone who may not run its event gets the not-found page, as
// for something missing.
func (a *App) runDate(w http.ResponseWriter, r *http.Request, c write.Command, done string) {
	f, ok := a.loadEvent(w, r, true, nil)
	if !ok {
		return
	}
	if !f.canManage() {
		a.notFound(w, r)
		return
	}
	back := "/dates/" + f.date.UID + "?done="
	if !a.limits.eventChanges.Allow(f.session.Person.UID) {
		http.Redirect(w, r, back+"many", http.StatusSeeOther)
		return
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), c)
	switch {
	case errors.Is(err, events.ErrDateGone):
		done = "gone"
	case errors.Is(err, write.ErrNotAllowed), errors.Is(err, write.ErrSignedOut):
		a.notFound(w, r)
		return
	case err != nil:
		a.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, back+done, http.StatusSeeOther)
}

func (a *App) postCancelDate(w http.ResponseWriter, r *http.Request) {
	a.runDate(w, r, events.CancelDate{UID: r.PathValue("uid")}, "cancelled")
}

func (a *App) postRestoreDate(w http.ResponseWriter, r *http.Request) {
	a.runDate(w, r, events.RestoreDate{UID: r.PathValue("uid")}, "restored")
}

// The form that opens one date wider than its series (P7): the series'
// visibility, or anything wider, with a reason when that is wider than the
// group (DEC-28).

type openDateData struct {
	Event      events.Event
	Day, UID   string
	Visibility []Choice
	Reason     Field
	ShowReason bool
	GroupVis   string
	Errors     []FieldError
}

func (a *App) openDateView(f eventFacts, checked, reason string, errs map[string]string) openDateData {
	same := Choice{ID: "vis-series", Name: "visibility", Type: "radio", Value: "", Label: "The same as the event",
		Hint: "Who can see the rest of the event: " + visibilityLabels[f.event.Visibility] + ".", Checked: checked == ""}
	var wider []string
	for _, v := range visibilities(f.event.ChurchWide()) {
		if policy.CanSetDateVisibility(f.event.Visibility, v, f.event.ChurchWide()) {
			wider = append(wider, v)
		}
	}
	gv := openedFrom(f, policy.Widest(f.event.Visibility, f.date.Visibility))
	d := openDateData{Event: f.event, Day: longDay(f.date.StartsAt.In(viewerZone(f.pageFacts))), UID: f.date.UID,
		Visibility: append([]Choice{same}, visibilityChoices("vis-", wider, checked, gv)...),
		Reason:     reasonField(reason, errs["reason"]), GroupVis: gv}
	for _, v := range wider {
		d.ShowReason = d.ShowReason || (gv != "" && policy.MoreOpen(v, gv))
	}
	d.Errors = errorSummary(d.Reason)
	if e := errs["visibility"]; e != "" {
		d.Visibility[0].Error = e
		d.Errors = append(d.Errors, FieldError{ID: d.Visibility[0].ID, Message: e})
	}
	return d
}

func (a *App) getOpenDate(w http.ResponseWriter, r *http.Request) {
	f, ok := a.loadEvent(w, r, true, nil)
	if !ok {
		return
	}
	if !policy.CanOpenDate(f.canManage(), f.date.State(a.clock.Now())) {
		a.notFound(w, r)
		return
	}
	f.Data = a.openDateView(f, f.date.Visibility, "", nil)
	a.render(w, r, http.StatusOK, "date_open", "", f.page)
}

func (a *App) postOpenDate(w http.ResponseWriter, r *http.Request) {
	f, ok := a.loadEvent(w, r, true, nil)
	if !ok {
		return
	}
	if !f.canManage() {
		a.notFound(w, r)
		return
	}
	vis := r.PostFormValue("visibility")
	raw := r.PostFormValue("reason")
	errs := map[string]string{}
	if !multiline(raw, events.MaxReason) {
		errs["reason"] = "Keep it under 500 characters."
	}
	if vis != "" && !policy.ValidVisibility(vis) {
		errs["visibility"] = "Choose who can see this date."
		vis = f.date.Visibility
	}
	if len(errs) > 0 {
		f.Data = a.openDateView(f, vis, raw, errs)
		a.render(w, r, http.StatusUnprocessableEntity, "date_open", "", f.page)
		return
	}
	c := &events.OpenDate{UID: f.date.UID, Visibility: vis, Reason: trimLines(raw), Private: r.PostFormValue("private") == "yes"}
	if !a.limits.eventChanges.Allow(f.session.Person.UID) {
		http.Redirect(w, r, "/dates/"+f.date.UID+"?done=many", http.StatusSeeOther)
		return
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), c)
	switch {
	case errors.Is(err, events.ErrMorePrivate):
		a.showPrivate(w, r, f.pageFacts, privateView{Event: f.event, Date: &f.date, Day: longDay(f.date.StartsAt.In(viewerZone(f.pageFacts))),
			From: visibilityLabels[policy.Widest(f.event.Visibility, f.date.Visibility)], To: visibilityLabels[policy.Widest(f.event.Visibility, vis)],
			Action: "/dates/" + f.date.UID + "/open", Back: "/dates/" + f.date.UID + "/open",
			Hidden: []Hidden{{"visibility", vis}, {"reason", trimLines(raw)}}}, c.Unseen)
		return
	case errors.Is(err, events.ErrDateGone):
		http.Redirect(w, r, "/dates/"+f.date.UID+"?done=gone", http.StatusSeeOther)
		return
	case errors.Is(err, write.ErrNotAllowed), errors.Is(err, write.ErrSignedOut):
		a.notFound(w, r)
		return
	case err != nil:
		a.serverError(w, r, err)
		return
	}
	done := "opened"
	if vis == "" {
		done = "closed"
	}
	http.Redirect(w, r, "/dates/"+f.date.UID+"?done="+done, http.StatusSeeOther)
}

type editDateData struct {
	Event                       events.Event
	UID, Day, ZoneHint          string
	Time, Hours, Minutes, Place Field
	Note                        Field
	Errors                      []FieldError
	HasOverride                 bool
	Reset                       Dialog
}

func (a *App) editDateView(r *http.Request, f eventFacts, hm, hours, mins, place, note string, errs map[string]string) editDateData {
	placeHint := "Leave as-is to use the event's usual place, or clear it for no place on this date."
	if f.event.Place != "" {
		placeHint = "Usual place: " + f.event.Place + ". Change it for this date alone, or leave blank."
	}
	d := editDateData{
		Event:       f.event,
		UID:         f.date.UID,
		Day:         longDay(f.date.StartsAt.In(viewerZone(f.pageFacts))),
		ZoneHint:    "Times are in " + events.ZoneCity(f.event.Zone) + " time (" + f.event.Zone + ").",
		Time:        Field{ID: "time", Name: "time", Label: "Start time", Type: "time", Value: hm, Required: true, Error: errs["time"]},
		Hours:       Field{ID: "hours", Name: "hours", Label: "Hours", Type: "number", Inputmode: "numeric", Value: hours, MaxLength: 3, Error: errs["hours"]},
		Minutes:     Field{ID: "minutes", Name: "minutes", Label: "Minutes", Type: "number", Inputmode: "numeric", Value: mins, MaxLength: 2},
		Place:       Field{ID: "place", Name: "place", Label: "Place", Hint: placeHint, Value: place, MaxLength: events.MaxPlace, Error: errs["place"]},
		Note:        Field{ID: "note", Name: "note", Label: "Note for this date", Hint: "Optional, shown on this date's page (for example, what to bring or where to park).", Value: note, MaxLength: events.MaxDateNote, Rows: 4, Error: errs["note"]},
		HasOverride: f.date.HasOverride(),
		Reset: Dialog{
			ID: "reset-date", OpenLabel: "Reset to the event's usual details", OpenKind: "secondary",
			Title: "Reset this date?", Text: "This puts the date back to the event's usual time and place and removes its note. People signed up keep their RSVPs and get a notice.",
			CancelLabel: "Keep my changes", ConfirmLabel: "Reset this date", ConfirmKind: "primary",
			Action: "/dates/" + f.date.UID + "/edit", CSRF: a.csrfToken(r),
			Hidden: []Hidden{{Name: "reset", Value: "1"}},
		},
	}
	focusFirstError(&d.Time, &d.Hours, &d.Place, &d.Note)
	d.Errors = errorSummary(d.Time, d.Hours, d.Place, d.Note)
	return d
}

func (a *App) getEditDate(w http.ResponseWriter, r *http.Request) {
	f, ok := a.loadEvent(w, r, true, nil)
	if !ok {
		return
	}
	if !policy.CanEditDate(f.canManage(), f.date.State(a.clock.Now())) {
		a.notFound(w, r)
		return
	}
	dur := int(f.date.EndsAt.Sub(f.date.StartsAt).Minutes())
	hm := f.date.StartsAt.In(mustZone(f.event.Zone)).Format("15:04")
	f.Data = a.editDateView(r, f, hm, strconv.Itoa(dur/60), strconv.Itoa(dur%60), f.date.EffectivePlace(f.event), f.date.Note, nil)
	a.render(w, r, http.StatusOK, "date_edit", "", f.page)
}

func (a *App) postEditDate(w http.ResponseWriter, r *http.Request) {
	f, ok := a.loadEvent(w, r, true, nil)
	if !ok {
		return
	}
	if !policy.CanEditDate(f.canManage(), f.date.State(a.clock.Now())) {
		a.notFound(w, r)
		return
	}
	if !a.limits.eventChanges.Allow(f.session.Person.UID) {
		http.Redirect(w, r, "/dates/"+f.date.UID+"?done=many", http.StatusSeeOther)
		return
	}
	if r.PostFormValue("reset") == "1" {
		err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), events.EditDate{UID: f.date.UID, Reset: true})
		switch {
		case errors.Is(err, events.ErrDateGone), errors.Is(err, events.ErrPastStart):
			http.Redirect(w, r, "/dates/"+f.date.UID+"?done=gone", http.StatusSeeOther)
			return
		case errors.Is(err, write.ErrNotAllowed), errors.Is(err, write.ErrSignedOut):
			a.notFound(w, r)
			return
		case err != nil:
			a.serverError(w, r, err)
			return
		}
		http.Redirect(w, r, "/dates/"+f.date.UID+"?done=reset", http.StatusSeeOther)
		return
	}

	hm := strings.TrimSpace(r.PostFormValue("time"))
	if len(hm) == 8 {
		hm = hm[:5]
	}
	hoursStr := strings.TrimSpace(r.PostFormValue("hours"))
	minsStr := strings.TrimSpace(r.PostFormValue("minutes"))
	place, okPlace := text(r, "place", events.MaxPlace)
	rawNote := r.PostFormValue("note")
	errs := map[string]string{}
	if t, err := time.Parse("15:04", hm); err != nil || t.Format("15:04") != hm {
		errs["time"] = "Choose the time it starts, like 7:00 pm."
	}
	hours, herr := strconv.Atoi(orZero(hoursStr))
	mins, merr := strconv.Atoi(orZero(minsStr))
	total := hours*60 + mins
	if herr != nil || merr != nil || hours < 0 || mins < 0 || mins > 59 || total < 1 || total > events.MaxMinutes {
		errs["hours"] = "Choose how long it lasts: at least a minute, and on the same day."
	} else if errs["time"] == "" {
		loc := mustZone(f.event.Zone)
		if day, err := time.ParseInLocation(events.DayLayout, f.date.Day, loc); err == nil {
			hmParsed, _ := time.Parse("15:04", hm)
			sAt, _, _ := events.Resolve(day.Year(), day.Month(), day.Day(), hmParsed.Hour(), hmParsed.Minute(), loc)
			eAt := sAt.Add(time.Duration(total) * time.Minute)
			sameSchedule := sAt.Equal(f.date.StartsAt) && eAt.Equal(f.date.EndsAt)
			if !sameSchedule && eAt.In(loc).Format(events.DayLayout) != f.date.Day {
				errs["hours"] = "Keep the end time on the same day."
			}
		}
	}
	if !okPlace {
		errs["place"] = "Keep the place on one line, under 200 characters."
	}
	if !multiline(rawNote, events.MaxDateNote) {
		errs["note"] = "Keep the note under 500 characters."
	}
	note := trimLines(rawNote)
	if len(errs) > 0 {
		f.Data = a.editDateView(r, f, hm, hoursStr, minsStr, place, rawNote, errs)
		a.render(w, r, http.StatusUnprocessableEntity, "date_edit", "", f.page)
		return
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), events.EditDate{
		UID: f.date.UID, StartTime: hm, Minutes: total, Place: place, Note: note,
	})
	switch {
	case errors.Is(err, events.ErrBadMinutes):
		errs["hours"] = "Keep the end time on the same day."
		f.Data = a.editDateView(r, f, hm, hoursStr, minsStr, place, rawNote, errs)
		a.render(w, r, http.StatusUnprocessableEntity, "date_edit", "", f.page)
		return
	case errors.Is(err, events.ErrPastStart):
		errs["time"] = "That time has already passed. Choose a later time today."
		f.Data = a.editDateView(r, f, hm, hoursStr, minsStr, place, rawNote, errs)
		a.render(w, r, http.StatusUnprocessableEntity, "date_edit", "", f.page)
		return
	case errors.Is(err, events.ErrDateGone):
		http.Redirect(w, r, "/dates/"+f.date.UID+"?done=gone", http.StatusSeeOther)
		return
	case errors.Is(err, write.ErrNotAllowed), errors.Is(err, write.ErrSignedOut):
		a.notFound(w, r)
		return
	case err != nil:
		a.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/dates/"+f.date.UID+"?done=edited", http.StatusSeeOther)
}
