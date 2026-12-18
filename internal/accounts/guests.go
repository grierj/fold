package accounts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"fold/internal/answers"
	"fold/internal/db"
	"fold/internal/events"
	"fold/internal/groups"
	"fold/internal/keys"
	"fold/internal/notices"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/signups"
	"fold/internal/write"
)

// Guests RSVP or sign up on a public date by emailed link. The form waits
// sealed in its row. No person, answer or claim exists until confirmation.

const (
	// JobGuestConfirm emails a confirm link. Its ref is the link and its
	// secret the token.
	JobGuestConfirm = "mail.guest_confirm"
	// JobGuestGoing emails the manage link after a guest's own answer
	// (notices.SendManage).
	JobGuestGoing = notices.JobManageMail
	// JobLinkCleanup deletes the links that hold personal data sealed, a
	// guest's confirm link and an email change's, once they no longer
	// work, and import previews past their hour. Its name is from when
	// only guests' did; jobs already queued carry it.
	JobLinkCleanup = "guests.cleanup"

	// MaxGuestPending is how many confirm links one address may have
	// waiting at once; past it a request does nothing and answers as usual.
	MaxGuestPending = 3
)

type sealedGuest struct {
	Name      string `json:"n"`
	Email     string `json:"e"`
	SlotUID   string `json:"s,omitempty"`
	Quantity  int    `json:"q,omitempty"`
	Note      string `json:"note,omitempty"`
	AlsoGoing bool   `json:"going,omitempty"`
}

// guestDate loads a date with what deciding about guests needs, inside the
// write.
func guestDate(tx *write.Tx, dateUID string) (events.Row, events.Event, groups.Group, bool, error) {
	d, e, err := events.DateByUID(tx.Context(), tx, dateUID)
	if errors.Is(err, events.ErrNotFound) {
		return d, e, groups.Group{}, false, nil
	}
	if err != nil {
		return d, e, groups.Group{}, false, err
	}
	return dateFacts(tx.Context(), tx, d, e, tx.Now)
}

func dateFacts(ctx context.Context, q db.Querier, d events.Row, e events.Event, now time.Time) (events.Row, events.Event, groups.Group, bool, error) {
	var g groups.Group
	if !e.ChurchWide() {
		var err error
		if g, err = groups.ByID(ctx, q, e.GroupID); err != nil {
			return d, e, g, false, err
		}
	}
	return d, e, g, !d.NeedsRoom && policy.GuestCanAnswer(e.Policy(false), d.Visibility, g.Policy(), d.Cancelled(), !d.EndsAt.After(now)), nil
}

// RequestGuest is the guest form, run from the queue so the form answers at once
// and the same for every address. It looks up no person at all: every address
// gets the same row and the same email. Asking again for the same date replaces
// the waiting link.
type RequestGuest struct {
	Name, Email, DateUID string
	SlotUID, Note        string
	Quantity             int
	AlsoGoing            bool
}

func (RequestGuest) Action() string { return "guest.request" }

func (c RequestGuest) Apply(tx *write.Tx) error {
	if facts, err := setupFacts(tx); err != nil || !facts.Done {
		if err != nil {
			return err
		}
		return write.ErrNothing
	}
	d, e, _, open, err := guestDate(tx, c.DateUID)
	if err != nil {
		return err
	}
	if !open {
		return write.ErrNothing
	}
	mac := tx.MAC(keys.GuestAddress, []byte(c.Email))
	old, err := db.Column[int64](tx.Query(`SELECT id FROM links WHERE purpose = 'guest' AND address_mac = ? AND date_id = ?`, mac, d.ID))
	if err != nil {
		return err
	}
	for _, id := range old {
		if _, err := tx.Exec(`DELETE FROM links WHERE id = ?`, id); err != nil {
			return err
		}
		if err := tx.CancelJobs(JobGuestConfirm, id); err != nil {
			return err
		}
	}
	var waiting int
	if err := tx.QueryRow(`SELECT count(*) FROM links WHERE purpose = 'guest' AND address_mac = ? AND expires_at > ? AND cancelled_at IS NULL`,
		mac, tx.Now.Unix()).Scan(&waiting); err != nil {
		return err
	}
	if waiting >= MaxGuestPending {
		return write.ErrNothing
	}
	plain, err := json.Marshal(sealedGuest{Name: c.Name, Email: c.Email, SlotUID: c.SlotUID,
		Quantity: c.Quantity, Note: c.Note, AlsoGoing: c.AlsoGoing})
	if err != nil {
		return err
	}
	token := NewToken()
	id, err := tx.InsertID(`INSERT INTO links (purpose, date_id, sealed, address_mac, token_hash, created_at, expires_at) VALUES ('guest', ?, ?, ?, ?, ?, ?)`,
		d.ID, tx.Seal(keys.Guest, plain), mac, Hash(token), tx.Now.Unix(), tx.Now.Add(LinkLife).Unix())
	if err != nil {
		return err
	}
	tx.Subject(d.UID)
	tx.Subject(e.UID)
	if len(old) > 0 {
		tx.Detail("replaced", "1")
	}
	// The sealed name and email go the moment the link expires.
	if err := tx.Enqueue(write.NewJob{Kind: JobLinkCleanup, RunAt: tx.Now.Add(LinkLife)}); err != nil {
		return err
	}
	return tx.Enqueue(write.NewJob{Kind: JobGuestConfirm, Ref: id, Secret: []byte(token)})
}

func openGuest(k interface {
	Open(keys.Purpose, []byte) ([]byte, bool, error)
}, sealed []byte) (sealedGuest, error) {
	var g sealedGuest
	plain, _, err := k.Open(keys.Guest, sealed)
	if err != nil {
		return g, err
	}
	return g, json.Unmarshal(plain, &g)
}

// UseGuestLink opens a confirm link: its row is deleted whatever happens next,
// and the date is asked about again. Outcome says what it did
// (policy.ConfirmGuest). Where it answers, the person is signed in in that
// browser, and a manage link for the date is emailed.
type UseGuestLink struct {
	Token                    string
	Outcome                  string // set on success; "" is a link that could not be read
	DateUID                  string // set on success
	SessionToken             string // set when signed in
	Signup, ClaimOK          bool
	RSVPWritten, RSVPWaiting bool
}

func (*UseGuestLink) Action() string { return "guest.confirm" }

func (c *UseGuestLink) Apply(tx *write.Tx) error {
	if !ValidTokenShape(c.Token) {
		return write.ErrNotAllowed
	}
	var id, dateID int64
	var sealed []byte
	var expires int64
	var cancelled sql.NullInt64
	err := tx.QueryRow(`SELECT id, date_id, sealed, expires_at, cancelled_at FROM links WHERE token_hash = ? AND purpose = 'guest'`, Hash(c.Token)).
		Scan(&id, &dateID, &sealed, &expires, &cancelled)
	if errors.Is(err, sql.ErrNoRows) {
		return write.ErrNotAllowed
	}
	if err != nil {
		return err
	}
	if !policy.LinkUsable(policy.Link{Found: true, Purpose: "guest", Cancelled: cancelled.Valid, ExpiresAt: time.Unix(expires, 0)}, "guest", tx.Now) {
		return write.ErrNotAllowed
	}
	if _, err := tx.Exec(`DELETE FROM links WHERE id = ?`, id); err != nil {
		return err
	}
	who, err := openGuest(tx, sealed)
	if err != nil {
		// Sealed before a key change: it is gone, and reads as a used link.
		tx.Detail("outcome", "unreadable")
		return nil
	}
	var duid string
	if err := tx.QueryRow(`SELECT uid FROM dates WHERE id = ?`, dateID).Scan(&duid); err != nil {
		return err
	}
	d, e, g, open, err := guestDate(tx, duid)
	if err != nil {
		return err
	}
	c.DateUID, c.Signup = d.UID, who.SlotUID != ""
	tx.Subject(d.UID)
	tx.Subject(e.UID)
	p, err := people.ByEmail(tx.Context(), tx, who.Email)
	if err != nil && !errors.Is(err, people.ErrNotFound) {
		return err
	}
	status, memberMay := "", false
	if err == nil {
		status = string(p.Status)
		if p.Status == people.StatusActive {
			rel, host := policy.NoMembership, false
			if !e.ChurchWide() {
				if rel, err = groups.RelOf(tx.Context(), tx, g.ID, p.ID); err != nil {
					return err
				}
			} else if host, err = events.IsHost(tx.Context(), tx, e.ID, p.ID); err != nil {
				return err
			}
			memberMay = !d.NeedsRoom && policy.CanAnswer(p.Policy(), e.Policy(host), d.Visibility, g.Policy(), rel, d.Cancelled(), !d.EndsAt.After(tx.Now))
		}
	}
	c.Outcome = policy.ConfirmGuest(open, status, memberMay)
	tx.Detail("outcome", c.Outcome)
	switch c.Outcome {
	case policy.ConfirmNew:
		uid := people.NewUID()
		pid, err := tx.InsertID(`INSERT INTO people (uid, name, email, status, created_at, updated_at) VALUES (?, ?, ?, 'guest', ?, ?)`,
			uid, who.Name, who.Email, tx.Now.Unix(), tx.Now.Unix())
		if err != nil {
			return err
		}
		p = people.Person{ID: pid, UID: uid, Status: people.StatusGuest}
	case policy.ConfirmAsThem:
	default:
		return nil // the link is gone, and nothing else changed
	}
	tx.Subject(p.UID)
	if c.Signup {
		_, c.ClaimOK, err = signups.ClaimForPerson(tx, p.ID, p.Guest(), d.ID, who.SlotUID, who.Quantity, who.Note)
		if err != nil {
			return err
		}
		if who.AlsoGoing {
			n, err := signups.AlsoGoing(tx, p.ID, d.ID)
			if err != nil {
				return err
			}
			c.RSVPWritten, c.RSVPWaiting = n.Written > 0, n.Waiting > 0
		}
	} else if _, err := answers.Set(tx, p.ID, []int64{d.ID}, policy.AnswerGoing); err != nil {
		return err
	}
	if !c.Signup || c.ClaimOK || who.AlsoGoing {
		if err := notices.SendManage(tx, p.ID, d.ID); err != nil {
			return err
		}
	}
	c.SessionToken, err = startSession(tx, p.ID, nil)
	return err
}

// Manage is what a manage link's page shows, read without using it.
type Manage struct {
	FeeStatus      string
	Works          bool
	AskAgain       bool // it stopped working, and its guest may RSVP again
	Date           events.Row
	Event          events.Event
	CanClaim, Full bool
	guest          bool
	personUID      string
	PersonID       int64
	Answer         string
	Claims         []signups.Mine
}

// LookUpManage reads a manage link. Anything but a working one comes back as the
// zero Manage, so every failure answers alike, but for one
// policy.ManageLinkAskAgain names, which carries its date.
func LookUpManage(ctx context.Context, q db.Querier, token string, now time.Time) (Manage, error) {
	if !ValidTokenShape(token) {
		return Manage{}, nil
	}
	var m Manage
	var revoked sql.NullInt64
	var status string
	err := q.QueryRowContext(ctx, `SELECT l.person_id, p.uid, l.cancelled_at, p.status, d.uid,
		coalesce((SELECT a.status FROM answers a WHERE a.person_id = l.person_id AND a.date_id = l.date_id), '')
		FROM links l JOIN people p ON p.id = l.person_id JOIN dates d ON d.id = l.date_id
		WHERE l.token_hash = ? AND l.purpose = 'manage'`, Hash(token)).Scan(&m.PersonID, &m.personUID, &revoked, &status, &m.Date.UID, &m.Answer)
	if errors.Is(err, sql.ErrNoRows) {
		return Manage{}, nil
	}
	if err != nil {
		return Manage{}, err
	}
	d, e, err := events.DateByUID(ctx, q, m.Date.UID)
	if err != nil {
		return Manage{}, err
	}
	var g groups.Group
	if !e.ChurchWide() {
		if g, err = groups.ByID(ctx, q, e.GroupID); err != nil {
			return Manage{}, err
		}
	}
	m.Claims, err = signups.MineOnDate(ctx, q, d.ID, m.PersonID)
	if err != nil {
		return Manage{}, err
	}
	ended := !d.EndsAt.After(now)
	facts := policy.ManageLink{Found: true, HasClaims: len(m.Claims) > 0, Revoked: revoked.Valid, Ended: ended,
		Visible: policy.CanSeeDate(nil, e.Policy(false), d.Visibility, g.Policy(), policy.NoMembership),
		SignsIn: status == string(people.StatusActive) || status == string(people.StatusGuest), Guest: status == string(people.StatusGuest),
		Open: !d.NeedsRoom && policy.GuestCanAnswer(e.Policy(false), d.Visibility, g.Policy(), d.Cancelled(), ended), Answer: m.Answer}
	if !policy.ManageLinkWorks(facts) {
		if policy.ManageLinkAskAgain(facts) {
			return Manage{AskAgain: true, Date: events.Row{UID: m.Date.UID}}, nil
		}
		return Manage{}, nil
	}
	m.Works, m.Date, m.Event, m.guest = true, d, e, facts.Guest
	if e.HasFee() {
		if m.FeeStatus, _, err = events.MyFee(ctx, q, e.ID, m.PersonID); err != nil {
			return Manage{}, err
		}
	}
	if !d.NeedsRoom && policy.ManageLinkCanClaim(facts, policy.CanPromote(true, d.Cancelled(), d.StartsAt, now)) {
		counts, err := answers.CountsFor(ctx, q, d.ID, false)
		if err != nil {
			return Manage{}, err
		}
		m.Full = !policy.HasSeat(d.Seats(e), counts.Going)
		m.CanClaim = !m.Full
	}
	return m, nil
}

// revokeManage cancels a person's manage links to a date.
func revokeManage(tx *write.Tx, personID, dateID int64) error {
	_, err := tx.Exec(`UPDATE links SET cancelled_at = ? WHERE purpose = 'manage' AND person_id = ? AND date_id = ? AND cancelled_at IS NULL`,
		tx.Now.Unix(), personID, dateID)
	return err
}

// ClaimByManageLink rechecks the guest's place and the seat in the same
// transaction. The link grants no access to other dates or answers.
type ClaimByManageLink struct{ Token string }

func (ClaimByManageLink) Action() string { return "answer.set" }

func (c ClaimByManageLink) Apply(tx *write.Tx) error {
	m, err := LookUpManage(tx.Context(), tx, c.Token, tx.Now)
	if err != nil {
		return err
	}
	if !m.CanClaim {
		return write.ErrNotAllowed
	}
	tx.Subject(m.Date.UID)
	tx.Subject(m.Event.UID)
	tx.Subject(m.personUID)
	tx.Detail("answer", policy.AnswerGoing)
	tx.Detail("guest", "1")
	_, err = answers.Set(tx, m.PersonID, []int64{m.Date.ID}, policy.AnswerGoing)
	return err
}

// CancelClaimByManageLink removes only the named entry belonging to the
// person and date authorized by the link. It never changes the RSVP.
type CancelClaimByManageLink struct {
	Token, ClaimUID string
	DateUID         string
	StillWorks      bool
}

func (*CancelClaimByManageLink) Action() string { return "signup.claim_cancel" }

func (c *CancelClaimByManageLink) Apply(tx *write.Tx) error {
	m, err := LookUpManage(tx.Context(), tx, c.Token, tx.Now)
	if err != nil {
		return err
	}
	if !m.Works {
		return write.ErrNotAllowed
	}
	n, err := tx.ExecCount(`DELETE FROM signup_claims WHERE uid = ? AND date_id = ? AND person_id = ?`, c.ClaimUID, m.Date.ID, m.PersonID)
	if err != nil {
		return err
	}
	if n == 0 {
		return write.ErrNotAllowed
	}
	tx.Subject(m.Date.UID)
	tx.Subject(m.Event.UID)
	tx.Subject(m.personUID)
	tx.Subject(c.ClaimUID)
	tx.Notify("date:" + m.Date.UID)
	c.DateUID = m.Date.UID
	c.StillWorks = len(m.Claims) > 1 || m.Answer == policy.AnswerGoing || m.Answer == policy.AnswerWaiting
	if c.StillWorks {
		return nil
	}
	return revokeManage(tx, m.PersonID, m.Date.ID)
}

// CancelByManageLink takes back the RSVP and leaves sign-ups untouched.
type CancelByManageLink struct {
	Token      string
	DateUID    string // set on success
	StillWorks bool
}

func (*CancelByManageLink) Action() string { return "guest.cancel" }

func (c *CancelByManageLink) Apply(tx *write.Tx) error {
	m, err := LookUpManage(tx.Context(), tx, c.Token, tx.Now)
	if err != nil {
		return err
	}
	if !m.Works || !policy.GuestCanCancel(m.Answer, false) {
		return write.ErrNotAllowed
	}
	c.DateUID = m.Date.UID
	c.StillWorks = len(m.Claims) > 0
	return cancelGuest(tx, m)
}

func cancelGuest(tx *write.Tx, m Manage) error {
	changed, err := answers.GuestCancel(tx, m.PersonID, m.Date.ID)
	if err != nil {
		return err
	}
	if !changed {
		return write.ErrNotAllowed
	}
	tx.Subject(m.Date.UID)
	tx.Subject(m.Event.UID)
	tx.Subject(m.personUID)
	if len(m.Claims) > 0 {
		return nil
	}
	return revokeManage(tx, m.PersonID, m.Date.ID)
}

// GuestCancel is a signed-in guest's Cancel on a date page: their own
// answer, on a date a signed-out visitor may still see, that has not ended.
type GuestCancel struct {
	DateUID string
}

func (GuestCancel) Action() string { return "guest.cancel" }

func (c GuestCancel) Apply(tx *write.Tx) error {
	p := tx.Actor.Person
	if p == nil || !p.Guest() {
		return write.ErrNotAllowed
	}
	d, e, g, _, err := guestDate(tx, c.DateUID)
	if err != nil {
		return err
	}
	if d.ID == 0 || !policy.CanSeeDate(nil, e.Policy(false), d.Visibility, g.Policy(), policy.NoMembership) {
		return write.ErrNotAllowed
	}
	mine, err := answers.Mine(tx.Context(), tx, d.ID, p.ID)
	if err != nil {
		return err
	}
	if !policy.GuestCanCancel(mine, !d.EndsAt.After(tx.Now)) {
		return write.ErrNotAllowed
	}
	claims, err := signups.MineOnDate(tx.Context(), tx, d.ID, p.ID)
	if err != nil {
		return err
	}
	return cancelGuest(tx, Manage{PersonID: p.ID, personUID: p.UID, Date: d, Event: e, Claims: claims})
}

// cleanupLinks deletes the links with something sealed in them that expired,
// were cancelled or were used: a guest's name and email, an email change's
// address; and the import previews done with. It is upkeep.
type cleanupLinks struct{}

func (cleanupLinks) Action() string { return "guest.cleanup" }
func (cleanupLinks) Upkeep()        {}

func (cleanupLinks) Apply(tx *write.Tx) error {
	links, err := tx.ExecCount(`DELETE FROM links WHERE sealed IS NOT NULL AND (expires_at <= ? OR cancelled_at IS NOT NULL OR used_at IS NOT NULL)`, tx.Now.Unix())
	if err != nil {
		return err
	}
	imports, err := cleanupImports(tx)
	if err != nil {
		return err
	}
	if links+imports == 0 {
		return write.ErrNothing
	}
	return nil
}

func CleanupLinks(e *write.Executor) write.Handler {
	return func(ctx context.Context, _ write.Job) error { return e.Run(ctx, write.System(), cleanupLinks{}) }
}
