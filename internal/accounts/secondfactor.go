package accounts

import (
	"context"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"errors"
	"strings"
	"time"

	"fold/internal/db"
	"fold/internal/keys"
	"fold/internal/notices"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/totp"
	"fold/internal/write"
)

// The admins' second factor (R73, R84, docs/HAZARDS.md section 9): a code
// from an authenticator app, set up from a QR code, with ten one-time
// recovery codes. A session acts as an admin only once its code is given
// there (people.BySession). Code entry's attempt limit is the caller's, in
// memory (app), spent before these commands compare.

const (
	// RememberFor is how long a browser where the code was given counts as
	// having given it, for every session it signs in (R89).
	RememberFor = 30 * 24 * time.Hour
	// RecoveryCount is how many recovery codes an admin has at a time.
	RecoveryCount = 10
	recoveryChars = 10 // 50 bits each
	recoverySize  = sha256.Size
)

var (
	// ErrWrongCode is a code that is not the app's for now, one already
	// used, or a recovery code that is not one of theirs still unused.
	ErrWrongCode = errors.New("accounts: that code does not work")
	// ErrNothingToReset is a reset of an admin with no authenticator app
	// set up. Nothing is changed.
	ErrNothingToReset = errors.New("accounts: no authenticator app to reset")
)

// factor is a person's second_factors row, its secret opened.
type factor struct {
	found, live bool
	secret      []byte
	session     int64 // the session that started it
	lastStep    int64
	recovery    []byte
}

func loadFactor(ctx context.Context, q db.Querier, k opener, personID int64) (factor, error) {
	var f factor
	var sealed []byte
	var live sql.NullInt64
	err := q.QueryRowContext(ctx, `SELECT sealed, session_id, live_at, last_step, recovery FROM second_factors WHERE person_id = ?`, personID).
		Scan(&sealed, &f.session, &live, &f.lastStep, &f.recovery)
	if errors.Is(err, sql.ErrNoRows) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	f.found, f.live = true, live.Valid
	f.secret, _, err = k.Open(keys.SecondFactor, sealed)
	return f, err
}

// actorFactor is the acting person's second factor, and the facts policy
// asks about it, read inside the write: the role from people, since the
// session's person is no admin until the code is given.
func actorFactor(tx *write.Tx) (policy.SecondFactor, factor, error) {
	p := tx.Actor.Person
	if p == nil {
		return policy.SecondFactorNotAdmin, factor{}, write.ErrNotAllowed
	}
	var admin bool
	if err := tx.QueryRow(`SELECT is_admin FROM people WHERE id = ?`, p.ID).Scan(&admin); err != nil {
		return policy.SecondFactorNotAdmin, factor{}, err
	}
	f, err := loadFactor(tx.Context(), tx, tx, p.ID)
	return policy.SecondFactorFor(admin, f.live, !tx.Actor.CodeAt.IsZero()), f, err
}

// codeGiven marks the session as having given the code now, and remembers
// the browser for RememberFor (R89): a new remembered-browser token, whose
// hash replaces the one the browser held (replaces), and the person's out
// of date ones. It returns the token, for the cookie.
func codeGiven(tx *write.Tx, replaces []byte) (string, error) {
	p, now := tx.Actor.Person.ID, tx.Now.Unix()
	if _, err := tx.Exec(`UPDATE sessions SET code_at = ? WHERE id = ?`, now, tx.Actor.SessionID); err != nil {
		return "", err
	}
	if _, err := tx.Exec(`DELETE FROM remembered_browsers WHERE person_id = ? AND (expires_at <= ? OR token_hash = ?)`, p, now, replaces); err != nil {
		return "", err
	}
	token := NewToken()
	_, err := tx.Exec(`INSERT INTO remembered_browsers (person_id, token_hash, created_at, expires_at) VALUES (?, ?, ?, ?)`,
		p, Hash(token), now, tx.Now.Add(RememberFor).Unix())
	return token, err
}

// forgetBrowsers forgets every browser remembered for a person's code.
func forgetBrowsers(tx *write.Tx, personID int64) error {
	_, err := tx.Exec(`DELETE FROM remembered_browsers WHERE person_id = ?`, personID)
	return err
}

// recoveryHash is a recovery code's keyed hash. The key comes from the
// person's own sealed secret: a copy of the database alone cannot test
// guesses at 50 bits, and a rotation of the server's key, which reseals the
// secret, leaves the codes working.
func recoveryHash(secret []byte, code string) []byte {
	k, err := hkdf.Key(sha256.New, secret, nil, "fold recovery codes/v1", 32)
	if err != nil {
		panic(err)
	}
	m := hmac.New(sha256.New, k)
	m.Write([]byte(code))
	return m.Sum(nil)
}

// newRecovery is ten new recovery codes, as shown, and their hashes as
// stored.
func newRecovery(secret []byte) ([]string, []byte) {
	codes := make([]string, RecoveryCount)
	stored := make([]byte, 0, RecoveryCount*recoverySize)
	for i := range codes {
		codes[i] = keys.Code(recoveryChars, recoveryChars/2)
		stored = append(stored, recoveryHash(secret, keys.NormalizeCode(codes[i]))...)
	}
	return codes, stored
}

// useRecovery zeroes the slot of a typed recovery code among the unused
// ones, comparing every slot, and reports whether there was one.
func useRecovery(f factor, typed string) bool {
	code := keys.NormalizeCode(typed)
	if len(code) != recoveryChars || strings.Trim(code, keys.CodeAlphabet) != "" {
		return false
	}
	h := recoveryHash(f.secret, code)
	hit := -1
	for i := 0; i+recoverySize <= len(f.recovery); i += recoverySize {
		if hmac.Equal(f.recovery[i:i+recoverySize], h) && hit < 0 {
			hit = i
		}
	}
	if hit < 0 {
		return false
	}
	clear(f.recovery[hit : hit+recoverySize])
	return true
}

// RecoveryLeft counts the unused codes in a stored set.
func RecoveryLeft(stored []byte) int {
	n := 0
	for i := 0; i+recoverySize <= len(stored); i += recoverySize {
		for _, b := range stored[i : i+recoverySize] {
			if b != 0 {
				n++
				break
			}
		}
	}
	return n
}

// StartSecondFactor begins setup with a secret not yet live, replacing one
// from an earlier start never confirmed. Only this session is shown it or
// may confirm it, so another session of the same inbox cannot read the
// secret over the admin's shoulder. Secret is new and random from the
// pages; only cmd/demo passes its own.
type StartSecondFactor struct{ Secret []byte }

func (StartSecondFactor) Action() string { return "second_factor.start" }

func (c StartSecondFactor) Apply(tx *write.Tx) error {
	sf, _, err := actorFactor(tx)
	if err != nil {
		return err
	}
	if sf != policy.SecondFactorNeedsSetup || len(c.Secret) != totp.SecretBytes {
		return write.ErrNotAllowed
	}
	if _, err := tx.Exec(`INSERT INTO second_factors (person_id, sealed, session_id, created_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (person_id) DO UPDATE SET sealed = excluded.sealed, session_id = excluded.session_id, last_step = 0, created_at = excluded.created_at`,
		tx.Actor.Person.ID, tx.Seal(keys.SecondFactor, c.Secret), tx.Actor.SessionID, tx.Now.Unix()); err != nil {
		return err
	}
	tx.Subject(tx.Actor.Person.UID)
	return nil
}

// ConfirmSecondFactor is setup's first correct code. It makes the secret
// live and the recovery codes, set in Codes to be shown once, and counts as
// the code given in this session and browser (Remember, the new cookie's
// token; Replaces, the hash of the one the browser held). Every admin is
// told, so a setup its admin did not make is seen at once (R87).
type ConfirmSecondFactor struct {
	Code     string
	Replaces []byte
	Codes    []string
	Remember string
}

func (*ConfirmSecondFactor) Action() string { return "second_factor.live" }

func (c *ConfirmSecondFactor) Apply(tx *write.Tx) error {
	sf, f, err := actorFactor(tx)
	if err != nil {
		return err
	}
	if sf != policy.SecondFactorNeedsSetup || !f.found || f.session != tx.Actor.SessionID {
		return write.ErrNotAllowed
	}
	code, ok := totp.Normalize(c.Code)
	if !ok {
		return ErrWrongCode
	}
	step, ok := totp.Match(f.secret, code, tx.Now, f.lastStep)
	if !ok {
		return ErrWrongCode
	}
	codes, stored := newRecovery(f.secret)
	if _, err := tx.Exec(`UPDATE second_factors SET live_at = ?, last_step = ?, recovery = ? WHERE person_id = ?`,
		tx.Now.Unix(), step, stored, tx.Actor.Person.ID); err != nil {
		return err
	}
	if c.Remember, err = codeGiven(tx, c.Replaces); err != nil {
		return err
	}
	c.Codes = codes
	p := tx.Actor.Person
	tx.Subject(p.UID)
	return notices.ToAdmins(tx, notices.New{Kind: notices.AuthenticatorSetUp, ActorID: p.ID, SubjectID: p.ID})
}

// GiveCode is the app's code, or a recovery code, given in this session
// and browser (Remember and Replaces as for ConfirmSecondFactor). A
// recovery code works once, and its admin is told, at the bell and by
// email.
type GiveCode struct {
	Code     string
	Replaces []byte
	Recovery bool   // set on success: it was a recovery code
	Remember string // set on success
}

func (*GiveCode) Action() string { return "second_factor.given" }

func (c *GiveCode) Apply(tx *write.Tx) error {
	sf, f, err := actorFactor(tx)
	if err != nil {
		return err
	}
	if !sf.CanGiveCode() {
		return write.ErrNotAllowed
	}
	p := tx.Actor.Person
	if code, ok := totp.Normalize(c.Code); ok {
		step, ok := totp.Match(f.secret, code, tx.Now, f.lastStep)
		if !ok {
			return ErrWrongCode
		}
		if _, err := tx.Exec(`UPDATE second_factors SET last_step = ? WHERE person_id = ?`, step, p.ID); err != nil {
			return err
		}
		tx.Detail("with", "app")
	} else {
		if !useRecovery(f, c.Code) {
			return ErrWrongCode
		}
		if _, err := tx.Exec(`UPDATE second_factors SET recovery = ? WHERE person_id = ?`, f.recovery, p.ID); err != nil {
			return err
		}
		c.Recovery = true
		tx.Detail("with", "recovery")
		if err := notices.Add(tx, notices.New{PersonID: p.ID, Kind: notices.RecoveryCodeUsed, SubjectID: p.ID}); err != nil {
			return err
		}
	}
	tx.Subject(p.UID)
	c.Remember, err = codeGiven(tx, c.Replaces)
	return err
}

// NewRecoveryCodes replaces all ten recovery codes, set in Codes to be
// shown once, for an admin who gave the code just now.
type NewRecoveryCodes struct{ Codes []string }

func (*NewRecoveryCodes) Action() string { return "second_factor.recovery_new" }

func (c *NewRecoveryCodes) Apply(tx *write.Tx) error {
	p := tx.Actor.Person
	if p == nil || !policy.IsAdmin(p.Policy()) {
		return write.ErrNotAllowed
	}
	if err := tx.NeedFreshCode(); err != nil {
		return err
	}
	f, err := loadFactor(tx.Context(), tx, tx, p.ID)
	if err != nil {
		return err
	}
	codes, stored := newRecovery(f.secret)
	res, err := tx.Exec(`UPDATE second_factors SET recovery = ? WHERE person_id = ? AND live_at IS NOT NULL`, stored, p.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return write.ErrNotAllowed
	}
	c.Codes = codes
	tx.Subject(p.UID)
	return nil
}

// ResetSecondFactor is an admin who gave the code just now resetting
// another admin's authenticator app, for one who lost their phone (R84).
// One with none set up is ErrNothingToReset.
type ResetSecondFactor struct{ PersonUID string }

func (ResetSecondFactor) Action() string { return "second_factor.reset" }

func (c ResetSecondFactor) Apply(tx *write.Tx) error {
	p := tx.Actor.Person
	if p == nil {
		return write.ErrNotAllowed
	}
	target, err := byUID(tx, c.PersonUID)
	if err != nil {
		return err
	}
	if !policy.CanResetSecondFactor(p.Policy(), target.Policy()) {
		return write.ErrNotAllowed
	}
	if err := tx.NeedFreshCode(); err != nil {
		return err
	}
	if live, err := HasSecondFactor(tx.Context(), tx, target.ID); err != nil || !live {
		if err == nil {
			err = ErrNothingToReset
		}
		return err
	}
	return resetSecondFactor(tx, target, p.ID)
}

// ServerResetSecondFactor is fold reset-second-factor (R84): the person at
// the server resetting an admin's authenticator app when no other admin
// can. An address with none changes nothing, and the server's answer is
// the same either way. UID is set on success, so the server can lift the
// person's code lock.
type ServerResetSecondFactor struct {
	Email string
	UID   string
}

func (*ServerResetSecondFactor) Action() string { return "second_factor.reset" }

func (c *ServerResetSecondFactor) Apply(tx *write.Tx) error {
	if !tx.Actor.IsSystem() {
		return write.ErrNotAllowed
	}
	p, err := people.ByEmail(tx.Context(), tx, people.NormalizeEmail(c.Email))
	if errors.Is(err, people.ErrNotFound) {
		return write.ErrNothing
	}
	if err != nil {
		return err
	}
	tx.Detail("from", "server")
	if err := resetSecondFactor(tx, p, 0); err != nil {
		return err
	}
	c.UID = p.UID
	return nil
}

// resetSecondFactor deletes the secret and recovery codes, forgets every
// remembered browser and ends every session of the person; they set it up
// again after signing in. Every admin, them included, is told.
func resetSecondFactor(tx *write.Tx, p people.Person, actorID int64) error {
	res, err := tx.Exec(`DELETE FROM second_factors WHERE person_id = ?`, p.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return write.ErrNothing
	}
	if err := forgetBrowsers(tx, p.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE sessions SET ended_at = ? WHERE person_id = ? AND ended_at IS NULL`, tx.Now.Unix(), p.ID); err != nil {
		return err
	}
	tx.Subject(p.UID)
	return notices.ToAdmins(tx, notices.New{Kind: notices.SecondFactorReset, ActorID: actorID, SubjectID: p.ID})
}

// NoteCodeLock tells every admin, at the bell and always by email, that an
// account's code entry locked for the day (R88): someone may hold that
// admin's email.
type NoteCodeLock struct{}

func (NoteCodeLock) Action() string { return "second_factor.locked" }

func (NoteCodeLock) Apply(tx *write.Tx) error {
	p := tx.Actor.Person
	if p == nil {
		return write.ErrNotAllowed
	}
	tx.Subject(p.UID)
	return notices.ToAdmins(tx, notices.New{Kind: notices.CodeEntryLocked, SubjectID: p.ID})
}

// ResealSecondFactors re-encrypts with the current key every secret sealed
// with the previous one, after a rotation, and reports how many. One that
// opens with neither is an error, as a mail setting is, so nothing is kept
// that the server cannot read.
func ResealSecondFactors(tx *write.Tx) (int, error) {
	rows, err := tx.Query(`SELECT person_id, sealed FROM second_factors`)
	if err != nil {
		return 0, err
	}
	type row struct {
		id     int64
		sealed []byte
	}
	var all []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.sealed); err != nil {
			rows.Close()
			return 0, err
		}
		all = append(all, r)
	}
	rows.Close()
	n := 0
	for _, r := range all {
		plain, previous, err := tx.Open(keys.SecondFactor, r.sealed)
		if err != nil {
			return 0, errors.New("accounts: an authenticator app's secret was sealed with a different SECRET_KEY")
		}
		if !previous {
			continue
		}
		if _, err := tx.Exec(`UPDATE second_factors SET sealed = ? WHERE person_id = ?`, tx.Seal(keys.SecondFactor, plain), r.id); err != nil {
			return 0, err
		}
		n++
	}
	return n, rows.Err()
}

// SecondFactorView is what a person's own second-factor pages show: during
// setup, to the session that started it, the secret (Pending); once live,
// how many recovery codes are left. The secret is never read for a live
// one.
type SecondFactorView struct {
	Pending []byte
	Live    bool
	Left    int
	LiveAt  time.Time
}

// SecondFactorOf reads a person's second factor for their own pages, in
// one of their sessions.
func SecondFactorOf(ctx context.Context, q db.Querier, k *keys.Keys, personID, sessionID int64) (SecondFactorView, error) {
	var v SecondFactorView
	var sealed, recovery []byte
	var live sql.NullInt64
	var session int64
	err := q.QueryRowContext(ctx, `SELECT sealed, session_id, live_at, recovery FROM second_factors WHERE person_id = ?`, personID).Scan(&sealed, &session, &live, &recovery)
	if errors.Is(err, sql.ErrNoRows) {
		return v, nil
	}
	if err != nil {
		return v, err
	}
	if live.Valid {
		v.Live, v.Left, v.LiveAt = true, RecoveryLeft(recovery), time.Unix(live.Int64, 0)
		return v, nil
	}
	if session != sessionID {
		return v, nil
	}
	v.Pending, _, err = k.Open(keys.SecondFactor, sealed)
	return v, err
}

// HasSecondFactor reports whether a person has one live, for another
// admin's view of them.
func HasSecondFactor(ctx context.Context, q db.Querier, personID int64) (bool, error) {
	var live bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM second_factors WHERE person_id = ? AND live_at IS NOT NULL)`, personID).Scan(&live)
	return live, err
}
