package announce

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"fold/internal/db"
	"fold/internal/notices"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/write"
)

const (
	// JobSend sends one announcement at its time; its ref is the message.
	// It has a unique key, so a restore keeps it and the message still
	// goes (a restore cancels only jobs without one).
	JobSend = "announce.send"
	// JobBatch makes the next BatchSize email jobs of a send; ref the message.
	JobBatch = "announce.batch"
	// JobMail emails one recipient (ref) with its unsubscribe token as the
	// secret; JobTest emails the author a test, its words sealed in the
	// secret (ref the author).
	JobMail = "mail.announcement"
	JobTest = "mail.announcement_test"

	// BatchSize is how many email jobs one write makes.
	BatchSize = 50
)

var (
	// ErrLimit is a leader or host past R61's daily limit for these people.
	ErrLimit = errors.New("announce: five sent to these people today")
	// ErrPast is a time to send at that passed before it was saved.
	ErrPast = errors.New("announce: that time has passed")
	// ErrDateOver is a date's announcement set to go once the date is over.
	ErrDateOver = errors.New("announce: the date is over by then")
)

// Save is an author writing a new announcement, or with UID changing their
// own scheduled one (P16: Version). SendAt is when it goes, up to a year
// ahead; zero is now. Its right and, for one going now, R61's limit are checked
// before any list is built; the send checks both again.
type Save struct {
	UID      string
	Version  int64
	Audience Audience
	Subject  string
	Body     string
	SendAt   time.Time
	NewUID   string // set on success
}

func (c *Save) Action() string {
	if c.UID != "" {
		return "announcement.edit"
	}
	return "announcement.schedule"
}

func (c *Save) Apply(tx *write.Tx) error {
	p := tx.Actor.Person
	if c.SendAt.IsZero() {
		c.SendAt = tx.Now
	}
	if p == nil || !ValidText(c.Subject, c.Body) || c.SendAt.After(tx.Now.Add(Ahead)) {
		return write.ErrNotAllowed
	}
	if c.SendAt.Before(tx.Now) {
		return ErrPast
	}
	a := c.Audience
	var m Message
	if c.UID != "" {
		var err error
		if m, err = ByUID(tx.Context(), tx, c.UID); errors.Is(err, ErrNotFound) || (err == nil && (m.AuthorID != p.ID || m.State != "scheduled")) {
			return write.ErrNotAllowed
		} else if err != nil {
			return err
		}
		if m.Version != c.Version {
			return write.ErrConflict
		}
		a.Kind, a.GroupID, a.EventID, a.DateID = m.Kind, m.GroupID, m.EventID, m.DateID
	}
	if !a.ValidAnswers() {
		return write.ErrNotAllowed
	}
	f, err := Facts(tx.Context(), tx, a, p.ID, c.SendAt)
	if errors.Is(err, ErrNotFound) {
		return write.ErrNotAllowed
	}
	if err != nil {
		return err
	}
	if f.DateEnded && c.SendAt.After(tx.Now) {
		return ErrDateOver
	}
	if !policy.CanAnnounce(p.Policy(), f) {
		return write.ErrNotAllowed
	}
	if !c.SendAt.After(tx.Now) {
		n, err := SentToday(tx.Context(), tx, p.ID, a, true, tx.Now)
		if err != nil {
			return err
		}
		if !policy.WithinAnnounceLimit(p.Policy(), n) {
			return ErrLimit
		}
	}
	if c.UID == "" {
		m.UID = people.NewUID()
		res, err := tx.Exec(`INSERT INTO messages (uid, author_id, audience, group_id, event_id, date_id, answers, subject, body, send_at, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, m.UID, p.ID, a.Kind, nullID(a.GroupID), nullID(a.EventID), nullID(a.DateID),
			strings.Join(a.Answers, " "), c.Subject, c.Body, c.SendAt.Unix(), tx.Now.Unix(), tx.Now.Unix())
		if err != nil {
			return err
		}
		m.ID, _ = res.LastInsertId()
		m.Version = 1
	} else {
		if _, err := tx.Exec(`UPDATE messages SET answers = ?, subject = ?, body = ?, send_at = ?, version = version + 1, updated_at = ? WHERE id = ?`,
			strings.Join(a.Answers, " "), c.Subject, c.Body, c.SendAt.Unix(), tx.Now.Unix(), m.ID); err != nil {
			return err
		}
		m.Version++
		if err := tx.CancelJobs(JobSend, m.ID); err != nil {
			return err
		}
	}
	c.NewUID = m.UID
	tx.Subject(m.UID)
	tx.Detail("audience", a.Kind)
	tx.Detail("send_at", strconv.FormatInt(c.SendAt.Unix(), 10))
	return tx.Enqueue(write.NewJob{Kind: JobSend, Ref: m.ID, RunAt: c.SendAt, UniqueKey: fmt.Sprintf("%s:%d:%d", JobSend, m.ID, m.Version)})
}

func nullID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

// Cancel stops a scheduled announcement before it is sent: its author, or
// an admin.
type Cancel struct{ UID string }

func (Cancel) Action() string { return "announcement.cancel" }

func (c Cancel) Apply(tx *write.Tx) error {
	p := tx.Actor.Person
	m, err := ByUID(tx.Context(), tx, c.UID)
	if errors.Is(err, ErrNotFound) || (err == nil && (p == nil || (m.AuthorID != p.ID && !policy.IsAdmin(p.Policy())) || m.State != "scheduled")) {
		return write.ErrNotAllowed
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE messages SET state = 'cancelled', updated_at = ? WHERE id = ?`, tx.Now.Unix(), m.ID); err != nil {
		return err
	}
	tx.Subject(m.UID)
	return tx.CancelJobs(JobSend, m.ID)
}

// send sends one announcement at its time. It asks again whether its author
// may write to those people (a date's must be on and not over) and is
// within R61's limit, counted and spent
// here, in this write; then it takes the list as it stands, keeps it in
// recipients, and starts the batches. The audit row keeps the words, the
// author and everyone it went to (R30).
type send struct{ ID int64 }

func (send) Action() string { return "announcement.send" }

func (c send) Apply(tx *write.Tx) error {
	ctx := tx.Context()
	m, err := byID(ctx, tx, c.ID)
	if err != nil {
		return err
	}
	if m.State != "scheduled" || m.SendAt.After(tx.Now) {
		return write.ErrNothing
	}
	author, err := people.ByID(ctx, tx, m.AuthorID)
	if err != nil {
		return err
	}
	tx.Subject(m.UID)
	tx.Detail("author", author.UID)
	f, err := Facts(ctx, tx, m.Audience, author.ID, tx.Now)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	if err != nil || !policy.CanAnnounce(author.Policy(), f) {
		return refuse(tx, m, "right")
	}
	n, err := SentToday(ctx, tx, author.ID, m.Audience, false, tx.Now)
	if err != nil {
		return err
	}
	if !policy.WithinAnnounceLimit(author.Policy(), n) {
		return refuse(tx, m, "limit")
	}
	list, err := Reach(ctx, tx, m.Audience, tx.Now)
	if err != nil {
		return err
	}
	to := 0
	for start := 0; start < len(list); start += 200 {
		chunk := list[start:min(start+200, len(list))]
		args := make([]any, 0, len(chunk)*3)
		for _, r := range chunk {
			state := "off"
			if r.Gets {
				state = "waiting"
				to++
				tx.Subject(r.UID)
			}
			args = append(args, m.ID, r.ID, state)
		}
		if _, err := tx.Exec(`INSERT INTO recipients (message_id, person_id, state) VALUES `+
			strings.TrimSuffix(strings.Repeat("(?, ?, ?), ", len(chunk)), ", "), args...); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE messages SET state = 'sent', sent_at = ?, updated_at = ? WHERE id = ?`, tx.Now.Unix(), tx.Now.Unix(), m.ID); err != nil {
		return err
	}
	tx.Text(auditText(m.Subject, m.Body))
	tx.Detail("audience", m.Kind)
	tx.Detail("to", strconv.Itoa(to))
	tx.Detail("off", strconv.Itoa(len(list)-to))
	return tx.Enqueue(write.NewJob{Kind: JobBatch, Ref: m.ID})
}

// refuse marks an announcement not sent, and tells its author at the bell.
func refuse(tx *write.Tx, m Message, why string) error {
	if _, err := tx.Exec(`UPDATE messages SET state = 'refused', refused = ?, updated_at = ? WHERE id = ?`, why, tx.Now.Unix(), m.ID); err != nil {
		return err
	}
	tx.Detail("refused", why)
	return notices.Add(tx, notices.New{PersonID: m.AuthorID, Kind: notices.AnnouncementRefused, MessageID: m.ID})
}

// batch makes the next BatchSize email jobs of a send, each with its own
// unsubscribe link (DEC-114), asking each person's switch again; while more
// are waiting it queues the next batch. It is the send's machinery (R19).
type batch struct{ ID int64 }

func (batch) Action() string { return "announcement.batch" }
func (batch) Upkeep()        {}

func (c batch) Apply(tx *write.Tx) error {
	rows, err := tx.Query(`SELECT id, person_id FROM recipients WHERE message_id = ? AND state = 'waiting' ORDER BY id LIMIT ?`, c.ID, BatchSize+1)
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
		if err := tx.Enqueue(write.NewJob{Kind: JobBatch, Ref: c.ID}); err != nil {
			return err
		}
	}
	for _, w := range list {
		m, err := notices.MaileeOf(tx.Context(), tx, w.person)
		if err != nil {
			return err
		}
		state := "off"
		if policy.MailOn(policy.LeaderMessages, policy.Broadcast, m) {
			state = "queued"
			token, err := notices.UnsubscribeLink(tx, w.person, policy.LeaderMessages)
			if err != nil {
				return err
			}
			if err := tx.Enqueue(write.NewJob{Kind: JobMail, Ref: w.id, Secret: []byte(token)}); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`UPDATE recipients SET state = ? WHERE id = ?`, state, w.id); err != nil {
			return err
		}
	}
	return nil
}

// Delivered records what became of one recipient's email: sent, or off
// when their switch was turned off before it went. It is upkeep (R19).
type Delivered struct {
	ID    int64
	State string
}

func (Delivered) Action() string { return "announcement.delivered" }
func (Delivered) Upkeep()        {}

func (c Delivered) Apply(tx *write.Tx) error {
	if c.State != "sent" && c.State != "off" {
		return write.ErrNotAllowed
	}
	_, err := tx.Exec(`UPDATE recipients SET state = ? WHERE id = ? AND state = 'queued'`, c.State, c.ID)
	return err
}

// Retry sends a sent announcement again to just the people it failed for
// (DEC-131), each asked about again: someone no longer among its people,
// or with the switch off now, is not sent to. Its author may, while they
// may still write to those people, and so may an admin.
type Retry struct {
	UID   string
	Again int // set on success: how many it goes to again
}

func (*Retry) Action() string { return "announcement.retry" }

func (c *Retry) Apply(tx *write.Tx) error {
	ctx := tx.Context()
	p := tx.Actor.Person
	m, err := ByUID(ctx, tx, c.UID)
	if errors.Is(err, ErrNotFound) || (err == nil && (p == nil || m.State != "sent" || (m.AuthorID != p.ID && !policy.IsAdmin(p.Policy())))) {
		return write.ErrNotAllowed
	}
	if err != nil {
		return err
	}
	f, err := Facts(ctx, tx, m.Audience, p.ID, tx.Now)
	if err != nil || !policy.CanAnnounce(p.Policy(), f) {
		if err == nil || errors.Is(err, ErrNotFound) {
			err = write.ErrNotAllowed
		}
		return err
	}
	failed, err := failedOf(ctx, tx, m.ID)
	if err != nil {
		return err
	}
	list, err := Reach(ctx, tx, m.Audience, tx.Now)
	if err != nil {
		return err
	}
	now := map[int64]bool{}
	for _, r := range list {
		now[r.ID] = r.Gets
	}
	for _, r := range failed {
		state := "off"
		if now[r.person] {
			state = "waiting"
			c.Again++
		}
		if _, err := tx.Exec(`UPDATE recipients SET state = ? WHERE id = ?`, state, r.id); err != nil {
			return err
		}
	}
	if len(failed) == 0 {
		return write.ErrNothing
	}
	tx.Subject(m.UID)
	tx.Detail("again", strconv.Itoa(c.Again))
	return tx.Enqueue(write.NewJob{Kind: JobBatch, Ref: m.ID})
}

type recipient struct{ id, person int64 }

func failedOf(ctx context.Context, q db.Querier, messageID int64) ([]recipient, error) {
	rows, err := q.QueryContext(ctx, `SELECT r.id, r.person_id FROM recipients r WHERE r.message_id = ? AND `+status+` = 'failed'`, messageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []recipient
	for rows.Next() {
		var r recipient
		if err := rows.Scan(&r.id, &r.person); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Test is "Send a test to me": the words as they would go, to their author
// alone, while they may write to those people. It sends to nobody else
// and keeps nothing but the job, whose sealed secret carries the words.
type Test struct {
	Audience      Audience
	Subject, Body string
}

func (Test) Action() string { return "announcement.test" }

func (c Test) Apply(tx *write.Tx) error {
	p := tx.Actor.Person
	if p == nil || !ValidText(c.Subject, c.Body) {
		return write.ErrNotAllowed
	}
	f, err := Facts(tx.Context(), tx, c.Audience, p.ID, tx.Now)
	if errors.Is(err, ErrNotFound) {
		return write.ErrNotAllowed
	}
	if err != nil {
		return err
	}
	if !policy.CanAnnounce(p.Policy(), f) {
		return write.ErrNotAllowed
	}
	words, err := json.Marshal(TestWords{Subject: c.Subject, Body: c.Body})
	if err != nil {
		return err
	}
	tx.Detail("audience", c.Audience.Kind)
	return tx.Enqueue(write.NewJob{Kind: JobTest, Ref: p.ID, Secret: words})
}

// TestWords is what a test email's job carries.
type TestWords struct {
	Subject string `json:"s"`
	Body    string `json:"b"`
}

// Handlers are the send's and the batches' jobs.
func Handlers(e *write.Executor, r *write.Runner) {
	r.Handle(JobSend, func(ctx context.Context, j write.Job) error { return e.Run(ctx, write.System(), send{j.Ref}) })
	r.Handle(JobBatch, func(ctx context.Context, j write.Job) error { return e.Run(ctx, write.System(), batch{j.Ref}) })
}

// Mail is what one recipient's email needs, read when it is sent.
type Mail struct {
	To, Status         string
	PersonID           int64
	Author             string
	Subject, Body, UID string
}

// ForMail reads one recipient's email.
func ForMail(ctx context.Context, q db.Querier, recipientID int64) (Mail, error) {
	var m Mail
	err := q.QueryRowContext(ctx, `SELECT p.email, p.status, p.id, `+people.ShownSQL("a.name")+`, m.subject, m.body, m.uid
		FROM recipients r JOIN people p ON p.id = r.person_id JOIN messages m ON m.id = r.message_id JOIN people a ON a.id = m.author_id
		WHERE r.id = ? AND r.state = 'queued'`, recipientID).Scan(&m.To, &m.Status, &m.PersonID, &m.Author, &m.Subject, &m.Body, &m.UID)
	return m, err
}
