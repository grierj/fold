package events

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"fold/internal/db"
	"fold/internal/groups"
	"fold/internal/people"
	"fold/internal/policy"
)

// Limits on what people type about an event, checked by the form.
const (
	MaxTitle    = 100
	MaxAbout    = 2000
	MaxPlace    = 200
	MaxDateNote = 500
)

type Event struct {
	RoomApproved bool
	Booking      Booking
	Online       bool
	ID           int64
	UID          string
	GroupID      int64
	Title        string
	About        string
	Place        string
	Visibility   string
	Zone         string
	StartsLocal  string
	Minutes      int
	Repeat       string
	MonthWeek    int
	Until        string
	Status       string
	Version      int64
	OpenReason   string // why it was opened wider than its group
	VideoURL     string // shown only as policy.CanSeeVideo allows
	Seats        int    // the most who may say Going to each date; 0 is no limit
	FeeCents     int
	FeeNote      string
	Remind       string // how long before each date its reminder goes
}

// ChurchWide is an event with no group.
func (e Event) ChurchWide() bool { return e.GroupID == 0 }

// Policy is the event in policy's terms; host is whether the person asking
// hosts it.
func (e Event) Policy(host bool) policy.Event {
	return policy.Event{Status: e.Status, Visibility: e.Visibility, ChurchWide: e.ChurchWide(), Host: host}
}

// Pattern is when the event happens.
func (e Event) Pattern() Pattern {
	return Pattern{Start: e.StartsLocal, Minutes: e.Minutes, Repeat: e.Repeat, MonthWeek: e.MonthWeek, Until: e.Until}
}

// ErrNotFound is an event or date that does not exist.
var ErrNotFound = errors.New("events: not found")

const eventColumns = `e.id, e.uid, coalesce(e.group_id, 0), e.title, e.about, e.place, e.visibility, e.zone, e.starts_local,
	e.minutes, e.repeat, coalesce(e.month_week, 0), coalesce(e.until, ''), e.status, e.version, e.open_reason, e.video_url, coalesce(e.seats, 0), e.remind, coalesce(e.room_uid,''), e.extra_setup, e.extra_teardown, e.online,e.room_approved, coalesce(e.fee_cents, 0), e.fee_note`

func scanEvent(row interface{ Scan(...any) error }) (Event, error) {
	var e Event
	err := row.Scan(&e.ID, &e.UID, &e.GroupID, &e.Title, &e.About, &e.Place, &e.Visibility, &e.Zone, &e.StartsLocal,
		&e.Minutes, &e.Repeat, &e.MonthWeek, &e.Until, &e.Status, &e.Version, &e.OpenReason, &e.VideoURL, &e.Seats, &e.Remind, &e.Booking.RoomUID, &e.Booking.ExtraSetup, &e.Booking.ExtraTeardown, &e.Online, &e.RoomApproved, &e.FeeCents, &e.FeeNote)
	if errors.Is(err, sql.ErrNoRows) {
		return Event{}, ErrNotFound
	}
	return e, err
}

// ByUID loads an event by its random id. A deleted event is loaded too, and
// policy hides it.
func ByUID(ctx context.Context, q db.Querier, uid string) (Event, error) {
	return scanEvent(q.QueryRowContext(ctx, `SELECT `+eventColumns+` FROM events e WHERE e.uid = ?`, uid))
}

func ByID(ctx context.Context, q db.Querier, id int64) (Event, error) {
	return scanEvent(q.QueryRowContext(ctx, `SELECT `+eventColumns+` FROM events e WHERE e.id = ?`, id))
}

type Row struct {
	RoomUID                               string
	NeedsRoom                             bool
	SeatLimit                             int
	RoomSetup, RoomTeardown, RoomCapacity int
	ApprovedFrom, ApprovedUntil           int64
	ID                                    int64
	UID                                   string
	EventID                               int64
	Day                                   string
	StartsAt                              time.Time
	EndsAt                                time.Time
	StartsLocal                           string
	Moved                                 bool
	Cancellation                          policy.DateCancellation
	Visibility                            string // its own when opened wider than its series, else ""
	OpenReason                            string
	PlaceOverride                         string // set when HasPlaceOverride is true
	HasPlaceOverride                      bool
	Note                                  string // per-date note shown on the date page
	CustomTime                            bool   // time was customized for this date alone
	Sequence                              int    // goes up with each change a calendar app shows
	UpdatedAt                             time.Time
}

func (d Row) Seats(e Event) int {
	if d.SeatLimit > 0 {
		return d.SeatLimit
	}
	if e.Seats == 0 {
		return d.RoomCapacity
	}
	return e.Seats
}

func (d Row) Cancelled() bool { return d.Cancellation != policy.DateScheduled }

// EffectivePlace returns the date's overridden place when set, or the event's usual place.
func (d Row) EffectivePlace(e Event) string {
	if d.HasPlaceOverride {
		return d.PlaceOverride
	}
	return e.Place
}

// HasOverride reports whether this date differs from its series's usual time, place, or has a note.
func (d Row) HasOverride() bool {
	return d.SeatLimit > 0 || d.HasPlaceOverride || d.Note != "" || d.CustomTime
}

func (d Row) State(now time.Time) policy.DateState {
	return policy.DateState{Started: !d.StartsAt.After(now), Cancellation: d.Cancellation}
}

// The dates CHECK constraint requires a cancellation reason exactly when the date is cancelled.
const dateColumns = `d.id, d.uid, d.event_id, d.day, d.starts_at, d.ends_at, d.starts_local, d.moved,
	coalesce(d.cancelled_by, ''), coalesce(d.visibility, ''), d.open_reason, d.place_override, d.note, d.custom_time, d.sequence, d.updated_at, coalesce(d.room_uid,''),d.room_setup,d.room_teardown,coalesce(d.room_capacity,0),coalesce(d.approved_from,0),coalesce(d.approved_until,0),d.needs_room,coalesce(d.seat_limit,0)`

func scanDate(row interface{ Scan(...any) error }) (Row, error) {
	var d Row
	var starts, ends, updated int64
	var placeOverride sql.NullString
	err := row.Scan(&d.ID, &d.UID, &d.EventID, &d.Day, &starts, &ends, &d.StartsLocal, &d.Moved, &d.Cancellation, &d.Visibility, &d.OpenReason,
		&placeOverride, &d.Note, &d.CustomTime, &d.Sequence, &updated, &d.RoomUID, &d.RoomSetup, &d.RoomTeardown, &d.RoomCapacity, &d.ApprovedFrom, &d.ApprovedUntil, &d.NeedsRoom, &d.SeatLimit)
	d.PlaceOverride, d.HasPlaceOverride = placeOverride.String, placeOverride.Valid
	d.StartsAt, d.EndsAt, d.UpdatedAt = time.Unix(starts, 0).UTC(), time.Unix(ends, 0).UTC(), time.Unix(updated, 0).UTC()
	return d, err
}

// DateByUID loads one date and its event. Callers ask policy about the
// event before showing either.
func DateByUID(ctx context.Context, q db.Querier, uid string) (Row, Event, error) {
	d, err := scanDate(q.QueryRowContext(ctx, `SELECT `+dateColumns+` FROM dates d WHERE d.uid = ?`, uid))
	if errors.Is(err, sql.ErrNoRows) {
		return Row{}, Event{}, ErrNotFound
	}
	if err != nil {
		return Row{}, Event{}, err
	}
	e, err := scanEvent(q.QueryRowContext(ctx, `SELECT `+eventColumns+` FROM events e WHERE e.id = ?`, d.EventID))
	return d, e, err
}

func DateByID(ctx context.Context, q db.Querier, id int64) (Row, error) {
	d, err := scanDate(q.QueryRowContext(ctx, `SELECT `+dateColumns+` FROM dates d WHERE d.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Row{}, ErrNotFound
	}
	return d, err
}

// stored lists every date of an event, for the series edit.
func stored(ctx context.Context, q db.Querier, eventID int64) ([]Row, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+dateColumns+` FROM dates d WHERE d.event_id = ? ORDER BY d.day`, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Row
	for rows.Next() {
		d, err := scanDate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

type Viewer struct {
	ID    int64 // 0 when signed out
	Admin bool
}

// visibleSQL is policy.CanSeeDate as SQL, so a list of dates is filtered before
// it is limited. It lives in package groups, whose directory needs it for each
// group's next meeting; the test that holds it to the policy function is here.
const visibleSQL = groups.DateVisibleSQL

type Listed struct {
	UID       string
	StartsAt  time.Time
	EndsAt    time.Time
	Moved     bool
	Cancelled bool   // only in a list asked to include dates cancelled by hand
	Mine      string // the viewer's own answer, or ""
	Event     string // the event's uid
	Title     string
	Zone      string
	Place     string // the effective place for this date
}

// Filter narrows a list of dates.
type Filter struct {
	Times   string // optional meeting windows, as in groups.Find
	GroupID int64
	EventID int64
	// ByHand includes future dates cancelled by hand, for the people who run
	// the event: the only way back to one to restore it.
	ByHand bool
	// Answerer keeps only dates this person is signed up to, and shows
	// their answer: a guest's own list, read as a signed-out viewer.
	Answerer int64
}

// Upcoming lists the scheduled dates the viewer may see that have not ended
// by now, soonest first. Visibility is filtered in the query, before the
// limit.
func Upcoming(ctx context.Context, q db.Querier, v Viewer, f Filter, now time.Time, limit int) ([]Listed, error) {
	admin := 0
	if v.Admin {
		admin = 1
	}
	rows, err := q.QueryContext(ctx, `SELECT d.uid, d.starts_at, d.ends_at, d.moved, d.status = 'cancelled',
		coalesce((SELECT a.status FROM answers a WHERE a.date_id = d.id AND a.person_id = coalesce(nullif(?8, 0), ?1)), ''), e.uid, e.title, e.zone, coalesce(d.place_override, e.place)
		FROM dates d JOIN events e ON e.id = d.event_id LEFT JOIN groups g ON g.id = e.group_id
		WHERE `+visibleSQL+` AND d.ends_at > ?3
		AND (d.status = 'scheduled' OR (?7 = 1 AND d.cancelled_by = 'person' AND d.starts_at > ?3))
		AND `+groups.DateMatchesSQL+` AND (?5 = 0 OR e.group_id = ?5) AND (?6 = 0 OR e.id = ?6)
		AND (?8 = 0 OR EXISTS (SELECT 1 FROM answers x WHERE x.date_id = d.id AND x.person_id = ?8 AND x.status IN ('going', 'maybe', 'waiting')))
		ORDER BY d.starts_at, d.id LIMIT `+strconv.Itoa(limit), v.ID, admin, now.Unix(), f.Times, f.GroupID, f.EventID, f.ByHand, f.Answerer)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Listed
	for rows.Next() {
		var l Listed
		var starts, ends int64
		if err := rows.Scan(&l.UID, &starts, &ends, &l.Moved, &l.Cancelled, &l.Mine, &l.Event, &l.Title, &l.Zone, &l.Place); err != nil {
			return nil, err
		}
		l.StartsAt, l.EndsAt = time.Unix(starts, 0).UTC(), time.Unix(ends, 0).UTC()
		out = append(out, l)
	}
	return out, rows.Err()
}

// IsHost reports whether a person hosts an event. A host's account must be
// active; a disabled host runs nothing.
func IsHost(ctx context.Context, q db.Querier, eventID, personID int64) (bool, error) {
	var yes bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM event_hosts h JOIN people p ON p.id = h.person_id
		WHERE h.event_id = ? AND h.person_id = ? AND p.status = 'active')`, eventID, personID).Scan(&yes)
	return yes, err
}

// Hosts are an event's hosts whose accounts are active, by name.
func Hosts(ctx context.Context, q db.Querier, eventID int64) ([]people.Named, error) {
	return people.Names(ctx, q, `FROM event_hosts h JOIN people p ON p.id = h.person_id
		WHERE h.event_id = ? AND p.status = 'active' ORDER BY p.name COLLATE NOCASE`, eventID)
}

// FindHosts searches active people by name who do not host the event yet.
// The caller has asked policy.CanFindHosts.
func FindHosts(ctx context.Context, q db.Querier, eventID int64, name string, limit int) ([]people.Named, error) {
	return people.Names(ctx, q, `FROM people p
		WHERE p.status = 'active' AND p.teen_birth_date IS NULL AND p.name LIKE ? ESCAPE '\'
		AND NOT EXISTS (SELECT 1 FROM event_hosts h WHERE h.event_id = ? AND h.person_id = p.id)
		ORDER BY p.name COLLATE NOCASE LIMIT ?`, "%"+groups.EscapeLike(name)+"%", eventID, limit)
}

func ChurchWide(ctx context.Context, q db.Querier) ([]Event, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+eventColumns+` FROM events e WHERE e.group_id IS NULL AND e.status = 'active'
		ORDER BY e.title COLLATE NOCASE, e.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// A numbered street can follow a venue name. A spaced dash separates
// directions from a destination without breaking hyphenated house numbers.
var (
	placeDivider   = regexp.MustCompile(`\s+-\s+|\s*[–—]\s*`)
	directionCount = regexp.MustCompile(`(?i)^[0-9]+\s+(?:miles?|blocks?|doors?|steps?|minutes?|yards?|feet|km|meters?)\b`)
	streetAddress  = regexp.MustCompile(`(?:^|,\s*)([0-9]+(?:-[0-9a-zA-Z]+)?[a-zA-Z]?\s+\S)`)
)

// MapsLink keeps the full place on the invitation. Prefer a street address
// on either side of the dash, then an explicitly separated venue. A room
// label alone is not enough to offer directions.
func MapsLink(place string) string {
	parts := placeDivider.Split(place, -1)
	destination := ""
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if m := streetAddress.FindStringSubmatchIndex(part); m != nil && !directionCount.MatchString(part[m[2]:]) {
			destination = part[m[2]:]
			break
		}
	}
	if destination == "" && len(parts) > 1 {
		destination = strings.TrimSpace(parts[0])
	}
	if destination == "" {
		return ""
	}
	return "https://www.google.com/maps/search/?api=1&query=" + url.QueryEscape(destination)
}
