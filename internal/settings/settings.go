// Package settings reads and writes the church's settings. A key ending in
// ".sealed" holds an encrypted value; it is never sent back to a browser.
package settings

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"fold/internal/db"
	"fold/internal/keys"
	"fold/internal/mail"
	"fold/internal/policy"
	"fold/internal/write"
)

const (
	ChurchName = "church.name"
	ChurchZone = "church.zone"
	SetupDone  = "setup.done"
	// MailingAddress is the church's postal address, at the foot of
	// optional email (DEC-116); ReplyTo is where replies to announcements
	// go (DEC-130). Each is one line, or "".
	MailingAddress = "church.address"
	ReplyTo        = "mail.reply_to"
	// OfficeEmail is the church office's address (R79), told at once when
	// someone asks to open the audit log. A plain address, or "".
	OfficeEmail = "church.office_email"

	// ErasureGeneration counts erasures, each adding one in its write, so
	// the church's data put together before one is never kept after it;
	// ErasureCleared is the count when the data waiting was last deleted
	// for them (export.Store.ClearOwed), and ErasureStuck the count when
	// admins were last told that delete failed.
	ErasureGeneration = "erasure.generation"
	ErasureCleared    = "erasure.cleared"
	ErasureStuck      = "erasure.stuck"

	MailProvider  = "mail.provider" // postmark, smtp, or outbox (development only)
	MailFrom      = "mail.from"     // the church's address, not a person's (R23)
	SMTPHost      = "mail.smtp.host"
	SMTPPort      = "mail.smtp.port"
	SMTPUsername  = "mail.smtp.username"
	SMTPPassword  = "mail.smtp.password.sealed"
	PostmarkToken = "mail.postmark.token.sealed"
	// PostmarkBroadcast names the Postmark stream announcements and
	// reminders go on (R67); "" is Postmark's own default.
	PostmarkBroadcast = "mail.postmark.broadcast"
	// PostmarkHook verifies the webhook's secret (R60): the SHA-256 of its
	// "username:password", in hex. The secret itself is kept nowhere.
	PostmarkHook = "mail.postmark.hook"
)

// Settings is every stored value, sealed ones still sealed.
type Settings map[string]string

func Load(ctx context.Context, q db.Querier) (Settings, error) {
	rows, err := q.QueryContext(ctx, `SELECT key, value FROM settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	s := Settings{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		s[k] = v
	}
	return s, rows.Err()
}

func (s Settings) Done() bool { return s[SetupDone] == "1" }

// Has reports whether a sealed secret is stored, without opening it.
func (s Settings) Has(key string) bool { return s[key] != "" }

// Save writes one plain value inside a command.
func Save(tx *write.Tx, key, value string) error {
	if strings.HasSuffix(key, ".sealed") {
		return fmt.Errorf("settings: %s must be saved sealed", key)
	}
	return put(tx, key, value)
}

// SaveSealed encrypts value under the settings key and writes it.
func SaveSealed(tx *write.Tx, key, value string) error {
	if !strings.HasSuffix(key, ".sealed") {
		return fmt.Errorf("settings: %s is not a sealed key", key)
	}
	return put(tx, key, base64.StdEncoding.EncodeToString(tx.Seal(keys.Settings, []byte(value))))
}

func put(tx *write.Tx, key, value string) error {
	_, err := tx.Exec(`INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, key, value, tx.Now.Unix())
	return err
}

// Open decrypts a sealed value; an empty value is "".
func (s Settings) Open(k *keys.Keys, key string) (string, error) {
	v := s[key]
	if v == "" {
		return "", nil
	}
	raw, err := base64.StdEncoding.DecodeString(v)
	if err != nil {
		return "", err
	}
	plain, _, err := k.Open(keys.Settings, raw)
	return string(plain), err
}

// MaxMailingAddress is the longest mailing address, in characters.
const MaxMailingAddress = 200

// ValidMailingAddress: one short line of text, so it can only ever be a
// line at the foot of an email.
func ValidMailingAddress(s string) bool { return oneLine(s, MaxMailingAddress) }

// MaxChurchName is the longest church name, in characters.
const MaxChurchName = 100

// ValidChurchName: one line of text, never empty. It goes into every
// email's subject and From, so nothing in it can start a header
// (docs/HAZARDS.md section 6).
func ValidChurchName(s string) bool {
	return s != "" && s == strings.TrimSpace(s) && oneLine(s, MaxChurchName)
}

func oneLine(s string, max int) bool {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > max {
		return false
	}
	for _, c := range s {
		if unicode.IsControl(c) || c == '\u2028' || c == '\u2029' {
			return false
		}
	}
	return true
}

// ValidOffice: the office's address is one plain address in lower case.
func ValidOffice(s string) bool { return mail.ValidAddress(s) && s == strings.ToLower(s) }

// SaveChurch is an admin saving the church's name, its time zone and the
// office's address (R77, R79). The zone is the one new events start in;
// every event keeps its own (R37). An empty office address clears it. No
// value goes in the audit row, only which changed.
type SaveChurch struct {
	Name, Zone, Office string
}

func (SaveChurch) Action() string { return "settings.church" }

func (c SaveChurch) Apply(tx *write.Tx) error {
	if p := tx.Actor.Person; p == nil || !policy.IsAdmin(p.Policy()) {
		return write.ErrNotAllowed
	}
	// events.LoadZone's rule; events reads settings, so it cannot be called.
	if _, err := time.LoadLocation(c.Zone); err != nil || c.Zone == "" || c.Zone == "Local" || len(c.Zone) > 64 {
		return write.ErrNotAllowed
	}
	if !ValidChurchName(c.Name) || (c.Office != "" && !ValidOffice(c.Office)) {
		return write.ErrNotAllowed
	}
	return saveChanged(tx, [][2]string{{ChurchName, c.Name}, {ChurchZone, c.Zone}, {OfficeEmail, c.Office}})
}

// saveChanged saves each value that differs from the one stored, and names
// the keys it changed in the audit row; none is ErrNothing.
func saveChanged(tx *write.Tx, kvs [][2]string) error {
	s, err := Load(tx.Context(), tx)
	if err != nil {
		return err
	}
	var changed []string
	for _, kv := range kvs {
		if s[kv[0]] == kv[1] {
			continue
		}
		if err := Save(tx, kv[0], kv[1]); err != nil {
			return err
		}
		changed = append(changed, kv[0])
	}
	if len(changed) == 0 {
		return write.ErrNothing
	}
	tx.Detail("changed", strings.Join(changed, "+"))
	return nil
}

// ValidStream: a Postmark stream's id, lower case letters, digits, dashes
// and underscores; or "" for Postmark's default.
func ValidStream(s string) bool {
	if len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// SaveEmail is an admin saving the church's mailing address, where replies
// go, and Postmark's broadcast stream. An empty value clears it. No value
// goes in the audit row, only which changed.
type SaveEmail struct {
	Address, ReplyTo, Broadcast string
}

func (SaveEmail) Action() string { return "settings.email" }

func (c SaveEmail) Apply(tx *write.Tx) error {
	if !policy.IsAdmin(tx.Actor.Person.Policy()) {
		return write.ErrNotAllowed
	}
	if !ValidMailingAddress(c.Address) || (c.ReplyTo != "" && !mail.ValidAddress(c.ReplyTo)) || !ValidStream(c.Broadcast) {
		return write.ErrNotAllowed
	}
	return saveChanged(tx, [][2]string{{MailingAddress, c.Address}, {ReplyTo, c.ReplyTo}, {PostmarkBroadcast, c.Broadcast}})
}

// Webhook reports whether the church's mail service reports bounces to the
// site: Postmark does; the development outbox stands in for it, so the
// webhook can be tried locally; SMTP gets them in the church's own mailbox
// (R60).
func (s Settings) Webhook() bool { return s[MailProvider] == "postmark" || s[MailProvider] == "outbox" }

// HookPrint names the webhook's secret without revealing it, for a page to
// say which one it means to replace; "" is none.
func (s Settings) HookPrint() string {
	if v := s[PostmarkHook]; len(v) == 2*sha256.Size {
		return v[:8]
	}
	return ""
}

// HookAllows: a webhook request's basic-auth credential is the secret,
// compared by its hash in constant time.
func (s Settings) HookAllows(user, password string) bool {
	want, err := hex.DecodeString(s[PostmarkHook])
	if err != nil || len(want) != sha256.Size {
		return false
	}
	got := sha256.Sum256([]byte(user + ":" + password))
	return subtle.ConstantTimeCompare(got[:], want) == 1
}

// NewHook is an admin making the webhook's secret: a random username and
// password Postmark sends as HTTP basic auth (R60). With Replaces it makes
// a new one, and the old stops working at once. Only the hash is kept, so
// the page that made it shows it once; User and Password are set on
// success for that page and written nowhere else, the audit row included.
// Like a feed link it does what it says once: making the first when there
// is one, or replacing one already replaced, is ErrHookUnchanged, so a
// page sent again never kills the secret just pasted into Postmark.
type NewHook struct {
	Replaces       string // HookPrint of the secret to replace; "" for the first
	User, Password string
	Replaced       bool
}

// ErrHookUnchanged is a webhook secret already as the request would leave it.
var ErrHookUnchanged = errors.New("settings: the webhook secret is already so")

func (*NewHook) Action() string { return "settings.webhook" }

func (c *NewHook) Apply(tx *write.Tx) error {
	if p := tx.Actor.Person; p == nil || !policy.IsAdmin(p.Policy()) {
		return write.ErrNotAllowed
	}
	s, err := Load(tx.Context(), tx)
	if err != nil {
		return err
	}
	if !s.Webhook() {
		return write.ErrNotAllowed
	}
	had := s.HookPrint()
	if had != c.Replaces {
		return ErrHookUnchanged
	}
	// base64url: letters, digits, - and _, safe in an address's user part.
	user, password := keys.Token()[:16], keys.Token()
	sum := sha256.Sum256([]byte(user + ":" + password))
	if err := Save(tx, PostmarkHook, hex.EncodeToString(sum[:])); err != nil {
		return err
	}
	if had != "" {
		tx.Detail("replaced", "yes")
	}
	c.User, c.Password, c.Replaced = user, password, had != ""
	return nil
}

// ErrNoMail is a site with no mail settings saved.
var ErrNoMail = errors.New("settings: no mail settings are saved")

// Sender builds the mail sender the saved settings describe. outbox is the
// development sender; it is offered only when dev is true.
func (s Settings) Sender(k *keys.Keys, outbox *mail.Outbox, dev bool) (mail.Sender, error) {
	from := s[MailFrom]
	switch s[MailProvider] {
	case "postmark":
		token, err := s.Open(k, PostmarkToken)
		if err != nil {
			return nil, write.Permanent(fmt.Errorf("the saved Postmark token could not be read with this server's secret key: %w", err))
		}
		return mail.NewPostmark(token, from, s[PostmarkBroadcast]), nil
	case "smtp":
		pass, err := s.Open(k, SMTPPassword)
		if err != nil {
			return nil, write.Permanent(fmt.Errorf("the saved SMTP password could not be read with this server's secret key: %w", err))
		}
		port, _ := strconv.Atoi(s[SMTPPort])
		return &mail.SMTP{Host: s[SMTPHost], Port: port, Username: s[SMTPUsername], Password: pass, From: from}, nil
	case "outbox":
		if dev && outbox != nil {
			return outbox, nil
		}
	}
	return nil, write.Permanent(ErrNoMail)
}

// ErrWrongKey is a sealed setting that opens with neither the current nor
// the previous secret.
var ErrWrongKey = errors.New("settings: the saved mail settings were sealed with a different SECRET_KEY")

// Reseal opens every sealed setting and re-encrypts with the current secret
// any that needed the previous one. It returns how many it resealed, or
// ErrWrongKey when one opens with neither, so nothing is kept that the
// server cannot read.
func Reseal(tx *write.Tx) (int, error) {
	s, err := Load(tx.Context(), tx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, key := range []string{PostmarkToken, SMTPPassword} {
		if !s.Has(key) {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(s[key])
		if err != nil {
			return 0, fmt.Errorf("%w (%s)", ErrWrongKey, key)
		}
		plain, usedPrevious, err := tx.Open(keys.Settings, raw)
		if err != nil {
			return 0, fmt.Errorf("%w (%s)", ErrWrongKey, key)
		}
		if usedPrevious {
			if err := SaveSealed(tx, key, string(plain)); err != nil {
				return 0, err
			}
			n++
		}
	}
	return n, nil
}
