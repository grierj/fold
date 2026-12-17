package announce

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"fold/internal/db"
	"fold/internal/groups"
	"fold/internal/notices"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/write"
)

const JobMember = "mail.member"

var ErrUnavailable = errors.New("member message cannot be delivered")

// MemberMessage is never a group announcement. Only the mail job and the
// sealed audit record keep the words.
type MemberMessage struct {
	GroupID                  int64
	PersonUID, Subject, Body string
}

type MemberMail struct {
	Subject, Body        string
	Token, GuardianToken string
}

func (MemberMessage) Action() string { return "message.send" }

func (c MemberMessage) Apply(tx *write.Tx) error {
	p := tx.Actor.Person
	if p == nil || !ValidText(c.Subject, c.Body) {
		return write.ErrNotAllowed
	}
	ctx := tx.Context()
	g, err := groups.ByID(ctx, tx, c.GroupID)
	if errors.Is(err, groups.ErrNotFound) {
		return write.ErrNotAllowed
	}
	if err != nil {
		return err
	}
	to, err := memberTarget(ctx, tx, *p, g, c.PersonUID)
	if err != nil {
		return err
	}
	n, err := SentToday(ctx, tx, p.ID, Audience{Kind: policy.AudienceGroup, GroupID: g.ID}, true, tx.Now)
	if err != nil {
		return err
	}
	if !policy.WithinAnnounceLimit(p.Policy(), n) {
		return ErrLimit
	}
	if err := memberMailOn(ctx, tx, to); err != nil {
		return err
	}

	id, err := tx.InsertID(`INSERT INTO member_messages (author_id,group_id,person_id,guardian_id,created_at) VALUES (?,?,?,?,?)`, p.ID, g.ID, to.ID, nullID(to.GuardianID), tx.Now.Unix())
	if err != nil {
		return err
	}
	tx.Subject(g.UID)
	tx.Subject(to.UID)
	tx.Text(auditText(c.Subject, c.Body))
	m := MemberMail{Subject: c.Subject, Body: c.Body}
	if m.Token, err = notices.UnsubscribeLink(tx, to.ID, policy.LeaderMessages); err != nil {
		return err
	}
	if to.GuardianID != 0 {
		guardian, err := people.ByID(ctx, tx, to.GuardianID)
		if err != nil {
			return err
		}
		tx.Subject(guardian.UID)
		tx.Detail("guardian", guardian.UID)
		if m.GuardianToken, err = notices.UnsubscribeLink(tx, to.GuardianID, policy.LeaderMessages); err != nil {
			return err
		}
	}
	secret, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return tx.Enqueue(write.NewJob{Kind: JobMember, Ref: id, Secret: secret})
}

func memberTarget(ctx context.Context, q db.Querier, author people.Person, g groups.Group, uid string) (groups.RosterRow, error) {
	rel, err := groups.RelOf(ctx, q, g.ID, author.ID)
	if err != nil {
		return groups.RosterRow{}, err
	}
	return groups.MessageRecipient(ctx, q, author.Policy(), g, rel, uid)
}

func memberMailOn(ctx context.Context, q db.Querier, to groups.RosterRow) error {
	for _, id := range []int64{to.ID, to.GuardianID} {
		if id == 0 {
			continue
		}
		m, err := notices.MaileeOf(ctx, q, id)
		if err != nil {
			return err
		}
		if !policy.MailOn(policy.LeaderMessages, policy.Broadcast, m) {
			return ErrUnavailable
		}
	}
	return nil
}

type Delivery struct {
	Author, Group, Member, Address string
	Guardian, Teen                 bool
}

// NextMemberCopy rechecks both people and the original guardian link before
// each delivery. No guardian change can redirect a pending message.
func NextMemberCopy(ctx context.Context, q db.Querier, id int64) (Delivery, error) {
	var d Delivery
	var group, author, guardian int64
	var uid string
	var copied bool
	err := q.QueryRowContext(ctx, `SELECT m.group_id,m.author_id,p.uid,coalesce(m.guardian_id,0),m.guardian_sent
		FROM member_messages m JOIN people p ON p.id=m.person_id WHERE m.id=?`, id).Scan(&group, &author, &uid, &guardian, &copied)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrUnavailable
	}
	if err != nil {
		return d, err
	}
	d.Guardian = guardian != 0 && !copied
	g, err := groups.ByID(ctx, q, group)
	if err != nil {
		return d, err
	}
	p, err := people.ByID(ctx, q, author)
	if err != nil {
		return d, err
	}
	to, err := memberTarget(ctx, q, p, g, uid)
	if errors.Is(err, write.ErrNotAllowed) {
		return d, ErrUnavailable
	}
	if err != nil {
		return d, err
	}
	if to.GuardianID != guardian {
		return d, ErrUnavailable
	}
	if err := memberMailOn(ctx, q, to); err != nil {
		return d, err
	}
	d.Author, d.Group, d.Member, d.Teen = p.Name, g.Name, to.Name, to.Teen
	recipient := to.ID
	if d.Guardian {
		recipient = guardian
	}
	err = q.QueryRowContext(ctx, `SELECT email FROM people WHERE id=?`, recipient).Scan(&d.Address)
	return d, err
}

// GuardianCopied lets a retry after a failed teen send skip the copy that
// the mail provider already accepted.
type GuardianCopied struct{ ID int64 }

func (GuardianCopied) Action() string { return "message.guardian_copied" }
func (GuardianCopied) Upkeep()        {}
func (c GuardianCopied) Apply(tx *write.Tx) error {
	if !tx.Actor.IsSystem() {
		return write.ErrNotAllowed
	}
	_, err := tx.Exec(`UPDATE member_messages SET guardian_sent=1 WHERE id=? AND guardian_id IS NOT NULL`, c.ID)
	return err
}
