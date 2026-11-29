// Package totp is the code an authenticator app shows (RFC 6238): HMAC-SHA1
// over 30-second steps, six digits, the defaults every app assumes when it
// scans an otpauth:// address.
package totp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"net/url"
	"strings"
	"time"
)

const (
	// SecretBytes is RFC 4226's recommended 160 bits.
	SecretBytes = 20
	Period      = 30 * time.Second
	Digits      = 6
)

// NewSecret is a fresh random secret.
func NewSecret() []byte {
	b := make([]byte, SecretBytes)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

// StepAt is the 30-second step a moment falls in.
func StepAt(t time.Time) int64 { return t.Unix() / int64(Period/time.Second) }

// Code is the code for one step.
func Code(secret []byte, step int64) string { return hotp(secret, uint64(step), Digits) }

// hotp is RFC 4226 with its dynamic truncation.
func hotp(secret []byte, counter uint64, digits int) string {
	m := hmac.New(sha1.New, secret)
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)
	m.Write(msg[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	n := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	mod := uint32(1)
	for range digits {
		mod *= 10
	}
	s := make([]byte, digits)
	n %= mod
	for i := digits - 1; i >= 0; i-- {
		s[i] = byte('0' + n%10)
		n /= 10
	}
	return string(s)
}

// Match finds the step a code was made for: the one now falls in, or one
// either side for a phone's clock that drifts. Only a step after the last
// one accepted counts, so a code works once. Every candidate is compared
// in full.
func Match(secret []byte, code string, now time.Time, last int64) (step int64, ok bool) {
	at := StepAt(now)
	for s := at - 1; s <= at+1; s++ {
		same := subtle.ConstantTimeCompare([]byte(Code(secret, s)), []byte(code)) == 1
		if same && s > last && !ok {
			step, ok = s, true
		}
	}
	return step, ok
}

// Text is the secret for typing into an app by hand: base32 without
// padding, in groups of four.
func Text(secret []byte) string {
	s := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(secret)
	var b strings.Builder
	for i, r := range s {
		if i > 0 && i%4 == 0 {
			b.WriteByte(' ')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// URI is the otpauth:// address a QR code carries (Google Authenticator's
// key URI format): the issuer names the church in the app's list, and
// account says which of its accounts the code is for.
func URI(issuer, account string, secret []byte) string {
	q := url.Values{}
	q.Set("secret", base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(secret))
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", "6")
	q.Set("period", "30")
	label := url.PathEscape(issuer) + ":" + url.PathEscape(account)
	// Some apps show a "+" for a space literally; base32 has no "+".
	return "otpauth://totp/" + label + "?" + strings.ReplaceAll(q.Encode(), "+", "%20")
}

// Normalize keeps the digits of a typed code, which apps show as "123 456".
// Anything but six digits after that is not a code.
func Normalize(s string) (string, bool) {
	s = strings.Map(func(r rune) rune {
		if r == ' ' || r == '-' || r == '\t' {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if len(s) != Digits {
		return "", false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	return s, true
}
