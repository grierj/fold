package mail

import (
	"strings"
	"testing"
)

// Postmark's webhook records, as its documentation shows them, and what
// each reports.
func TestParsePostmark(t *testing.T) {
	cases := []struct {
		name, body string
		want       ReportKind // "" is ignored
		tag        string
	}{
		{"a hard bounce", `{"RecordType":"Bounce","MessageStream":"outbound","ID":4323372036854775807,"Type":"HardBounce","TypeCode":1,
			"Name":"Hard bounce","Tag":"event","MessageID":"883953f4-6105-42a2-a16a-77a8eac79483","ServerID":23,"Description":"The server was unable to deliver your message",
			"Details":"Test bounce details","Email":" Mia@Example.org ","From":"office@cloverdale.example","BouncedAt":"2026-11-25T16:33:54.9070259Z",
			"DumpAvailable":true,"Inactive":true,"CanActivate":true,"Subject":"Test subject","Content":"..."}`, HardBounce, "event"},
		{"a badly formed address (R72)", `{"RecordType":"Bounce","ID":3,"Type":"BadEmailAddress","MessageID":"m","Email":"mia@example.org","BouncedAt":"2026-11-25T16:33:54Z"}`, HardBounce, ""},
		{"deactivated by hand (R72)", `{"RecordType":"Bounce","ID":4,"Type":"ManuallyDeactivated","MessageID":"m","Email":"mia@example.org","BouncedAt":"2026-11-25T16:33:54Z"}`, HardBounce, ""},
		{"a soft bounce", `{"RecordType":"Bounce","ID":1,"Type":"SoftBounce","MessageID":"m","Email":"mia@example.org","BouncedAt":"2026-11-25T16:33:54Z"}`, "", ""},
		{"a transient bounce", `{"RecordType":"Bounce","ID":1,"Type":"Transient","MessageID":"m","Email":"mia@example.org","BouncedAt":"2026-11-25T16:33:54Z"}`, "", ""},
		{"a spam complaint", `{"RecordType":"SpamComplaint","MessageStream":"broadcast","ID":42,"Type":"SpamComplaint","TypeCode":512,"Tag":"leaders",
			"MessageID":"00000000-0000-0000-0000-000000000000","Email":"mia@example.org","BouncedAt":"2026-11-25T16:33:54Z","Inactive":true}`, Complaint, "leaders"},
		{"an unsubscribe on a broadcast stream", `{"RecordType":"SubscriptionChange","MessageID":"883953f4","ServerID":123456,"MessageStream":"broadcast",
			"ChangedAt":"2026-11-25T10:53:34.416071Z","Recipient":"mia@example.org","Origin":"Recipient","SuppressSending":true,
			"SuppressionReason":"ManualSuppression","Tag":"event","Metadata":{"a":"b"}}`, Unsubscribed, "event"},
		{"Postmark's own suppression after a hard bounce", `{"RecordType":"SubscriptionChange","MessageID":"m","ChangedAt":"2026-11-25T10:53:34Z",
			"Recipient":"mia@example.org","Origin":"Recipient","SuppressSending":true,"SuppressionReason":"HardBounce"}`, HardBounce, ""},
		{"Postmark's own suppression after a complaint", `{"RecordType":"SubscriptionChange","MessageID":"m","ChangedAt":"2026-11-25T10:53:34Z",
			"Recipient":"mia@example.org","SuppressSending":true,"SuppressionReason":"SpamComplaint"}`, Complaint, ""},
		{"suppressed in Postmark's pages (R72)", `{"RecordType":"SubscriptionChange","MessageID":"","ChangedAt":"2026-11-25T10:53:34Z",
			"Recipient":"mia@example.org","Origin":"Customer","SuppressSending":true,"SuppressionReason":"ManualSuppression","Tag":"event"}`, HardBounce, "event"},
		{"suppressed through the API", `{"RecordType":"SubscriptionChange","ChangedAt":"2026-11-25T10:53:34Z","Recipient":"mia@example.org","Origin":"Admin",
			"SuppressSending":true,"SuppressionReason":"ManualSuppression"}`, HardBounce, ""},
		{"a manual suppression from nobody said", `{"RecordType":"SubscriptionChange","ChangedAt":"2026-11-25T10:53:34Z","Recipient":"mia@example.org",
			"SuppressSending":true,"SuppressionReason":"ManualSuppression"}`, HardBounce, ""},
		{"sending again", `{"RecordType":"SubscriptionChange","ChangedAt":"2026-11-25T10:53:34Z","Recipient":"mia@example.org","Origin":"Customer","SuppressSending":false}`, Resubscribed, ""},
		{"a change that says neither", `{"RecordType":"SubscriptionChange","ChangedAt":"2026-11-25T10:53:34Z","Recipient":"mia@example.org"}`, "", ""},
		{"a delivery", `{"RecordType":"Delivery","MessageID":"m","Recipient":"mia@example.org","DeliveredAt":"2026-11-25T10:53:34Z"}`, "", ""},
		{"an open", `{"RecordType":"Open","MessageID":"m","Recipient":"mia@example.org"}`, "", ""},
		{"an unknown type", `{"RecordType":"Hello","Email":"mia@example.org"}`, "", ""},
		{"not JSON", `RecordType=Bounce`, "", ""},
		{"a list", `[{"RecordType":"Bounce","Type":"HardBounce","Email":"mia@example.org","BouncedAt":"x"}]`, "", ""},
		{"no address", `{"RecordType":"Bounce","ID":1,"Type":"HardBounce","MessageID":"m","BouncedAt":"2026-11-25T16:33:54Z"}`, "", ""},
		{"two addresses", `{"RecordType":"Bounce","ID":1,"Type":"HardBounce","MessageID":"m","Email":"a@example.org, b@example.org","BouncedAt":"2026-11-25T16:33:54Z"}`, "", ""},
		{"no time", `{"RecordType":"Bounce","ID":1,"Type":"HardBounce","MessageID":"m","Email":"mia@example.org"}`, "", ""},
		{"a long message id", `{"RecordType":"Bounce","ID":1,"Type":"HardBounce","MessageID":"` + strings.Repeat("m", 65) + `","Email":"mia@example.org","BouncedAt":"x"}`, "", ""},
		{"an id that is no number", `{"RecordType":"Bounce","ID":"x","Type":"HardBounce","MessageID":"m","Email":"mia@example.org","BouncedAt":"x"}`, "", ""},
	}
	for _, c := range cases {
		r, ok := ParsePostmark([]byte(c.body))
		if ok != (c.want != "") || r.Kind != c.want || r.Tag != c.tag {
			t.Errorf("%s: %+v %v", c.name, r, ok)
			continue
		}
		if ok && (r.Address != "mia@example.org" || r.Key == "" || strings.Contains(r.Key, "@")) {
			t.Errorf("%s: address %q, key %q", c.name, r.Address, r.Key)
		}
	}
}

// The same record sent again has the same key; another record has
// another, even two changes made in Postmark's pages in the same instant,
// which have no id or message (they differ only by address, which the key
// holds hashed).
func TestPostmarkKeys(t *testing.T) {
	one := `{"RecordType":"Bounce","ID":1,"Type":"HardBounce","MessageID":"m","Email":"mia@example.org","BouncedAt":"2026-11-25T16:33:54Z"}`
	a, _ := ParsePostmark([]byte(one))
	b, _ := ParsePostmark([]byte(one))
	c, _ := ParsePostmark([]byte(strings.Replace(one, `"ID":1`, `"ID":2`, 1)))
	if a.Key != b.Key || a.Key == c.Key {
		t.Fatalf("keys %q %q %q", a.Key, b.Key, c.Key)
	}
	page := `{"RecordType":"SubscriptionChange","ChangedAt":"2026-11-25T10:53:34Z","Recipient":"mia@example.org","Origin":"Customer","SuppressSending":false}`
	d, _ := ParsePostmark([]byte(page))
	e, _ := ParsePostmark([]byte(strings.Replace(page, "mia@", "bo@", 1)))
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
