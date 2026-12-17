// Package announce is announcements: a leader, host or admin writes to the
// people of a group, an event or one date, or an admin to the whole church. The
// send takes its list as it stands when it goes, and the mail goes out a few
// jobs at a time.
package announce

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"fold/internal/answers"
	"fold/internal/audit"
	"fold/internal/db"
	"fold/internal/events"
	"fold/internal/groups"
	"fold/internal/notices"
	"fold/internal/people"
	"fold/internal/policy"
)

const (
	MaxSubject = 150
	MaxBody    = 10000
	// Ahead is how far ahead an announcement may be scheduled.
	Ahead = 365 * 24 * time.Hour
)

// Answers an event or date audience may reach, and the ones it starts with.
var (
	Answers        = []string{policy.AnswerGoing, policy.AnswerMaybe, policy.AnswerWaiting}
	DefaultAnswers = Answers // everyone signed up, as reminders reach
)

type Audience struct {
	Kind    string // policy.AudienceGroup, Event, Date or Church
	GroupID int64
	EventID int64 // the date's event, for a date
	DateID  int64
	Answers []string // an event or date: which of Answers
}

// ValidAnswers: an event or date audience names one or more of Answers,
// once each; any other audience names none.
func (a Audience) ValidAnswers() bool {
	if a.Kind != policy.AudienceEvent && a.Kind != policy.AudienceDate {
		return len(a.Answers) == 0
	}
	for i, x := range a.Answers {
		if !slices.Contains(Answers, x) || slices.Contains(a.Answers[:i], x) {
			return false
		}
	}
	return len(a.Answers) > 0
}

// ValidText: a subject of one line and a body of plain text, within their
// lengths, and together short enough for the audit row that keeps them, which
// counts bytes.
func ValidText(subject, body string) bool {
	if subject == "" || body == "" || !utf8.ValidString(subject+body) || utf8.RuneCountInString(subject) > MaxSubject ||
		utf8.RuneCountInString(body) > MaxBody || len(auditText(subject, body)) > audit.MaxText {
		return false
	}
	for _, c := range subject {
		if c < 0x20 || c == 0x7f || c == ' ' || c == ' ' {
			return false
		}
	}
	for _, c := range body {
		if (c < 0x20 && c != '\n' && c != '\t') || c == 0x7f {
			return false
		}
	}
	return true
}

func auditText(subject, body string) string { return subject + "\n\n" + body }

type Message struct {
	ID       int64
	UID      string
	AuthorID int64
	Audience
	Subject, Body  string
	State, Refused string
	SendAt, SentAt time.Time
	Version        int64
}

// ErrNotFound is an announcement that does not exist.
var ErrNotFound = errors.New("announce: not found")

const messageColumns = `id, uid, author_id, audience, coalesce(group_id, 0), coalesce(event_id, 0), coalesce(date_id, 0), answers,
	subject, body, state, refused, send_at, coalesce(sent_at, 0), version`

func scanMessage(row interface{ Scan(...any) error }) (Message, error) {
	var m Message
	var answers string
	var sendAt, sentAt int64
	err := row.Scan(&m.ID, &m.UID, &m.AuthorID, &m.Kind, &m.GroupID, &m.EventID, &m.DateID, &answers,
		&m.Subject, &m.Body, &m.State, &m.Refused, &sendAt, &sentAt, &m.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNotFound
	}
	m.Answers = strings.Fields(answers)
	m.SendAt, m.SentAt = time.Unix(sendAt, 0).UTC(), time.Unix(sentAt, 0).UTC()
	return m, err
}

func ByUID(ctx context.Context, q db.Querier, uid string) (Message, error) {
	return scanMessage(q.QueryRowContext(ctx, `SELECT `+messageColumns+` FROM messages WHERE uid = ?`, uid))
}

func byID(ctx context.Context, q db.Querier, id int64) (Message, error) {
	return scanMessage(q.QueryRowContext(ctx, `SELECT `+messageColumns+` FROM messages WHERE id = ?`, id))
}

// Facts loads what policy needs to decide about an audience for one person,
// for an announcement going at at.
func Facts(ctx context.Context, q db.Querier, a Audience, personID int64, at time.Time) (policy.Announce, error) {
	f := policy.Announce{Kind: a.Kind}
	var g groups.Group
	var err error
	switch a.Kind {
	case policy.AudienceGroup:
		g, err = groups.ByID(ctx, q, a.GroupID)
	case policy.AudienceEvent, policy.AudienceDate:
		var e events.Event
		if e, err = events.ByID(ctx, q, a.EventID); err != nil {
			return f, err
		}
		var host bool
		if e.ChurchWide() {
			host, err = events.IsHost(ctx, q, e.ID, personID)
		} else {
			g, err = groups.ByID(ctx, q, e.GroupID)
		}
		f.Event = e.Policy(host)
		if err == nil && a.Kind == policy.AudienceDate {
			var d events.Row
			if d, err = events.DateByID(ctx, q, a.DateID); err == nil && d.EventID != e.ID {
				err = ErrNotFound
			}
			f.DateCancelled, f.DateEnded = d.Cancelled(), !d.EndsAt.After(at)
		}
	}
	if err != nil || g.ID == 0 {
		return f, err
	}
	f.Group = g.Policy()
	f.Rel, err = groups.RelOf(ctx, q, g.ID, personID)
	return f, err
}

// SentToday counts the announcements an author sent in the last day to the
// people of an audience's group or event, for the limit. With due it
// also counts those of theirs due to go now but not sent yet, as a new
// one to go now must.
func SentToday(ctx context.Context, q db.Querier, authorID int64, a Audience, due bool, now time.Time) (int, error) {
	key, id := "event_id", a.EventID
	if a.Kind == policy.AudienceGroup {
		key, id = "group_id", a.GroupID
	}
	var n int
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM messages WHERE author_id = ? AND `+key+` = ?
		AND ((state = 'sent' AND sent_at > ?) OR (? AND state = 'scheduled' AND send_at <= ?))`,
		authorID, id, now.Add(-24*time.Hour).Unix(), due, now.Unix()).Scan(&n)
	if err != nil || a.Kind != policy.AudienceGroup {
		return n, err
	}
	// Individual messages share the group's allowance, including queued mail.
	var direct int
	err = q.QueryRowContext(ctx, `SELECT count(*) FROM member_messages WHERE author_id=? AND group_id=? AND created_at>?`, authorID, id, now.Add(-24*time.Hour).Unix()).Scan(&direct)
	return n + direct, err
}

type Reached struct {
	ID          int64
	UID, Name   string
	Guest, Teen bool
	Gets        bool          // Fold may email them messages from leaders now
	Why         policy.NoMail // why not, for an admin's eyes only
}

// Reach is everyone an audience reaches now, by name: what the preview shows and
// what the send takes, through the same rules. A group's are its active members
// and leaders; an event's or date's, the active accounts and guests with the
// chosen answers who may still see their date, a guest only while a date of
// theirs is still to come; the church's, every active member.
func Reach(ctx context.Context, q db.Querier, a Audience, now time.Time) ([]Reached, error) {
	var out []Reached
	switch a.Kind {
	case policy.AudienceChurch, policy.AudienceGroup:
		query, args := `SELECT id, uid, name, teen_birth_date IS NOT NULL FROM people WHERE status = 'active'`, []any{}
		if a.Kind == policy.AudienceGroup {
			query, args = `SELECT p.id, p.uid, p.name, p.teen_birth_date IS NOT NULL FROM active_memberships am JOIN people p ON p.id = am.person_id WHERE am.group_id = ?`, []any{a.GroupID}
		}
		rows, err := q.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var r Reached
			if err := rows.Scan(&r.ID, &r.UID, &r.Name, &r.Teen); err != nil {
				rows.Close()
				return nil, err
			}
			out = append(out, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	case policy.AudienceEvent, policy.AudienceDate:
		e, err := answers.EventOf(ctx, q, a.EventID)
		if err != nil {
			return nil, err
		}
		where, arg := `d.status = 'scheduled' AND d.starts_at > ?`, now.Unix()
		if a.Kind == policy.AudienceDate {
			where, arg = `d.id = ?`, a.DateID
		}
		signed, err := answers.SignedUp(ctx, q, e, where, arg)
		if err != nil {
			return nil, err
		}
		seen := map[int64]bool{}
		for _, s := range signed {
			if seen[s.PersonID] || !slices.Contains(a.Answers, s.Answer) || !s.Sees(e, e.Visibility, s.DateVis) || (s.Guest() && s.StartsAt <= now.Unix()) {
				continue
			}
			seen[s.PersonID] = true
			out = append(out, Reached{ID: s.PersonID, UID: s.UID, Name: s.Name, Guest: s.Guest(), Teen: s.Teen()})
		}
	}
	mailees, err := mailees(ctx, q)
	if err != nil {
		return nil, err
	}
	for i := range out {
		m := mailees[out[i].ID]
		m.Guest = out[i].Guest
		out[i].Why = policy.WhyNoMail(policy.LeaderMessages, policy.Broadcast, m)
		out[i].Gets = out[i].Why == policy.Sends
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

// mailees is everyone's choices and stops that bear on messages from
// leaders, in one read for a whole list, as notices.MaileeOf reads them
// for one person.
func mailees(ctx context.Context, q db.Querier) (map[int64]policy.Mailee, error) {
	rows, err := q.QueryContext(ctx, `SELECT person_id, kind, '' FROM mail_off WHERE kind IN (?, ?)
		UNION ALL SELECT person_id, kind, stream FROM live_mail_stops`, string(policy.LeaderMessages), string(policy.AllOptional))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]policy.Mailee{}
	for rows.Next() {
		var id int64
		var kind, stream string
		if err := rows.Scan(&id, &kind, &stream); err != nil {
			return nil, err
		}
		m := out[id]
		if !notices.AddStop(&m, kind, stream) {
			if m.Off == nil {
				m.Off = map[policy.Switch]bool{}
			}
			m.Off[policy.Switch(kind)] = true
		}
		out[id] = m
	}
	return out, rows.Err()
}

// Name is what an audience is called on a page: a group's name, an event's
// title, or a date's title and day.
func Name(ctx context.Context, q db.Querier, a Audience, church string) (string, error) {
	switch a.Kind {
	case policy.AudienceGroup:
		g, err := groups.ByID(ctx, q, a.GroupID)
		return g.Name, err
	case policy.AudienceEvent, policy.AudienceDate:
		e, err := events.ByID(ctx, q, a.EventID)
		if err != nil || a.Kind == policy.AudienceEvent {
			return e.Title, err
		}
		d, err := events.DateByID(ctx, q, a.DateID)
		if err != nil {
			return "", err
		}
		day, err := time.Parse(events.DayLayout, d.Day)
		if err != nil {
			return "", err
		}
		return e.Title + ", " + day.Format("Mon, Jan 2"), nil
	}
	return "Everyone at " + church, nil
}

// Readable asks policy whether someone may read an announcement now; nil is a
// signed-out visitor.
func Readable(ctx context.Context, q db.Querier, m Message, p *people.Person, now time.Time) (bool, error) {
	r := policy.AnnouncementRead{Kind: m.Kind, Sent: m.State == "sent"}
	if p == nil {
		return false, nil
	}
	who := p.Policy()
	r.Author, r.Guest = p.ID == m.AuthorID, p.Guest()
	switch m.Kind {
	case policy.AudienceGroup:
		g, err := groups.ByID(ctx, q, m.GroupID)
		if err != nil {
			return false, err
		}
		rel, err := groups.RelOf(ctx, q, g.ID, p.ID)
		if err != nil {
			return false, err
		}
		r.Member, r.Sees = rel.Member(), policy.CanSeeGroup(who, g.Policy(), rel)
	case policy.AudienceEvent, policy.AudienceDate:
		f, err := Facts(ctx, q, m.Audience, p.ID, now)
		if err != nil {
			return false, err
		}
		r.Runs = policy.CanManageEvent(who, f.Event, f.Group, f.Rel)
		where, arg := `d.starts_at > ?`, now.Unix()
		if m.Kind == policy.AudienceDate {
			where, arg = `d.id = ?`, m.DateID
		}
		rows, err := q.QueryContext(ctx, `SELECT coalesce(d.visibility, ''), a.status IN ('going', 'maybe', 'waiting')
			FROM dates d LEFT JOIN answers a ON a.date_id = d.id AND a.person_id = ? WHERE d.event_id = ? AND `+where, p.ID, m.EventID, arg)
		if err != nil {
			return false, err
		}
		for rows.Next() {
			var vis string
			var signed sql.NullBool
			if err := rows.Scan(&vis, &signed); err != nil {
				rows.Close()
				return false, err
			}
			sees := policy.CanSeeDate(who, f.Event, vis, f.Group, f.Rel)
			r.Sees = r.Sees || sees
			r.SignedUp = r.SignedUp || (sees && signed.Bool)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return false, err
		}
		if m.Kind == policy.AudienceEvent {
			r.Sees = r.Sees || policy.CanSeeEvent(who, f.Event, f.Group, f.Rel)
		}
	}
	return policy.CanReadAnnouncement(who, r), nil
}

// ReadableBy is Readable for one person by id, as an email job asks it: a
// person turned off reads nothing.
func ReadableBy(ctx context.Context, q db.Querier, uid string, personID int64, now time.Time) (bool, error) {
	m, err := ByUID(ctx, q, uid)
	if err != nil {
		return false, err
	}
	p, err := people.ByID(ctx, q, personID)
	if err != nil || !p.SignsIn() {
		return false, err
	}
	return Readable(ctx, q, m, &p, now)
}

type Listed struct {
	Message
	Counts
}

// Counts are what became of an announcement's emails.
type Counts struct{ Sent, Sending, Failed, Off int }

// status is each recipient's state as its jobs say it: one whose email job
// is gone, or whose batch is gone before its job was made, failed.
const status = `CASE
	WHEN r.state IN ('sent', 'off') THEN r.state
	WHEN r.state = 'waiting' THEN CASE WHEN EXISTS (SELECT 1 FROM jobs j WHERE j.kind = '` + JobBatch + `' AND j.ref = r.message_id AND j.state = 'pending')
		THEN 'sending' ELSE 'failed' END
	ELSE coalesce((SELECT CASE j.state WHEN 'pending' THEN 'sending' WHEN 'done' THEN 'sent' ELSE 'failed' END
		FROM jobs j WHERE j.kind = '` + JobMail + `' AND j.ref = r.id ORDER BY j.id DESC LIMIT 1), 'failed')
	END`

func CountsOf(ctx context.Context, q db.Querier, messageID int64) (Counts, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+status+`, count(*) FROM recipients r WHERE r.message_id = ? GROUP BY 1`, messageID)
	if err != nil {
		return Counts{}, err
	}
	defer rows.Close()
	var c Counts
	for rows.Next() {
		var s string
		var n int
		if err := rows.Scan(&s, &n); err != nil {
			return c, err
		}
		switch s {
		case "sent":
			c.Sent = n
		case "sending":
			c.Sending = n
		case "failed":
			c.Failed = n
		case "off":
			c.Off = n
		}
	}
	return c, rows.Err()
}

// List is announcements newest first, with what became of them: one
// author's, or with authorID 0 everyone's.
func List(ctx context.Context, q db.Querier, authorID int64, limit int) ([]Listed, error) {
	query, args := `SELECT `+messageColumns+` FROM messages`, []any{}
	if authorID != 0 {
		query, args = query+` WHERE author_id = ?`, append(args, authorID)
	}
	return listed(ctx, q, query+` ORDER BY coalesce(sent_at, send_at) DESC, id DESC LIMIT ?`, append(args, limit)...)
}

// Sent lists the announcements sent to a group's people, or an event's
// (its dates' too), or a date's (its event's too), newest first. Pages ask
// Readable before showing each.
func Sent(ctx context.Context, q db.Querier, groupID, eventID, dateID int64, limit int) ([]Listed, error) {
	where, args := `audience = 'group' AND group_id = ?`, []any{groupID}
	switch {
	case dateID != 0:
		where, args = `event_id = ? AND (audience = 'event' OR date_id = ?)`, []any{eventID, dateID}
	case eventID != 0:
		where, args = `event_id = ?`, []any{eventID}
	}
	return listed(ctx, q, `SELECT `+messageColumns+` FROM messages WHERE state = 'sent' AND `+where+` ORDER BY sent_at DESC, id DESC LIMIT ?`, append(args, limit)...)
}

func readMessages(ctx context.Context, q db.Querier, query string, args ...any) ([]Message, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	var out []Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func listed(ctx context.Context, q db.Querier, query string, args ...any) ([]Listed, error) {
	messages, err := readMessages(ctx, q, query, args...)
	if err != nil {
		return nil, err
	}
	var out []Listed
	for _, m := range messages {
		counts, err := CountsOf(ctx, q, m.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, Listed{Message: m, Counts: counts})
	}
	return out, nil
}

// Received lists recent announcements addressed to this person, including
// those they chose not to get by email. Access can change after delivery.
// Read in batches so inaccessible messages never crowd out readable ones.
func Received(ctx context.Context, q db.Querier, p people.Person, since, now time.Time, limit int) ([]Message, error) {
	const query = `SELECT ` + messageColumns + ` FROM messages
		WHERE state = 'sent' AND sent_at >= ?
		AND EXISTS (SELECT 1 FROM recipients r WHERE r.message_id = messages.id AND r.person_id = ?)
		ORDER BY sent_at DESC, id DESC LIMIT ? OFFSET ?`
	var out []Message
	for offset := 0; len(out) < limit; offset += limit {
		batch, err := readMessages(ctx, q, query, since.Unix(), p.ID, limit, offset)
		if err != nil {
			return nil, err
		}
		for _, m := range batch {
			ok, err := Readable(ctx, q, m, &p, now)
			if err != nil {
				return nil, err
			}
			if ok {
				out = append(out, m)
				if len(out) == limit {
					return out, nil
				}
			}
		}
		if len(batch) < limit {
			break
		}
	}
	return out, nil
}
