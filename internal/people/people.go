// Package people reads the people table, where every name and email lives
// (AGENTS.md, structural choice 3).
package people

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"errors"
	"strings"
	"time"

	"fold/internal/db"
	"fold/internal/policy"
)

type Status string

const (
	// StatusSetup is the first admin while setup waits for the test email.
	// They cannot sign in.
	StatusSetup Status = "setup"
	// StatusPending is an account request waiting for an admin. It cannot
	// sign in.
	StatusPending  Status = "pending"
	StatusActive   Status = "active"
	StatusDisabled Status = "disabled"
	// StatusGuest answered a public date by emailed link and is not a
	// member (R15, R35). A guest signs in by link and may only see and
	// manage their own answers.
	StatusGuest Status = "guest"
)

// SignsIn: an active account or a guest may sign in by link (R15).
func (p Person) SignsIn() bool { return p.Status == StatusActive || p.Status == StatusGuest }

// Guest reports whether the person is a guest.
func (p Person) Guest() bool { return p.Status == StatusGuest }

type Person struct {
	ID            int64
	UID           string
	Name          string
	Email         string
	Status        Status
	IsAdmin       bool // the role; through a session, only once its code is given there (BySession)
	Zone          string
	ContactHidden bool // P5: leaders of their groups do not see the address
	Version       int64
	FeedPrint     string // its calendar feed's fingerprint (accounts.FeedPrint), "" for none; the link itself is never loaded
}

// Policy is the person in policy's terms. A guest is a signed-out visitor
// to every rule: what a guest may do besides has its own rules, asked with
// the guest's id (R15).
func (p Person) Policy() *policy.Person {
	if p.Guest() {
		return nil
	}
	return &policy.Person{ID: p.ID, Admin: p.IsAdmin, Inactive: p.Status != StatusActive}
}

const columns = `p.id, p.uid, p.name, p.email, p.status, p.is_admin, p.zone, p.contact_hidden, p.version, coalesce(lower(substr(hex(p.feed_hash), 1, 8)), '')`

func scan(row interface{ Scan(...any) error }) (Person, error) {
	var p Person
	err := row.Scan(&p.ID, &p.UID, &p.Name, &p.Email, &p.Status, &p.IsAdmin, &p.Zone, &p.ContactHidden, &p.Version, &p.FeedPrint)
	return p, err
}

// ErrNotFound is a person who does not exist or may not be loaded.
var ErrNotFound = errors.New("people: not found")

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// Session is a signed-in visit: the person and the session row. Its
// person is an admin (IsAdmin) only once the second factor's code is given
// in this session, or in the remembered browser that signed it in
// (policy.AdminPowers); Admin is the role itself, for sending an admin to
// give it.
type Session struct {
	ID         int64
	Person     Person
	Admin      bool
	Live       bool      // the person has a second factor set up
	CodeAt     time.Time // when its code was last given here; zero if not since it was set up
	Remembered bool      // signed in by a browser where the code was given within 30 days (R89)
	RenewedAt  time.Time
	ExpiresAt  time.Time
}

// SecondFactor is the session in policy's terms.
func (s Session) SecondFactor() policy.SecondFactor {
	return policy.SecondFactor{Admin: s.Admin, Live: s.Live, Given: !s.CodeAt.IsZero() || s.Remembered}
}

// BySession loads the person behind a live session. An ended or expired
// session, or a person who is neither active nor a guest, is ErrNotFound.
// A code given, or a browser remembered, before the second factor went
// live counts for nothing, so one set up again needs its code everywhere.
func BySession(ctx context.Context, q db.Querier, tokenHash []byte, now time.Time) (Session, error) {
	row := q.QueryRowContext(ctx, `SELECT s.id, s.renewed_at, s.expires_at, f.live_at IS NOT NULL,
		CASE WHEN s.code_at >= f.live_at THEN s.code_at END, rb.id IS NOT NULL, `+columns+`
		FROM sessions s JOIN people p ON p.id = s.person_id
		LEFT JOIN second_factors f ON f.person_id = p.id AND f.live_at IS NOT NULL
		LEFT JOIN remembered_browsers rb ON rb.id = s.remembered_id AND rb.person_id = p.id AND rb.expires_at > ?2 AND rb.created_at >= f.live_at
		WHERE s.token_hash = ?1 AND s.ended_at IS NULL AND s.expires_at > ?2 AND p.status IN ('active', 'guest')`,
		tokenHash, now.Unix())
	var s Session
	var renewed, expires int64
	var codeAt sql.NullInt64
	err := row.Scan(&s.ID, &renewed, &expires, &s.Live, &codeAt, &s.Remembered, &s.Person.ID, &s.Person.UID, &s.Person.Name, &s.Person.Email,
		&s.Person.Status, &s.Person.IsAdmin, &s.Person.Zone, &s.Person.ContactHidden, &s.Person.Version, &s.Person.FeedPrint)
	if err != nil {
		return Session{}, notFound(err)
	}
	s.RenewedAt, s.ExpiresAt = time.Unix(renewed, 0), time.Unix(expires, 0)
	if codeAt.Valid {
		s.CodeAt = time.Unix(codeAt.Int64, 0)
	}
	s.Admin = s.Person.IsAdmin
	s.Person.IsAdmin = policy.AdminPowers(s.SecondFactor())
	return s, nil
}

func ByID(ctx context.Context, q db.Querier, id int64) (Person, error) {
	p, err := scan(q.QueryRowContext(ctx, `SELECT `+columns+` FROM people p WHERE p.id = ?`, id))
	return p, notFound(err)
}

// ByEmail looks up an address after NormalizeEmail.
func ByEmail(ctx context.Context, q db.Querier, email string) (Person, error) {
	p, err := scan(q.QueryRowContext(ctx, `SELECT `+columns+` FROM people p WHERE p.email = ?`, email))
	return p, notFound(err)
}

// NormalizeEmail lower-cases and trims an address. SQLite's NOCASE covers
// ASCII only, so every address is stored and compared in this form.
func NormalizeEmail(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// NewUID is a person's random identifier: 128 bits, so it is never reused.
func NewUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b[:]))
}
