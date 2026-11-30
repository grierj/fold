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
	// Broadcast is a record from the church's broadcast stream (R67).
	// Postmark keeps its stops per stream, and so does the site: only a
	// change on a stream lifts the stops that came from it.
	Broadcast bool
	// Key names the record itself, never its address, so a record sent
	// again is known.
	Key string
}

type ReportKind string

const (
	// HardBounce is the service no longer delivering to an address: it
	// bounced for good, is badly formed, or, on the transactional stream,
	// was deactivated by hand in the service's own pages (R72).
	HardBounce ReportKind = "bounce"
	Complaint  ReportKind = "complaint"
	// BroadcastStopped is the recipient's own unsubscribe on the broadcast
	// stream, through Postmark's link or their inbox's button: Postmark
	// sends nothing more on that stream to them until it is lifted (R103).
	BroadcastStopped ReportKind = "broadcast"
	// BroadcastBlocked is the church blocking an address on the broadcast
	// stream, in Postmark's pages or its API (R104).
	BroadcastBlocked ReportKind = "blocked"
	// Resubscribed is the service sending to an address again, which clears
	// Fold's stops on it too (R70).
	Resubscribed ReportKind = "resubscribe"
)

// postmarkRecord is the part of a Postmark webhook record Fold reads. The
// shapes are from Postmark's documentation; a hard bounce and its
// reactivation were checked on a live account, an unsubscribe on the
// broadcast stream not yet (docs/FIRST-CHURCH-CHECKS.md):
//
//   - Bounce: RecordType "Bounce"; ID (a number); Type, "HardBounce" for a
//     hard bounce, "BadEmailAddress" and "ManuallyDeactivated" for the
//     other two Postmark stops sending for, and "SoftBounce", "Transient"
//     and others otherwise; MessageID; MessageStream, the stream's id;
//     Email; BouncedAt.
//   - SpamComplaint: RecordType "SpamComplaint", Type "SpamComplaint", and
//     otherwise as a Bounce.
//   - SubscriptionChange: RecordType "SubscriptionChange"; MessageID (null
//     for a change made in Postmark's pages or its API, and for a
//     reactivation); MessageStream, the stream's id; Recipient; ChangedAt;
//     SuppressSending, false for a reactivation; SuppressionReason,
//     "HardBounce", "SpamComplaint" or "ManualSuppression" (an unsubscribe
//     is one); and Origin, "Recipient" for the recipient's own unsubscribe,
//     which Postmark offers on a broadcast stream alone, "Customer" or
//     "Admin" for a suppression made in Postmark's pages or its API.
//   - Delivery, Open, Click and anything else: ignored.
type postmarkRecord struct {
	RecordType        string
	ID                json.Number
	Type              string
	MessageID         string
	MessageStream     string
	Email             string
	Recipient         string
	BouncedAt         string
	ChangedAt         string
	SuppressSending   *bool
	SuppressionReason string
	Origin            string
}

// ParsePostmark reads one Postmark webhook record, for a church whose
// broadcast stream has the id broadcast. ok is false for a record Fold does
// not act on, or one it cannot read; either way nothing changes.
func ParsePostmark(body []byte, broadcast string) (r Report, ok bool) {
	var p postmarkRecord
	if json.Unmarshal(body, &p) != nil {
		return Report{}, false
	}
	at, address := p.BouncedAt, p.Email
	r.Broadcast = p.MessageStream == broadcast
	switch {
	case p.RecordType == "Bounce" && p.Type == "ManuallyDeactivated" && r.Broadcast:
		r.Kind = BroadcastBlocked
	case p.RecordType == "Bounce" && (p.Type == "HardBounce" || p.Type == "BadEmailAddress" || p.Type == "ManuallyDeactivated"):
		r.Kind = HardBounce
	case (p.RecordType == "Bounce" || p.RecordType == "SpamComplaint") && p.Type == "SpamComplaint":
		r.Kind = Complaint
	case p.RecordType == "SubscriptionChange" && p.SuppressSending != nil:
		at, address = p.ChangedAt, p.Recipient
		// Postmark also reports, this way, the suppression that follows its
		// own hard bounce or complaint, and one made by hand in its pages or
		// its API. On the broadcast stream any block but a bounce or a
		// complaint is the person's own unsubscribe (R103) or the church's
		// (R104); on the transactional stream, the church's is a bounce
		// (R72).
		switch {
		case !*p.SuppressSending:
			r.Kind = Resubscribed
		case p.SuppressionReason == "SpamComplaint":
			r.Kind = Complaint
		case p.SuppressionReason == "HardBounce":
			r.Kind = HardBounce
		case r.Broadcast && p.Origin == "Recipient":
			r.Kind = BroadcastStopped
		case r.Broadcast:
			r.Kind = BroadcastBlocked
		case p.SuppressionReason == "ManualSuppression" && p.Origin == "Recipient":
			// On a stream the site no longer sends on, such as the one it
			// used before its broadcast stream's id was changed: it stops
			// nothing the site sends.
			return Report{}, false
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
