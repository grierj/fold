// Package export builds the spreadsheets a person downloads of their own data
// and an admin downloads of the church's, and keeps the church's sealed until
// its download.
package export

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"strconv"
	"strings"
	"time"

	"fold/internal/brand"
	"fold/internal/clock"
	"fold/internal/db"
	"fold/internal/events"
	"fold/internal/groups"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/settings"
)

// The zips' names never carry a person's name.
var (
	MineName   = strings.ToLower(brand.Name) + "-my-data.zip"
	ChurchName = strings.ToLower(brand.Name) + "-church-data.zip"
)

// Safe keeps a spreadsheet from running a cell as a formula.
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
	"fee":    {policy.FeePaid: "Paid", policy.FeeUnpaid: "Unpaid", policy.FeeWaived: "Waived"},
	"date":   {"scheduled": "On", "cancelled": "Cancelled"},
	"yes":    {"1": "Yes", "0": "No"},
	"switch": {"group": "Group updates", "event": "Event updates", "leaders": "Messages from leaders", "admin": "Admin notices", "all": "All optional email"},
}

// build reads one export in one read: everyone's rows (only 0), or one person's.
// A group or event is named only as the viewer may see it now. Every query takes
// the same arguments: ?1 is the viewer's id (0 for a guest, read as a signed-out
// visitor), ?2 is 1 for an admin, ?3 is only.
type build struct {
	ctx    context.Context
	q      db.Querier
	viewer *policy.Person
	args   []any
	loc    *time.Location
	err    error
}

func newBuild(ctx context.Context, q db.Querier, viewer people.Person, only int64) (*build, error) {
	s, err := settings.Load(ctx, q)
	if err != nil {
		return nil, err
	}
	loc, err := clock.LoadZone(s[settings.ChurchZone])
	if err != nil {
		loc = time.UTC
	}
	b := &build{ctx: ctx, q: q, viewer: viewer.Policy(), loc: loc}
	var id, admin int64
	if b.viewer != nil {
		id = b.viewer.ID
	}
	if policy.IsAdmin(b.viewer) {
		admin = 1
	}
	b.args = []any{id, admin, only}
	return b, nil
}

// Mine is a person's own data, on their own clock: their profile,
// memberships, answers, sign-ups, attendance, fees, notices and email choices. No other
// person's name or address is in it.
func Mine(ctx context.Context, q db.Querier, p people.Person, now time.Time) (Zip, error) {
	b, err := newBuild(ctx, q, p, p.ID)
	if err != nil {
		return Zip{}, err
	}
	if loc, err := clock.LoadZone(p.Zone); err == nil {
		b.loc = loc
	}
	return b.zip(now, b.sheet("people"), b.memberships(), b.sheet("answers"), b.sheet("signups"), b.sheet("attendance"), b.myFees(), b.sheet("notices"), b.sheet("email"))
}

// Church is the church's data, read as the admin who asked. Each file names
// its columns, so no secret, token, sealed value or audit row is in it.
func Church(ctx context.Context, q db.Querier, admin people.Person, now time.Time) (Zip, error) {
	b, err := newBuild(ctx, q, admin, 0)
	if err != nil {
		return Zip{}, err
	}
	return b.zip(now, b.sheet("people"), b.sheet("groups"), b.memberships(), b.sheet("events"), b.sheet("dates"), b.sheet("answers"), b.sheet("signups"), b.sheet("attendance"), b.sheet("fees"))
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

// each runs query and gives row each result, every column as text.
func (b *build) each(query string, n int, row func(v []string)) {
	if b.err != nil {
		return
	}
	rows, err := b.q.QueryContext(b.ctx, query, b.args...)
	if err != nil {
		b.err = err
		return
	}
	defer rows.Close()
	vals, ptrs := make([]sql.NullString, n), make([]any, n)
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if b.err = rows.Scan(ptrs...); b.err != nil {
			return
		}
		v := make([]string, n)
		for i := range vals {
			v[i] = vals[i].String
		}
		row(v)
	}
	b.err = rows.Err()
}

// sheet is a file whose columns are its query's, in order, each named
// "Header" or "Header:kind": a time on the church's clock (at), or a
// stored value written in words[kind].
func (b *build) sheet(name string) *sheet {
	f := files[name]
	heads, kinds := make([]string, len(f.cols)), make([]string, len(f.cols))
	for i, c := range f.cols {
		heads[i], kinds[i], _ = strings.Cut(c, ":")
	}
	s := newSheet(name, heads...)
	b.each(f.query, len(f.cols), func(v []string) {
		for i, kind := range kinds {
			if kind == "at" {
				v[i] = b.at(v[i])
			} else if kind == "money" {
				v[i] = feeAmount(v[i])
			} else if kind != "" {
				v[i] = words[kind][v[i]]
			}
		}
		s.add(v...)
	})
	return s
}

func (b *build) at(unix string) string {
	n, err := strconv.ParseInt(unix, 10, 64)
	if err != nil {
		return ""
	}
	return time.Unix(n, 0).In(b.loc).Format("2006-01-02 15:04")
}

func feeAmount(raw string) string {
	if raw == "" {
		return ""
	}
	cents, _ := strconv.Atoi(raw)
	return events.FormatFee(cents)
}

// A date opened to a wider audience does not grant access to its series.
// Keep private notes and marker identities out of this query altogether.
func (b *build) myFees() *sheet {
	s := newSheet("fees", "Event", "Fee", "Status", "Updated")
	b.each(`SELECT e.title, e.fee_cents, f.status, f.marked_at, e.visibility, g.status, am.role,
		e.group_id IS NULL, h.person_id IS NOT NULL
		FROM event_fees f JOIN events e ON e.id = f.event_id`+liveJoin+`
		LEFT JOIN active_memberships am ON am.group_id = g.id AND am.person_id = ?1
		LEFT JOIN event_hosts h ON h.event_id = e.id AND h.person_id = ?1
		WHERE `+live+` AND f.person_id = ?3 ORDER BY e.title, e.id`, 9, func(v []string) {
		e := policy.Event{Status: policy.EventActive, Visibility: v[4], ChurchWide: v[7] == "1", Host: v[8] == "1"}
		if policy.CanSeeEvent(b.viewer, e, policy.Group{Status: v[5]}, policy.Rel(v[6])) {
			s.add(v[0], feeAmount(v[1]), words["fee"][v[2]], b.at(v[3]))
		}
	})
	return s
}

// memberships name a group only as policy.CanSeeGroup lets the viewer,
// from their own membership row.
func (b *build) memberships() *sheet {
	s := newSheet("memberships", "Group", "Name", "Email", "Role", "State", "Since")
	b.each(`SELECT g.name, p.name, p.email, x.role, x.state, x.created_at, g.status, g.visibility, coalesce(m.state, ''), coalesce(m.role, '')
		FROM memberships x JOIN groups g ON g.id = x.group_id JOIN people p ON p.id = x.person_id
		LEFT JOIN memberships m ON m.group_id = x.group_id AND m.person_id = ?1
		WHERE g.status <> 'deleted' AND (?3 = 0 OR x.person_id = ?3) ORDER BY g.name, g.id, p.name`, 10, func(v []string) {
		rel := policy.MembershipRel(v[8], v[9], true)
		if !policy.CanSeeGroup(b.viewer, policy.Group{Status: v[6], Visibility: v[7]}, rel) {
			v[0] = "A group you can no longer see"
		}
		s.add(v[0], v[1], v[2], words["role"][v[3]], words["state"][v[4]], b.at(v[5]))
	})
	return s
}

// liveJoin and live limit dates, and the rows on them, to events and
// groups not deleted.
const (
	liveJoin = ` LEFT JOIN groups g ON g.id = e.group_id`
	live     = ` e.status = 'active' AND coalesce(g.status, '') <> 'deleted'`
)

// onDate is a row x's date's event and start, as the viewer may see them,
// and the person the row is about.
const onDate = `SELECT CASE WHEN ` + groups.DateVisibleSQL + ` THEN e.title ELSE 'An event you can no longer see' END,
	CASE WHEN ` + groups.DateVisibleSQL + ` THEN d.starts_at END, p.name, p.email`

// dateRows joins rows x to their date, event and person.
const dateRows = ` x JOIN dates d ON d.id = x.date_id JOIN people p ON p.id = x.person_id JOIN events e ON e.id = d.event_id` + liveJoin +
	` WHERE` + live + ` AND (?3 = 0 OR x.person_id = ?3) ORDER BY d.starts_at, d.id, p.name`

// files are the exports' files but memberships. A person's own notices are
// kinds and times, not words, which name other people; their email is the
// kinds they turned off.
var files = map[string]struct {
	query string
	cols  []string
}{
	"people": {`SELECT p.name, p.email, p.status, p.is_admin, p.zone, p.created_at, p.teen_birth_date,
		tg.guardian_at, tg.approved_at, CASE WHEN ?3 = 0 AND tg.approved_at IS NOT NULL THEN guardian.name END
		FROM people p LEFT JOIN teen_guardians tg ON tg.teen_id = p.id LEFT JOIN people guardian ON guardian.id = tg.guardian_id
		WHERE p.status <> 'erased' AND (?3 = 0 OR p.id = ?3) ORDER BY p.name, p.id`,
		[]string{"Name", "Email", "Status:person", "Administrator:yes", "Time zone", "Since:at", "Birth date", "Guardian consent:at", "Admin approval:at", "Confirmed guardian"}},
	"groups": {`SELECT name, about, visibility, status, created_at FROM groups WHERE status <> 'deleted' ORDER BY name, id`,
		[]string{"Group", "About", "Who can see it:seen", "Status:group", "Since:at"}},
	"events": {`SELECT e.title, coalesce(g.name, 'Church-wide'), e.about, e.place, e.visibility, e.repeat, e.minutes, coalesce(e.seats, ''), e.fee_cents, e.fee_note, e.created_at
		FROM events e` + liveJoin + ` WHERE` + live + ` ORDER BY e.title, e.id`,
		[]string{"Event", "Group", "About", "Place", "Who can see it:seen", "Repeats:repeat", "Minutes", "Seats", "Fee:money", "Fee note", "Since:at"}},
	"dates": {`SELECT e.title, d.starts_at, d.ends_at, d.status, d.visitors FROM dates d JOIN events e ON e.id = d.event_id` + liveJoin +
		` WHERE` + live + ` ORDER BY d.starts_at, d.id`, []string{"Event", "Starts:at", "Ends:at", "Status:date", "Visitors"}},
	"answers": {onDate + `, x.status, x.updated_at FROM answers` + dateRows, []string{"Event", "Date:at", "Name", "Email", "Answer:answer", "Answered:at"}},
	"signups": {`SELECT e.title, d.starts_at, s.title, coalesce(p.name,c.guest_name), p.email, c.quantity, c.note, c.updated_at
		FROM signup_claims c JOIN signup_slots s ON s.id = c.slot_id AND s.date_id = c.date_id
		JOIN dates d ON d.id = c.date_id JOIN events e ON e.id = d.event_id LEFT JOIN people p ON p.id = c.person_id` + liveJoin +
		` WHERE ` + live + ` AND (?3 = 0 OR c.person_id = ?3) AND (` + groups.DateVisibleSQL + `)
		ORDER BY d.starts_at, d.id, s.position, s.id, c.id`,
		[]string{"Event", "Date:at", "Item", "Name", "Email", "Quantity", "Note", "Updated:at"}},
	"fees": {`SELECT e.title, p.name, p.email, f.status, f.note, m.name, f.marked_at
		FROM event_fees f JOIN events e ON e.id = f.event_id JOIN people p ON p.id = f.person_id
		LEFT JOIN people m ON m.id = f.marked_by` + liveJoin + ` WHERE ` + live + ` AND ?2 = 1 ORDER BY e.title, e.id, p.name, p.id`,
		[]string{"Event", "Name", "Email", "Status:fee", "Note", "Marked by", "Updated:at"}},
	"attendance": {onDate + ` FROM attendance` + dateRows, []string{"Event", "Date:at", "Name", "Email"}},
	"notices": {`SELECT kind, created_at, read_at IS NOT NULL FROM notices WHERE person_id = ?3 ORDER BY created_at DESC, id DESC`,
		[]string{"Notice", "Sent:at", "Read:yes"}},
	"email": {`SELECT kind FROM mail_off WHERE person_id = ?3 ORDER BY kind`, []string{"Email turned off:switch"}},
}
