// Package remind is reminders: before each date, people bringing items, Going or Maybe get
// a reminder and the waitlist a "still waiting" note, guests included, under
// event updates and never at the bell. A sweep every few minutes takes each
// date's list once, as an announcement's send does; the mail goes a few jobs at
// a time, and each email asks again when it goes.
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
	"fold/internal/remind/internal/sqlc"
	"fold/internal/signups"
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

// sweep takes the reminders of the dates that are due, from the start of the
// window or, continuing one, after the date After. It is upkeep: nobody acted.
type sweep struct{ After int64 }

func (sweep) Action() string { return "reminder.sweep" }
func (sweep) Upkeep()        {}

func (c sweep) Apply(tx *write.Tx) error {
	queries := sqlc.New(tx)
	from, fromID := tx.Now.Unix(), int64(math.MaxInt64)
	if c.After != 0 {
		starts, err := queries.GetDateStartsAt(tx.Context(), c.After)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil && starts > from {
			from, fromID = starts, c.After
		}
	}
	type date struct {
		id, event int64
		starts    time.Time
		due       bool
	}
	rows, err := queries.ListDueDates(tx.Context(), sqlc.ListDueDatesParams{
		AfterStartsAt: from,
		AfterID:       fromID,
		UntilStartsAt: tx.Now.Add(events.RemindLead).Unix(),
		LimitRows:     SweepChunk,
	})
	if err != nil {
		return err
	}
	chunk := make([]date, 0, len(rows))
	for _, row := range rows {
		d := date{
			id:     row.ID,
			event:  row.EventID,
			starts: time.Unix(row.StartsAt, 0),
		}
		rd := policy.RemindDate{
			EventActive: row.EventActive != 0,
			GroupActive: row.GroupActive != 0,
		}
		// A zone this build no longer knows leaves its dates alone.
		if loc, err := clock.LoadZone(row.Zone); err == nil {
			at, on := events.RemindAt(row.Remind, d.starts, row.StartsLocal, loc)
			rd.Off = !on
			d.due = policy.ReminderDue(rd, at, tx.Now)
		}
		chunk = append(chunk, d)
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

func mark(tx *write.Tx, dateID int64) error {
	return sqlc.New(tx).MarkDateReminded(tx.Context(), sqlc.MarkDateRemindedParams{
		RemindedAt: sql.NullInt64{Int64: tx.Now.Unix(), Valid: true},
		ID:         dateID,
	})
}

// take combines the date's RSVP audience with its visible claimants.
// The unique date/person pair keeps one reminder for someone in both.
func take(tx *write.Tx, eventID, dateID int64) error {
	list, err := announce.Reach(tx.Context(), tx, announce.Audience{Kind: policy.AudienceDate, EventID: eventID, DateID: dateID, Answers: announce.Answers}, tx.Now)
	if err != nil {
		return err
	}
	ids, err := signups.ClaimantIDs(tx.Context(), tx, dateID)
	if err != nil {
		return err
	}
	for _, r := range list {
		ids = append(ids, r.ID)
	}
	for start := 0; start < len(ids); start += 200 {
		chunk := ids[start:min(start+200, len(ids))]
		args := make([]any, 0, len(chunk)*2)
		for _, id := range chunk {
			args = append(args, dateID, id)
		}
		if _, err := tx.Exec(`INSERT INTO reminders (date_id, person_id) VALUES `+
			strings.TrimSuffix(strings.Repeat("(?, ?), ", len(chunk)), ", ")+` ON CONFLICT DO NOTHING`, args...); err != nil {
			return err
		}
	}
	if err := mark(tx, dateID); err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	return tx.Enqueue(write.NewJob{Kind: JobBatch, Ref: dateID})
}

// batch makes the next BatchSize email jobs of a date's reminders, each with its
// own unsubscribe link and, for a guest, a manage link to cancel in one step,
// asking each person's switch and the day's cap on optional email again; while
// more wait it queues the next batch. It is the sweep's machinery.
type batch struct{ DateID int64 }

func (batch) Action() string { return "reminder.batch" }
func (batch) Upkeep()        {}

func (c batch) Apply(tx *write.Tx) error {
	queries := sqlc.New(tx)
	list, err := queries.ListWaitingReminders(tx.Context(), sqlc.ListWaitingRemindersParams{
		DateID: c.DateID,
		Limit:  BatchSize + 1,
	})
	if err != nil {
		return err
	}
	if len(list) > BatchSize {
		list = list[:BatchSize]
		if err := tx.Enqueue(write.NewJob{Kind: JobBatch, Ref: c.DateID}); err != nil {
			return err
		}
	}
	for _, w := range list {
		state, err := queue(tx, c.DateID, w.ID, w.PersonID)
		if err != nil {
			return err
		}
		if err := queries.SetReminderState(tx.Context(), sqlc.SetReminderStateParams{
			State: state,
			ID:    w.ID,
		}); err != nil {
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

// Delivered records what became of one reminder's email: sent, or off when it
// was not sent after all. It is upkeep.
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
	return sqlc.New(tx).MarkReminderDelivered(tx.Context(), sqlc.MarkReminderDeliveredParams{
		State: c.State,
		ID:    c.ID,
	})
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
	Kind   string // policy.ReminderFor
	Claims []signups.Mine
	Answer string // theirs now
	Place  int    // on the waitlist, from 1
	Date   events.Row
	Event  events.Event
}

// ForMail reads one queued reminder for its email and asks policy again what it
// should say: false when nothing should go. A row no longer queued, its email
// recorded already, is sql.ErrNoRows.
func ForMail(ctx context.Context, q db.Querier, id int64, now time.Time) (Mail, bool, error) {
	var m Mail
	row, err := sqlc.New(db.ReadDBTX(q)).GetQueuedReminder(ctx, id)
	if err != nil {
		return m, false, err
	}
	dateID, personID := row.DateID, row.PersonID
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
	if sees {
		if m.Claims, err = signups.MineOnDate(ctx, q, dateID, p.ID); err != nil {
			return m, false, err
		}
	}
	m.Kind = policy.ReminderFor(m.Answer, sees, len(m.Claims) > 0, policy.RemindDate{Off: m.Date.NeedsRoom || m.Event.Remind == events.RemindOff, Cancelled: m.Date.Cancelled(), Started: !m.Date.StartsAt.After(now),
		EventActive: m.Event.Status == policy.EventActive, GroupActive: m.Event.ChurchWide() || g.Status == policy.GroupActive})
	if m.Kind == policy.ReminderWaiting {
		m.Place, err = answers.Place(ctx, q, dateID, p.ID)
	}
	return m, m.Kind != policy.ReminderNone, err
}
