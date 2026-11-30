package mail

import (
	"fmt"
	"strings"
	"testing"
)

// Postmark's webhook records, as its documentation shows them, and what
// each reports for a church whose broadcast stream is "broadcast".
func TestParsePostmark(t *testing.T) {
	change := func(stream, origin, reason string, suppress bool) string {
		return fmt.Sprintf(`{"RecordType":"SubscriptionChange","MessageID":null,"ServerID":123456,"MessageStream":%q,"ChangedAt":"2026-11-25T10:53:34.416071Z",
			"Recipient":"mia@example.org","Origin":%q,"SuppressSending":%v,"SuppressionReason":%q,"Tag":null,"Metadata":{}}`, stream, origin, suppress, reason)
	}
	cases := []struct {
		name, body string
		want       ReportKind // "" is ignored
		broadcast  bool
	}{
		{"a hard bounce", `{"RecordType":"Bounce","MessageStream":"outbound","ID":4323372036854775807,"Type":"HardBounce","TypeCode":1,
			"Name":"Hard bounce","Tag":"event","MessageID":"883953f4-6105-42a2-a16a-77a8eac79483","ServerID":23,"Description":"The server was unable to deliver your message",
			"Details":"Test bounce details","Email":" Mia@Example.org ","From":"office@cloverdale.example","BouncedAt":"2026-11-25T16:33:54.9070259Z",
			"DumpAvailable":true,"Inactive":true,"CanActivate":true,"Subject":"Test subject","Content":"..."}`, HardBounce, false},
		{"a badly formed address (R72)", `{"RecordType":"Bounce","ID":3,"Type":"BadEmailAddress","MessageID":"m","Email":"mia@example.org","BouncedAt":"2026-11-25T16:33:54Z"}`, HardBounce, false},
		{"deactivated by hand (R72)", `{"RecordType":"Bounce","ID":4,"Type":"ManuallyDeactivated","MessageID":"m","Email":"mia@example.org","BouncedAt":"2026-11-25T16:33:54Z"}`, HardBounce, false},
		{"a soft bounce", `{"RecordType":"Bounce","ID":1,"Type":"SoftBounce","MessageID":"m","Email":"mia@example.org","BouncedAt":"2026-11-25T16:33:54Z"}`, "", false},
		{"a transient bounce", `{"RecordType":"Bounce","ID":1,"Type":"Transient","MessageID":"m","Email":"mia@example.org","BouncedAt":"2026-11-25T16:33:54Z"}`, "", false},
		{"a spam complaint", `{"RecordType":"SpamComplaint","MessageStream":"broadcast","ID":42,"Type":"SpamComplaint","TypeCode":512,"Tag":"leaders",
			"MessageID":"00000000-0000-0000-0000-000000000000","Email":"mia@example.org","BouncedAt":"2026-11-25T16:33:54Z","Inactive":true}`, Complaint, true},
		{"a hard bounce on the broadcast stream", `{"RecordType":"Bounce","MessageStream":"broadcast","ID":5,"Type":"HardBounce","MessageID":"m","Email":"mia@example.org","BouncedAt":"2026-11-25T16:33:54Z"}`, HardBounce, true},
		{"a hard bounce on no stream said", `{"RecordType":"Bounce","ID":6,"Type":"HardBounce","MessageID":"m","Email":"mia@example.org","BouncedAt":"2026-11-25T16:33:54Z"}`, HardBounce, false},
		// R103: the person's own unsubscribe on the broadcast stream, and
		// that stream sending to them again.
		{"an unsubscribe on the broadcast stream", `{"RecordType":"SubscriptionChange","MessageID":"883953f4","ServerID":123456,"MessageStream":"broadcast",
			"ChangedAt":"2026-11-25T10:53:34.416071Z","Recipient":"mia@example.org","Origin":"Recipient","SuppressSending":true,
			"SuppressionReason":"ManualSuppression","Tag":"leaders","Metadata":{"a":"b"}}`, BroadcastStopped, true},
		{"the broadcast stream sending again", change("broadcast", "Customer", "", false), Resubscribed, true},
		{"the broadcast stream sending again, from nobody said", change("broadcast", "", "", false), Resubscribed, true},
		{"the transactional stream sending again", change("outbound", "Customer", "", false), Resubscribed, false},
		{"an unsubscribe on a stream the site no longer sends on", change("old-news", "Recipient", "ManualSuppression", true), "", false},
		{"an unsubscribe on no stream", change("", "Recipient", "ManualSuppression", true), "", false},
		// A hard bounce or a complaint is one on either stream; on the
		// broadcast stream it holds only what goes on it (R104).
		{"Postmark's own suppression after a hard bounce", change("outbound", "Recipient", "HardBounce", true), HardBounce, false},
		{"after a hard bounce on the broadcast stream", change("broadcast", "Recipient", "HardBounce", true), HardBounce, true},
		{"Postmark's own suppression after a complaint", change("outbound", "", "SpamComplaint", true), Complaint, false},
		{"after a complaint on the broadcast stream", change("broadcast", "Recipient", "SpamComplaint", true), Complaint, true},
		// R72 on the transactional stream: the church's block is a bounce.
		{"suppressed in Postmark's pages (R72)", change("outbound", "Customer", "ManualSuppression", true), HardBounce, false},
		{"suppressed through the API (R72)", change("outbound", "Admin", "ManualSuppression", true), HardBounce, false},
		{"a manual suppression from nobody said (R72)", change("outbound", "", "ManualSuppression", true), HardBounce, false},
		// R104 on the broadcast stream: any other block is the person's or
		// the church's, and stops announcements and reminders alone.
		{"suppressed in Postmark's pages on the broadcast stream", change("broadcast", "Customer", "ManualSuppression", true), BroadcastBlocked, true},
		{"suppressed through the API on the broadcast stream", change("broadcast", "Admin", "ManualSuppression", true), BroadcastBlocked, true},
		{"a manual suppression on the broadcast stream from nobody said", change("broadcast", "", "ManualSuppression", true), BroadcastBlocked, true},
		{"a block of no reason on the broadcast stream", change("broadcast", "Customer", "", true), BroadcastBlocked, true},
		{"the person's own, of no reason said", change("broadcast", "Recipient", "", true), BroadcastStopped, true},
		{"deactivated by hand on the broadcast stream", `{"RecordType":"Bounce","MessageStream":"broadcast","ID":7,"Type":"ManuallyDeactivated","MessageID":"m","Email":"mia@example.org","BouncedAt":"2026-11-25T16:33:54Z"}`, BroadcastBlocked, true},
		{"a badly formed address on the broadcast stream", `{"RecordType":"Bounce","MessageStream":"broadcast","ID":8,"Type":"BadEmailAddress","MessageID":"m","Email":"mia@example.org","BouncedAt":"2026-11-25T16:33:54Z"}`, HardBounce, true},
		{"a change that says neither", `{"RecordType":"SubscriptionChange","MessageStream":"broadcast","ChangedAt":"2026-11-25T10:53:34Z","Recipient":"mia@example.org"}`, "", false},
		{"a delivery", `{"RecordType":"Delivery","MessageID":"m","Recipient":"mia@example.org","DeliveredAt":"2026-11-25T10:53:34Z"}`, "", false},
		{"an open", `{"RecordType":"Open","MessageID":"m","Recipient":"mia@example.org"}`, "", false},
		{"an unknown type", `{"RecordType":"Hello","Email":"mia@example.org"}`, "", false},
		{"not JSON", `RecordType=Bounce`, "", false},
		{"a list", `[{"RecordType":"Bounce","Type":"HardBounce","Email":"mia@example.org","BouncedAt":"x"}]`, "", false},
		{"no address", `{"RecordType":"Bounce","ID":1,"Type":"HardBounce","MessageID":"m","BouncedAt":"2026-11-25T16:33:54Z"}`, "", false},
		{"two addresses", `{"RecordType":"Bounce","ID":1,"Type":"HardBounce","MessageID":"m","Email":"a@example.org, b@example.org","BouncedAt":"2026-11-25T16:33:54Z"}`, "", false},
		{"no time", `{"RecordType":"Bounce","ID":1,"Type":"HardBounce","MessageID":"m","Email":"mia@example.org"}`, "", false},
		{"a long message id", `{"RecordType":"Bounce","ID":1,"Type":"HardBounce","MessageID":"` + strings.Repeat("m", 65) + `","Email":"mia@example.org","BouncedAt":"x"}`, "", false},
		{"an id that is no number", `{"RecordType":"Bounce","ID":"x","Type":"HardBounce","MessageID":"m","Email":"mia@example.org","BouncedAt":"x"}`, "", false},
	}
	for _, c := range cases {
		r, ok := ParsePostmark([]byte(c.body), "broadcast")
		if ok != (c.want != "") || r.Kind != c.want || r.Broadcast != c.broadcast {
			t.Errorf("%s: %+v %v", c.name, r, ok)
			continue
		}
		if ok && (r.Address != "mia@example.org" || r.Key == "" || strings.Contains(r.Key, "@")) {
			t.Errorf("%s: address %q, key %q", c.name, r.Address, r.Key)
		}
	}
	// A church that gave its broadcast stream another id: that stream is
	// the one whose unsubscribe stops announcements and reminders.
	if r, ok := ParsePostmark([]byte(change("church-news", "Recipient", "ManualSuppression", true)), "church-news"); !ok || r.Kind != BroadcastStopped || !r.Broadcast {
		t.Errorf("another id: %+v %v", r, ok)
	}
	if _, ok := ParsePostmark([]byte(change("broadcast", "Recipient", "ManualSuppression", true)), "church-news"); ok {
		t.Error("an unsubscribe on Postmark's default stream, which this church does not send on, stopped something")
	}
}

// The same record sent again has the same key; another record has
// another, even two changes made in Postmark's pages in the same instant,
// which have no id or message (they differ only by address, which the key
// holds hashed).
func TestPostmarkKeys(t *testing.T) {
	one := `{"RecordType":"Bounce","ID":1,"Type":"HardBounce","MessageID":"m","Email":"mia@example.org","BouncedAt":"2026-11-25T16:33:54Z"}`
	a, _ := ParsePostmark([]byte(one), "broadcast")
	b, _ := ParsePostmark([]byte(one), "broadcast")
	c, _ := ParsePostmark([]byte(strings.Replace(one, `"ID":1`, `"ID":2`, 1)), "broadcast")
	if a.Key != b.Key || a.Key == c.Key {
		t.Fatalf("keys %q %q %q", a.Key, b.Key, c.Key)
	}
	page := `{"RecordType":"SubscriptionChange","ChangedAt":"2026-11-25T10:53:34Z","Recipient":"mia@example.org","Origin":"Customer","SuppressSending":false}`
	d, _ := ParsePostmark([]byte(page), "broadcast")
	e, _ := ParsePostmark([]byte(strings.Replace(page, "mia@", "bo@", 1)), "broadcast")
	if d.Key == e.Key || strings.Contains(d.Key, "mia") {
		t.Fatalf("keys %q %q", d.Key, e.Key)
	}
}

// An optional email carries its kind to Postmark as its tag; required mail
// carries none, and a tag that is not a kind is refused.
func TestOptionalEmailIsTagged(t *testing.T) {
	m, err := Email{Church: "c", Subject: "s", Optional: &Optional{Kind: "leaders", Unsubscribe: "https://example.org/u/x"}}.Message("https://church.example.org", "pat@example.org")
	if err != nil || m.Tag != "leaders" {
		t.Fatalf("%q %v", m.Tag, err)
	}
	if m, _ := (Email{Church: "c", Subject: "s"}).Message("https://church.example.org", "pat@example.org"); m.Tag != "" {
		t.Fatalf("required mail tagged %q", m.Tag)
	}
	if err := check(Message{To: "pat@example.org", Tag: "x\r\ny"}); err == nil {
		t.Fatal("a tag with a line break")
	}
}
