// Package keys turns the server's one secret into a separate key per purpose,
// and seals small secrets (mail passwords, a link waiting to be emailed) so
// they are never stored in the clear.
//
// The secret comes from SECRET_KEY in the church's .env file, outside the
// data volume, so a copy of the data directory or a backup does not carry the
// key that opens it. SECRET_KEY_PREVIOUS lets the secret be rotated: sealed
// values are opened with either and resealed with the current one on start
// (docs/OPERATIONS.md, "Rotating the secret key").
package keys

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// Purpose names one use of a key. A new purpose gets its own name; a key is
// never shared between two.
type Purpose string

const (
	CSRF     Purpose = "csrf/v1"
	Settings Purpose = "settings/v1"
	Jobs     Purpose = "jobs/v1"
	Setup    Purpose = "setup/v1"
	Device   Purpose = "device/v1"
	// Guest seals a guest's name and email. GuestAddress keys the MAC for
	// links issued to an address before that person is known. A rotation
	// drops links still waiting, as it does mail still queued.
	Guest        Purpose = "guest/v1"
	GuestAddress Purpose = "guest-address/v1"
	// TeenRequest seals a request until the teen confirms their address.
	TeenRequest Purpose = "teen-request/v1"
	// EmailChange seals the address an email change's link is about. A
	// rotation drops a change still waiting, like a guest's confirm link.
	EmailChange Purpose = "email-change/v1"
	// SecondFactor seals an admin's authenticator secret (R73). It lasts
	// as long as the admin does, so a rotation reseals it rather than
	// dropping it.
	SecondFactor Purpose = "second-factor/v1"
	// Import seals an import's preview: the rows of a spreadsheet as parsed
	// (R91). It lasts an hour, so a rotation drops one still waiting.
	Import Purpose = "import/v1"
	// Export seals the church's data while it waits for its download
	// (R80). It lasts a day, so a rotation drops one still waiting.
	Export Purpose = "export/v1"
	// AuditRelease seals a released audit log while it waits for its one
	// download (P17). It lasts a day, so a rotation drops one waiting.
	AuditRelease Purpose = "audit-release/v1"
	// Inbox keys the rate limits counted per inbox, so the process holds a
	// MAC of each address and never the address.
	Inbox Purpose = "inbox/v1"
	// SignInCode keys the HMAC of 6-digit email sign-in codes (R111) so a
	// database copy alone cannot offline brute-force a 6-digit code.
	SignInCode Purpose = "signin-code/v1"
)

// Token is 32 random bytes, URL-safe: every emailed link and session.
func Token() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// CodeAlphabet is the letters and digits of a code a person reads and
// types: no 0 or O, no 1 or I.
const CodeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// Code is n random characters from CodeAlphabet, 5 bits each, with a dash
// after every group of them.
func Code(n, group int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	var s strings.Builder
	for i, x := range b {
		if i > 0 && i%group == 0 {
			s.WriteByte('-')
		}
		s.WriteByte(CodeAlphabet[int(x)%len(CodeAlphabet)]) // 256 is a multiple of 32: no bias
	}
	return s.String()
}

// NormalizeCode ignores case, dashes and any whitespace, so a code pasted
// from a terminal with a trailing newline still matches.
func NormalizeCode(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || unicode.IsSpace(r) {
			return -1
		}
		return r
	}, strings.ToUpper(s))
}

// TokenHash is what the database stores for a token, so a copy of the
// database opens nothing.
func TokenHash(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// TokenShape refuses anything that cannot be a token before any lookup.
func TokenShape(s string) bool {
	if len(s) != 43 {
		return false
	}
	_, err := base64.RawURLEncoding.DecodeString(s)
	return err == nil
}

// MinSecretBytes is the shortest secret accepted: 32 random bytes, written as
// 64 hex characters (openssl rand -hex 32).
const MinSecretBytes = 32

type Keys struct {
	current  []byte
	previous []byte // nil unless rotating
}

// ErrNoOpen is a sealed value neither key opens.
var ErrNoOpen = errors.New("keys: the sealed value does not open with this secret")

// Parse reads a hex secret, and an optional previous one.
func Parse(currentHex, previousHex string) (*Keys, error) {
	cur, err := decode(currentHex)
	if err != nil {
		return nil, fmt.Errorf("SECRET_KEY: %w", err)
	}
	k := &Keys{current: cur}
	if previousHex != "" {
		prev, err := decode(previousHex)
		if err != nil {
			return nil, fmt.Errorf("SECRET_KEY_PREVIOUS: %w", err)
		}
		k.previous = prev
	}
	return k, nil
}

// FromBytes is for tests and dev.
func FromBytes(secret []byte) *Keys { return &Keys{current: secret} }

func decode(s string) ([]byte, error) {
	b, err := hex.DecodeString(s)
	if err != nil {
		return nil, errors.New("must be hex (make one with: openssl rand -hex 32)")
	}
	if len(b) < MinSecretBytes {
		return nil, fmt.Errorf("must be at least %d bytes (%d hex characters)", MinSecretBytes, 2*MinSecretBytes)
	}
	return b, nil
}

func derive(secret []byte, p Purpose) []byte {
	k, err := hkdf.Key(sha256.New, secret, nil, string(p), 32)
	if err != nil {
		panic(err) // only for an impossible length
	}
	return k
}

// MAC is HMAC-SHA256 under the purpose key.
func (k *Keys) MAC(p Purpose, msg []byte) []byte {
	m := hmac.New(sha256.New, derive(k.current, p))
	m.Write(msg)
	return m.Sum(nil)
}

// CheckMAC accepts a MAC made with the current key or, while rotating, the
// previous one.
func (k *Keys) CheckMAC(p Purpose, msg, mac []byte) bool {
	if hmac.Equal(mac, k.MAC(p, msg)) {
		return true
	}
	if k.previous == nil {
		return false
	}
	m := hmac.New(sha256.New, derive(k.previous, p))
	m.Write(msg)
	return hmac.Equal(mac, m.Sum(nil))
}

const sealVersion = 1

// Seal encrypts plaintext with AES-256-GCM under the purpose key. The purpose
// is also bound as associated data.
func (k *Keys) Seal(p Purpose, plaintext []byte) []byte {
	aead := newAEAD(derive(k.current, p))
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic(err)
	}
	out := append([]byte{sealVersion}, nonce...)
	return aead.Seal(out, nonce, plaintext, []byte(p))
}

// Open reverses Seal. It reports whether the previous key was needed, so the
// caller can reseal.
func (k *Keys) Open(p Purpose, sealed []byte) (plain []byte, usedPrevious bool, err error) {
	if out, err := open(derive(k.current, p), p, sealed); err == nil {
		return out, false, nil
	}
	if k.previous != nil {
		if out, err := open(derive(k.previous, p), p, sealed); err == nil {
			return out, true, nil
		}
	}
	return nil, false, ErrNoOpen
}

func open(key []byte, p Purpose, sealed []byte) ([]byte, error) {
	aead := newAEAD(key)
	if len(sealed) < 1+aead.NonceSize() || sealed[0] != sealVersion {
		return nil, ErrNoOpen
	}
	nonce := sealed[1 : 1+aead.NonceSize()]
	return aead.Open(nil, nonce, sealed[1+aead.NonceSize():], []byte(p))
}

func newAEAD(key []byte) cipher.AEAD {
	block, err := aes.NewCipher(key)
	if err != nil {
		panic(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	return aead
}

// Rotating reports whether a previous secret is set.
func (k *Keys) Rotating() bool { return k.previous != nil }
