package notices

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"fold/internal/db"
	"fold/internal/keys"
	"fold/internal/policy"
	"fold/internal/write"
)

// Every notice also emails, under its kind's switch, and each person chooses
// which kinds of optional email they get.

// mailRule is the switch a kind's email follows: going to someone with a Going
// or Maybe still to come on what it is about (New.Answer), which makes losing it
// always sent, and other to anyone else. self, when set, is the switch for the
// person the notice is about (SubjectID).
type mailRule struct{ going, other, self policy.Switch }

func both(s policy.Switch) mailRule { return mailRule{going: s, other: s} }

// mailing is every notice kind and the switch its email follows. Add refuses a
// kind that is not here, so no kind can be added without one.
var mailing = map[string]mailRule{
	GuardianConsent:       both(policy.Always),
	AccountRequested:      both(policy.AdminNotices),
	GroupInvitationReview: both(policy.AdminNotices),
	GroupRequested:        both(policy.AdminNotices),
	GroupApproved:         both(policy.GroupUpdates),
	GroupRejected:         both(policy.GroupUpdates),
	GroupDeleted:          {going: policy.Always, other: policy.GroupUpdates},
	MemberAdded:           both(policy.GroupUpdates),
	// An import's welcome names the groups.
	MemberImported: both(policy.Bell),
	MadeLeader:     both(policy.GroupUpdates),
	Invited:        both(policy.GroupUpdates),
	EventOpened:    both(policy.EventUpdates),
	RoomQueue:      both(policy.AdminNotices), RoomApproved: both(policy.EventUpdates), RoomDeclined: both(policy.EventUpdates), RoomShared: both(policy.EventUpdates),
	RoomNeeded:          both(policy.EventUpdates),
	HostNamed:           both(policy.EventUpdates),
	NoRoom:              both(policy.EventUpdates),
	SignupAddedByLeader: both(policy.EventUpdates),
	SignupClaimRemoved:  both(policy.EventUpdates),
	SignupSlotRemoved:   both(policy.EventUpdates),
	DatesRestored:       both(policy.EventUpdates),
	DatesRetimed:        both(policy.EventUpdates),
	LocationChanged:     both(policy.EventUpdates),
	TimeAndPlaceChanged: both(policy.EventUpdates),
	DateChanged:         both(policy.EventUpdates),
	Promoted:            both(policy.Always),
	AnswerRemoved:       both(policy.Always),
	AnswerRemovedAll:    both(policy.Always),
	DateCancelled:       {going: policy.Always, other: policy.EventUpdates},
	EventDeleted:        {going: policy.Always, other: policy.EventUpdates},
	DatesDropped:        {going: policy.Always, other: policy.EventUpdates},
	DatesMoved:          {going: policy.Always, other: policy.EventUpdates},
	// The author's own announcement not going is news only they can act on.
	AnnouncementRefused: both(policy.Always),
	// At the bell.
	BroadcastNotOn: both(policy.Bell),
	// Admin notices are an admin's switch, which a removed admin no longer
	// has: the person it is about is always told.
	AdminMade:    {going: policy.AdminNotices, other: policy.AdminNotices, self: policy.Always},
	AdminRemoved: {going: policy.AdminNotices, other: policy.AdminNotices, self: policy.Always},
	// Someone's change of email started by an admin or the server: every admin
	// hears, whatever their switches.
	EmailChangeStarted: both(policy.Always),
	// News about an admin's own way in, always sent: a reset, a recovery code used,
	// one set up, code entry locked for the day.
	SecondFactorReset:  both(policy.Always),
	RecoveryCodeUsed:   both(policy.Always),
	AuthenticatorSetUp: both(policy.Always),
	CodeEntryLocked:    both(policy.Always),
	// The church's data: ready or not built, at the bell; downloaded, emailed to
	// every admin whatever their switches.
	ExportReady:      both(policy.Bell),
	ExportStopped:    both(policy.Bell),
	ExportDownloaded: both(policy.Always),
	// Every admin hears of an account deleted, whatever their switches.
	PersonErased: both(policy.Always),
	// An admin made from the server: every admin, whatever their switches.
	AdminMadeFromServer: both(policy.Always),
	SettingCleared:      both(policy.Bell),
	ExportCleanupFailed: both(policy.Bell),
	// A request to open the audit log: the bell here, and its own email,
	// sent whatever anyone's switches and caps (AuditTold).
	AuditAsked:      both(policy.Bell),
	AuditApproved:   both(policy.Bell),
	AuditRefused:    both(policy.Bell),
	AuditWithdrawn:  both(policy.Bell),
	AuditLapsed:     both(policy.Bell),
	AuditReady:      both(policy.Bell),
	AuditDownloaded: both(policy.Bell),
	AuditStopped:    both(policy.Bell),
}

func MailSwitch(n New) (policy.Switch, error) {
	r, ok := mailing[n.Kind]
	switch {
	case !ok:
		return "", fmt.Errorf("notices: %q has no email switch", n.Kind)
	case r.self != "" && n.SubjectID != 0 && n.SubjectID == n.PersonID:
		return r.self, nil
	case policy.Urgent(n.Answer):
		return r.going, nil
	}
	return r.other, nil
}

const (
	// JobMail emails a notice that is always sent; JobOptionalMail one under
	// a switch, whose secret is its unsubscribe link's token. The ref of
	// each is the notice.
	JobMail         = "mail.notice"
	JobOptionalMail = "mail.notice_optional"

	// MailsPerDay is how many emails of one notice kind a person gets in a
	// day.
	MailsPerDay = 10
	// UrgentPerDay is how many always-sent notice emails a person gets in a day, so
	// nobody running an event can fill an inbox by cancelling and restoring. Past it
	// the bell still tells them.
	UrgentPerDay = 5
	// OptionalPerDay is how many optional notice emails a person gets in a
	// day, every switch together.
	OptionalPerDay = 20
)

// queueMail queues a notice's email under switch s, unless the person turned
// it off or a day's cap is spent; the bell has the notice either way.
func queueMail(tx *write.Tx, id, person int64, kind string, s policy.Switch) error {
	if s == policy.Bell {
		return nil
	}
	day := tx.Now.Add(-24 * time.Hour).Unix()
	var today int
	if err := tx.QueryRow(`SELECT count(*) FROM notices WHERE person_id = ? AND kind = ? AND created_at > ? AND id <= ?`,
		person, kind, day, id).Scan(&today); err != nil {
		return err
	}
	if today > MailsPerDay {
		return nil
	}
	m, err := MaileeOf(tx.Context(), tx, person)
	if err != nil || !policy.MailOn(s, policy.Transactional, m) {
		return err
	}
	job, limit := write.NewJob{Kind: JobOptionalMail, Ref: id}, OptionalPerDay
	var sent int
	if s == policy.Always {
		job.Kind, limit = JobMail, UrgentPerDay
		err = tx.QueryRow(`SELECT count(*) FROM jobs j JOIN notices n ON n.id = j.ref WHERE j.kind = ? AND j.created_at > ? AND n.person_id = ?`,
			job.Kind, day, person).Scan(&sent)
	} else {
		sent, err = OptionalToday(tx, person)
	}
	if err != nil || sent >= limit {
		return err
	}
	switch {
	case s != policy.Always:
		token, err := UnsubscribeLink(tx, person, s)
		if err != nil {
			return err
		}
		job.Secret = []byte(token)
	case kind == Promoted:
		// A guest has no pages to sign in to: their mail carries a new manage link to
		// the date they moved up on.
		if job.Secret, err = guestManageLink(tx, id); err != nil {
			return err
		}
	}
	return tx.Enqueue(job)
}

// JobReminder emails one person a date's reminder (package remind); its
// ref is the reminders row. It is optional email, under event updates.
const JobReminder = "mail.reminder"

// OptionalToday counts the optional emails queued for a person in the last
// day, notices and reminders together, for OptionalPerDay. It counts the
// jobs already queued, inside the one write, so the cap is spent as each
// email is queued.
func OptionalToday(tx *write.Tx, personID int64) (int, error) {
	var n int
	err := tx.QueryRow(`SELECT (SELECT count(*) FROM jobs j JOIN notices n ON n.id = j.ref WHERE j.kind = ?1 AND j.created_at > ?3 AND n.person_id = ?4)
		+ (SELECT count(*) FROM jobs j JOIN reminders r ON r.id = j.ref WHERE j.kind = ?2 AND j.created_at > ?3 AND r.person_id = ?4)`,
		JobOptionalMail, JobReminder, tx.Now.Add(-24*time.Hour).Unix(), personID).Scan(&n)
	return n, err
}

func MaileeOf(ctx context.Context, q db.Querier, personID int64) (policy.Mailee, error) {
	var m policy.Mailee
	var off string
	var stops string
	err := q.QueryRowContext(ctx, `SELECT p.status = 'guest', p.is_admin, coalesce((SELECT group_concat(kind) FROM mail_off WHERE person_id = p.id), ''),
		coalesce((SELECT group_concat(kind || ' ' || stream) FROM live_mail_stops WHERE person_id = p.id), '')
		FROM people p WHERE p.id = ?`, personID).Scan(&m.Guest, &m.Admin, &off, &stops)
	if err != nil {
		return m, err
	}
	m.Off = map[policy.Switch]bool{}
	for k := range strings.SplitSeq(off, ",") {
		if k != "" {
			m.Off[policy.Switch(k)] = true
		}
	}
	for st := range strings.SplitSeq(stops, ",") {
		kind, stream, _ := strings.Cut(st, " ")
		AddStop(&m, kind, stream)
	}
	return m, nil
}

// UnsubscribeLife is how long an unsubscribe link works; the nightly
// cleanup deletes older ones.
const UnsubscribeLife = 365 * 24 * time.Hour

// UnsubscribeLink makes the link an optional email under s carries to its
// person, and returns its token for the job that sends it: one per email,
// random, and stored only as its hash.
func UnsubscribeLink(tx *write.Tx, personID int64, s policy.Switch) (string, error) {
	token := keys.Token()
	_, err := tx.Exec(`INSERT INTO unsubscribes (person_id, kind, token_hash, created_at) VALUES (?, ?, ?, ?)`,
		personID, string(s), keys.TokenHash(token), tx.Now.Unix())
	return token, err
}

// OptOut is an unsubscribe link that works: whose it is and what it turns
// off. Every other link reads as the zero OptOut, alike.
type OptOut struct {
	Works    bool
	PersonID int64
	Switch   policy.Switch
}

// LookUpOptOut reads an unsubscribe link without using it.
func LookUpOptOut(ctx context.Context, q db.Querier, token string, now time.Time) (OptOut, error) {
	if !keys.TokenShape(token) {
		return OptOut{}, nil
	}
	var o OptOut
	u := policy.Unsubscribe{Found: true}
	err := q.QueryRowContext(ctx, `SELECT u.person_id, u.kind, p.status, p.is_admin,
		EXISTS (SELECT 1 FROM answers a JOIN dates d ON d.id = a.date_id
			WHERE a.person_id = u.person_id AND a.status IN ('going', 'maybe', 'waiting') AND d.ends_at > ?1)
		OR EXISTS (SELECT 1 FROM counted_signup_claims c JOIN dates d ON d.id = c.date_id
			WHERE c.person_id = u.person_id AND d.ends_at > ?1)
		FROM unsubscribes u JOIN people p ON p.id = u.person_id WHERE u.token_hash = ?`, now.Unix(), keys.TokenHash(token)).
		Scan(&o.PersonID, &u.Switch, &u.Status, &u.Admin, &u.Upcoming)
	if errors.Is(err, sql.ErrNoRows) {
		return OptOut{}, nil
	}
	if err != nil || !policy.UnsubscribeWorks(u) {
		return OptOut{}, err
	}
	o.Works, o.Switch = true, u.Switch
	return o, nil
}

// OptionalFor is the switch an optional email's link turns off, read when
// the email is sent, and whether it should still go on the stream on: not
// once its person turned that switch off since, or the link is gone with
// their account.
func OptionalFor(ctx context.Context, q db.Querier, token string, on policy.Stream) (policy.Switch, bool, error) {
	var s policy.Switch
	var person int64
	err := q.QueryRowContext(ctx, `SELECT kind, person_id FROM unsubscribes WHERE token_hash = ?`, keys.TokenHash(token)).Scan(&s, &person)
	if errors.Is(err, sql.ErrNoRows) {
		return s, false, nil
	}
	if err != nil {
		return s, false, err
	}
	m, err := MaileeOf(ctx, q, person)
	return s, err == nil && policy.MailOn(s, on, m), err
}

// ForgetUnsubscribe deletes the link of an optional email that will not be sent,
// so no link outlives an email nobody got. It is upkeep.
type ForgetUnsubscribe struct{ Token string }

func (ForgetUnsubscribe) Action() string { return "unsubscribe.forget" }
func (ForgetUnsubscribe) Upkeep()        {}

func (c ForgetUnsubscribe) Apply(tx *write.Tx) error {
	n, err := tx.ExecCount(`DELETE FROM unsubscribes WHERE token_hash = ?`, keys.TokenHash(c.Token))
	if err != nil {
		return err
	}
	if n == 0 {
		return write.ErrNothing
	}
	return nil
}

func setOff(tx *write.Tx, personID int64, s policy.Switch, off bool) (bool, error) {
	query := `DELETE FROM mail_off WHERE person_id = ? AND kind = ?`
	if off {
		query = `INSERT INTO mail_off (person_id, kind) VALUES (?, ?) ON CONFLICT DO NOTHING`
	}
	n, err := tx.ExecCount(query, personID, string(s))
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func onOff(off bool) string { return map[bool]string{true: "off", false: "on"}[off] }

// SetMail is a person's own choice on the email settings page: one of their
// switches, or all optional email, on or off. It saves when changed; the last
// change wins.
type SetMail struct {
	Switch policy.Switch
	Off    bool
}

func (SetMail) Action() string { return "email.choice" }

func (c SetMail) Apply(tx *write.Tx) error {
	p := tx.Actor.Person
	if p == nil {
		return write.ErrNotAllowed
	}
	m, err := MaileeOf(tx.Context(), tx, p.ID)
	if err != nil {
		return err
	}
	if !policy.MayChoose(m, c.Switch) {
		return write.ErrNotAllowed
	}
	if changed, err := setOff(tx, p.ID, c.Switch, c.Off); err != nil || !changed {
		if err == nil {
			err = write.ErrNothing
		}
		return err
	}
	tx.Subject(p.UID)
	tx.Detail("switch", string(c.Switch))
	tx.Detail("now", onOff(c.Off))
	return nil
}

// Unsubscribe is an unsubscribe link's button, or the inbox's one-click
// (RFC 8058): it turns off the link's own kind and can do nothing else. A
// link that does not work changes nothing, the same as one that is already
// off. It acts for whoever holds the link, so the audit row names the
// person as its subject, as a manage link's cancel does.
type Unsubscribe struct{ Token string }

func (Unsubscribe) Action() string { return "email.unsubscribe" }

func (c Unsubscribe) Apply(tx *write.Tx) error {
	o, err := LookUpOptOut(tx.Context(), tx, c.Token, tx.Now)
	if err != nil || !o.Works {
		if err == nil {
			err = write.ErrNothing
		}
		return err
	}
	if changed, err := setOff(tx, o.PersonID, o.Switch, true); err != nil || !changed {
		if err == nil {
			err = write.ErrNothing
		}
		return err
	}
	var uid string
	if err := tx.QueryRow(`SELECT uid FROM people WHERE id = ?`, o.PersonID).Scan(&uid); err != nil {
		return err
	}
	tx.Subject(uid)
	tx.Detail("switch", string(o.Switch))
	tx.Detail("now", "off")
	return nil
}
