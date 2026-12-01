package accounts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"fold/internal/db"
	"fold/internal/keys"
	"fold/internal/mail"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/settings"
	"fold/internal/write"
)

// JobTeenRequest emails the link to an inbox that has yet to be verified.
const JobTeenRequest = "mail.teen_request"

// RequestTeenAccount waits for the requester to prove their email. Until
// then nothing goes to a guardian or admin and no account is created or changed.
type RequestTeenAccount struct {
	Name  string `json:"n"`
	Email string `json:"e"`
}

func (RequestTeenAccount) Action() string { return "account.teen_request" }

func (c RequestTeenAccount) Apply(tx *write.Tx) error {
	facts, err := setupFacts(tx)
	if err != nil {
		return err
	}
	if !facts.Done {
		return write.ErrNothing
	}
	mac := tx.MAC(keys.GuestAddress, []byte(c.Email))
	var old int64
	err = tx.QueryRow(`SELECT id FROM links WHERE purpose = ? AND address_mac = ?`, policy.LinkTeenRequest, mac).Scan(&old)
	switch {
	case err == nil:
		if err := forgetTeenRequest(tx, old); err != nil {
			return err
		}
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	plain, err := json.Marshal(c)
	if err != nil {
		return err
	}
	token, expires := NewToken(), tx.Now.Add(LinkLife)
	res, err := tx.Exec(`INSERT INTO links (purpose, sealed, address_mac, token_hash, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?)`,
		policy.LinkTeenRequest, tx.Seal(keys.TeenRequest, plain), mac, Hash(token), tx.Now.Unix(), expires.Unix())
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	if err := tx.Enqueue(write.NewJob{Kind: JobTeenRequest, Ref: id, Secret: []byte(token)}); err != nil {
		return err
	}
	return tx.Enqueue(write.NewJob{Kind: JobLinkCleanup, RunAt: expires})
}

func forgetTeenRequest(tx *write.Tx, id int64) error {
	if err := tx.CancelJobs(JobTeenRequest, id); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM links WHERE id = ?`, id)
	return err
}

func openTeenRequest(o interface {
	Open(keys.Purpose, []byte) ([]byte, bool, error)
}, sealed []byte) (RequestTeenAccount, bool) {
	var r RequestTeenAccount
	plain, prev, err := o.Open(keys.TeenRequest, sealed)
	if err != nil || prev || json.Unmarshal(plain, &r) != nil {
		return r, false
	}
	return r, true
}

func liveTeenRequest(ctx context.Context, q db.Querier, token string, now time.Time) (linkRow, error) {
	if !ValidTokenShape(token) {
		return linkRow{}, nil
	}
	l, err := loadLink(ctx, q, token)
	if err != nil || !policy.LinkUsable(l.facts, policy.LinkTeenRequest, now) {
		return linkRow{}, err
	}
	return l, nil
}

var (
	ErrTeenBirthDate     = errors.New("enter a birth date for someone aged 13 to 17")
	ErrTeenGuardianEmail = errors.New("enter an email address for your parent or guardian")
	ErrTeenSameInbox     = errors.New("use a different email address from your own")
)

// FinishTeenRequest finishes the inbox proof and consumes the link in the
// same transaction as the request. A corrected field can be submitted with
// the same link. A valid birth date under 13 ends the request immediately.
type FinishTeenRequest struct {
	Token, BirthDate, GuardianEmail string
	Under13                         bool
}

func (*FinishTeenRequest) Action() string { return "account.teen_confirm" }

func (c *FinishTeenRequest) Apply(tx *write.Tx) error {
	l, err := liveTeenRequest(tx.Context(), tx, c.Token, tx.Now)
	if err != nil {
		return err
	}
	if !l.facts.Found {
		return write.ErrNotAllowed
	}
	who, ok := openTeenRequest(tx, l.sealed)
	if !ok {
		return write.ErrNotAllowed
	}
	today, err := churchToday(tx)
	if err != nil {
		return err
	}
	age, valid := ageAt(c.BirthDate, today)
	if !valid || age >= 18 {
		return ErrTeenBirthDate
	}
	if age < 13 {
		c.Under13 = true
		return forgetTeenRequest(tx, l.ID)
	}
	if !mail.ValidAddress(c.GuardianEmail) {
		return ErrTeenGuardianEmail
	}
	if people.InboxAddress(c.GuardianEmail) == people.InboxAddress(who.Email) {
		return ErrTeenSameInbox
	}
	if err := registerTeen(tx, who.Name, who.Email, c.BirthDate, c.GuardianEmail); err != nil {
		return err
	}
	return forgetTeenRequest(tx, l.ID)
}

func (m *Mailer) sendTeenRequest(ctx context.Context, j write.Job) error {
	token := string(j.Secret)
	if !ValidTokenShape(token) {
		return write.Permanent(errors.New("the link's token is gone"))
	}
	var to string
	var s settings.Settings
	err := m.Reader.Read(ctx, func(q *sql.Tx) error {
		l, err := liveTeenRequest(ctx, q, token, m.Clock.Now())
		if err != nil || !l.facts.Found || l.ID != j.Ref {
			return err
		}
		who, ok := openTeenRequest(m.Keys, l.sealed)
		if !ok {
			return nil
		}
		to = who.Email
		s, err = settings.Load(ctx, q)
		return err
	})
	if err != nil || to == "" {
		return err
	}
	church := s[settings.ChurchName]
	return m.sendRequired(ctx, s, to, mail.Email{Church: church, Subject: "Continue your account request at " + church, Footer: footer(church),
		Before: []string{"Someone asked for a teen account using this email address. If that was you, use this link to finish your request.",
			"You'll need your birth date and your parent or guardian's email address. Your parent or guardian and an administrator will need to approve your request."},
		Button: &mail.Button{Label: "Continue my request", URL: m.SiteURL + "/l/" + token},
		After:  []string{"The link works once, within 24 hours. If you didn't ask, you can ignore this message."}})
}
