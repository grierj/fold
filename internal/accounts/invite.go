package accounts

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"fold/internal/db"
	"fold/internal/groups"
	"fold/internal/notices"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/write"
)

// Invitations. Adding someone to a group, or inviting them by email, is an
// invitation they accept: nothing about the invited person changes until they
// do. That keeps an adult in charge of what they join, keeps their email off a
// roster they didn't choose, keeps an inviter from learning whether an address
// has an account, and lets the invited person, not the inviter, say they are an
// adult. The inviter's right is checked again when the invitation is used.

const (
	// NameInviteLife is how long an invitation by name waits for an answer.
	NameInviteLife = 30 * 24 * time.Hour
	// EmailInviteLife is how long an emailed invitation works.
	EmailInviteLife = 7 * 24 * time.Hour
	// JobInvitationMail emails an invitation. Its ref is the invitation and
	// its secret the link's token, erased when the job ends.
	JobInvitationMail = "mail.invitation"
)

var (
	// ErrInvited is an invitation by name to someone already invited.
	ErrInvited = errors.New("accounts: already invited")
	// ErrUnder18 is an invitation answered by someone under 18. Nothing is
	// created and the invitation ends.
	ErrUnder18 = errors.New("accounts: under 18")
)

// InviteByName invites an active person a leader found by name into a group.
// They answer from their notice.
type InviteByName struct{ GroupUID, PersonUID string }

func (InviteByName) Action() string { return "group.invite" }

func (c InviteByName) Apply(tx *write.Tx) error {
	actor := tx.Actor.Person.Policy()
	g, rel, err := groupFor(tx, c.GroupUID, tx.Actor.Person.ID)
	if err != nil {
		return err
	}
	if !policy.CanAddToGroup(actor, g.Policy(), rel) {
		return write.ErrNotAllowed
	}
	p, err := byUID(tx, c.PersonUID)
	if err != nil {
		return err
	}
	if p.Status != people.StatusActive {
		return write.ErrNotAllowed
	}
	prel, err := groups.RelOf(tx.Context(), tx, g.ID, p.ID)
	if err != nil {
		return err
	}
	if prel.Member() {
		return groups.ErrUnchanged
	}
	var open int
	if err := tx.QueryRow(`SELECT count(*) FROM live_group_invitations WHERE group_id = ? AND person_id = ? AND expires_at > ?`,
		g.ID, p.ID, tx.Now.Unix()).Scan(&open); err != nil {
		return err
	}
	if open > 0 {
		return ErrInvited
	}
	// Supersede invitations whose sender can no longer invite. Restoring
	// the former leader later must not bring back the replaced invitation.
	if _, err := tx.Exec(`UPDATE invitations SET state='cancelled',decided_at=? WHERE group_id=? AND person_id=? AND state='open'`, tx.Now.Unix(), g.ID, p.ID); err != nil {
		return err
	}
	var agreement any
	if p.Teen && policy.IsAdmin(actor) {
		agreement = "admin"
	}
	if _, err := tx.Exec(`INSERT INTO invitations (uid, inviter_id, group_id, person_id, created_at, expires_at, teen_agreement) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		people.NewUID(), tx.Actor.Person.ID, g.ID, p.ID, tx.Now.Unix(), tx.Now.Add(NameInviteLife).Unix(), agreement); err != nil {
		return err
	}
	tx.Subject(g.UID)
	tx.Subject(p.UID)
	return notices.Add(tx, notices.New{PersonID: p.ID, Kind: notices.Invited, ActorID: tx.Actor.Person.ID, GroupID: g.ID})
}

// InviteByEmail invites an address, into a group or none. The same thing
// happens whatever the address: an emailed link the person must open and
// accept.
type InviteByEmail struct {
	GroupUID string // "" for no group
	Name     string
	Email    string
}

func (InviteByEmail) Action() string { return "account.invite" }

func (c InviteByEmail) Apply(tx *write.Tx) error {
	actor := tx.Actor.Person.Policy()
	var groupID any
	var target *policy.Group
	var leadsTarget bool
	if c.GroupUID != "" {
		g, rel, err := groupFor(tx, c.GroupUID, tx.Actor.Person.ID)
		if err != nil {
			return err
		}
		pg := g.Policy()
		target, leadsTarget, groupID = &pg, rel.Leader(), g.ID
		tx.Subject(g.UID)
	}
	leadsAnywhere, err := groups.LeadsActive(tx.Context(), tx, tx.Actor.Person.ID)
	if err != nil {
		return err
	}
	if !policy.CanInvite(actor, target, leadsTarget, leadsAnywhere) {
		return write.ErrNotAllowed
	}
	// Only a link that hasn't expired can be replaced.
	old, err := db.Column[int64](tx.Query(`SELECT id FROM invitations
		WHERE email = ? AND group_id IS ? AND state = 'open' AND expires_at > ?`, c.Email, groupID, tx.Now.Unix()))
	if err != nil {
		return err
	}
	for _, id := range old {
		if _, err := tx.Exec(`UPDATE invitations SET state = 'cancelled', decided_at = ? WHERE id = ?`, tx.Now.Unix(), id); err != nil {
			return err
		}
		if err := tx.CancelJobs(JobInvitationMail, id); err != nil {
			return err
		}
	}
	token := NewToken()
	id, err := tx.InsertID(`INSERT INTO invitations (uid, inviter_id, group_id, name, email, token_hash, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		people.NewUID(), tx.Actor.Person.ID, groupID, c.Name, c.Email, Hash(token), tx.Now.Unix(), tx.Now.Add(EmailInviteLife).Unix())
	if err != nil {
		return err
	}
	return tx.Enqueue(write.NewJob{Kind: JobInvitationMail, Ref: id, Secret: []byte(token)})
}

func groupFor(tx *write.Tx, uid string, actorID int64) (groups.Group, policy.Rel, error) {
	g, err := groups.ByUID(tx.Context(), tx, uid)
	if errors.Is(err, groups.ErrNotFound) {
		return groups.Group{}, policy.NoMembership, write.ErrNotAllowed
	}
	if err != nil {
		return groups.Group{}, policy.NoMembership, err
	}
	rel, err := groups.RelOf(tx.Context(), tx, g.ID, actorID)
	return g, rel, err
}

type invitation struct {
	ID, InviterID     int64
	GroupID, PersonID sql.NullInt64
	Name, Email       sql.NullString
	State, Agreement  string
	ExpiresAt         time.Time
}

func loadInvitation(ctx context.Context, q db.Querier, where string, arg any) (invitation, error) {
	var i invitation
	var expires int64
	err := q.QueryRowContext(ctx, `SELECT id, inviter_id, group_id, person_id, name, email, state, expires_at, coalesce(teen_agreement, '') FROM invitations WHERE `+where, arg).
		Scan(&i.ID, &i.InviterID, &i.GroupID, &i.PersonID, &i.Name, &i.Email, &i.State, &expires, &i.Agreement)
	if errors.Is(err, sql.ErrNoRows) {
		return invitation{}, write.ErrNotAllowed
	}
	i.ExpiresAt = time.Unix(expires, 0)
	return i, err
}

func (i invitation) open(now time.Time) bool { return i.State == "open" && now.Before(i.ExpiresAt) }

// inviterStillMay checks, when the invitation is used, that the inviter may
// still invite into its group: they are active and, for a group, it is active
// and they still lead it or are an admin.
func inviterStillMay(tx *write.Tx, i invitation) (*groups.Group, error) {
	may, err := inviterMay(tx.Context(), tx, i)
	if err != nil {
		return nil, err
	}
	if !may {
		return nil, write.ErrNotAllowed
	}
	if !i.GroupID.Valid {
		return nil, nil
	}
	g, err := groups.ByID(tx.Context(), tx, i.GroupID.Int64)
	return &g, err
}

func decide(tx *write.Tx, id int64, state string) error {
	_, err := tx.Exec(`UPDATE invitations SET state = ?, decided_at = ? WHERE id = ?`, state, tx.Now.Unix(), id)
	return err
}

// AnswerInvitation is the invited person joining, or saying no thanks, from
// an invitation by name.
type AnswerInvitation struct {
	UID    string
	Accept bool
	Group  string // set on success: the group's uid
}

func (c *AnswerInvitation) Action() string {
	if c.Accept {
		return "invitation.accept"
	}
	return "invitation.decline"
}

func (c *AnswerInvitation) Apply(tx *write.Tx) error {
	i, err := loadInvitation(tx.Context(), tx, `uid = ?`, c.UID)
	if err != nil {
		return err
	}
	me := tx.Actor.Person
	if !i.PersonID.Valid || i.PersonID.Int64 != me.ID || !i.open(tx.Now) {
		return write.ErrNotAllowed
	}
	if !c.Accept {
		return decide(tx, i.ID, "declined")
	}
	g, err := inviterStillMay(tx, i)
	if err != nil {
		return err
	}
	tx.Subject(g.UID)
	tx.Subject(me.UID)
	if me.Teen && i.Agreement != "admin" {
		if i.Agreement == "teen" {
			return write.ErrNotAllowed
		}
		if _, err := tx.Exec(`UPDATE invitations SET teen_agreement = 'teen' WHERE id = ?`, i.ID); err != nil {
			return err
		}
		return notices.ToAdmins(tx, notices.New{Kind: notices.GroupInvitationReview, SubjectID: me.ID, GroupID: g.ID})
	}
	if err := groups.AddMembership(tx, g.ID, me.ID); err != nil {
		return err
	}
	c.Group = g.UID
	return nil
}

// RedeemInvitation is the page behind an emailed invitation: the person
// says they are an adult and accepts. A new address becomes an account, a
// waiting request is approved, an existing account joins; in every case
// the person is signed in, since the link proves the inbox is theirs.
type RedeemInvitation struct {
	Token        string
	Name         string
	Adult        bool
	SessionToken string // set on success
	Group        string // the group's uid, if any
}

func (*RedeemInvitation) Action() string { return "invitation.redeem" }

func (c *RedeemInvitation) Apply(tx *write.Tx) error {
	if !ValidTokenShape(c.Token) {
		return write.ErrNotAllowed
	}
	i, err := loadInvitation(tx.Context(), tx, `token_hash = ?`, Hash(c.Token))
	if err != nil {
		return err
	}
	if !i.Email.Valid || !i.open(tx.Now) {
		return write.ErrNotAllowed
	}
	g, err := inviterStillMay(tx, i)
	if err != nil {
		return err
	}
	p, err := people.ByEmail(tx.Context(), tx, i.Email.String)
	if !c.Adult || (err == nil && p.Teen) {
		c.Adult = false
		// Email invitations admit adults only. A stored birth date takes precedence
		// over the form. An underage recipient can still request their own account.
		if _, err := tx.Exec(`DELETE FROM invitations WHERE id = ?`, i.ID); err != nil {
			return err
		}
		if err := tx.CancelJobs(JobInvitationMail, i.ID); err != nil {
			return err
		}
		tx.Detail("outcome", "under18")
		return nil
	}
	switch {
	case errors.Is(err, people.ErrNotFound):
		name := c.Name
		if name == "" {
			name = i.Name.String
		}
		uid := people.NewUID()
		id, err := tx.InsertID(`INSERT INTO people (uid, name, email, status, created_at, updated_at) VALUES (?, ?, ?, 'active', ?, ?)`,
			uid, name, i.Email.String, tx.Now.Unix(), tx.Now.Unix())
		if err != nil {
			return err
		}
		p = people.Person{ID: id, UID: uid, Status: people.StatusActive}
	case err != nil:
		return err
	case p.Status == people.StatusPending, p.Guest():
		// A leader's invitation needs no approval: a waiting request or a guest becomes
		// a member, a guest keeping their answers.
		if _, err := tx.Exec(`UPDATE people SET status = 'active', requested_at = NULL, updated_at = ?, version = version + 1 WHERE id = ?`, tx.Now.Unix(), p.ID); err != nil {
			return err
		}
	case p.Status != people.StatusActive:
		return write.ErrNotAllowed // turned off, or the first admin mid-setup
	}
	if g != nil {
		if err := groups.AddMembership(tx, g.ID, p.ID); err != nil {
			return err
		}
		c.Group = g.UID
		tx.Subject(g.UID)
	}
	tx.Subject(p.UID)
	if err := decide(tx, i.ID, "accepted"); err != nil {
		return err
	}
	c.SessionToken, err = startSession(tx, p.ID, nil)
	return err
}

type Invitation struct {
	UID, Inviter, GroupUID, GroupName, GroupAbout, Name, Church string
	Open                                                        bool
	ByEmail, Waiting                                            bool
}

// ByUID reads an invitation by name for its invited person; ok is false
// when it is not theirs.
func InvitationForPerson(ctx context.Context, q db.Querier, uid string, personID int64, now time.Time) (Invitation, bool, error) {
	i, err := loadInvitation(ctx, q, `uid = ?`, uid)
	if errors.Is(err, write.ErrNotAllowed) || (err == nil && (!i.PersonID.Valid || i.PersonID.Int64 != personID)) {
		return Invitation{}, false, nil
	}
	if err != nil {
		return Invitation{}, false, err
	}
	v, err := describe(ctx, q, i, now)
	v.UID, v.Waiting = uid, i.Agreement == "teen"
	return v, true, err
}

func InvitationForToken(ctx context.Context, q db.Querier, token string, now time.Time) (Invitation, bool, error) {
	if !ValidTokenShape(token) {
		return Invitation{}, false, nil
	}
	i, err := loadInvitation(ctx, q, `token_hash = ?`, Hash(token))
	if errors.Is(err, write.ErrNotAllowed) || (err == nil && !i.Email.Valid) {
		return Invitation{}, false, nil
	}
	if err != nil {
		return Invitation{}, false, err
	}
	v, err := describe(ctx, q, i, now)
	v.ByEmail, v.Name = true, i.Name.String
	return v, true, err
}

// describe reads what an invitation's page and email show. An invitation whose
// inviter may no longer invite into its group is closed, and shows nothing of
// the group: the same check as using it, read now.
func describe(ctx context.Context, q db.Querier, i invitation, now time.Time) (Invitation, error) {
	may, err := inviterMay(ctx, q, i)
	if err != nil {
		return Invitation{}, err
	}
	v := Invitation{Open: i.open(now) && may}
	if !v.Open {
		return v, nil
	}
	q.QueryRowContext(ctx, `SELECT name FROM people WHERE id = ?`, i.InviterID).Scan(&v.Inviter)
	if i.GroupID.Valid {
		g, err := groups.ByID(ctx, q, i.GroupID.Int64)
		if err != nil {
			return v, err
		}
		v.GroupUID, v.GroupName, v.GroupAbout = g.UID, g.Name, g.About
	}
	return v, nil
}

// inviterMay reports whether the inviter may still invite into the
// invitation's group: they are active, and the group is active and they
// lead it or are an admin; with no group, they may invite at all.
func inviterMay(ctx context.Context, q db.Querier, i invitation) (bool, error) {
	inviter, err := people.ByID(ctx, q, i.InviterID)
	if errors.Is(err, people.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	p := inviter.Policy()
	if !i.GroupID.Valid {
		leads, err := groups.LeadsActive(ctx, q, p.ID)
		return err == nil && policy.CanInvite(p, nil, false, leads), err
	}
	g, err := groups.ByID(ctx, q, i.GroupID.Int64)
	if errors.Is(err, groups.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	rel, err := groups.RelOf(ctx, q, g.ID, p.ID)
	if err != nil {
		return false, err
	}
	return g.Status == policy.GroupActive && policy.CanAddToGroup(p, g.Policy(), rel), nil
}

// OpenInvitationFor is the uid of the person's open invitation to a group,
// if it is still good (for their notice).
func OpenInvitationFor(ctx context.Context, q db.Querier, groupID, personID int64, now time.Time) (string, bool, error) {
	var uid string
	err := q.QueryRowContext(ctx, `SELECT uid FROM live_group_invitations WHERE group_id = ? AND person_id = ? AND expires_at > ?
		ORDER BY id DESC LIMIT 1`, groupID, personID, now.Unix()).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return uid, err == nil, err
}

// JobInvitationCleanup deletes finished invitations daily, with the names
// and addresses typed into them: emailed ones a week after they ended,
// ones by name 90 days after.
const JobInvitationCleanup = "invitations.cleanup"

type cleanupInvitations struct{}

func (cleanupInvitations) Action() string { return "invitation.cleanup" }
func (cleanupInvitations) Upkeep()        {}

func (cleanupInvitations) Apply(tx *write.Tx) error {
	week, quarter := tx.Now.Add(-7*24*time.Hour).Unix(), tx.Now.Add(-90*24*time.Hour).Unix()
	n, err := tx.ExecCount(`DELETE FROM invitations WHERE
		(email IS NOT NULL AND ((state <> 'open' AND decided_at < ?1) OR expires_at < ?1))
		OR (person_id IS NOT NULL AND ((state <> 'open' AND decided_at < ?2) OR expires_at < ?2))`, week, quarter)
	if err != nil {
		return err
	}
	if n == 0 {
		return write.ErrNothing
	}
	return nil
}

func CleanupInvitations(e *write.Executor) write.Handler {
	return func(ctx context.Context, _ write.Job) error { return e.Run(ctx, write.System(), cleanupInvitations{}) }
}

type SentInvitation struct {
	Name, State   string
	Sent, Expires time.Time
}

// SentInvitations lists the viewer's own email invitations in the group they
// can invite to, or their account invitations for groupID zero. Only use the
// name they typed. Looking up the recipient could reveal an existing account.
func SentInvitations(ctx context.Context, q db.Querier, viewerID, groupID int64, now time.Time) ([]SentInvitation, error) {
	// Older versions also cancelled expired links when sending a new invitation.
	rows, err := q.QueryContext(ctx, `SELECT name, created_at, expires_at,
		CASE WHEN state = 'open' AND expires_at <= ? THEN 'expired'
		     WHEN state = 'cancelled' AND decided_at >= expires_at THEN 'expired'
		     ELSE state END AS outcome
		FROM invitations WHERE inviter_id = ? AND group_id IS nullif(?, 0) AND email IS NOT NULL
		ORDER BY (outcome = 'open') DESC, created_at DESC, id DESC`, now.Unix(), viewerID, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []SentInvitation
	for rows.Next() {
		var i SentInvitation
		var sent, expires int64
		if err := rows.Scan(&i.Name, &sent, &expires, &i.State); err != nil {
			return nil, err
		}
		i.Sent, i.Expires = time.Unix(sent, 0), time.Unix(expires, 0)
		list = append(list, i)
	}
	return list, rows.Err()
}

// OpenByName lists the names of people with an open invitation by name to
// a group, for its roster.
func OpenByName(ctx context.Context, q db.Querier, groupID int64, now time.Time) ([]string, error) {
	return db.Column[string](q.QueryContext(ctx, `SELECT invitee_name FROM live_group_invitations
		WHERE group_id = ? AND expires_at > ? ORDER BY invitee_name COLLATE NOCASE`, groupID, now.Unix()))
}

func byUID(tx *write.Tx, uid string) (people.Person, error) {
	p, err := people.ByUID(tx.Context(), tx, uid)
	if errors.Is(err, people.ErrNotFound) {
		return people.Person{}, write.ErrNotAllowed
	}
	return p, err
}

// TeenInvitation is a group invitation the teen accepted and an admin still needs to review.
type TeenInvitation struct{ UID, Name, Group string }

func TeenInvitations(ctx context.Context, q db.Querier, now time.Time) ([]TeenInvitation, error) {
	rows, err := q.QueryContext(ctx, `SELECT uid, invitee_name, group_name FROM live_group_invitations
		WHERE teen_agreement = 'teen' AND expires_at > ? ORDER BY id LIMIT 100`, now.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []TeenInvitation
	for rows.Next() {
		var i TeenInvitation
		if err := rows.Scan(&i.UID, &i.Name, &i.Group); err != nil {
			return nil, err
		}
		list = append(list, i)
	}
	return list, rows.Err()
}

type DecideTeenInvitation struct {
	UID     string
	Approve bool
}

func (c DecideTeenInvitation) Action() string {
	if c.Approve {
		return "invitation.approve"
	}
	return "invitation.reject"
}

func (c DecideTeenInvitation) Apply(tx *write.Tx) error {
	if !policy.IsAdmin(tx.Actor.Person.Policy()) {
		return write.ErrNotAllowed
	}
	var id, groupID, personID int64
	var groupUID, personUID string
	err := tx.QueryRow(`SELECT i.id, i.group_id, g.uid, i.person_id, p.uid FROM live_group_invitations i
		JOIN people p ON p.id = i.person_id JOIN groups g ON g.id = i.group_id
		WHERE i.uid = ? AND i.teen_agreement = 'teen' AND i.expires_at > ?`, c.UID, tx.Now.Unix()).Scan(&id, &groupID, &groupUID, &personID, &personUID)
	if errors.Is(err, sql.ErrNoRows) {
		return write.ErrNotAllowed
	}
	if err != nil {
		return err
	}
	tx.Subject(groupUID)
	tx.Subject(personUID)
	if !c.Approve {
		return decide(tx, id, "declined")
	}
	return groups.AddAndNotify(tx, tx.Actor.Person.ID, groupID, personID, false)
}
