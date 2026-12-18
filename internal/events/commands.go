package events

import (
	"cmp"
	"context"
	"errors"
	"strconv"
	"time"

	"fold/internal/answers"
	"fold/internal/clock"
	"fold/internal/groups"
	"fold/internal/notices"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/rooms"
	"fold/internal/settings"
	"fold/internal/write"
)

// MaxReason is the most an opening's reason may say.
const MaxReason = 500

// Input is what the event form saves. The form checks lengths and shapes;
// the commands check what policy and the clock decide.
type Input struct {
	Booking                         Booking
	Online                          bool
	Title, About, Place, Visibility string
	Pattern                         Pattern
	// Reason is why it is opened wider than its group, if it is.
	Reason string
	// VideoURL is an https link out to a video call, or "".
	VideoURL string
	// Seats is the most who may say Going to each date, or 0 for no limit. Past it,
	// Going waits.
	Seats    int
	FeeCents int
	FeeNote  string
	// Remind is the reminder choice: one of Reminds, or "" to keep an event's own,
	// or for a new one the default.
	Remind string
}

func (in Input) remind(current string) (string, bool) {
	if in.Remind == "" {
		return current, true
	}
	return in.Remind, ValidRemind(in.Remind)
}

func actor(tx *write.Tx) *policy.Person {
	if tx.Actor.Person == nil {
		return nil
	}
	return tx.Actor.Person.Policy()
}

// groupOf loads a group and the actor's relation to it, inside the write, so
// policy is asked with facts no older than the change. A church-wide event has
// none: id 0 gives the zero group.
func groupOf(tx *write.Tx, groupID int64) (groups.Group, policy.Rel, error) {
	if groupID == 0 {
		return groups.Group{}, policy.NoMembership, nil
	}
	g, err := groups.ByID(tx.Context(), tx, groupID)
	if errors.Is(err, groups.ErrNotFound) {
		return groups.Group{}, policy.NoMembership, write.ErrNotAllowed
	}
	if err != nil {
		return groups.Group{}, policy.NoMembership, err
	}
	var rel policy.Rel
	if tx.Actor.Person != nil {
		if rel, err = groups.RelOf(tx.Context(), tx, g.ID, tx.Actor.Person.ID); err != nil {
			return groups.Group{}, policy.NoMembership, err
		}
	}
	return g, rel, nil
}

func insertDates(tx *write.Tx, eventID int64, ds []Date) error {
	for _, d := range ds {
		if _, err := tx.Exec(`INSERT INTO dates (uid, event_id, day, starts_at, ends_at, starts_local, moved, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			people.NewUID(), eventID, d.Day, d.StartsAt.Unix(), d.EndsAt.Unix(), d.StartsLocal, d.Moved, tx.Now.Unix()); err != nil {
			return err
		}
	}
	return nil
}

func nullable[T comparable](v T) any {
	var zero T
	if v == zero {
		return nil
	}
	return v
}

// tellOpened tells a group's other leaders and every admin that an event, or one
// date of it, was opened wider than the group. The reason goes into the audit
// row with everyone it reached.
func tellOpened(tx *write.Tx, groupID, eventID, dateID int64, reason string) error {
	rows, err := tx.Query(`SELECT p.id, p.uid FROM people p WHERE p.status = 'active' AND p.id <> ? AND (p.is_admin = 1
		OR EXISTS (SELECT 1 FROM active_memberships am WHERE am.group_id = ? AND am.person_id = p.id AND am.role = 'leader'))
		ORDER BY p.id`, tx.Actor.Person.ID, groupID)
	if err != nil {
		return err
	}
	type to struct {
		id  int64
		uid string
	}
	var list []to
	for rows.Next() {
		var t to
		if err := rows.Scan(&t.id, &t.uid); err != nil {
			rows.Close()
			return err
		}
		list = append(list, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	tx.Detail("opened", "1")
	tx.Text(reason)
	for _, t := range list {
		tx.Subject(t.uid)
		if err := notices.Add(tx, notices.New{PersonID: t.id, Kind: notices.EventOpened, ActorID: tx.Actor.Person.ID,
			GroupID: groupID, EventID: eventID, DateID: dateID}); err != nil {
			return err
		}
	}
	return nil
}

// Create schedules an event, in the church's zone, with its dates stored to the
// horizon. With a GroupUID it is that group's, made by its leaders or admins,
// and starts with the group's visibility unless they choose otherwise; opening
// it wider than the group is told. With none it is church-wide, made by an
// admin.
type Create struct {
	Share    bool
	GroupUID string
	Input
	UID string // set on success
}

func (*Create) Action() string { return "event.create" }

func (c *Create) Apply(tx *write.Tx) error {
	var g groups.Group
	churchWide := c.GroupUID == ""
	if churchWide {
		if !policy.CanCreateChurchEvent(actor(tx)) {
			return write.ErrNotAllowed
		}
	} else {
		var err error
		g, err = groups.ByUID(tx.Context(), tx, c.GroupUID)
		if errors.Is(err, groups.ErrNotFound) {
			return write.ErrNotAllowed
		}
		if err != nil {
			return err
		}
		_, rel, err := groupOf(tx, g.ID)
		if err != nil {
			return err
		}
		if !policy.CanScheduleEvent(actor(tx), g.Policy(), rel) {
			return write.ErrNotAllowed
		}
	}
	remind, ok := c.remind(Remind1d)
	if !policy.CanSetEventVisibility(c.Visibility, churchWide) || !policy.ValidSeats(c.Seats) || !c.validFee() || !ok {
		return write.ErrNotAllowed
	}
	s, err := settings.Load(tx.Context(), tx)
	if err != nil {
		return err
	}
	zone := s[settings.ChurchZone]
	loc, err := clock.LoadZone(zone)
	if err != nil {
		return err
	}
	p := c.Pattern
	if err := CheckStart(p, loc, tx.Now); err != nil {
		return err
	}
	ds, err := Ahead(p, loc, tx.Now)
	if err != nil {
		return err
	}
	room, err := c.Input.prepareRoom(tx, Event{})
	if err != nil {
		return err
	}
	opened := policy.OpensWider(g.Visibility, c.Visibility, g.Visibility, churchWide)
	reason := ""
	if opened {
		reason = c.Reason
	}
	c.UID = people.NewUID()
	id, err := tx.InsertID(`INSERT INTO events (uid, group_id, title, about, place, visibility, zone, starts_local, minutes, repeat, month_week, until,
		open_reason, video_url, seats, remind, fee_cents, fee_note, created_by, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.UID, nullable(g.ID), c.Title, c.About, c.Place, c.Visibility, zone, p.Start, p.Minutes, p.Repeat, nullable(p.MonthWeek), nullable(p.Until),
		reason, c.VideoURL, nullable(c.Seats), remind, nullable(c.FeeCents), c.FeeNote, tx.Actor.Person.ID, tx.Now.Unix(), tx.Now.Unix())
	if err != nil {
		return err
	}
	if err := c.Input.saveRoom(tx, id); err != nil {
		return err
	}
	if err := addDates(tx, id, ds, room, c.Booking, c.Seats, p.Repeat != Once, false, c.Share); err != nil {
		return err
	}
	tx.Subject(c.UID)
	if !churchWide {
		tx.Subject(g.UID)
	}
	c.auditFee(tx, Event{})
	tx.Detail("repeat", p.Repeat)
	tx.Detail("visibility", c.Visibility)
	if c.Seats > 0 {
		tx.Detail("seats", strconv.Itoa(c.Seats))
	}
	if remind != Remind1d {
		tx.Detail("remind", remind)
	}
	if opened {
		return tellOpened(tx, g.ID, id, 0, reason)
	}
	return nil
}

// target loads an event that is not deleted and its group, and refuses
// anyone policy does not let run it. A host's row and account are read here,
// inside the write, so a disabled or removed host is refused at once.
func target(tx *write.Tx, uid string) (Event, groups.Group, error) {
	e, err := ByUID(tx.Context(), tx, uid)
	if errors.Is(err, ErrNotFound) {
		return Event{}, groups.Group{}, write.ErrNotAllowed
	}
	if err != nil {
		return Event{}, groups.Group{}, err
	}
	return check(tx, e)
}

func check(tx *write.Tx, e Event) (Event, groups.Group, error) {
	g, rel, host, err := factsOf(tx, e)
	if err != nil {
		return Event{}, groups.Group{}, err
	}
	if !policy.CanManageEvent(actor(tx), e.Policy(host), g.Policy(), rel) {
		return Event{}, groups.Group{}, write.ErrNotAllowed
	}
	return e, g, nil
}

// factsOf loads what policy asks about the actor and an event, inside the
// write: its group, their relation to it, and whether they host it.
func factsOf(tx *write.Tx, e Event) (groups.Group, policy.Rel, bool, error) {
	g, rel, err := groupOf(tx, e.GroupID)
	if err != nil || !e.ChurchWide() || tx.Actor.Person == nil {
		return g, rel, false, err
	}
	host, err := IsHost(tx.Context(), tx, e.ID, tx.Actor.Person.ID)
	return g, rel, host, err
}

// ErrDropsDates is a series edit that would cancel scheduled dates, which
// the person has not yet been asked about. Nothing is saved; Edit.Drops
// and Edit.Told say how many dates and how many people.
var ErrDropsDates = errors.New("events: the edit drops dates")

// ErrMorePrivate is an edit that makes an event or a date more private, which
// the person has not yet been asked about. Nothing is saved; Unseen lists who
// signed up would no longer see it.
var ErrMorePrivate = errors.New("events: the edit makes it more private")

// Edit saves an event and edits its series onto its future dates. The form
// carries the version it was opened with; if the event changed since, nothing is
// saved. An edit that would cancel dates is refused until the person has seen
// how many dates and people, and one that makes it more private until they have
// seen who would lose sight of it. Each question has its own answer. The people
// signed up to cancelled dates are told, and answers never follow a date to
// another day; those signed up to dates back on, or on new times the same day,
// are told too and keep their answers. Raising or clearing the seat limit moves
// the waitlist up; lowering it bumps nobody. The zone never changes: edit forms
// use the event's own.
type Edit struct {
	Request bool
	UID     string
	Input
	Version   int64
	Confirmed bool     // the person saw that dates would be cancelled
	Private   bool     // the person saw who would no longer see it
	Drops     int      // set when the edit would cancel dates
	Told      int      // with Drops: how many people that tells
	Unseen    []Unseen // set with ErrMorePrivate
}

func (*Edit) Action() string { return "event.edit" }

func (c *Edit) Apply(tx *write.Tx) error {
	e, g, err := target(tx, c.UID)
	if err != nil {
		return err
	}
	if e.Version != c.Version {
		return write.ErrConflict
	}
	if !policy.CanSetEventVisibility(c.Visibility, e.ChurchWide()) {
		return write.ErrNotAllowed
	}
	loc, err := clock.LoadZone(e.Zone)
	if err != nil {
		return err
	}
	p := c.Pattern
	// Only a new first day is bounded, so an event that began over a year
	// ago can still change its time.
	newDay, err := p.StartDay()
	if err != nil {
		return err
	}
	oldDay, err := e.Pattern().StartDay()
	if err != nil {
		return err
	}
	if !newDay.Equal(oldDay) {
		if err := CheckStart(p, loc, tx.Now); err != nil {
			return err
		}
	}
	next, err := Ahead(p, loc, tx.Now)
	if err != nil {
		return err
	}
	have, err := stored(tx.Context(), tx, e.ID)
	if err != nil {
		return err
	}
	remind, ok := c.remind(e.Remind)
	if !policy.ValidSeats(c.Seats) || !c.validFee() || !ok {
		return write.ErrNotAllowed
	}
	plan := PlanSeries(have, next, tx.Now)
	if c.Request {
		r, err := c.Input.prepareRoom(tx, e)
		if err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM room_requests WHERE event_id=? AND date_id IS NOT NULL", e.ID); err != nil {
			return err
		}
		return c.requestWindows(tx, e, have, plan, r)
	}
	if err := reconcileRequests(tx, e, c.Input, &plan); err != nil {
		return err
	}
	if err := reconcileConflicts(tx, e, c.Input, &plan); err != nil {
		return err
	}
	notifyDates := func(ids []int64, kind string) ([]notices.New, error) {
		if len(ids) == 0 {
			return nil, nil
		}
		where, args := dateIDs(ids)
		list, err := signedUp(tx.Context(), tx, e, g, where, args...)
		if err != nil {
			return nil, err
		}
		return audience(list, e, g, c.Visibility, tx.Actor.Person.ID, kind), nil
	}
	dropKind := notices.DatesDropped
	if len(plan.Add) > 0 {
		dropKind = notices.DatesMoved
	}
	told, err := notifyDates(plan.Cancel, dropKind)
	if err != nil {
		return err
	}
	if len(plan.Cancel) > 0 && !c.Confirmed {
		c.Drops, c.Told = len(plan.Cancel), len(told)
		return ErrDropsDates
	}
	if policy.MorePrivate(e.Visibility, c.Visibility) && !c.Private {
		list, err := answers.SignedUp(tx.Context(), tx, e.answers(g), upcoming, tx.Now.Unix())
		if err != nil {
			return err
		}
		if c.Unseen, err = unseen(tx.Context(), tx, list, e, g, c.Visibility, func(s answers.Signed) string { return s.DateVis }, tx.Now, false); err != nil {
			return err
		}
		return ErrMorePrivate
	}
	room, err := c.Input.prepareRoom(tx, e)
	if err != nil {
		return err
	}
	opened := policy.OpensWider(e.Visibility, c.Visibility, g.Visibility, e.ChurchWide())
	reason := e.OpenReason // kept while it stays wider; a title edit tells nobody
	switch {
	case opened:
		reason = c.Reason
	case !policy.MoreOpen(c.Visibility, g.Visibility) || e.ChurchWide():
		reason = ""
	}
	if _, err := tx.Exec(`UPDATE events SET title = ?, about = ?, place = ?, visibility = ?, starts_local = ?, minutes = ?, repeat = ?,
		month_week = ?, until = ?, open_reason = ?, video_url = ?, seats = ?, remind = ?, fee_cents = ?, fee_note = ?, updated_at = ?, version = version + 1 WHERE id = ?`,
		c.Title, c.About, c.Place, c.Visibility, p.Start, p.Minutes, p.Repeat, nullable(p.MonthWeek), nullable(p.Until), reason, c.VideoURL,
		nullable(c.Seats), remind, nullable(c.FeeCents), c.FeeNote, tx.Now.Unix(), e.ID); err != nil {
		return err
	}
	if c.Title != e.Title || c.About != e.About || c.Place != e.Place || c.VideoURL != e.VideoURL || c.Visibility != e.Visibility {
		if _, err := tx.Exec(`UPDATE dates SET `+touched+` WHERE event_id = ?`, tx.Now.Unix(), e.ID); err != nil {
			return err
		}
	} else if p.Start[11:] != e.StartsLocal[11:] || p.Minutes != e.Minutes {
		// Custom dates keep their times, but Reset now targets a different schedule.
		if _, err := tx.Exec(`UPDATE dates SET `+touched+` WHERE event_id = ? AND custom_time = 1`, tx.Now.Unix(), e.ID); err != nil {
			return err
		}
	}
	for _, ch := range append(plan.Move, plan.Restore...) {
		if err := retime(tx, ch.ID, ch.Date); err != nil {
			return err
		}
	}
	cancelled := map[int64]bool{}
	for _, id := range plan.Cancel {
		cancelled[id] = true
		if err := cancelDate(tx, id, policy.DateCancelledBySeries); err != nil {
			return err
		}
	}
	if err := c.Input.saveRoom(tx, e.ID); err != nil {
		return err
	}
	if c.Seats > 0 && c.Seats != e.Seats {
		var shared bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM dates WHERE event_id=? AND shared_with IS NOT NULL AND starts_at>? AND seat_limit>?)", e.ID, tx.Now.Unix(), c.Seats).Scan(&shared); err != nil {
			return err
		}
		if shared {
			return ErrSharedLimit
		}
		if _, err := tx.Exec("UPDATE dates SET seat_limit=?,"+touched+" WHERE event_id=? AND starts_at>? AND seat_limit>?", c.Seats, tx.Now.Unix(), e.ID, tx.Now.Unix(), c.Seats); err != nil {
			return err
		}
	}
	if err := changeRooms(tx, e, have, c.Input, room); err != nil {
		return err
	}
	carry := e.RoomApproved && e.Booking == c.Booking && e.StartsLocal == p.Start && e.Minutes == p.Minutes &&
		e.Repeat == p.Repeat && e.MonthWeek == p.MonthWeek && e.Until == p.Until
	if err := addDates(tx, e.ID, plan.Add, room, c.Booking, c.Seats, p.Repeat != Once, carry, false); err != nil {
		return err
	}
	tx.Subject(e.UID)
	c.auditFee(tx, e)
	for k, n := range map[string]int{"moved": len(plan.Move), "cancelled": len(plan.Cancel), "restored": len(plan.Restore), "added": len(plan.Add)} {
		if n > 0 {
			tx.Detail(k, strconv.Itoa(n))
		}
	}
	if c.Visibility != e.Visibility {
		tx.Detail("visibility", c.Visibility)
		tx.Detail("was", e.Visibility)
	}
	if c.Seats != e.Seats {
		tx.Detail("seats", strconv.Itoa(c.Seats))
	}
	if remind != e.Remind {
		tx.Detail("remind", remind)
	}
	var retimed, relocated, back []int64
	for _, ch := range plan.Move {
		retimed = append(retimed, ch.ID)
	}
	for _, ch := range plan.Restore {
		back = append(back, ch.ID)
	}
	if c.Place != e.Place || c.Booking.RoomUID != e.Booking.RoomUID || c.Online != e.Online {
		for _, d := range have {
			if d.StartsAt.After(tx.Now) && !d.Cancelled() && !cancelled[d.ID] && (!d.HasPlaceOverride || d.NeedsRoom) {
				relocated = append(relocated, d.ID)
			}
		}
	}
	times, err := notifyDates(retimed, notices.DatesRetimed)
	if err != nil {
		return err
	}
	locations, err := notifyDates(relocated, notices.LocationChanged)
	if err != nil {
		return err
	}
	restored, err := notifyDates(back, notices.DatesRestored)
	if err != nil {
		return err
	}
	ns := append(told, combineUpdates(have, times, locations)...)
	ns = append(ns, restored...)
	settle := append(retimed, back...)
	if c.Seats != e.Seats || c.Booking != e.Booking {
		if settle, err = scanDates(tx, `SELECT d.id FROM dates d WHERE d.event_id = ? AND `+upcoming, e.ID, tx.Now.Unix()); err != nil {
			return err
		}
	}
	if err := tell(tx, ns); err != nil {
		return err
	}
	if err := answers.Settle(tx, settle); err != nil {
		return err
	}
	for _, d := range have {
		tx.Notify("date:" + d.UID)
		if cancelled[d.ID] {
			tx.Notify("attendance:" + d.UID)
		}
	}
	if opened {
		return tellOpened(tx, g.ID, e.ID, 0, reason)
	}
	return nil
}

func scanDates(tx *write.Tx, query string, args ...any) ([]int64, error) {
	rows, err := tx.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func retime(tx *write.Tx, id int64, d Date) error {
	_, err := tx.Exec(`UPDATE dates SET starts_at = ?, ends_at = ?, starts_local = ?, moved = ?, custom_time = 0, status = 'scheduled', cancelled_by = NULL, `+touched+` WHERE id = ?`,
		d.StartsAt.Unix(), d.EndsAt.Unix(), d.StartsLocal, d.Moved, tx.Now.Unix(), id)
	return err
}

func cancelDate(tx *write.Tx, id int64, by policy.DateCancellation) error {
	if err := clearShare(tx, id); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM room_requests WHERE date_id=?", id); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE dates SET status = 'cancelled', cancelled_by = ?, `+touched+` WHERE id = ?`, by, tx.Now.Unix(), id)
	return err
}

// touched is the SET clause every change to what a calendar shows about a
// date carries, with tx.Now as its one argument: calendar apps take the
// copy with the higher SEQUENCE.
const touched = `sequence = sequence + 1, updated_at = ?`

// Delete deletes an event. Its row and dates stay, marked by the event, and
// nothing shows them again. Everyone signed up to a date still to come who may
// see it is told once, as Telling counts them.
type Delete struct{ UID string }

func (Delete) Action() string { return "event.delete" }

func (c Delete) Apply(tx *write.Tx) error {
	e, g, err := target(tx, c.UID)
	if err != nil {
		return err
	}
	list, err := signedUp(tx.Context(), tx, e, g, upcoming, tx.Now.Unix())
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE events SET status = 'deleted', updated_at = ?, version = version + 1 WHERE id = ?`, tx.Now.Unix(), e.ID); err != nil {
		return err
	}
	if err := rooms.EndSharing(tx, e.ID, 0); err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT uid FROM dates WHERE event_id = ?`, e.ID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			rows.Close()
			return err
		}
		tx.Notify("date:"+uid, "attendance:"+uid)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	tx.Subject(e.UID)
	return tell(tx, audience(list, e, g, e.Visibility, tx.Actor.Person.ID, notices.EventDeleted))
}

// dateTarget loads one date and its event, and refuses anyone who may not
// run the event.
func dateTarget(tx *write.Tx, uid string) (Row, Event, groups.Group, error) {
	d, e, err := DateByUID(tx.Context(), tx, uid)
	if errors.Is(err, ErrNotFound) {
		return Row{}, Event{}, groups.Group{}, write.ErrNotAllowed
	}
	if err != nil {
		return Row{}, Event{}, groups.Group{}, err
	}
	e, g, err := check(tx, e)
	if err != nil {
		return Row{}, Event{}, groups.Group{}, err
	}
	tx.Subject(d.UID)
	tx.Subject(e.UID)
	return d, e, g, nil
}

// ErrDateGone is a date-by-date change that no longer applies: the date has
// begun, or was cancelled or restored since the page was drawn.
var ErrDateGone = errors.New("events: that date can't be changed now")

// ErrUnchanged: the host was already named, or already gone. Nothing is
// written, and the page says so.
var ErrUnchanged = errors.New("events: already so")

// CancelDate cancels one date by hand. A series edit never moves it or brings it
// back; only RestoreDate does. Its answers stay for that, and the people signed
// up are told, as Telling counts them.
type CancelDate struct{ UID string }

func (CancelDate) Action() string { return "date.cancel" }

func (c CancelDate) Apply(tx *write.Tx) error {
	d, e, g, err := dateTarget(tx, c.UID)
	if err != nil {
		return err
	}
	if !policy.CanCancelDate(true, d.State(tx.Now)) {
		return ErrDateGone
	}
	if err := cancelDate(tx, d.ID, policy.DateCancelledByPerson); err != nil {
		return err
	}
	tx.Notify("date:"+d.UID, "attendance:"+d.UID)
	list, err := signedUp(tx.Context(), tx, e, g, `d.id = ?`, d.ID)
	if err != nil {
		return err
	}
	return tell(tx, audience(list, e, g, e.Visibility, tx.Actor.Person.ID, notices.DateCancelled))
}

// RestoreDate brings back a date cancelled by hand, on the event's times as they
// are now, while its repeat still makes that day. Its answers come back as they
// were, a Going over a lowered limit included; the people signed up are told,
// and a free seat moves the waitlist up.
type RestoreDate struct{ UID, RoomUID string }

func (RestoreDate) Action() string { return "date.restore" }

func (c RestoreDate) Apply(tx *write.Tx) error {
	d, e, g, err := dateTarget(tx, c.UID)
	if err != nil {
		return err
	}
	occurrence, stillOn, err := e.FutureDateOn(d.Day, tx.Now)
	if err != nil && !errors.Is(err, clock.ErrBadZone) {
		return err
	}
	if !policy.CanRestoreDate(true, d.State(tx.Now), stillOn) {
		return ErrDateGone
	}
	if c.RoomUID != "" {
		r, err := roomFor(tx, c.RoomUID)
		if !policy.CanChooseRoom(actor(tx), r.Hidden) {
			return write.ErrNotAllowed
		}
		if err != nil {
			return err
		}
		d.NeedsRoom = false
		d.RoomUID = c.RoomUID
		d.HasPlaceOverride = d.RoomUID != e.Booking.RoomUID
		var name any
		if d.HasPlaceOverride {
			name = r.Name
		}
		if _, err := tx.Exec("UPDATE dates SET place_override=? WHERE id=?", name, d.ID); err != nil {
			return err
		}
		tx.Subject(c.RoomUID)
	}
	if err := restoreRoom(tx, e, d, occurrence); err != nil {
		return err
	}
	if err := retime(tx, d.ID, occurrence); err != nil {
		return err
	}
	tx.Notify("date:" + d.UID)
	list, err := signedUp(tx.Context(), tx, e, g, `d.id = ?`, d.ID)
	if err != nil {
		return err
	}
	if err := tell(tx, audience(list, e, g, e.Visibility, tx.Actor.Person.ID, notices.DatesRestored)); err != nil {
		return err
	}
	return answers.Settle(tx, []int64{d.ID})
}

// OpenDate opens one date wider than its series, or puts it back to the series'
// with "". It is never narrower than its event. Opening it wider than its group
// is told, with the reason. Closing it again removes nobody, and asks first with
// who would lose sight of it.
type OpenDate struct {
	UID        string
	Visibility string
	Reason     string
	Private    bool     // the person saw who would no longer see it
	Unseen     []Unseen // set with ErrMorePrivate
}

func (*OpenDate) Action() string { return "date.visibility" }

func (c *OpenDate) Apply(tx *write.Tx) error {
	d, e, g, err := dateTarget(tx, c.UID)
	if err != nil {
		return err
	}
	if !policy.CanSetDateVisibility(e.Visibility, c.Visibility, e.ChurchWide()) {
		return write.ErrNotAllowed
	}
	if !policy.CanOpenDate(true, d.State(tx.Now)) {
		return ErrDateGone
	}
	was, now := policy.Widest(e.Visibility, d.Visibility), policy.Widest(e.Visibility, c.Visibility)
	if policy.MorePrivate(was, now) && !c.Private {
		list, err := answers.SignedUp(tx.Context(), tx, e.answers(g), `d.id = ?`, d.ID)
		if err != nil {
			return err
		}
		if c.Unseen, err = unseen(tx.Context(), tx, list, e, g, e.Visibility, func(answers.Signed) string { return c.Visibility }, tx.Now, true); err != nil {
			return err
		}
		return ErrMorePrivate
	}
	opened := policy.OpensWider(was, now, g.Visibility, e.ChurchWide())
	reason := d.OpenReason
	switch {
	case opened:
		reason = c.Reason
	case c.Visibility == "" || !policy.MoreOpen(now, g.Visibility) || e.ChurchWide():
		reason = ""
	}
	if _, err := tx.Exec(`UPDATE dates SET visibility = ?, open_reason = ?, `+touched+` WHERE id = ?`, nullable(c.Visibility), reason, tx.Now.Unix(), d.ID); err != nil {
		return err
	}
	tx.Notify("date:" + d.UID)
	tx.Detail("visibility", now)
	tx.Detail("was", was)
	if opened {
		return tellOpened(tx, g.ID, e.ID, d.ID, reason)
	}
	return nil
}

// ErrPastStart is a single-date time edit that would put the date in the past.
var ErrPastStart = errors.New("events: that time has already passed")

// EditDate overrides one future scheduled date's same-day time, place, or note
// without altering the rest of the series or dropping RSVPs. When Reset is true
// it restores the date to the event's usual time and place and clears its note.
type EditDate struct {
	Requested   *bool
	Limit       *int
	RoomUID     string
	ReleaseRoom bool
	UID         string
	Sequence    int
	StartTime   string // HH:MM in the event's zone (ignored when Reset is true)
	Minutes     int    // duration in minutes (ignored when Reset is true)
	Place       string // effective place; matches e.Place -> clears override
	Note        string // optional note for this date alone
	Reset       bool
}

func (EditDate) Action() string { return "date.edit" }

func (c EditDate) Apply(tx *write.Tx) error {
	d, e, g, err := dateTarget(tx, c.UID)
	if err != nil {
		return err
	}
	if !policy.CanEditDate(true, d.State(tx.Now)) {
		return ErrDateGone
	}
	if d.Sequence != c.Sequence {
		return write.ErrConflict
	}
	loc, err := clock.LoadZone(e.Zone)
	if err != nil {
		return err
	}
	day, err := time.Parse(DayLayout, d.Day)
	if err != nil {
		return err
	}
	// Compute the series's default time on this day so we know whether the
	// resulting time differs from the series (custom_time).
	seriesHM, err := time.Parse("15:04", e.StartsLocal[11:])
	if err != nil {
		return err
	}
	defStart, defMoved, _ := Resolve(day.Year(), day.Month(), day.Day(), seriesHM.Hour(), seriesHM.Minute(), loc)
	defEnd := defStart.Add(time.Duration(e.Minutes) * time.Minute)
	defLocal := defStart.In(loc).Format(WallLayout)

	var nextStart, nextEnd time.Time
	var nextLocal string
	var nextMoved, nextCustom bool
	nextPlace := e.Place
	var nextNote string

	if c.Reset {
		if !defStart.After(tx.Now) {
			return ErrPastStart
		}
		nextStart, nextEnd, nextLocal, nextMoved = defStart, defEnd, defLocal, defMoved
	} else {
		hm, err := time.Parse("15:04", c.StartTime)
		if err != nil || hm.Format("15:04") != c.StartTime {
			return ErrBadStart
		}
		if c.Minutes < 1 || c.Minutes > MaxMinutes {
			return ErrBadMinutes
		}
		if len([]rune(c.Place)) > MaxPlace || len([]rune(c.Note)) > MaxDateNote {
			return write.ErrNotAllowed
		}
		nextStart, nextMoved, _ = Resolve(day.Year(), day.Month(), day.Day(), hm.Hour(), hm.Minute(), loc)
		if !nextStart.After(tx.Now) {
			return ErrPastStart
		}
		nextEnd = nextStart.Add(time.Duration(c.Minutes) * time.Minute)
		sameSchedule := nextStart.Equal(d.StartsAt) && nextEnd.Equal(d.EndsAt)
		if sameSchedule {
			nextMoved = d.Moved
		} else if nextEnd.In(loc).Format(DayLayout) != d.Day {
			return ErrBadMinutes
		}
		nextLocal = nextStart.In(loc).Format(WallLayout)
		nextCustom = !nextStart.Equal(defStart) || !nextEnd.Equal(defEnd)
		nextPlace, nextNote = c.Place, c.Note
	}

	timeChanged := !nextStart.Equal(d.StartsAt) || !nextEnd.Equal(d.EndsAt)
	uid := d.RoomUID
	switch {
	case c.Reset:
		uid = e.Booking.RoomUID
	case c.ReleaseRoom:
		uid = ""
	case c.RoomUID != "":
		uid = c.RoomUID
	}
	roomChanged := uid != d.RoomUID || d.NeedsRoom && (c.Reset || c.ReleaseRoom)
	if d.NeedsRoom && !roomChanged {
		nextPlace = rooms.Unconfirmed
	}
	previousLimit := d.SeatLimit
	if c.Reset {
		d.SeatLimit = 0
	} else if c.Limit != nil {
		d.SeatLimit = *c.Limit
	}
	limitChanged := previousLimit != d.SeatLimit
	if limitChanged && !roomChanged && !timeChanged {
		if err := checkSharedLimit(tx, d); err != nil {
			return err
		}
	}
	if limitChanged {
		if !policy.ValidSeats(d.SeatLimit) || e.Seats > 0 && d.SeatLimit > e.Seats {
			return ErrRoomSmall
		}
		if limit := cmp.Or(d.SeatLimit, e.Seats); limit > 0 {
			var going int
			if err := tx.QueryRow("SELECT count(*) FROM counted_answers WHERE date_id=? AND status='going'", d.ID).Scan(&going); err != nil {
				return err
			}
			if going > limit {
				return ErrRoomSmall
			}
		}
		tx.Detail("limit", strconv.Itoa(d.SeatLimit))
	}
	if uid != "" || roomChanged {
		nextPlace, err = editDateRoom(tx, e, d, uid, nextStart, nextEnd, nextPlace)
		if errors.Is(err, ErrRoomApproval) && !c.Reset {
			if nextNote != d.Note {
				return ErrRoomApproval
			}
			r, err := roomFor(tx, uid)
			if err != nil {
				return err
			}
			t, err := r.Reserve(nextStart, nextEnd, e.Booking.ExtraSetup, e.Booking.ExtraTeardown)
			if err != nil {
				return err
			}
			if c.Requested != nil {
				*c.Requested = true
			}
			return requestMove(tx, e, d, t)
		}
		if err != nil {
			return err
		}
	}
	placeChanged := nextPlace != d.EffectivePlace(e) || roomChanged
	noteChanged := nextNote != d.Note
	detailsChanged := timeChanged || placeChanged || noteChanged
	var placeOverride *string
	if nextPlace != e.Place || uid != e.Booking.RoomUID {
		placeOverride = &nextPlace
	}
	if !detailsChanged && !limitChanged && nextCustom == d.CustomTime && (placeOverride != nil) == d.HasPlaceOverride {
		return write.ErrNothing
	}
	if roomChanged || timeChanged || limitChanged {
		if _, err := tx.Exec("DELETE FROM room_requests WHERE date_id=?", d.ID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE dates SET starts_at = ?, ends_at = ?, starts_local = ?, moved = ?, custom_time = ?,
		place_override = ?, note = ?, seat_limit=?, `+touched+` WHERE id = ?`,
		nextStart.Unix(), nextEnd.Unix(), nextLocal, nextMoved, nextCustom, placeOverride, nextNote, nullable(d.SeatLimit), tx.Now.Unix(), d.ID); err != nil {
		return err
	}
	tx.Notify("date:" + d.UID)
	tx.Subject(e.UID)
	if c.Reset {
		tx.Detail("reset", "1")
	} else {
		if timeChanged {
			tx.Detail("time", "1")
		}
		if placeChanged {
			tx.Detail("place", "1")
		}
		if noteChanged {
			tx.Detail("note", "1")
		}
	}
	if !detailsChanged {
		return answers.Settle(tx, []int64{d.ID})
	}
	kind := notices.DateChanged
	if placeChanged {
		kind = notices.LocationChanged
		if timeChanged {
			kind = notices.TimeAndPlaceChanged
		}
	}
	list, err := signedUp(tx.Context(), tx, e, g, `d.id = ?`, d.ID)
	if err != nil {
		return err
	}
	if err := tell(tx, audience(list, e, g, e.Visibility, tx.Actor.Person.ID, kind)); err != nil {
		return err
	}
	if timeChanged || roomChanged || limitChanged {
		return answers.Settle(tx, []int64{d.ID})
	}
	return nil
}

// AddHost names a host of a church-wide event, who gets a leader's rights over
// it alone and is told.
type AddHost struct{ EventUID, PersonUID string }

func (AddHost) Action() string { return "event.host_add" }

func (c AddHost) Apply(tx *write.Tx) error {
	e, _, err := target(tx, c.EventUID)
	if err != nil {
		return err
	}
	p, err := people.ByUID(tx.Context(), tx, c.PersonUID)
	if errors.Is(err, people.ErrNotFound) {
		return write.ErrNotAllowed
	}
	if err != nil {
		return err
	}
	host, err := IsHost(tx.Context(), tx, e.ID, tx.Actor.Person.ID)
	if err != nil {
		return err
	}
	if !policy.CanNameHost(actor(tx), e.Policy(host), p.Policy()) {
		return write.ErrNotAllowed
	}
	n, err := tx.ExecCount(`INSERT INTO event_hosts (event_id, person_id, created_at) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, e.ID, p.ID, tx.Now.Unix())
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrUnchanged
	}
	tx.Subject(e.UID)
	tx.Subject(c.PersonUID)
	if p.ID == tx.Actor.Person.ID {
		return nil
	}
	return notices.Add(tx, notices.New{PersonID: p.ID, Kind: notices.HostNamed, ActorID: tx.Actor.Person.ID, EventID: e.ID})
}

// RemoveHost takes a host off a church-wide event. The last may go; admins
// still run it.
type RemoveHost struct{ EventUID, PersonUID string }

func (RemoveHost) Action() string { return "event.host_remove" }

func (c RemoveHost) Apply(tx *write.Tx) error {
	e, _, err := target(tx, c.EventUID)
	if err != nil {
		return err
	}
	host, err := IsHost(tx.Context(), tx, e.ID, tx.Actor.Person.ID)
	if err != nil {
		return err
	}
	if !policy.CanRemoveHost(actor(tx), e.Policy(host)) {
		return write.ErrNotAllowed
	}
	n, err := tx.ExecCount(`DELETE FROM event_hosts WHERE event_id = ? AND person_id = (SELECT id FROM people WHERE uid = ?)`, e.ID, c.PersonUID)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrUnchanged
	}
	tx.Subject(e.UID)
	tx.Subject(c.PersonUID)
	return nil
}

// JobExtend keeps every repeating event's dates stored 18 months ahead.
const JobExtend = "events.extend"

// extend adds the days the horizon has reached. It only adds, so running it
// twice is the same as once; it is upkeep, not something a person did.
type extend struct{}

func (extend) Action() string { return "event.extend" }
func (extend) Upkeep()        {}

func (extend) Apply(tx *write.Tx) error {
	rows, err := tx.Query(`SELECT ` + eventColumns + ` FROM events e LEFT JOIN groups g ON g.id = e.group_id
		WHERE e.status = 'active' AND (e.group_id IS NULL OR g.status <> 'deleted') AND (e.room_uid IS NULL OR g.id IS NULL OR g.status='active') AND e.repeat <> 'once'`)
	if err != nil {
		return err
	}
	var list []Event
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			rows.Close()
			return err
		}
		list = append(list, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	added, err := extendClosures(tx)
	if err != nil {
		return err
	}
	for _, e := range list {
		loc, err := clock.LoadZone(e.Zone)
		if err != nil {
			continue // a zone this build no longer knows keeps the dates it has
		}
		ds, err := Ahead(e.Pattern(), loc, tx.Now)
		if err != nil {
			continue
		}
		if e.Booking.RoomUID != "" {
			n, err := extendRooms(tx, e, ds)
			if err != nil {
				return err
			}
			added += n
			continue
		}
		for _, d := range ds {
			if !d.StartsAt.After(tx.Now) {
				continue
			}
			n, err := tx.ExecCount(`INSERT INTO dates (uid, event_id, day, starts_at, ends_at, starts_local, moved, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (event_id, day) DO NOTHING`, people.NewUID(), e.ID, d.Day, d.StartsAt.Unix(), d.EndsAt.Unix(), d.StartsLocal, d.Moved, tx.Now.Unix())
			if err != nil {
				return err
			}
			added += n
		}
	}
	if added == 0 {
		return write.ErrNothing
	}
	return nil
}

func Extend(e *write.Executor) write.Handler {
	return func(ctx context.Context, _ write.Job) error { return e.Run(ctx, write.System(), extend{}) }
}
