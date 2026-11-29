package mail

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// Report is what the mail service's webhook said about one address (R60).
type Report struct {
	Kind    ReportKind
	Address string // lower case
	Tag     string // the tag Fold set on the email it was about, or ""
	// Key names the record itself, never its address, so a record sent
	// again is known.
	Key string
}

type ReportKind string

const (
	// HardBounce is the service no longer delivering to an address: it
	// bounced for good, is badly formed, or was deactivated by hand in the
	// service's own pages (R72).
	HardBounce ReportKind = "bounce"
	Complaint  ReportKind = "complaint"
	// Unsubscribed is the recipient using the service's own unsubscribe
	// link.
	Unsubscribed ReportKind = "unsubscribe"
	// Resubscribed is the service sending to an address again, which clears
	// Fold's stops on it too (R70).
	Resubscribed ReportKind = "resubscribe"
)

// postmarkRecord is the part of a Postmark webhook record Fold reads. The
// shapes are from Postmark's documentation as remembered, not checked
// against a live account (docs/FIRST-CHURCH-CHECKS.md):
//
//   - Bounce: RecordType "Bounce"; ID (a number); Type, "HardBounce" for a
//     hard bounce, "BadEmailAddress" and "ManuallyDeactivated" for the
//     other two Postmark stops sending for, and "SoftBounce", "Transient"
//     and others otherwise; MessageID; Email; Tag; BouncedAt.
//   - SpamComplaint: RecordType "SpamComplaint", Type "SpamComplaint", and
//     otherwise as a Bounce.
//   - SubscriptionChange: RecordType "SubscriptionChange"; MessageID (empty
//     for a change made in Postmark's own pages); Recipient; Tag;
//     ChangedAt; SuppressSending; SuppressionReason, "HardBounce",
//     "SpamComplaint" or "ManualSuppression"; and Origin, "Recipient" for
//     the recipient's own unsubscribe on a broadcast stream, "Customer" or
//     "Admin" for a suppression made in Postmark's pages or its API.
//   - Delivery, Open, Click and anything else: ignored.
type postmarkRecord struct {
	RecordType        string
	ID                json.Number
	Type              string
	MessageID         string
	Email             string
	Recipient         string
	Tag               string
	BouncedAt         string
	ChangedAt         string
	SuppressSending   *bool
	SuppressionReason string
	Origin            string
}

// ParsePostmark reads one Postmark webhook record. ok is false for a record
// Fold does not act on, or one it cannot read; either way nothing changes.
func ParsePostmark(body []byte) (r Report, ok bool) {
	var p postmarkRecord
	if json.Unmarshal(body, &p) != nil {
		return Report{}, false
	}
	at, address := p.BouncedAt, p.Email
	switch {
	case p.RecordType == "Bounce" && (p.Type == "HardBounce" || p.Type == "BadEmailAddress" || p.Type == "ManuallyDeactivated"):
		r.Kind = HardBounce
	case (p.RecordType == "Bounce" || p.RecordType == "SpamComplaint") && p.Type == "SpamComplaint":
		r.Kind = Complaint
	case p.RecordType == "SubscriptionChange" && p.SuppressSending != nil:
		at, address = p.ChangedAt, p.Recipient
		// Postmark also reports, this way, the suppression that follows its
		// own hard bounce or complaint, and one made by hand in its pages;
		// those are stops an admin clears, never a switch turned off, which
		// only the person's own unsubscribe does (R72).
		switch {
		case !*p.SuppressSending:
			r.Kind = Resubscribed
		case p.SuppressionReason == "SpamComplaint":
			r.Kind = Complaint
		case p.SuppressionReason == "ManualSuppression" && p.Origin == "Recipient":
			r.Kind = Unsubscribed
		default:
			r.Kind = HardBounce
		}
	default:
		return Report{}, false
	}
	r.Address = strings.ToLower(strings.TrimSpace(address))
	if !ValidAddress(r.Address) || !short(p.ID.String(), p.MessageID, at) || at == "" {
		return Report{}, false
	}
	if len(p.Tag) <= 20 {
		r.Tag = p.Tag
	}
	// A change made in Postmark's pages has no id and no message, so the
	// address, hashed, tells two made in the same instant apart.
	sum := sha256.Sum256([]byte(r.Address))
	r.Key = strings.Join([]string{p.RecordType, p.ID.String(), p.MessageID, at, string(r.Kind), hex.EncodeToString(sum[:])}, "|")
	return r, true
}

// short: each part of a record's key is a line of printable text Postmark
// would write, at most 64 bytes.
func short(parts ...string) bool {
	for _, s := range parts {
		if len(s) > 64 || !utf8.ValidString(s) || strings.ContainsFunc(s, func(c rune) bool { return c < ' ' || c == 0x7f }) {
			return false
		}
	}
	return true
}
