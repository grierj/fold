package accounts

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"fold/internal/db"
	"fold/internal/keys"
	"fold/internal/mail"
	"fold/internal/notices"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/settings"
	"fold/internal/write"
)

const (
	// EmailUndoLife is how long the old address can put itself back.
	EmailUndoLife = 7 * 24 * time.Hour

	// The emails of a change. Each one's ref is its link, and its secret
	// the token; JobEmailTaken's ref is the person whose address it is.
	// JobEmailChangedFeedOff is JobEmailChanged when the change also turned
	// a calendar feed off, which the email then says.
	JobEmailCurrent        = "mail.email_current"
	JobEmailNew            = "mail.email_new"
	JobEmailChanged        = "mail.email_changed"
	JobEmailChangedFeedOff = "mail.email_changed_feed"
	JobEmailTaken          = "mail.email_taken"
)

// The link purpose records how far an email change has progressed (R81).
// After confirmation, undo links from earlier changes can still be live.
type emailChangeStage string

const (
	awaitingCurrentInbox emailChangeStage = policy.LinkEmailCurrent
	awaitingNewInbox     emailChangeStage = policy.LinkEmailNew
	emailChangeUndoable  emailChangeStage = policy.LinkEmailUndo
)

func (s emailChangeStage) pendingJob() string {
	switch s {
	case awaitingCurrentInbox:
		return JobEmailCurrent
	case awaitingNewInbox:
		return JobEmailNew
	default:
		return ""
	}
}

// ErrEmailTaken is a change, or its undo, whose address became another
// account's after the link was sent. Nothing is changed.
var ErrEmailTaken = errors.New("accounts: the address belongs to another account")

type opener interface {
	Open(keys.Purpose, []byte) ([]byte, bool, error)
}

func openAddress(k opener, sealed []byte) (string, error) {
	plain, _, err := k.Open(keys.EmailChange, sealed)
	return string(plain), err
}

func emailLink(tx *write.Tx, personID int64, stage emailChangeStage, address, job string) error {
	token := NewToken()
	life := LinkLife
	if stage == emailChangeUndoable {
		life = EmailUndoLife
	}
	expires := tx.Now.Add(life)
	res, err := tx.Exec(`INSERT INTO links (purpose, person_id, sealed, token_hash, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?)`,
		stage, personID, tx.Seal(keys.EmailChange, []byte(address)), Hash(token), tx.Now.Unix(), expires.Unix())
	if err != nil {
		return err
	}
	id, _ := res.LastInsertId()
	if job != "" {
		if err := tx.Enqueue(write.NewJob{Kind: job, Ref: id, Secret: []byte(token)}); err != nil {
			return err
		}
	}
	return tx.Enqueue(write.NewJob{Kind: JobLinkCleanup, RunAt: expires})
}

func dropPending(tx *write.Tx, personID int64) (bool, error) {
	rows, err := tx.Query(`DELETE FROM links WHERE person_id = ? AND purpose IN (?, ?) RETURNING id, purpose`,
		personID, awaitingCurrentInbox, awaitingNewInbox)
	if err != nil {
		return false, err
	}
	type link struct {
		id    int64
		stage emailChangeStage
	}
	var found []link
	for rows.Next() {
		var l link
		if err := rows.Scan(&l.id, &l.stage); err != nil {
			rows.Close()
			return false, err
		}
		found = append(found, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	for _, l := range found {
		if err := tx.CancelJobs(l.stage.pendingJob(), l.id); err != nil {
			return false, err
		}
	}
	return len(found) > 0, nil
}

func replacePendingEmail(tx *write.Tx, p people.Person) error {
	replaced, err := dropPending(tx, p.ID)
	if err != nil {
		return err
	}
	tx.Subject(p.UID)
	if replaced {
		tx.Detail("replaced", "1")
	}
	return nil
}

// AskEmailChange sends proof to the current inbox before looking up the
// proposed address, so the profile gives the same answer for every address.
type AskEmailChange struct{ Email string }

func (AskEmailChange) Action() string { return "email.change_ask" }

func (c AskEmailChange) Apply(tx *write.Tx) error {
	p := tx.Actor.Person
	if p == nil || !policy.CanChangeEmail(p.Policy()) {
		return write.ErrNotAllowed
	}
	if c.Email != people.NormalizeEmail(c.Email) || !mail.ValidAddress(c.Email) || c.Email == p.Email {
		return write.ErrNotAllowed
	}
	if err := replacePendingEmail(tx, *p); err != nil {
		return err
	}
	return emailLink(tx, p.ID, awaitingCurrentInbox, c.Email, awaitingCurrentInbox.pendingJob())
}

func emailStep(tx *write.Tx, token string, stage emailChangeStage) (linkRow, people.Person, string, error) {
	if !ValidTokenShape(token) {
		return linkRow{}, people.Person{}, "", write.ErrNotAllowed
	}
	l, err := loadLink(tx.Context(), tx, token)
	if err != nil {
		return l, people.Person{}, "", err
	}
	if !l.facts.Found || l.facts.Purpose != string(stage) {
		return l, people.Person{}, "", write.ErrNotAllowed
	}
	p, err := people.ByID(tx.Context(), tx, l.PersonID)
	if err != nil {
		return l, p, "", err
	}
	var ok bool
	if stage == emailChangeUndoable {
		ok = policy.LinkUsable(l.facts, string(stage), tx.Now)
	} else {
		ok = policy.EmailStep(p.Policy(), l.facts, string(stage), tx.Now)
	}
	if !ok {
		return l, p, "", write.ErrNotAllowed
	}
	addr, err := openAddress(tx, l.sealed)
	if err != nil {
		return l, p, "", write.ErrNotAllowed // sealed before a key change: it reads as gone
	}
	return l, p, addr, nil
}

// addressOwner is the id of the person whose address it is, or 0.
func addressOwner(tx *write.Tx, addr string) (int64, error) {
	var id int64
	err := tx.QueryRow(`SELECT id FROM people WHERE email = ?`, addr).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

type UseEmailCurrentLink struct{ Token string }

func (*UseEmailCurrentLink) Action() string { return "email.change_proved" }

func (c *UseEmailCurrentLink) Apply(tx *write.Tx) error {
	l, p, addr, err := emailStep(tx, c.Token, awaitingCurrentInbox)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM links WHERE id = ?`, l.ID); err != nil {
		return err
	}
	tx.Subject(p.UID)
	return newAddressLink(tx, p.ID, addr)
}

func newAddressLink(tx *write.Tx, personID int64, addr string) error {
	owner, err := addressOwner(tx, addr)
	if err != nil {
		return err
	}
	job := awaitingNewInbox.pendingJob()
	if owner != 0 {
		// The profile shows the same pending stage for an address in use.
		tx.Detail("address", "in_use")
		if err := tx.Enqueue(write.NewJob{Kind: JobEmailTaken, Ref: owner}); err != nil {
			return err
		}
		job = ""
	}
	return emailLink(tx, personID, awaitingNewInbox, addr, job)
}

// StartEmailChange is an admin starting someone's change of email when
// their old inbox is gone, having checked who they are in person (R85).
// It begins at step 2: the new address's link goes there alone, and the
// person still opens it, as in their own change. The admin never sees the
// link, and every admin is told.
type StartEmailChange struct{ PersonUID, Email string }

func (StartEmailChange) Action() string { return "email.change_started" }

func (c StartEmailChange) Apply(tx *write.Tx) error {
	if tx.Actor.Person == nil {
		return write.ErrNotAllowed
	}
	target, err := byUID(tx, c.PersonUID)
	if err != nil {
		return err
	}
	// Asked here with the target as the write reads them: one made an
	// admin since the page was drawn is refused (R86).
	if !policy.CanStartEmailChange(tx.Actor.Person.Policy(), target.Policy()) {
		return write.ErrNotAllowed
	}
	if c.Email != people.NormalizeEmail(c.Email) || !mail.ValidAddress(c.Email) || c.Email == target.Email {
		return write.ErrNotAllowed
	}
	if err := replacePendingEmail(tx, target); err != nil {
		return err
	}
	if err := newAddressLink(tx, target.ID, c.Email); err != nil {
		return err
	}
	return notices.ToAdmins(tx, notices.New{Kind: notices.EmailChangeStarted, ActorID: tx.Actor.Person.ID, SubjectID: target.ID})
}

// ServerEmailChange is fold change-email (R86): the operator at the server
// starting a change of email for any active account, admins included,
// whose old inbox is gone. It is R85's flow: the link goes to the new
// address alone, the person opens it there, and every admin is told. An
// address with no active account changes nothing, and the server's answer
// says the same either way.
type ServerEmailChange struct{ Old, New string }

func (ServerEmailChange) Action() string { return "email.change_started" }

func (c ServerEmailChange) Apply(tx *write.Tx) error {
	if !tx.Actor.IsSystem() {
		return write.ErrNotAllowed
	}
	if c.New != people.NormalizeEmail(c.New) || !mail.ValidAddress(c.New) || c.New == c.Old {
		return write.ErrNothing
	}
	p, err := people.ByEmail(tx.Context(), tx, people.NormalizeEmail(c.Old))
	if errors.Is(err, people.ErrNotFound) {
		return write.ErrNothing
	}
	if err != nil {
		return err
	}
	if !policy.CanChangeEmail(p.Policy()) {
		return write.ErrNothing
	}
	if err := replacePendingEmail(tx, p); err != nil {
		return err
	}
	tx.Detail("from", "server")
	if err := newAddressLink(tx, p.ID, c.New); err != nil {
		return err
	}
	return notices.ToAdmins(tx, notices.New{Kind: notices.EmailChangeStarted, SubjectID: p.ID})
}

// UseEmailNewLink is step 3: the new address's link makes the change. Every
// other session of the account ends; Keep is the token hash of the browser
// pressing the button, whose session stays only if it is this person's own.
// Every link of the account still out is cancelled, but an undo link from
// an earlier change, which belongs to an address the person proved before,
// and the calendar feed is turned off, since its link may have been seen.
// Unsubscribe links stay: each can only turn one kind of email off. The
// old address is sent a link to put it back.
type UseEmailNewLink struct {
	Token   string
	Keep    []byte
	Kept    bool // set on success: the browser that pressed it is still signed in
	Taken   bool // set on success: the address became someone's since, and nothing changed
	FeedOff bool // set on success: a calendar feed was on, and is off now
}

func (*UseEmailNewLink) Action() string { return "email.change" }

func (c *UseEmailNewLink) Apply(tx *write.Tx) error {
	_, p, addr, err := emailStep(tx, c.Token, awaitingNewInbox)
	if err != nil {
		return err
	}
	tx.Subject(p.UID)
	if owner, err := addressOwner(tx, addr); err != nil || owner != 0 {
		if err != nil {
			return err
		}
		c.Taken = true
		tx.Detail("outcome", "in_use")
		_, err := dropPending(tx, p.ID)
		return err
	}
	c.FeedOff = p.FeedPrint != ""
	if err := setAccountEmail(tx, p.ID, addr, c.Keep); err != nil {
		return err
	}
	if _, err := dropPending(tx, p.ID); err != nil {
		return err
	}
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM sessions WHERE token_hash = ? AND person_id = ? AND ended_at IS NULL AND expires_at > ?)`,
		c.Keep, p.ID, tx.Now.Unix()).Scan(&c.Kept); err != nil {
		return err
	}
	job := JobEmailChanged
	if c.FeedOff {
		job = JobEmailChangedFeedOff
	}
	return emailLink(tx, p.ID, emailChangeUndoable, p.Email, job)
}

// The feed URL may be known to someone who controlled the account before
// this change. Unsubscribe links can only turn one kind of mail off.
func setAccountEmail(tx *write.Tx, personID int64, addr string, keep []byte) error {
	now := tx.Now.Unix()
	if _, err := tx.Exec(`UPDATE people SET email = ?, feed_hash = NULL, updated_at = ?, version = version + 1 WHERE id = ?`, addr, now, personID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE sessions SET ended_at = ? WHERE person_id = ? AND ended_at IS NULL AND token_hash IS NOT ?`, now, personID, keep); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE links SET cancelled_at = ? WHERE person_id = ? AND used_at IS NULL AND cancelled_at IS NULL AND purpose <> ?`, now, personID, emailChangeUndoable)
	return err
}

type UndoEmailChange struct {
	Token   string
	FeedOff bool // set on success: a calendar feed was on, and is off now
}

func (*UndoEmailChange) Action() string { return "email.change_undone" }

func (c *UndoEmailChange) Apply(tx *write.Tx) error {
	l, p, addr, err := emailStep(tx, c.Token, emailChangeUndoable)
	if err != nil {
		return err
	}
	if owner, err := addressOwner(tx, addr); err != nil || (owner != 0 && owner != p.ID) {
		if err != nil {
			return err
		}
		return ErrEmailTaken
	}
	c.FeedOff = p.FeedPrint != ""
	if err := setAccountEmail(tx, p.ID, addr, nil); err != nil {
		return err
	}
	if err := forgetBrowsers(tx, p.ID); err != nil {
		return err
	}
	// Earlier undo links still belong to addresses the person proved before.
	if _, err := tx.Exec(`DELETE FROM links WHERE person_id = ? AND purpose = ? AND id >= ?`, p.ID, emailChangeUndoable, l.ID); err != nil {
		return err
	}
	if _, err := dropPending(tx, p.ID); err != nil {
		return err
	}
	tx.Subject(p.UID)
	return nil
}

// CancelEmailChange is the profile's Cancel on a change still waiting.
type CancelEmailChange struct{}

func (CancelEmailChange) Action() string { return "email.change_cancel" }

func (CancelEmailChange) Apply(tx *write.Tx) error {
	p := tx.Actor.Person
	if p == nil || !policy.CanChangeEmail(p.Policy()) {
		return write.ErrNotAllowed
	}
	had, err := dropPending(tx, p.ID)
	if err != nil || !had {
		if err == nil {
			err = write.ErrNothing
		}
		return err
	}
	tx.Subject(p.UID)
	return nil
}

// PendingEmail is a change waiting for its person: the new address, and
// whether the link to the current address has been used.
type PendingEmail struct {
	Address string // "" is none
	Proved  bool
}

// PendingEmailOf reads the change a person has waiting, if any.
func PendingEmailOf(ctx context.Context, q db.Querier, k *keys.Keys, personID int64, now time.Time) (PendingEmail, error) {
	var stage emailChangeStage
	var sealed []byte
	err := q.QueryRowContext(ctx, `SELECT purpose, sealed FROM links WHERE person_id = ? AND purpose IN (?, ?)
		AND used_at IS NULL AND cancelled_at IS NULL AND expires_at > ? ORDER BY id DESC LIMIT 1`,
		personID, awaitingCurrentInbox, awaitingNewInbox, now.Unix()).Scan(&stage, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return PendingEmail{}, nil
	}
	if err != nil {
		return PendingEmail{}, err
	}
	addr, err := openAddress(k, sealed)
	if err != nil {
		return PendingEmail{}, nil
	}
	return PendingEmail{Address: addr, Proved: stage == awaitingNewInbox}, nil
}

// FeedOffLine is what the person is told when a change of email, or its
// undo, turned their calendar feed off.
const FeedOffLine = "Your calendar feed was turned off. You can turn it on again from your profile."

// SendEmailChange emails a change's link (JobEmailCurrent, JobEmailNew,
// JobEmailChanged and JobEmailChangedFeedOff), to the address it is about: the one the account has
// for the first, and the one sealed in the link for the others, never
// people.email. A link used, cancelled or expired since sends nothing. The
// new address is unproven, so nothing the person typed but the address
// itself goes to it.
func (m *Mailer) SendEmailChange(ctx context.Context, j write.Job) error {
	if j.Secret == nil {
		return write.Permanent(errors.New("the link's token is gone"))
	}
	var stage emailChangeStage
	var current string
	var sealed []byte
	var usable bool
	var s settings.Settings
	err := m.Reader.Read(ctx, func(q *sql.Tx) error {
		var expires int64
		var used, cancelled sql.NullInt64
		err := q.QueryRowContext(ctx, `SELECT l.purpose, l.sealed, l.expires_at, l.used_at, l.cancelled_at, p.email
			FROM links l JOIN people p ON p.id = l.person_id WHERE l.id = ?`, j.Ref).Scan(&stage, &sealed, &expires, &used, &cancelled, &current)
		if err != nil {
			return err
		}
		usable = !used.Valid && !cancelled.Valid && m.Clock.Now().Before(time.Unix(expires, 0))
		s, err = settings.Load(ctx, q)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !usable) {
		return nil
	}
	if err != nil {
		return err
	}
	addr, err := openAddress(m.Keys, sealed)
	if err != nil {
		return nil // sealed before a key change: nothing to send
	}
	church, url := s[settings.ChurchName], m.SiteURL+"/l/"+string(j.Secret)
	to, e := current, mail.Email{Church: church, Footer: footer(church)}
	switch stage {
	case awaitingCurrentInbox:
		e.Subject = "Confirm you want to change your email"
		e.Before = []string{"Someone, probably you, asked to change the email you sign in with at " + church + " to " + addr + ".",
			"Press the button to confirm it's you. Then we'll email a link to " + addr + " to finish."}
		e.Button = &mail.Button{Label: "Yes, change my email", URL: url}
		e.After = []string{"The link works once, within 24 hours.",
			"If you didn't ask, you can ignore this message, and your email stays as it is. Someone may be signed in to your account: signing out on your profile signs out everywhere."}
	case awaitingNewInbox:
		to = addr
		e.Subject = "Confirm your new email for " + church
		e.Before = []string{"Someone, probably you, asked to use this address to sign in at " + church + ".",
			"Press the button to confirm it."}
		e.Button = &mail.Button{Label: "Confirm my new email", URL: url}
		e.After = []string{"The link works once, within 24 hours.",
			"If you didn't ask, you can ignore this message. Nothing changes."}
	case emailChangeUndoable:
		to = addr
		e.Subject = "Your email at " + church + " was changed"
		e.Before = []string{"The email you sign in with at " + church + " was changed to " + current + "."}
		if j.Kind == JobEmailChangedFeedOff {
			e.Before = append(e.Before, FeedOffLine)
		}
		e.Before = append(e.Before, "If you made this change, there's nothing more to do.",
			"If you didn't, press the button. It puts this address back and signs everyone out of your account.")
		e.Button = &mail.Button{Label: "Undo the change", URL: url}
		e.After = []string{"The button works once, for seven days."}
	default:
		return write.Permanent(errors.New("not an email change's link"))
	}
	return m.sendRequired(ctx, s, to, e)
}

// takenEmail goes to an address someone tried to change their email to
// that is already someone's (JobEmailTaken): the hint the profile cannot
// give (docs/HAZARDS.md section 3).
func takenEmail(church, site string) mail.Email {
	return mail.Email{Church: church, Subject: "Someone tried to use your email at " + church, Footer: footer(church),
		Before: []string{"Someone with an account at " + church + " asked to change the email they sign in with to this address. It's already in use there, so nothing changed."},
		Button: &mail.Button{Label: "Sign in", URL: site + "/signin"},
		After:  []string{"If it was you, you can sign in with this address as it is. If it wasn't, you can ignore this message."}}
}
