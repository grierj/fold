package accounts

import (
	"database/sql"
	"errors"
	"time"

	"fold/internal/keys"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/write"
)

// RequestSignIn sends a sign-in link to an active account. It runs from the
// sign-in queue, never from the request, so the form answers in the same
// time whether or not the address has an account (docs/HAZARDS.md section 3).
// An address with no active account changes nothing and writes no row.
type RequestSignIn struct {
	Email string
}

func (RequestSignIn) Action() string { return "signin.request" }

func (c RequestSignIn) Apply(tx *write.Tx) error {
	p, err := people.ByEmail(tx.Context(), tx, c.Email)
	if errors.Is(err, people.ErrNotFound) {
		return write.ErrNothing
	}
	if err != nil {
		return err
	}
	if p.Status == people.StatusPending && p.Teen {
		tx.Subject(p.UID)
		return tx.Enqueue(write.NewJob{Kind: JobRequestReceived, Ref: p.ID})
	}
	if !policy.SendSignInLink(policy.Account{Exists: true, Active: p.SignsIn()}) {
		return write.ErrNothing
	}
	tx.Subject(p.UID)
	_, err = issueLink(tx, p.ID, "signin")
	return err
}

// UseSignInLink is the sign-in page's button, and a welcome's (R74).
// Remember is the hash of the browser's remembered-browser cookie, if it
// has one (R89).
type UseSignInLink struct {
	Token        string
	Remember     []byte
	SessionToken string // set on success
}

func (*UseSignInLink) Action() string { return "signin.link" }

func (c *UseSignInLink) Apply(tx *write.Tx) error {
	if !ValidTokenShape(c.Token) {
		return write.ErrNotAllowed
	}
	l, err := loadLink(tx.Context(), tx, c.Token)
	if err != nil {
		return err
	}
	if !l.facts.Found || (l.facts.Purpose != "signin" && l.facts.Purpose != policy.LinkWelcome) {
		return write.ErrNotAllowed
	}
	p, err := people.ByID(tx.Context(), tx, l.PersonID)
	if err != nil {
		return err
	}
	if !policy.SignIn(policy.Account{Exists: true, Active: p.SignsIn()}, l.facts, tx.Now) {
		return write.ErrNotAllowed
	}
	if err := useLink(tx, l.ID); err != nil {
		return err
	}
	tx.Subject(p.UID)
	if l.facts.Purpose == policy.LinkWelcome {
		tx.Detail("purpose", l.facts.Purpose)
	}
	c.SessionToken, err = startSession(tx, p.ID, c.Remember)
	return err
}

// UseSignInCode signs a person in with the 6-digit one-time code emailed
// alongside their sign-in link (R111). Using the code consumes the same link
// row so the link cannot be used again. A wrong guess increments code_tries
// (and clears code_hash at MaxSignInCodeTries) atomically in the same
// transaction without writing an audit row, and unknown addresses run the
// same query, MAC check, and committed refusal path.
type UseSignInCode struct {
	Email        string
	Code         string
	Remember     []byte
	SessionToken string // set on success
}

func (*UseSignInCode) Action() string { return "signin.code" }

var dummySignInCodeMAC = make([]byte, 32)

func (c *UseSignInCode) Apply(tx *write.Tx) error {
	code, ok := NormalizeSignInCode(c.Code)
	if !ok {
		return write.ErrNotAllowed
	}
	var personID, linkID, expires, codeExpires int64
	var uid, status string
	var codeHash []byte
	var tries int
	err := tx.QueryRow(`SELECT p.id, p.uid, p.status,
		coalesce(l.id, 0), coalesce(l.expires_at, 0), l.code_hash, coalesce(l.code_expires_at, 0), coalesce(l.code_tries, 0)
		FROM people p
		LEFT JOIN links l ON l.id = (
			SELECT id FROM links
			WHERE person_id = p.id AND purpose = 'signin' AND used_at IS NULL AND cancelled_at IS NULL
				AND code_hash IS NOT NULL AND code_expires_at IS NOT NULL
			ORDER BY id DESC LIMIT 1
		)
		WHERE p.email = ?`, people.NormalizeEmail(c.Email)).
		Scan(&personID, &uid, &status, &linkID, &expires, &codeHash, &codeExpires, &tries)
	found := true
	if errors.Is(err, sql.ErrNoRows) {
		found = false
		err = nil
	}
	if err != nil {
		return err
	}
	storedMAC := dummySignInCodeMAC
	if len(codeHash) > 0 {
		storedMAC = codeHash
	}
	macOK := tx.CheckMAC(keys.SignInCode, signInCodeMsg(personID, code), storedMAC)
	p := people.Person{ID: personID, UID: uid, Status: people.Status(status)}
	facts := policy.Link{Found: found && linkID > 0, Purpose: "signin", ExpiresAt: time.Unix(expires, 0)}
	valid := found && linkID > 0 && len(codeHash) > 0 &&
		policy.SignIn(policy.Account{Exists: true, Active: p.SignsIn()}, facts, tx.Now) &&
		tx.Now.Before(time.Unix(codeExpires, 0)) && tries < MaxSignInCodeTries && macOK
	if !valid {
		targetID := int64(-1)
		if found && linkID > 0 {
			targetID = linkID
		}
		if _, err := tx.Exec(`UPDATE links SET code_tries = code_tries + 1,
			code_hash = CASE WHEN code_tries + 1 >= ? THEN NULL ELSE code_hash END
			WHERE id = ?`, MaxSignInCodeTries, targetID); err != nil {
			return err
		}
		return write.ErrRefusedCommit
	}
	if err := useLink(tx, linkID); err != nil {
		return err
	}
	tx.Subject(p.UID)
	c.SessionToken, err = startSession(tx, p.ID, c.Remember)
	return err
}

// RenewSession extends a session by a week from now (R8), at most hourly.
// It is upkeep, not something the person did, so it writes no audit row
// (R19).
type RenewSession struct{}

func (RenewSession) Action() string { return "session.renew" }
func (RenewSession) Upkeep()        {}

func (RenewSession) Apply(tx *write.Tx) error {
	res, err := tx.Exec(`UPDATE sessions SET renewed_at = ?, expires_at = ? WHERE id = ? AND renewed_at <= ?`,
		tx.Now.Unix(), tx.Now.Add(SessionLife).Unix(), tx.Actor.SessionID, tx.Now.Add(-RenewEvery).Unix())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return write.ErrNothing
	}
	return nil
}

// SignOut ends every session of the account, so a copied cookie dies too
// (Fold M7.2), and forgets every browser remembered for its code (R89).
type SignOut struct{}

func (SignOut) Action() string { return "session.end_all" }

func (SignOut) Apply(tx *write.Tx) error {
	if _, err := tx.Exec(`UPDATE sessions SET ended_at = ? WHERE person_id = ? AND ended_at IS NULL`,
		tx.Now.Unix(), tx.Actor.Person.ID); err != nil {
		return err
	}
	if err := forgetBrowsers(tx, tx.Actor.Person.ID); err != nil {
		return err
	}
	tx.Subject(tx.Actor.Person.UID)
	return nil
}
