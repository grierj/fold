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
	"fold/internal/rooms"
	"fold/internal/signups"
	"fold/internal/write"
)

// One date's page, and what the people running its event do to that date alone:
// cancel it, bring it back, or open it wider than its series.

var dateStatuses = map[string]string{
	"room":      "That room could not be booked. The date is unchanged. Check the room and time before trying again.",
	"cancelled": "This date is cancelled.",
	"restored":  "This date is back on.",
	"removed":   "Removed from this date.",
	"opened":    "Saved.",
	"closed":    "Saved. This date is back to who can see the rest of the event.",
	"edited":    "Saved.",
	"requested": "Waiting for approval. Your current booking stays in place.",
	"reset":     "Back to the event's usual time and place.",
	"gone":      "That could not be done. The page shows how things stand now.",
	"many":      "That's a lot of changes in a short time, so this one could not be saved. Try again in a little while.",
}

// Keep a long description from burying the RSVP on a phone. Break at a
// paragraph or word when possible and leave the rest in a native disclosure.
func invitationText(s string) (string, string) {
	text := []rune(s)
	if len(text) <= 240 && strings.Count(s, "\n") < 4 {
		return s, ""
	}
	intro := string(text[:min(len(text), 220)])
	if i := strings.IndexByte(intro, '\n'); i > 0 {
		intro = intro[:i]
	} else if i := strings.LastIndexByte(intro, ' '); i > 0 {
		intro = intro[:i]
	}
	return intro, strings.TrimSpace(s[len(intro):])
}

// answerFacts are what the date page shows about answers, read in the page's one
// read. Can't go is read only for those who may see it.
type answerFacts struct {
	fee                         feeView
	restore                     Select
	mine                        string
	triedGoing                  bool
	place                       int // on the waitlist, from 1
	counts                      answers.Counts
	going, maybe, cant, waiting []answers.Named
	telling                     int  // for those running it: whom cancelling tells
	open                        bool // who's coming stays open, after a removal
	news                        newsBlock
	signup                      signups.List
	attended                    *attendedBlock // only for those policy.CanSeeAttendance allows
	liveVer                     uint64
}

// attendedBlock is how many came, and the way to take attendance while the
// viewer may.
type attendedBlock struct {
	Line string
	Take bool
}

// Each live fragment needs the viewer's answer, but only its own list.
func datePart(r *http.Request) string {
	if r.Header.Get("HX-Request") != "true" {
		return ""
	}
	if r.Method == http.MethodGet && r.URL.Query().Get("part") == "signup" {
		return "signup"
	}
	return "answer"
}

func (a *App) loadDate(w http.ResponseWriter, r *http.Request) (eventFacts, answerFacts, bool) {
	part := datePart(r)
	af := answerFacts{liveVer: a.live.Version("date:" + r.PathValue("uid"))}
	f, ok := a.loadEvent(w, r, true, func(q *sql.Tx, f *eventFacts) error {
		ctx, p, ev, g := r.Context(), f.viewer(), f.ev(), f.group.Policy()
		var err error
		if who := f.someone(); who != nil {
			if af.mine, err = answers.Mine(ctx, q, f.date.ID, who.Person.ID); err != nil {
				return err
			}
			if part != "signup" && af.mine == policy.AnswerWaiting {
				if af.place, err = answers.Place(ctx, q, f.date.ID, who.Person.ID); err != nil {
					return err
				}
			}
		}
		if part != "answer" {
			af.signup, err = signups.ListForDate(ctx, q, f.date.ID)
			if err != nil || part == "signup" {
				return err
			}
		}
		if af.fee, err = f.feeView(ctx, q); err != nil {
			return err
		}
		if f.date.Cancelled() && f.canManage() {
			list, err := rooms.Choices(ctx, q, p)
			if err != nil {
				return err
			}
			af.restore = Select{ID: "restore-room", Name: "room", Label: "Restore with a different room"}
			for _, room := range list {
				if room.UID != f.date.RoomUID && (policy.IsAdmin(p) || !room.Approval) {
					af.restore.Options = append(af.restore.Options, Option{Value: room.UID, Label: roomLabel(room)})
				}
			}
		}
		aud := announce.Audience{Kind: policy.AudienceDate, EventID: f.event.ID, DateID: f.date.ID}
		if af.news, err = a.newsFor(ctx, q, f.pageFacts, aud, f.date.UID, "Write to the people signed up"); err != nil {
			return err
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

// answerBlock is the part of the date page that answering swaps: the control,
// the status line that stays, the person's place on the waitlist, who is coming,
// and the video link. Can't go is in it only for those running the event, and so
// is Remove beside each name.
type answerBlock struct {
	UID                         string
	CanAnswer, SignIn           bool
	Guest                       bool // a stranger may RSVP as a guest
	GuestGoing, GuestCancel     bool
	ClaimSeat, MissedSeat       bool
	Automatic                   bool
	Mine                        string
	Heading                     string
	Segment                     Segment
	Scope                       *Select
	KeepScope                   bool
	Status                      string
	WaitStatus, Waitlist        string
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

type nameRow struct {
	Name   string
	Teen   bool
	Guest  bool // marked "Guest"
	Remove *Dialog
}

// answerConfirm asks before a Can't go for several dates.
type answerConfirm struct {
	Count string
	Scope string
}

var answerLabels = map[string]string{policy.AnswerGoing: "Going", policy.AnswerMaybe: "Maybe", policy.AnswerCant: "Can't go"}

// answerStatus is the line that stays after an answer. dates is the count the
// answer itself wrote, and waiting how many of them were full; a redirect, which
// can't carry a count it can vouch for, words it for one date. A single date's
// place on the waitlist has its own line.
func answerStatus(answer string, dates, waiting int) string {
	switch answer {
	case policy.AnswerGoing:
		switch {
		case dates > 1 && waiting == dates:
			return "Those " + strconv.Itoa(dates) + " dates are full, so you're on their waitlists. " + events.WaitlistRule
		case dates > 1 && waiting > 0:
			return "You're going to " + strconv.Itoa(dates-waiting) + " of " + strconv.Itoa(dates) + " dates. " + strconv.Itoa(waiting) +
				" are full, so you're on their waitlists. " + events.WaitlistRule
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
					Title: "Take " + n.Name + " off " + day + "?", Text: "They can answer again while they can see this date. " + events.WaitlistRule,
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
	full := !policy.HasSeat(f.date.Seats(f.event), af.counts.Going)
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
	if f.date.NeedsRoom {
		b.SignIn, b.GuestGoing, b.Guest = false, false, false
		b.CanAnswer = b.CanAnswer && policy.WithdrawWhileWaiting(af.mine)
	}
	if !ended && !f.date.Cancelled() && !f.date.NeedsRoom {
		b.Automatic = policy.CanPromote(true, false, f.date.StartsAt, now)
		switch {
		case af.mine == policy.AnswerWaiting && b.Automatic:
			b.WaitStatus = "You're on the waitlist, number " + strconv.Itoa(af.place) + "."
			b.Waitlist = "We'll email you if you get a seat. " + events.WaitlistRule
		case af.mine == policy.AnswerWaiting:
			b.ClaimSeat = !full && (b.CanAnswer || b.GuestCancel)
			b.MissedSeat = full && af.triedGoing
			b.WaitStatus = "You're on the waitlist."
			b.Waitlist = events.LateWaitlistRule
		case full && af.mine != policy.AnswerGoing:
			b.Waitlist = events.WaitlistRule
			if !b.Automatic {
				b.Waitlist = events.LateWaitlistRule
			}
		}
	}
	if b.CanAnswer || b.SignIn || b.GuestGoing || b.ClaimSeat {
		b.Heading = "Are you going?"
	} else if b.GuestCancel {
		b.Heading = "Your RSVP"
	}
	if b.CanAnswer {
		b.Segment = Segment{Label: "Your answer", Name: "answer"}
		for _, v := range []string{policy.AnswerGoing, policy.AnswerMaybe, policy.AnswerCant} {
			if f.date.NeedsRoom && v != policy.AnswerCant {
				continue
			}
			o := SegmentOption{Label: answerLabels[v], Value: v, Pressed: af.mine == v}
			switch {
			case v == policy.AnswerGoing && b.ClaimSeat:
				o.Label = "Claim a seat"
			case v == policy.AnswerGoing && af.mine == policy.AnswerWaiting:
				o.Label, o.Pressed = "On the waitlist", true
			case v == policy.AnswerGoing && full && af.mine != policy.AnswerGoing:
				o.Label = "Join the waitlist"
			}
			b.Segment.Options = append(b.Segment.Options, o)
		}
		if !f.date.NeedsRoom && policy.CanAnswerSeries(p, ev, g, f.rel, f.event.Repeat != events.Once) {
			// A live headcount refresh must not silently change a pending
			// choice. A completed answer starts over at just this date.
			b.KeepScope = r.Method == http.MethodGet && r.Header.Get("HX-Request") == "true"
			b.Scope = &Select{ID: "scope", Name: "scope", Label: "Answer for",
				Hint: "New dates added later won't be answered for you.", Options: []Option{
					{Value: policy.ScopeDate, Label: "Just this date", Selected: true},
					{Value: policy.ScopeFollowing, Label: "This and later dates"},
					{Value: policy.ScopeAll, Label: "All event dates"},
				}}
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
	seats := f.date.Seats(f.event)
	switch left := seats - af.counts.Going; {
	case seats == 0:
	case left <= 0:
		b.Seats = "All " + plural(seats, "seat", "seats") + " are taken."
		if seats == 1 {
			b.Seats = "The one seat is taken."
		}
	default:
		b.Seats = strconv.Itoa(left) + " of " + plural(seats, "seat", "seats") + " left."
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
	block := datePart(r)
	if block != "" {
		if seq := r.URL.Query().Get("seq"); f.date.Cancelled() || (seq != "" && seq != strconv.Itoa(f.date.Sequence)) {
			w.Header().Set("HX-Refresh", "true")
		}
		if block == "signup" {
			f.Data = struct{ Signup signupBlock }{a.signupView(r, f, af, a.clock.Now())}
			a.render(w, r, http.StatusOK, "date", block, f.page)
			return
		}
	}
	done := r.URL.Query().Get("done")
	af.triedGoing = done == policy.AnswerGoing
	a.showDate(w, r, f, af, http.StatusOK, a.doneLine(f, af, done), block, nil)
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
		var err error
		_, stillOn, err = f.event.FutureDateOn(f.date.Day, now)
		if err != nil {
			a.serverError(w, r, err)
			return
		}
	}
	groupName, groupHref := groupLink(f)
	opened := ""
	if f.date.Visibility != "" && policy.MoreOpen(f.date.Visibility, f.event.Visibility) && manages {
		opened = "This date is open wider than the rest of the event: " + visibilityLabels[f.date.Visibility] + ", where the event is " + visibilityLabels[f.event.Visibility] + "."
	}
	pageStatus, pageWarning, roomNotice, answerStatus := status, "", "", ""
	if status == dateStatuses["room"] || status == dateStatuses["gone"] || status == dateStatuses["many"] {
		pageStatus, pageWarning = "", status
	}
	if f.date.NeedsRoom && !f.date.Cancelled() && f.date.EndsAt.After(now) {
		roomNotice = "New RSVPs are paused until a room is confirmed."
	}
	if block == "answer" || strings.HasPrefix(status, "You") || strings.HasPrefix(status, "Got it") {
		pageStatus, answerStatus = "", status
	}
	cover := coverFor(f.event.Title)
	var about, moreAbout, eventHref string
	if f.seesEvent() {
		about, moreAbout = invitationText(f.event.About)
		eventHref = "/events/" + f.event.UID
	}
	place := f.date.EffectivePlace(f.event)
	var roomWindow string
	if manages && f.date.RoomUID != "" && !f.date.Cancelled() {
		window := f.date.Reservation()
		church := churchZone(f.pageFacts)
		roomWindow = span(window.BusyFrom(), window.BusyUntil(), church, now) + " (" + church.String() + ")"
	}
	overrideTitle, overrideText := dateOverrideSummary(f.date, f.event)
	f.Data = struct {
		Fee                                feeView
		Title, About, MoreAbout, EventHref string
		Repeats                            bool
		Day, When, ZoneLine                string
		Moved, Opened                      string
		Visibility                         string
		Cancelled, BySeries                bool
		Past, ChurchWide, CanSubscribe     bool
		GroupName, GroupHref               string
		Place, Maps, RoomWindow            string
		HasOverride                        bool
		OverrideTitle, OverrideText        string
		DateNote                           string
		Status, Warning, RoomNotice        string
		CanRemoveRoom                      bool
		CanCancel, CanOpen, CanEdit        bool
		CanRestore                         bool
		RestoreRoom                        Select
		UID                                string
		Cancel, Restore                    Dialog
		Answer                             answerBlock
		Signup                             signupBlock
		Share                              Field
		News                               newsBlock
		Attended                           *attendedBlock
		Cover                              string
	}{
		Fee: af.fee, News: af.news, Attended: af.attended, Cover: cover, CanSubscribe: policy.CanHaveFeed(f.viewer()),
		Title: f.event.Title, About: about, MoreAbout: moreAbout, EventHref: eventHref, Repeats: f.event.Repeat != events.Once,
		Day: longDay(start), When: when, ZoneLine: zoneLine(f.event.Zone, loc), Moved: moved, Opened: opened,
		Visibility: visibilityLabels[policy.Widest(f.event.Visibility, f.date.Visibility)],
		Cancelled:  f.date.Cancelled(), BySeries: state.Cancellation == policy.DateCancelledBySeries, Past: !f.date.EndsAt.After(now), ChurchWide: f.event.ChurchWide() && eventHref != "",
		GroupName: groupName, GroupHref: groupHref, Place: place, RoomWindow: roomWindow, Maps: events.MapsLink(place),
		HasOverride: overrideTitle != "", OverrideTitle: overrideTitle, OverrideText: overrideText, DateNote: f.date.Note,
		Status:        pageStatus,
		Warning:       pageWarning,
		RoomNotice:    roomNotice,
		CanCancel:     policy.CanCancelDate(manages, state),
		CanOpen:       policy.CanOpenDate(manages, state),
		CanRemoveRoom: policy.CanManageRooms(f.viewer()) && f.date.RoomUID != "" && policy.CanEditDate(manages, state),
		CanEdit:       policy.CanEditDate(manages, state),
		RestoreRoom:   af.restore,
		CanRestore:    policy.CanRestoreDate(manages, state, stillOn),
		UID:           f.date.UID,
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
		Signup: a.signupView(r, f, af, now),
		Share:  Field{ID: "share-link", Name: "link", Label: "Link to this date", Value: a.origin + "/dates/" + f.date.UID, ReadOnly: true},
	}
	if block == "" && policy.CanSeeDate(nil, f.event.Policy(false), f.date.Visibility, f.group.Policy(), policy.NoMembership) {
		desc := longDay(start) + " · " + when
		if place != "" {
			desc += " · " + place
		}
		f.OG = &ogMeta{Image: a.coverURL(cover), Title: f.event.Title, Description: ogSnippet(desc), URL: a.origin + "/dates/" + f.date.UID}
	}
	a.render(w, r, code, "date", block, f.page)
}

func dateOverrideSummary(d events.Row, e events.Event) (title, text string) {
	if !d.CustomTime && !d.HasPlaceOverride && d.Note == "" {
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

// getDateICS downloads one date for a calendar app, to anyone who may see the
// date, with what its page shows: the event's description only to someone who
// may see the event, no group, and the video link as the page gives it.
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

// dateEvent is one date as a calendar file gives it, the same in the one-date
// download and the feed: About and Video are already cleared for the viewer.
// Going is confirmed, Maybe and waiting tentative, and a cancelled date says so,
// so a calendar app takes it off.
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
	htmx := r.Header.Get("HX-Request") == "true"
	signIn := func() {
		// A session can end while the invitation is open. Navigate the
		// whole page rather than swapping a sign-in form into the RSVP.
		if htmx {
			w.Header().Set("HX-Redirect", f.SignInHref)
			return
		}
		http.Redirect(w, r, f.SignInHref, http.StatusSeeOther)
	}
	who := f.someone() // a guest answers too, as guests may
	if who == nil {
		signIn()
		return
	}
	block := ""
	if htmx {
		block = "answer"
	}
	scope := r.PostFormValue("scope")
	if scope == "" {
		scope = policy.ScopeDate
	}
	c := &events.Answer{DateUID: f.date.UID, Status: r.PostFormValue("answer"), Scope: scope, Confirmed: r.PostFormValue("confirmed") == "yes"}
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
		af.triedGoing = c.Dates == 1 && c.Waiting == 1
		a.showDate(w, r, f, af, code, status, block, confirm)
	}
	if !a.limits.answers.Allow(who.Person.UID) {
		again(http.StatusTooManyRequests, "That's a lot of answers in a short time, so this one could not be saved. Try again in a little while.", nil)
		return
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), c)
	switch {
	case errors.Is(err, events.ErrConfirmCantGo):
		again(http.StatusOK, "", &answerConfirm{Count: strconv.Itoa(c.Dates) + " dates", Scope: scope})
		return
	case errors.Is(err, events.ErrDateGone):
		again(http.StatusConflict, "This date can't be answered now. The page shows how things stand.", nil)
		return
	case errors.Is(err, write.ErrSignedOut):
		signIn()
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

// willTell says how many people a change will tell. The number is shown, not
// bound to the press.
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
	case roomProblem(err) != "":
		done = "room"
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
	a.runDate(w, r, events.RestoreDate{UID: r.PathValue("uid"), RoomUID: r.PostFormValue("room")}, "restored")
}

// The form that opens one date wider than its series: the series' visibility, or
// anything wider, with a reason when that is wider than the group.

type openDateData struct {
	AlreadyPublic bool
	Event         events.Event
	Day, UID      string
	Visibility    []Choice
	Reason        Field
	ShowReason    bool
	GroupVis      string
	Errors        []FieldError
}

func (a *App) openDateView(f eventFacts, checked, reason string, errs map[string]string) openDateData {
	same := Choice{ID: "vis-series", Name: "visibility", Type: "radio", Value: "", Label: "The same as the event",
		Hint: "Who can see the rest of the event: " + visibilityLabels[f.event.Visibility] + ".", Checked: !policy.MoreOpen(checked, f.event.Visibility)}
	if f.date.Visibility != "" && !policy.MoreOpen(f.date.Visibility, f.event.Visibility) {
		same.Hint += " Saving clears this date’s earlier setting so it follows the event if you change it later."
	}
	var wider []string
	for _, v := range visibilities(f.event.ChurchWide()) {
		if policy.CanSetDateVisibility(f.event.Visibility, v, f.event.ChurchWide()) {
			wider = append(wider, v)
		}
	}
	gv := openedFrom(f, policy.Widest(f.event.Visibility, f.date.Visibility))
	d := openDateData{AlreadyPublic: len(wider) == 0 && f.date.Visibility == "" && len(errs) == 0,
		Event: f.event, Day: longDay(f.date.StartsAt.In(viewerZone(f.pageFacts))), UID: f.date.UID,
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

type dateForm struct {
	Limit                             string
	Location                          string
	Time, Hours, Minutes, Place, Note string
}

type editDateData struct {
	Limit                       Field
	Location                    Select
	Sequence                    int
	Conflict                    string
	Draft                       *dateForm
	Event                       events.Event
	UID, Day, ZoneHint          string
	Time, Hours, Minutes, Place Field
	Note                        Field
	Errors                      []FieldError
	HasOverride                 bool
	Reset                       Dialog
}

func (a *App) editDateView(r *http.Request, f eventFacts, v dateForm, errs map[string]string) editDateData {
	placeHint := "The event has no usual place. Add one for this date alone, or leave blank."
	if f.event.Place != "" {
		placeHint = "Usual place: " + f.event.Place + ". Change it for this date alone, or leave blank."
	}
	d := editDateData{
		Limit:       Field{ID: "date_limit", Name: "date_limit", Type: "number", Inputmode: "numeric", Value: v.Limit, Label: "RSVP limit for this date", Hint: "Leave blank to use the event limit or the room’s capacity. A lower limit must fit everyone already going.", Error: errs["date_limit"]},
		Sequence:    f.date.Sequence,
		Event:       f.event,
		UID:         f.date.UID,
		Day:         longDay(f.date.StartsAt.In(viewerZone(f.pageFacts))),
		ZoneHint:    "Times are in " + events.ZoneCity(f.event.Zone) + " time (" + f.event.Zone + ").",
		Time:        Field{ID: "time", Name: "time", Label: "Start time", Type: "time", Value: v.Time, Required: true, Error: errs["time"]},
		Hours:       Field{ID: "hours", Name: "hours", Label: "Hours", Type: "number", Inputmode: "numeric", Value: v.Hours, MaxLength: 3, Error: errs["hours"]},
		Minutes:     Field{ID: "minutes", Name: "minutes", Label: "Minutes", Type: "number", Inputmode: "numeric", Value: v.Minutes, MaxLength: 2},
		Place:       Field{ID: "place", Name: "place", Label: "Place", Hint: placeHint + " " + placeHelp, Value: v.Place, MaxLength: events.MaxPlace, Error: errs["place"]},
		Note:        Field{ID: "note", Name: "note", Label: "Note for this date", Hint: "Optional, shown on this date's page (for example, what to bring or where to park).", Value: v.Note, MaxLength: events.MaxDateNote, Rows: 4, Error: errs["note"]},
		HasOverride: f.date.HasOverride(),
		Reset: Dialog{
			ID: "reset-date", OpenLabel: "Reset to the event's usual details", OpenKind: "secondary",
			Title: "Reset this date?", Text: "This restores the usual time and place and removes the note. People keep their RSVPs. We'll tell them if the details change.",
			CancelLabel: "Keep my changes", ConfirmLabel: "Reset this date", ConfirmKind: "primary",
			Action: "/dates/" + f.date.UID + "/edit", CSRF: a.csrfToken(r),
			Hidden: []Hidden{{Name: "reset", Value: "1"}, {Name: "seq", Value: strconv.Itoa(f.date.Sequence)}},
		},
	}
	if f.date.CustomTime {
		d.Time.Hint = "Usual schedule: " + pattern(f.event, a.clock.Now()) + "."
	}
	focusFirstError(&d.Time, &d.Hours, &d.Limit, &d.Place, &d.Note)
	d.Errors = errorSummary(d.Time, d.Hours, d.Limit, d.Place, d.Note)
	return d
}

func (a *App) getEditDate(w http.ResponseWriter, r *http.Request) {
	a.showCurrentDate(w, r, http.StatusOK, nil)
}

func (a *App) showCurrentDate(w http.ResponseWriter, r *http.Request, status int, draft *dateForm) {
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
	current := dateForm{Time: hm, Hours: strconv.Itoa(dur / 60), Minutes: strconv.Itoa(dur % 60), Place: f.date.EffectivePlace(f.event), Note: f.date.Note}
	if f.date.SeatLimit > 0 {
		current.Limit = strconv.Itoa(f.date.SeatLimit)
	}
	if f.date.NeedsRoom {
		current.Location = "keep"
		current.Place = ""
	}
	if f.date.RoomUID != "" {
		current.Location = "room-" + f.date.RoomUID
		current.Place = ""
	}
	d := a.editDateView(r, f, current, nil)
	if !a.dateRoomOptions(w, r, f, &d, current.Location) {
		return
	}
	if status == http.StatusConflict {
		d.Conflict = "This date changed while you were editing. The form shows the latest details. Compare them with your draft and apply the changes you still want."
		d.Draft = draft
		if draft == nil {
			d.Conflict = "This date changed before you could reset it. Review the latest details below before trying again."
		}
	}
	f.Data = d
	a.render(w, r, status, "date_edit", "", f.page)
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
	var requested bool
	cmd := events.EditDate{Requested: &requested, UID: f.date.UID, Reset: r.PostFormValue("reset") == "1", Sequence: f.date.Sequence}
	var draft *dateForm
	if !cmd.Reset {
		draft = &dateForm{
			Limit:    r.PostFormValue("date_limit"),
			Location: r.PostFormValue("location"),
			Time:     strings.TrimSpace(r.PostFormValue("time")),
			Hours:    strings.TrimSpace(r.PostFormValue("hours")),
			Minutes:  strings.TrimSpace(r.PostFormValue("minutes")),
			Place:    strings.TrimSpace(r.PostFormValue("place")),
			Note:     r.PostFormValue("note"),
		}
		if len(draft.Time) == 8 {
			draft.Time = draft.Time[:5]
		}
	}
	if r.PostFormValue("seq") != strconv.Itoa(f.date.Sequence) {
		a.showCurrentDate(w, r, http.StatusConflict, draft)
		return
	}
	invalid := func(errs map[string]string) {
		d := a.editDateView(r, f, *draft, errs)
		if !a.dateRoomOptions(w, r, f, &d, draft.Location) {
			return
		}
		if msg := errs["location"]; msg != "" {
			d.Location.Error = msg
			d.Errors = append(d.Errors, FieldError{ID: "location", Message: msg})
		}
		f.Data = d
		a.render(w, r, http.StatusUnprocessableEntity, "date_edit", "", f.page)
	}
	if draft != nil {
		total, errs, err := draft.check(f)
		if err != nil {
			a.serverError(w, r, err)
			return
		}
		if len(errs) > 0 {
			invalid(errs)
			return
		}
		if r.PostForm.Has("date_limit") {
			n, err := strconv.Atoi(draft.Limit)
			if draft.Limit != "" && (err != nil || n < 1 || !policy.ValidSeats(n)) {
				invalid(map[string]string{"date_limit": "Enter a positive RSVP limit or leave it blank."})
				return
			}
			cmd.Limit = &n
		}
		if draft.Location != "" && draft.Location != "offsite" && draft.Place != "" && draft.Place != f.date.EffectivePlace(f.event) {
			invalid(map[string]string{"place": "Choose off-site to use this place, or clear it to book a room."})
			return
		}
		switch {
		case draft.Location == "offsite":
			cmd.ReleaseRoom = true
		case strings.HasPrefix(draft.Location, "room-"):
			cmd.RoomUID = strings.TrimPrefix(draft.Location, "room-")
		case draft.Location == "keep" || draft.Location == "":
		default:
			a.notFound(w, r)
			return
		}
		cmd.StartTime, cmd.Minutes, cmd.Place, cmd.Note = draft.Time, total, draft.Place, trimLines(draft.Note)
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), cmd)
	switch {
	case errors.Is(err, write.ErrConflict):
		a.showCurrentDate(w, r, http.StatusConflict, draft)
		return
	case roomProblem(err) != "":
		if cmd.Reset {
			http.Redirect(w, r, "/dates/"+f.date.UID+"?done=room", http.StatusSeeOther)
		} else {
			if errors.Is(err, events.ErrRoomSmall) {
				invalid(map[string]string{"date_limit": "Choose a limit for this date that fits the room, the event limit and everyone already going."})
			} else {
				invalid(map[string]string{"location": roomProblem(err)})
			}
		}
		return
	case !cmd.Reset && errors.Is(err, events.ErrBadMinutes):
		invalid(map[string]string{"hours": "Keep the end time on the same day."})
		return
	case !cmd.Reset && errors.Is(err, events.ErrPastStart):
		invalid(map[string]string{"time": "That time has already passed. Choose a later time today."})
		return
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
	done := "edited"
	if requested {
		done = "requested"
	}
	if cmd.Reset {
		done = "reset"
	}
	http.Redirect(w, r, "/dates/"+f.date.UID+"?done="+done, http.StatusSeeOther)
}

func (v dateForm) check(f eventFacts) (int, map[string]string, error) {
	errs := map[string]string{}
	hmParsed, timeErr := time.Parse("15:04", v.Time)
	if timeErr != nil || hmParsed.Format("15:04") != v.Time {
		errs["time"] = "Choose the time it starts, like 7:00 pm."
	}
	hours, herr := strconv.Atoi(orZero(v.Hours))
	mins, merr := strconv.Atoi(orZero(v.Minutes))
	total := hours*60 + mins
	if herr != nil || merr != nil || hours < 0 || mins < 0 || mins > 59 || total < 1 || total > events.MaxMinutes {
		errs["hours"] = "Choose how long it lasts: at least a minute, and on the same day."
	} else if errs["time"] == "" {
		loc := mustZone(f.event.Zone)
		day, err := time.ParseInLocation(events.DayLayout, f.date.Day, loc)
		if err != nil {
			return 0, nil, err
		}
		sAt, _, _ := events.Resolve(day.Year(), day.Month(), day.Day(), hmParsed.Hour(), hmParsed.Minute(), loc)
		eAt := sAt.Add(time.Duration(total) * time.Minute)
		sameSchedule := sAt.Equal(f.date.StartsAt) && eAt.Equal(f.date.EndsAt)
		if !sameSchedule && eAt.In(loc).Format(events.DayLayout) != f.date.Day {
			errs["hours"] = "Keep the end time on the same day."
		}
	}
	if !oneLine(v.Place, events.MaxPlace) {
		errs["place"] = "Keep the place on one line, under 200 characters."
	}
	if !multiline(v.Note, events.MaxDateNote) {
		errs["note"] = "Keep the note under 500 characters."
	}
	return total, errs, nil
}
