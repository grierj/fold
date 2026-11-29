// Package export builds the spreadsheets a person downloads of their own
// data and an admin downloads of the church's (R80), and keeps the
// church's sealed until its download (R83).
package export

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"strings"
	"time"

	"fold/internal/brand"
	"fold/internal/db"
	"fold/internal/events"
	"fold/internal/notices"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/settings"
)

// The zips' names never carry a person's name.
var (
	MineName   = strings.ToLower(brand.Name) + "-my-data.zip"
	ChurchName = strings.ToLower(brand.Name) + "-church-data.zip"
)

// Safe keeps a spreadsheet from running a cell as a formula
// (docs/HAZARDS.md section 6).
func Safe(s string) string {
	if s != "" && strings.IndexByte("=+-@\t\r", s[0]) >= 0 {
		return "'" + s
	}
	return s
}

// sheet is one CSV file: UTF-8 with a byte-order mark, so Excel reads
// accents, and CRLF line ends.
type sheet struct {
	name string
	buf  bytes.Buffer
	w    *csv.Writer
	rows int
}

func newSheet(name string, header ...string) *sheet {
	s := &sheet{name: name}
	s.buf.WriteString("\ufeff")
	s.w = csv.NewWriter(&s.buf)
	s.w.UseCRLF = true
	s.add(header...)
	s.rows = 0
	return s
}

// add is the only way a cell is written, so every cell passes Safe.
func (s *sheet) add(cells ...string) {
	for i, c := range cells {
		cells[i] = Safe(c)
	}
	s.w.Write(cells) // a bytes.Buffer never fails
	s.rows++
}

// Zip is a built export, and how many rows each of its files holds.
type Zip struct {
	Bytes  []byte
	Counts map[string]int
}

// Words for stored values, by column.
var words = map[string]map[string]string{
	"person": {"setup": "Setting up", "pending": "Waiting for approval", "active": "Member", "guest": "Guest", "disabled": "Turned off"},
	"group":  {"pending": "Waiting for approval", "active": "Active", "archived": "Archived"},
	"seen":   {policy.Public: "Public", policy.Church: "Church only", policy.InviteOnly: "Invite only"},
	"repeat": {"once": "Just once", "weekly": "Every week", "biweekly": "Every other week", "monthly": "Every month"},
	"role":   {"member": "Member", "leader": "Leader"},
	"state":  {"active": "Member", "left": "Left", "removed": "Removed"},
	"answer": {"going": "Going", "maybe": "Maybe", "cant": "Can't go", "waiting": "On the waitlist", "cancelled": "Cancelled"},
	"date":   {"scheduled": "On", "cancelled": "Cancelled"},
	"yes":    {"1": "Yes", "0": "No"},
}

const (
	unseenEvent = "An event you can no longer see"
	unseenGroup = "A group you can no longer see"
)

// build reads one export in one read: everyone's rows (only 0), or one
// person's. A group or event is named only as viewer may see it now
// (docs/HAZARDS.md section 2); id is the viewer's, for their own
// memberships and host rows.
type build struct {
	ctx    context.Context
	q      db.Querier
	viewer *policy.Person
	id     int64
	only   int64
	loc    *time.Location
	err    error
}

func newBuild(ctx context.Context, q db.Querier, viewer people.Person, only int64) (*build, error) {
	s, err := settings.Load(ctx, q)
	if err != nil {
		return nil, err
	}
	loc, err := events.LoadZone(s[settings.ChurchZone])
	if err != nil {
		loc = time.UTC
	}
	return &build{ctx: ctx, q: q, viewer: viewer.Policy(), id: viewer.ID, only: only, loc: loc}, nil
}

// Mine is a person's own data: their profile, memberships, answers,
// attendance, notices and email choices. No other person's name or
// address is in it.
func Mine(ctx context.Context, q db.Querier, p people.Person, now time.Time) (Zip, error) {
	b, err := newBuild(ctx, q, p, p.ID)
	if err != nil {
		return Zip{}, err
	}
	return b.zip(now, b.people(), b.memberships(), b.answers(), b.attendance(), b.notices(), b.email())
}

// Church is the church's data, read as the admin who asked. Each file names
// its columns, so no secret, token, sealed value or audit row is in it.
func Church(ctx context.Context, q db.Querier, admin people.Person, now time.Time) (Zip, error) {
	b, err := newBuild(ctx, q, admin, 0)
	if err != nil {
		return Zip{}, err
	}
	return b.zip(now, b.people(), b.groups(), b.memberships(), b.events(), b.dates(), b.answers(), b.attendance())
}

func (b *build) zip(now time.Time, sheets ...*sheet) (Zip, error) {
	if b.err != nil {
		return Zip{}, b.err
	}
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	z := Zip{Counts: map[string]int{}}
	for _, s := range sheets {
		s.w.Flush()
		f, err := w.CreateHeader(&zip.FileHeader{Name: s.name + ".csv", Method: zip.Deflate, Modified: now})
		if err != nil {
			return Zip{}, err
		}
		if _, err := f.Write(s.buf.Bytes()); err != nil {
			return Zip{}, err
		}
		z.Counts[s.name] = s.rows
	}
	if err := w.Close(); err != nil {
		return Zip{}, err
	}
	z.Bytes = buf.Bytes()
	return z, nil
}

// each runs query and gives row each result's scan.
func (b *build) each(query string, args []any, row func(scan func(...any) error) error) {
	if b.err != nil {
		return
	}
	rows, err := b.q.QueryContext(b.ctx, query, args...)
	if err != nil {
		b.err = err
		return
	}
	defer rows.Close()
	for rows.Next() {
		if err := row(rows.Scan); err != nil {
			b.err = err
			return
		}
	}
	b.err = rows.Err()
}

// at is an instant on the church's clock.
func (b *build) at(unix int64) string { return time.Unix(unix, 0).In(b.loc).Format("2006-01-02 15:04") }

func (b *build) people() *sheet {
	s := newSheet("people", "Name", "Email", "Status", "Administrator", "Time zone", "Since")
	b.each(`SELECT name, email, status, is_admin, zone, created_at FROM people WHERE ?1 = 0 OR id = ?1 ORDER BY name, id`, []any{b.only},
		func(scan func(...any) error) error {
			var name, email, status, admin, zone string
			var since int64
			err := scan(&name, &email, &status, &admin, &zone, &since)
			s.add(name, email, words["person"][status], words["yes"][admin], zone, b.at(since))
			return err
		})
	return s
}

func (b *build) groups() *sheet {
	s := newSheet("groups", "Group", "About", "Who can see it", "Status", "Since")
	b.each(`SELECT name, about, visibility, status, created_at FROM groups WHERE status <> 'deleted' ORDER BY name, id`, nil,
		func(scan func(...any) error) error {
			var name, about, vis, status string
			var since int64
			err := scan(&name, &about, &vis, &status, &since)
			s.add(name, about, words["seen"][vis], words["group"][status], b.at(since))
			return err
		})
	return s
}

func (b *build) memberships() *sheet {
	s := newSheet("memberships", "Group", "Name", "Email", "Role", "State", "Since")
	b.each(`SELECT g.name, g.status, g.visibility, coalesce(m.state, ''), coalesce(m.role, ''), p.name, p.email, x.role, x.state, x.created_at
		FROM memberships x JOIN groups g ON g.id = x.group_id JOIN people p ON p.id = x.person_id
		LEFT JOIN memberships m ON m.group_id = x.group_id AND m.person_id = ?1
		WHERE g.status <> 'deleted' AND (?2 = 0 OR x.person_id = ?2) ORDER BY g.name, g.id, p.name`, []any{b.id, b.only},
		func(scan func(...any) error) error {
			var group, name, email, role, state string
			var g policy.Group
			var r rel
			var since int64
			err := scan(&group, &g.Status, &g.Visibility, &r.state, &r.role, &name, &email, &role, &state, &since)
			if !policy.CanSeeGroup(b.viewer, g, r.of()) {
				group = unseenGroup
			}
			s.add(group, name, email, words["role"][role], words["state"][state], b.at(since))
			return err
		})
	return s
}

func (b *build) events() *sheet {
	s := newSheet("events", "Event", "Group", "About", "Place", "Who can see it", "Repeats", "Minutes", "Seats", "Since")
	b.each(`SELECT e.title, coalesce(g.name, ''), e.about, e.place, e.visibility, e.repeat, e.minutes, coalesce(e.seats, ''), e.created_at
		FROM events e LEFT JOIN groups g ON g.id = e.group_id
		WHERE e.status = 'active' AND coalesce(g.status, '') <> 'deleted' ORDER BY e.title, e.id`, nil,
		func(scan func(...any) error) error {
			var title, group, about, place, vis, repeat, minutes, seats string
			var since int64
			err := scan(&title, &group, &about, &place, &vis, &repeat, &minutes, &seats, &since)
			if group == "" {
				group = "Church-wide"
			}
			s.add(title, group, about, place, words["seen"][vis], words["repeat"][repeat], minutes, seats, b.at(since))
			return err
		})
	return s
}

// liveJoin and live limit dates, and the rows on them, to events and
// groups not deleted.
const (
	liveJoin = ` JOIN events e ON e.id = d.event_id LEFT JOIN groups g ON g.id = e.group_id`
	live     = ` e.status = 'active' AND coalesce(g.status, '') <> 'deleted'`
)

func (b *build) dates() *sheet {
	s := newSheet("dates", "Event", "Starts", "Ends", "Status", "Visitors")
	b.each(`SELECT e.title, d.starts_at, d.ends_at, d.status, d.visitors FROM dates d`+liveJoin+` WHERE`+live+` ORDER BY d.starts_at, d.id`, nil,
		func(scan func(...any) error) error {
			var title, status, visitors string
			var starts, ends int64
			err := scan(&title, &starts, &ends, &status, &visitors)
			s.add(title, b.at(starts), b.at(ends), words["date"][status], visitors)
			return err
		})
	return s
}

// onDate is the start of a query over rows x on a date: the date's event
// as the viewer may see it, and the person the row is about.
const onDate = `SELECT e.title, d.starts_at, e.visibility, coalesce(d.visibility, ''), e.group_id IS NULL,
	EXISTS (SELECT 1 FROM event_hosts h WHERE h.event_id = e.id AND h.person_id = ?1),
	coalesce(g.status, ''), coalesce(g.visibility, ''), coalesce(m.state, ''), coalesce(m.role, ''), p.name, p.email`

// dateRows joins rows x to their date, event, person and the viewer's
// membership of the event's group.
const dateRows = ` x JOIN dates d ON d.id = x.date_id JOIN people p ON p.id = x.person_id` + liveJoin +
	` LEFT JOIN memberships m ON m.group_id = e.group_id AND m.person_id = ?1
	WHERE` + live + ` AND (?2 = 0 OR x.person_id = ?2) ORDER BY d.starts_at, d.id, p.name`

// seenDate scans onDate's columns and names the event, and when, only as
// the viewer may see it.
type seenDate struct {
	title, dateVis, name, email string
	starts                      int64
	e                           policy.Event
	g                           policy.Group
	r                           rel
}

func (d *seenDate) dest() []any {
	return []any{&d.title, &d.starts, &d.e.Visibility, &d.dateVis, &d.e.ChurchWide, &d.e.Host, &d.g.Status, &d.g.Visibility, &d.r.state, &d.r.role, &d.name, &d.email}
}

func (d *seenDate) when(b *build) (title, starts string) {
	d.e.Status = policy.EventActive
	if !policy.CanSeeDate(b.viewer, d.e, d.dateVis, d.g, d.r.of()) {
		return unseenEvent, ""
	}
	return d.title, b.at(d.starts)
}

// rel is the viewer's membership row, as groups.RelOf reads it: only an
// active viewer reads an export, and its group is not deleted.
type rel struct{ state, role string }

func (r rel) of() policy.Rel {
	active := r.state == "active"
	return policy.Rel{Member: active, Leader: active && r.role == "leader", Removed: r.state == "removed"}
}

func (b *build) answers() *sheet {
	s := newSheet("answers", "Event", "Date", "Name", "Email", "Answer", "Answered")
	b.each(onDate+`, x.status, x.updated_at FROM answers`+dateRows, []any{b.id, b.only}, func(scan func(...any) error) error {
		var d seenDate
		var answer string
		var at int64
		err := scan(append(d.dest(), &answer, &at)...)
		title, starts := d.when(b)
		s.add(title, starts, d.name, d.email, words["answer"][answer], b.at(at))
		return err
	})
	return s
}

func (b *build) attendance() *sheet {
	s := newSheet("attendance", "Event", "Date", "Name", "Email")
	b.each(onDate+` FROM attendance`+dateRows, []any{b.id, b.only}, func(scan func(...any) error) error {
		var d seenDate
		err := scan(d.dest()...)
		title, starts := d.when(b)
		s.add(title, starts, d.name, d.email)
		return err
	})
	return s
}

// notices are kinds and times, not words: a notice's words name other
// people.
func (b *build) notices() *sheet {
	s := newSheet("notices", "Notice", "Sent", "Read")
	b.each(`SELECT kind, created_at, read_at IS NOT NULL FROM notices WHERE person_id = ? ORDER BY created_at DESC, id DESC`, []any{b.only},
		func(scan func(...any) error) error {
			var kind, read string
			var at int64
			err := scan(&kind, &at, &read)
			s.add(kind, b.at(at), words["yes"][read])
			return err
		})
	return s
}

func (b *build) email() *sheet {
	s := newSheet("email", "Email", "Setting")
	if b.err != nil {
		return s
	}
	m, err := notices.MaileeOf(b.ctx, b.q, b.only)
	if err != nil {
		b.err = err
		return s
	}
	onOff := map[bool]string{true: "Off", false: "On"}
	for _, sw := range m.Switches() {
		name := policy.SwitchName[sw]
		s.add(strings.ToUpper(name[:1])+name[1:], onOff[m.Off[sw]])
	}
	s.add("All optional email", onOff[m.Off[policy.AllOptional]])
	return s
}
