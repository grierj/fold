// Package accounts holds the commands and reads for setup, sign-in and
// sessions.
package accounts

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"fold/internal/db"
	"fold/internal/keys"
	"fold/internal/policy"
	"fold/internal/write"
)

const (
	// LinkLife is how long an emailed link works (R8).
	LinkLife = 24 * time.Hour
	// SignInCodeLife is how long a 6-digit email sign-in code works (R111).
	SignInCodeLife = 15 * time.Minute
	// MaxSignInCodeTries caps guesses against a single 6-digit code in the database.
	MaxSignInCodeTries = 5
	// SessionLife is how long a session lasts without a visit (R8).
	SessionLife = 7 * 24 * time.Hour
	// RenewEvery is how often a visit renews a session. Renewing writes a row
	// and an audit row, so it happens at most hourly; a session therefore
	// lasts a week from the last visit, give or take an hour.
	RenewEvery = time.Hour

	// JobLinkMail emails a link. Its ref is the link id and its secret the
	// token, erased when the job ends.
	JobLinkMail = "mail.link"
	// JobApprovedMail emails a sign-in link saying the account was approved.
	JobApprovedMail = "mail.approved"

	// JobAccountExists tells an address that already has an account that
	// someone asked for one; its ref is the person. JobRequestReceived tells
	// a new requester their request is waiting.
	JobAccountExists   = "mail.account_exists"
	JobRequestReceived = "mail.request_received"
)

// linkJobs are the job kinds that carry a link's token.
var linkJobs = []string{JobLinkMail, JobApprovedMail, JobWelcomeMail}

// NewToken is a new link or session token.
func NewToken() string { return keys.Token() }

// Hash is what the database stores for a token: links and sessions are
// stored hashed, so a copy of the database signs nobody in.
func Hash(token string) []byte { return keys.TokenHash(token) }

// ValidTokenShape refuses anything that cannot be a token before any lookup.
func ValidTokenShape(s string) bool { return keys.TokenShape(s) }

type linkRow struct {
	ID       int64
	PersonID int64  // 0 for an email address still to be verified
	Email    string // "" if the person row is gone
	sealed   []byte // personal data this link keeps until its owner acts
	facts    policy.Link
}

func loadLink(ctx context.Context, q db.Querier, token string) (linkRow, error) {
	var l linkRow
	var expires int64
	var used, cancelled sql.NullInt64
	var email sql.NullString
	err := q.QueryRowContext(ctx, `SELECT l.id, coalesce(l.person_id, 0), l.purpose, l.expires_at, l.used_at, l.cancelled_at, p.email, l.sealed
		FROM links l LEFT JOIN people p ON p.id = l.person_id WHERE l.token_hash = ?`,
		Hash(token)).Scan(&l.ID, &l.PersonID, &l.facts.Purpose, &expires, &used, &cancelled, &email, &l.sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return linkRow{}, nil
	}
	if err != nil {
		return linkRow{}, err
	}
	l.facts.Found = true
	l.Email = email.String
	l.facts.Used, l.facts.Cancelled = used.Valid, cancelled.Valid
	l.facts.ExpiresAt = time.Unix(expires, 0)
	return l, nil
}

// LinkInfo is what the page behind an emailed link needs before acting: the
// purpose, whether the link can still be used, and the address it was sent
// to, which the same-device check compares (R26).
type LinkInfo struct {
	Purpose string
	Usable  bool
	Email   string
}

// LookUpLink reads a link without using it. A manage link is not opened
// here (it has its own page), so it reads as unknown; a guest's confirm
// link gives the address sealed in it, for the same-device check.
func LookUpLink(ctx context.Context, q db.Querier, k *keys.Keys, token string, now time.Time) (LinkInfo, error) {
	if !ValidTokenShape(token) {
		return LinkInfo{}, nil
	}
	l, err := loadLink(ctx, q, token)
	if err != nil || !l.facts.Found || l.facts.Purpose == "manage" {
		return LinkInfo{}, err
	}
	if l.facts.Purpose == "guest" {
		// One that no longer opens has no address to match a browser to; its
		// button deletes it (UseGuestLink).
		if g, err := openGuest(k, l.sealed); err == nil {
			l.Email = g.Email
		}
	}
	if l.facts.Purpose == policy.LinkTeenRequest {
		if _, ok := openTeenRequest(k, l.sealed); !ok {
			return LinkInfo{Purpose: l.facts.Purpose}, nil
		}
	}
	return LinkInfo{Purpose: l.facts.Purpose, Usable: policy.LinkUsable(l.facts, l.facts.Purpose, now), Email: l.Email}, nil
}

// issueLink cancels the person's earlier links of the same purpose (asking for
// a new one cancels the old, R8), creates a new one and queues its email.
func issueLink(tx *write.Tx, personID int64, purpose string) (int64, error) {
	return issueLinkAs(tx, personID, purpose, JobLinkMail)
}

// issueLinkAs is issueLink with the email that carries the link: the plain
// sign-in email, or one saying why (an approval, an invitation).
func issueLinkAs(tx *write.Tx, personID int64, purpose, jobKind string) (int64, error) {
	return issueLinkWith(tx, personID, purpose, jobKind, func(token string) []byte { return []byte(token) })
}

// issueLinkWith is issueLinkAs with what the email's job carries, made from
// the token: a welcome's carries the groups it names too (R92). For every
// sign-in link (purpose "signin", whether requested or sent on account
// approval), a 6-digit one-time code is also generated and stored hashed on
// the same link row (R111).
func issueLinkWith(tx *write.Tx, personID int64, purpose, jobKind string, secret func(token string) []byte) (int64, error) {
	rows, err := tx.Query(`SELECT id FROM links WHERE person_id = ? AND purpose = ? AND used_at IS NULL AND cancelled_at IS NULL`, personID, purpose)
	if err != nil {
		return 0, err
	}
	var old []int64
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		old = append(old, id)
	}
	rows.Close()
	for _, id := range old {
		if _, err := tx.Exec(`UPDATE links SET cancelled_at = ? WHERE id = ?`, tx.Now.Unix(), id); err != nil {
			return 0, err
		}
		for _, kind := range linkJobs {
			if err := tx.CancelJobs(kind, id); err != nil {
				return 0, err
			}
		}
	}
	token := NewToken()
	var codeHash any
	var codeExpires any
	jobSecret := secret(token)
	if purpose == "signin" {
		code := newSixDigitCode()
		codeHash = tx.MAC(keys.SignInCode, signInCodeMsg(personID, code))
		codeExpires = tx.Now.Add(SignInCodeLife).Unix()
		jobSecret = []byte(token + "\n" + code)
	}
	res, err := tx.Exec(`INSERT INTO links (purpose, person_id, token_hash, code_hash, code_expires_at, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		purpose, personID, Hash(token), codeHash, codeExpires, tx.Now.Unix(), tx.Now.Add(LinkLife).Unix())
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	if err := tx.Enqueue(write.NewJob{Kind: jobKind, Ref: id, Secret: jobSecret}); err != nil {
		return 0, err
	}
	tx.Detail("purpose", purpose)
	if len(old) > 0 {
		tx.Detail("replaced", "1")
	}
	return id, nil
}

func newSixDigitCode() string {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%06d", n.Int64())
}

func signInCodeMsg(personID int64, code string) []byte {
	return []byte(fmt.Sprintf("%d:%s", personID, code))
}

// NormalizeSignInCode strips spaces and dashes and reports whether s is a
// 6-digit numeric sign-in code.
func NormalizeSignInCode(s string) (string, bool) {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '\t' || r == '\r' || r == '\n':
		default:
			return "", false
		}
	}
	out := b.String()
	return out, len(out) == 6
}

// useLink marks a link used, inside the write that acts on it.
func useLink(tx *write.Tx, id int64) error {
	_, err := tx.Exec(`UPDATE links SET used_at = ? WHERE id = ? AND used_at IS NULL`, tx.Now.Unix(), id)
	return err
}

// startSession creates a session and returns its token, for the cookie.
// remember is the hash of the browser's remembered-browser cookie, if any:
// one of this person's still in date marks the session as signed in by a
// browser where the code was given (R89).
func startSession(tx *write.Tx, personID int64, remember []byte) (string, error) {
	var rid sql.NullInt64
	if remember != nil {
		err := tx.QueryRow(`SELECT id FROM remembered_browsers WHERE token_hash = ? AND person_id = ? AND expires_at > ?`,
			remember, personID, tx.Now.Unix()).Scan(&rid)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
	}
	token := NewToken()
	_, err := tx.Exec(`INSERT INTO sessions (token_hash, person_id, created_at, renewed_at, expires_at, remembered_id) VALUES (?, ?, ?, ?, ?, ?)`,
		Hash(token), personID, tx.Now.Unix(), tx.Now.Unix(), tx.Now.Add(SessionLife).Unix(), rid)
	return token, err
}
