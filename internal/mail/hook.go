package mail

import (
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
	HardBounce ReportKind = "bounce"
	Complaint  ReportKind = "complaint"
	// Unsubscribed is the service no longer sending to an address for a
	// reason of its own: the recipient used the service's unsubscribe link,
	// or someone suppressed the address in the service's own pages.
	Unsubscribed ReportKind = "unsubscribe"
	// Resubscribed is the service sending to an address again. Fold keeps
	// its own stops until an admin clears them.
	Resubscribed ReportKind = "resubscribe"
)

// postmarkRecord is the part of a Postmark webhook record Fold reads. The
// shapes are from Postmark's documentation as remembered, not checked
// against a live account (docs/FIRST-CHURCH-CHECKS.md):
//
//   - Bounce: RecordType "Bounce"; ID (a number); Type, "HardBounce" for a
//     hard bounce and "SoftBounce", "Transient" and others otherwise;
//     MessageID; Email; Tag; BouncedAt.
//   - SpamComplaint: RecordType "SpamComplaint", Type "SpamComplaint", and
//     otherwise as a Bounce.
//   - SubscriptionChange: RecordType "SubscriptionChange"; MessageID (empty
//     for a change made in Postmark's own pages); Recipient; Tag;
//     ChangedAt; SuppressSending; and SuppressionReason, "HardBounce",
//     "SpamComplaint" or "ManualSuppression" (the recipient's unsubscribe on
//     a broadcast stream, or the account's own suppression).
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
	case p.RecordType == "Bounce" && p.Type == "HardBounce":
		r.Kind = HardBounce
	case (p.RecordType == "Bounce" || p.RecordType == "SpamComplaint") && p.Type == "SpamComplaint":
		r.Kind = Complaint
	case p.RecordType == "SubscriptionChange" && p.SuppressSending != nil:
		at, address = p.ChangedAt, p.Recipient
		// Postmark also reports, this way, the suppression that follows its
		// own hard bounce or complaint; those mean what their own records
		// mean, never an unsubscribe, which would outlast an admin's Clear.
		switch {
		case !*p.SuppressSending:
			r.Kind = Resubscribed
		case p.SuppressionReason == "HardBounce":
			r.Kind = HardBounce
		case p.SuppressionReason == "SpamComplaint":
			r.Kind = Complaint
		default:
			r.Kind = Unsubscribed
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
	r.Key = strings.Join([]string{p.RecordType, p.ID.String(), p.MessageID, at, string(r.Kind)}, "|")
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
