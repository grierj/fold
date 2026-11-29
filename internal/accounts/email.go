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

// Changing your own email takes three links (R81, P3, docs/HAZARDS.md
// section 5):
//
//  1. AskEmailChange: on the profile the person types the new address; a
//     link goes to the address they have now, proving it is them.
//  2. UseEmailCurrentLink: that link sends one to the new address. An
//     address that is already someone's gets only an email saying someone
//     tried, and the person sees the same as for any other (section 3).
//  3. UseEmailNewLink: the new address's link makes the change, ends the
//     account's other sessions and links, turns the calendar feed off, and
//     sends the old address a standing link to put it back for seven days
//     (UndoEmailChange).
//
// When the old inbox is gone, an admin who has checked who the person is
// starts at step 2 for them (StartEmailChange, R85), unless they are an
// admin, whose change starts from the server (ServerEmailChange, R86).
//
// Each link keeps the one address it is about sealed in its row. The row is
// deleted when it is used or the change is cancelled, and within the hour
// once it expires (JobLinkCleanup), so the address goes with it.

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

// pendingJobs is the email that carries each waiting step's link.
var pendingJobs = map[string]string{
	policy.LinkEmailCurrent: JobEmailCurrent,
	policy.LinkEmailNew:     JobEmailNew,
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

// emailLink makes one link of a change, with its address sealed, and queues
// the email that carries it, unless job is "".
func emailLink(tx *write.Tx, personID int64, purpose, address string, life time.Duration, job string) error {
	token := NewToken()
	res, err := tx.Exec(`INSERT INTO links (purpose, person_id, sealed, token_hash, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?)`,
		purpose, personID, tx.Seal(keys.EmailChange, []byte(address)), Hash(token), tx.Now.Unix(), tx.Now.Add(life).Unix())
	if err != nil {
		return err
	}
	id, _ := res.LastInsertId()
	if job != "" {
		if err := tx.Enqueue(write.NewJob{Kind: job, Ref: id, Secret: []byte(token)}); err != nil {
			return err
		}
	}
	return tx.Enqueue(write.NewJob{Kind: JobLinkCleanup, RunAt: tx.Now.Add(life)})
}

// dropPending deletes a change waiting at its first or second step, with its
// address and its email if not yet sent. It reports whether there was one.
func dropPending(tx *write.Tx, personID int64) (bool, error) {
	rows, err := tx.Query(`SELECT id, purpose FROM links WHERE person_id = ? AND purpose IN (?, ?)`, personID, policy.LinkEmailCurrent, policy.LinkEmailNew)
	if err != nil {
		return false, err
	}
	type link struct {
		id      int64
		purpose string
	}
	var found []link
	for rows.Next() {
		var l link
		rows.Scan(&l.id, &l.purpose)
		found = append(found, l)
	}
	rows.Close()
	for _, l := range found {
		if _, err := tx.Exec(`DELETE FROM links WHERE id = ?`, l.id); err != nil {
			return false, err
		}
		if err := tx.CancelJobs(pendingJobs[l.purpose], l.id); err != nil {
			return false, err
		}
	}
	return len(found) > 0, nil
}

// AskEmailChange is step 1, from the profile. Email is already lower case
// and checked. It never looks the new address up, so its answer is the
// same for every address.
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
	replaced, err := dropPending(tx, p.ID)
	if err != nil {
		return err
	}
	tx.Subject(p.UID)
	if replaced {
		tx.Detail("replaced", "1")
	}
	return emailLink(tx, p.ID, policy.LinkEmailCurrent, c.Email, LinkLife, JobEmailCurrent)
}

// emailStep loads a link of a change inside the write that uses it, with
// its person and the address sealed in it, or ErrNotAllowed.
func emailStep(tx *write.Tx, token, purpose string) (linkRow, people.Person, string, error) {
	if !ValidTokenShape(token) {
		return linkRow{}, people.Person{}, "", write.ErrNotAllowed
	}
	l, err := loadLink(tx.Context(), tx, token)
	if err != nil {
		return l, people.Person{}, "", err
	}
	if !l.facts.Found || l.facts.Purpose != purpose {
		return l, people.Person{}, "", write.ErrNotAllowed
	}
	p, err := people.ByID(tx.Context(), tx, l.PersonID)
	if err != nil {
		return l, p, "", err
	}
	ok := policy.LinkUsable(l.facts, purpose, tx.Now)
	if purpose != policy.LinkEmailUndo {
		ok = policy.EmailStep(p.Policy(), l.facts, purpose, tx.Now)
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

// UseEmailCurrentLink is step 2: the current address's link. It makes the
// new address's link either way, so the profile reads the same; only for an
// address nobody has is it emailed. One that is someone's, an account or a
// guest, gets an email saying someone tried, and the link goes nowhere.
type UseEmailCurrentLink struct{ Token string }

func (*UseEmailCurrentLink) Action() string { return "email.change_proved" }

func (c *UseEmailCurrentLink) Apply(tx *write.Tx) error {
	l, p, addr, err := emailStep(tx, c.Token, policy.LinkEmailCurrent)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM links WHERE id = ?`, l.ID); err != nil {
		return err
	}
	tx.Subject(p.UID)
	return newAddressLink(tx, p.ID, addr)
}

// newAddressLink makes the new address's link either way, so every page
// reads the same; only for an address nobody has is it emailed. One that is
// someone's, an account or a guest, gets an email saying someone tried,
// and the link goes nowhere.
func newAddressLink(tx *write.Tx, personID int64, addr string) error {
	owner, err := addressOwner(tx, addr)
	if err != nil {
		return err
	}
	if owner != 0 {
		tx.Detail("address", "in_use")
		if err := tx.Enqueue(write.NewJob{Kind: JobEmailTaken, Ref: owner}); err != nil {
			return err
		}
		return emailLink(tx, personID, policy.LinkEmailNew, addr, LinkLife, "")
	}
	return emailLink(tx, personID, policy.LinkEmailNew, addr, LinkLife, JobEmailNew)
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
	replaced, err := dropPending(tx, target.ID)
	if err != nil {
		return err
	}
	tx.Subject(target.UID)
	if replaced {
		tx.Detail("replaced", "1")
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
	replaced, err := dropPending(tx, p.ID)
	if err != nil {
		return err
	}
	tx.Subject(p.UID)
	tx.Detail("from", "server")
	if replaced {
		tx.Detail("replaced", "1")
	}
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
	_, p, addr, err := emailStep(tx, c.Token, policy.LinkEmailNew)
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
	now := tx.Now.Unix()
	c.FeedOff = p.FeedPrint != ""
	for _, q := range []string{
		`UPDATE people SET email = ?3, feed_hash = NULL, updated_at = ?1, version = version + 1 WHERE id = ?2`,
		`UPDATE sessions SET ended_at = ?1 WHERE person_id = ?2 AND ended_at IS NULL AND token_hash IS NOT ?4`,
		`UPDATE links SET cancelled_at = ?1 WHERE person_id = ?2 AND used_at IS NULL AND cancelled_at IS NULL AND purpose <> 'email_undo'`,
	} {
		if _, err := tx.Exec(q, now, p.ID, addr, c.Keep); err != nil {
			return err
		}
	}
	if _, err := dropPending(tx, p.ID); err != nil {
		return err
	}
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM sessions WHERE token_hash = ? AND person_id = ? AND ended_at IS NULL AND expires_at > ?)`,
		c.Keep, p.ID, now).Scan(&c.Kept); err != nil {
		return err
	}
	job := JobEmailChanged
	if c.FeedOff {
		job = JobEmailChangedFeedOff
	}
	return emailLink(tx, p.ID, policy.LinkEmailUndo, p.Email, EmailUndoLife, job)
}

// UndoEmailChange is the old address's link: it puts the address back,
// ends every session, forgets every browser remembered for the second
// factor's code, cancels every link of the account, and turns the
// calendar feed off, since whoever made the change may have seen it. Undo
// links from later changes go with it, since they belong to addresses
// after this one; one from an earlier change still works, so the first
// address has the last word for its seven days. Unsubscribe links stay.
type UndoEmailChange struct {
	Token   string
	FeedOff bool // set on success: a calendar feed was on, and is off now
}

func (*UndoEmailChange) Action() string { return "email.change_undone" }

func (c *UndoEmailChange) Apply(tx *write.Tx) error {
	l, p, addr, err := emailStep(tx, c.Token, policy.LinkEmailUndo)
	if err != nil {
		return err
	}
	if owner, err := addressOwner(tx, addr); err != nil || (owner != 0 && owner != p.ID) {
		if err != nil {
			return err
		}
		return ErrEmailTaken
	}
	now := tx.Now.Unix()
	c.FeedOff = p.FeedPrint != ""
	for _, q := range []string{
		`UPDATE people SET email = ?3, feed_hash = NULL, updated_at = ?1, version = version + 1 WHERE id = ?2`,
		`UPDATE sessions SET ended_at = ?1 WHERE person_id = ?2 AND ended_at IS NULL`,
		`UPDATE links SET cancelled_at = ?1 WHERE person_id = ?2 AND used_at IS NULL AND cancelled_at IS NULL AND purpose <> 'email_undo'`,
		`DELETE FROM remembered_browsers WHERE person_id = ?2`,
	} {
		if _, err := tx.Exec(q, now, p.ID, addr); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM links WHERE person_id = ? AND purpose = 'email_undo' AND id >= ?`, p.ID, l.ID); err != nil {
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
	var purpose string
	var sealed []byte
	err := q.QueryRowContext(ctx, `SELECT purpose, sealed FROM links WHERE person_id = ? AND purpose IN (?, ?)
		AND used_at IS NULL AND cancelled_at IS NULL AND expires_at > ? ORDER BY id DESC LIMIT 1`,
		personID, policy.LinkEmailCurrent, policy.LinkEmailNew, now.Unix()).Scan(&purpose, &sealed)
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
	return PendingEmail{Address: addr, Proved: purpose == policy.LinkEmailNew}, nil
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
	var purpose, current string
	var sealed []byte
	var usable bool
	var s settings.Settings
	err := m.Reader.Read(ctx, func(q *sql.Tx) error {
		var expires int64
		var used, cancelled sql.NullInt64
		err := q.QueryRowContext(ctx, `SELECT l.purpose, l.sealed, l.expires_at, l.used_at, l.cancelled_at, p.email
			FROM links l JOIN people p ON p.id = l.person_id WHERE l.id = ?`, j.Ref).Scan(&purpose, &sealed, &expires, &used, &cancelled, &current)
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
	switch purpose {
	case policy.LinkEmailCurrent:
		e.Subject = "Confirm you want to change your email"
		e.Before = []string{"Someone, probably you, asked to change the email you sign in with at " + church + " to " + addr + ".",
			"Press the button to confirm it's you. Then we'll email a link to " + addr + " to finish."}
		e.Button = &mail.Button{Label: "Yes, change my email", URL: url}
		e.After = []string{"The link works once, within 24 hours.",
			"If you didn't ask, you can ignore this message, and your email stays as it is. Someone may be signed in to your account: signing out on your profile signs out everywhere."}
	case policy.LinkEmailNew:
		to = addr
		e.Subject = "Confirm your new email for " + church
		e.Before = []string{"Someone, probably you, asked to use this address to sign in at " + church + ".",
			"Press the button to confirm it."}
		e.Button = &mail.Button{Label: "Confirm my new email", URL: url}
		e.After = []string{"The link works once, within 24 hours.",
			"If you didn't ask, you can ignore this message. Nothing changes."}
	case policy.LinkEmailUndo:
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
