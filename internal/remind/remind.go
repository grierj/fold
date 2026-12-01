// Package remind is reminders (DEC-133, R57, R58): before each date, the
// people Going and Maybe get a reminder and the waitlist a "still waiting"
// note, guests included, under event updates and never at the bell
// (DEC-44). A sweep every few minutes takes each date's list once, as an
// announcement's send does; the mail goes a few jobs at a time
// (docs/HAZARDS.md section 7), and each email asks again when it goes.
package remind

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"

	"fold/internal/announce"
	"fold/internal/answers"
	"fold/internal/clock"
	"fold/internal/db"
	"fold/internal/events"
	"fold/internal/groups"
	"fold/internal/notices"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/write"
)

const (
	// JobSweep finds the dates whose reminders are due. It recurs every
	// Every, and queues itself again when one run leaves some.
	JobSweep = "remind.sweep"
	// JobBatch makes the next BatchSize email jobs of one date's
	// reminders; its ref is the date.
	JobBatch = "remind.batch"
	// JobMail emails one reminder; its ref is the reminders row and its
	// secret a Secret.
	JobMail = notices.JobReminder

	Every = 5 * time.Minute
	// One sweep's write reads at most SweepChunk dates and takes at most
	// SweepDates of them. A window holding more queues the next write from
	// where it stopped, so a date late in a long window is still reached by
	// the same sweep, a chunk per write.
	SweepDates = 20
	SweepChunk = 200
	// BatchSize is how many email jobs one write makes, as for an
	// announcement.
	BatchSize = announce.BatchSize
)

// Next is when the sweep runs after now.
func Next(now time.Time) time.Time { return now.UTC().Truncate(Every).Add(Every) }

// Secret is what one reminder's job carries: its unsubscribe link's token,
// and for a guest a manage link's, or "" past that link's cap.
type Secret struct {
	Unsubscribe string `json:"u"`
	Manage      string `json:"m,omitempty"`
}

// dueQuery reads the dates that may be due, a chunk at a time in the order
// of their start: only those not yet taken that begin within the longest
// reminder's lead, after the cursor (a start and a date id), which
// dates_to_remind holds by their start.
const dueQuery = `SELECT d.id, d.event_id, d.starts_at, d.starts_local, e.remind, e.zone, e.status = 'active', coalesce(g.status, 'active') = 'active'
	FROM dates d JOIN events e ON e.id = d.event_id LEFT JOIN groups g ON g.id = e.group_id
	WHERE d.reminded_at IS NULL AND d.status = 'scheduled' AND (d.starts_at, d.id) > (?, ?) AND d.starts_at <= ?
	ORDER BY d.starts_at, d.id LIMIT ?`

// sweep takes the reminders of the dates that are due, from the start of
// the window or, continuing one, after the date After. It is upkeep (R19):
// nobody acted.
type sweep struct{ After int64 }

func (sweep) Action() string { return "reminder.sweep" }
func (sweep) Upkeep()        {}

func (c sweep) Apply(tx *write.Tx) error {
	from, fromID := tx.Now.Unix(), int64(math.MaxInt64)
	if c.After != 0 {
		var starts int64
		err := tx.QueryRow(`SELECT starts_at FROM dates WHERE id = ?`, c.After).Scan(&starts)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if starts > from {
			from, fromID = starts, c.After
		}
	}
	type date struct {
		id, event int64
		starts    time.Time
		due       bool
	}
	rows, err := tx.Query(dueQuery, from, fromID, tx.Now.Add(events.RemindLead).Unix(), SweepChunk)
	if err != nil {
		return err
	}
	var chunk []date
	for rows.Next() {
		var d date
		var starts int64
		var local, choice, zone string
		var rd policy.RemindDate
		if err := rows.Scan(&d.id, &d.event, &starts, &local, &choice, &zone, &rd.EventActive, &rd.GroupActive); err != nil {
			rows.Close()
			return err
		}
		d.starts = time.Unix(starts, 0)
		// A zone this build no longer knows leaves its dates alone.
		if loc, err := clock.LoadZone(zone); err == nil {
			at, on := events.RemindAt(choice, d.starts, local, loc)
			rd.Off = !on
			d.due = policy.ReminderDue(rd, at, tx.Now)
		}
		chunk = append(chunk, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var next int64 // the date the next write continues after, or none
	if len(chunk) == SweepChunk {
		next = chunk[len(chunk)-1].id
	}
	taken := 0
	for _, d := range chunk {
		if !d.due {
			continue
		}
		var err error
		if policy.ReminderTooLate(d.starts, tx.Now) {
			err = mark(tx, d.id)
		} else {
			err = take(tx, d.event, d.id)
		}
		if err != nil {
			return err
		}
		if taken++; taken == SweepDates {
			next = d.id
			break
		}
	}
	if next != 0 {
		if err := tx.Enqueue(write.NewJob{Kind: JobSweep, Ref: next}); err != nil {
			return err
		}
	} else if taken == 0 {
		return write.ErrNothing
	}
	return nil
}

// mark records a date's reminders as taken.
func mark(tx *write.Tx, dateID int64) error {
	_, err := tx.Exec(`UPDATE dates SET reminded_at = ? WHERE id = ?`, tx.Now.Unix(), dateID)
	return err
}

// take keeps a date's list as it stands: those Going, Maybe or waiting who
// may see it, as a date's announcement to them would reach (announce.Reach).
func take(tx *write.Tx, eventID, dateID int64) error {
	list, err := announce.Reach(tx.Context(), tx, announce.Audience{Kind: policy.AudienceDate, EventID: eventID, DateID: dateID, Answers: announce.Answers}, tx.Now)
	if err != nil {
		return err
	}
	for start := 0; start < len(list); start += 200 {
		chunk := list[start:min(start+200, len(list))]
		args := make([]any, 0, len(chunk)*2)
		for _, r := range chunk {
			args = append(args, dateID, r.ID)
		}
		if _, err := tx.Exec(`INSERT INTO reminders (date_id, person_id) VALUES `+
			strings.TrimSuffix(strings.Repeat("(?, ?), ", len(chunk)), ", ")+` ON CONFLICT DO NOTHING`, args...); err != nil {
			return err
		}
	}
	if err := mark(tx, dateID); err != nil {
		return err
	}
	if len(list) == 0 {
		return nil
	}
	return tx.Enqueue(write.NewJob{Kind: JobBatch, Ref: dateID})
}

// batch makes the next BatchSize email jobs of a date's reminders, each with
// its own unsubscribe link (DEC-114) and, for a guest, a manage link to
// cancel in one step (DEC-55), asking each person's switch and the day's
// cap on optional email again; while more wait it queues the next batch.
// It is the sweep's machinery (R19).
type batch struct{ DateID int64 }

func (batch) Action() string { return "reminder.batch" }
func (batch) Upkeep()        {}

func (c batch) Apply(tx *write.Tx) error {
	rows, err := tx.Query(`SELECT id, person_id FROM reminders WHERE date_id = ? AND state = 'waiting' ORDER BY id LIMIT ?`, c.DateID, BatchSize+1)
	if err != nil {
		return err
	}
	type waiting struct{ id, person int64 }
	var list []waiting
	for rows.Next() {
		var w waiting
		if err := rows.Scan(&w.id, &w.person); err != nil {
			rows.Close()
			return err
		}
		list = append(list, w)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(list) > BatchSize {
		list = list[:BatchSize]
		if err := tx.Enqueue(write.NewJob{Kind: JobBatch, Ref: c.DateID}); err != nil {
			return err
		}
	}
	for _, w := range list {
		state, err := queue(tx, c.DateID, w.id, w.person)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE reminders SET state = ? WHERE id = ?`, state, w.id); err != nil {
			return err
		}
	}
	return nil
}

// queue makes one reminder's email job, unless its person turned event
// updates off or spent the day's optional email, and says the row's state.
func queue(tx *write.Tx, dateID, id, person int64) (string, error) {
	m, err := notices.MaileeOf(tx.Context(), tx, person)
	if err != nil || !policy.MailOn(policy.EventUpdates, policy.Broadcast, m) {
		return "off", err
	}
	if n, err := notices.OptionalToday(tx, person); err != nil || n >= notices.OptionalPerDay {
		return "off", err
	}
	var s Secret
	if s.Unsubscribe, err = notices.UnsubscribeLink(tx, person, policy.EventUpdates); err != nil {
		return "", err
	}
	if m.Guest {
		if s.Manage, err = notices.CappedManageLink(tx, person, dateID); err != nil {
			return "", err
		}
	}
	secret, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	return "queued", tx.Enqueue(write.NewJob{Kind: JobMail, Ref: id, Secret: secret})
}

// Delivered records what became of one reminder's email: sent, or off when
// it was not sent after all. It is upkeep (R19).
type Delivered struct {
	ID    int64
	State string
}

func (Delivered) Action() string { return "reminder.delivered" }
func (Delivered) Upkeep()        {}

func (c Delivered) Apply(tx *write.Tx) error {
	if c.State != "sent" && c.State != "off" {
		return write.ErrNotAllowed
	}
	_, err := tx.Exec(`UPDATE reminders SET state = ? WHERE id = ? AND state = 'queued'`, c.State, c.ID)
	return err
}

// Sweep runs the sweep now from the start of the window, as its recurring
// job does; the writes it queues read the rest.
func Sweep(ctx context.Context, e *write.Executor) error { return e.Run(ctx, write.System(), sweep{}) }

// Handlers are the sweep's and the batches' jobs. A sweep's ref is the date
// it continues after, or 0 for the start.
func Handlers(e *write.Executor, r *write.Runner) {
	r.Handle(JobSweep, func(ctx context.Context, j write.Job) error { return e.Run(ctx, write.System(), sweep{j.Ref}) })
	r.Handle(JobBatch, func(ctx context.Context, j write.Job) error { return e.Run(ctx, write.System(), batch{j.Ref}) })
}

// Mail is what one reminder's email needs, read when it is sent.
type Mail struct {
	To     string
	Zone   string // the person's own, or "" for none (a guest has none)
	Guest  bool
	Kind   string // policy.ReminderComing or ReminderWaiting
	Answer string // theirs now
	Place  int    // on the waitlist, from 1
	Date   events.Row
	Event  events.Event
}

// ForMail reads one queued reminder for its email and asks policy again
// what it should say (docs/HAZARDS.md section 2, #350): false when nothing
// should go. A row no longer queued, its email recorded already, is
// sql.ErrNoRows.
func ForMail(ctx context.Context, q db.Querier, id int64, now time.Time) (Mail, bool, error) {
	var m Mail
	var dateID, personID int64
	if err := q.QueryRowContext(ctx, `SELECT date_id, person_id FROM reminders WHERE id = ? AND state = 'queued'`, id).Scan(&dateID, &personID); err != nil {
		return m, false, err
	}
	p, err := people.ByID(ctx, q, personID)
	if err != nil || !p.SignsIn() {
		return m, false, err
	}
	m.To, m.Zone, m.Guest = p.Email, p.Zone, p.Guest()
	if m.Date, err = events.DateByID(ctx, q, dateID); err != nil {
		return m, false, err
	}
	if m.Event, err = events.ByID(ctx, q, m.Date.EventID); err != nil {
		return m, false, err
	}
	var g groups.Group
	var rel policy.Rel
	host := false
	if m.Event.ChurchWide() {
		host, err = events.IsHost(ctx, q, m.Event.ID, p.ID)
	} else if g, err = groups.ByID(ctx, q, m.Event.GroupID); err == nil {
		rel, err = groups.RelOf(ctx, q, g.ID, p.ID)
	}
	if err != nil {
		return m, false, err
	}
	if m.Answer, err = answers.Mine(ctx, q, dateID, p.ID); err != nil {
		return m, false, err
	}
	sees := policy.CanSeeDate(p.Policy(), m.Event.Policy(host), m.Date.Visibility, g.Policy(), rel)
	m.Kind = policy.ReminderFor(m.Answer, sees, policy.RemindDate{Off: m.Event.Remind == events.RemindOff, Cancelled: m.Date.Cancelled(), Started: !m.Date.StartsAt.After(now),
		EventActive: m.Event.Status == policy.EventActive, GroupActive: m.Event.ChurchWide() || g.Status == policy.GroupActive})
	if m.Kind == policy.ReminderWaiting {
		m.Place, err = answers.Place(ctx, q, dateID, p.ID)
	}
	return m, m.Kind != policy.ReminderNone, err
}
