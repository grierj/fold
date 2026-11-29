package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestHeadersCannotBeInjected(t *testing.T) {
	if got := fromHeader("a@example.org", "Pat\r\nBcc: x@evil.test"); strings.ContainsAny(got, "\r\n") {
		t.Fatalf("From header %q", got)
	}
	if oneLine("a\r\nb") != "a  b" {
		t.Fatal("oneLine")
	}
	for _, bad := range []string{"", "a@b", "a@b.org, c@d.org", "Pat <a@b.org>", "a@b.org\r\nBcc: x@y.org",
		"erased-abc@erased.invalid", "pat@Example.INVALID"} { // an erased person's placeholder, and its domain
		if ValidAddress(bad) {
			t.Errorf("ValidAddress(%q)", bad)
		}
	}
	if !ValidAddress("pat@example.org") {
		t.Error("a plain address")
	}
}

func TestLayoutEscapes(t *testing.T) {
	_, html, err := Email{Church: "<script>x</script>", Subject: "s", Before: []string{"<b>hi</b>"},
		Button: &Button{Label: "Go", URL: "https://example.org/l/abc"}}.Render("https://church.example.org")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(html, "<script>") || strings.Contains(html, "<b>hi") {
		t.Fatal("layout did not escape")
	}
	if !strings.Contains(html, `href="https://example.org/l/abc"`) {
		t.Fatal("button link missing")
	}
}

func TestPostmark(t *testing.T) {
	var got postmarkEmail
	var token string
	var raw []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token = r.Header.Get("X-Postmark-Server-Token")
		raw, _ = io.ReadAll(r.Body)
		json.Unmarshal(raw, &got)
		if got.To == "bad@example.org" {
			w.WriteHeader(422)
			w.Write([]byte(`{"ErrorCode":406,"Message":"Inactive recipient"}`))
			return
		}
		w.Write([]byte(`{"ErrorCode":0,"MessageID":"pm-1"}`))
	}))
	defer srv.Close()
	p := NewPostmark("tok", "office@example.org", "")
	p.API = srv.URL
	id, err := p.Send(context.Background(), Message{To: "pat@example.org", Subject: "Hi\nthere", Text: "x", FromName: "Cloverdale"})
	if err != nil || id != "pm-1" || token != "tok" || got.Subject != "Hi there" || got.From != `"Cloverdale" <office@example.org>` {
		t.Fatalf("send: %v %q %q %+v", err, id, token, got)
	}
	// No tracking, whatever the account's defaults.
	if !bytes.Contains(raw, []byte(`"TrackOpens":false`)) || !bytes.Contains(raw, []byte(`"TrackLinks":"None"`)) {
		t.Fatalf("the request asks for tracking: %s", raw)
	}
	_, err = p.Send(context.Background(), Message{To: "bad@example.org", Subject: "s", Text: "x"})
	if !IsPermanent(err) {
		t.Fatalf("422 should be permanent: %v", err)
	}
}

func TestSMTPRefusesPlaintext(t *testing.T) {
	srv := fakeSMTP(t, false)
	msg := Message{To: "pat@example.org", Subject: "s", Text: "x"}
	// "localhost." reaches the fake on loopback but is not the loopback
	// exception, so it stands for any outside server without STARTTLS.
	remote := &SMTP{Host: "localhost.", Port: srv.port, From: "office@example.org"}
	_, err := remote.Send(context.Background(), msg)
	if err == nil || !IsPermanent(err) || !strings.Contains(err.Error(), "encryption") {
		t.Fatalf("a server without STARTTLS: %v", err)
	}
	local := &SMTP{Host: "127.0.0.1", Port: srv.port, From: "office@example.org"}
	if _, err := local.Send(context.Background(), msg); err != nil {
		t.Fatalf("a mail catcher on loopback: %v", err)
	}
	if !loopback("localhost") || loopback("mail.example.org") || loopback("10.0.0.1") {
		t.Fatal("loopback")
	}
}

func TestOutboxFail(t *testing.T) {
	o := &Outbox{Fail: errors.New("down")}
	if _, err := o.Send(context.Background(), Message{To: "pat@example.org"}); err == nil {
		t.Fatal("Fail ignored")
	}
}

// RFC 8058 and DEC-130: optional mail carries both unsubscribe headers, and
// Reply-To when the church set one; required mail carries none of them.
// Each is checked before it can become a header.
func TestOptionalMailHeaders(t *testing.T) {
	srv := fakeSMTP(t, false)
	local := &SMTP{Host: "127.0.0.1", Port: srv.port, From: "office@example.org"}
	optional := Message{To: "pat@example.org", Subject: "s", Text: "x", ReplyTo: "office@example.org", Unsubscribe: "https://church.example/u/abc"}
	if _, err := local.Send(context.Background(), optional); err != nil {
		t.Fatal(err)
	}
	head, _, _ := strings.Cut(<-srv.msgs, "\r\n\r\n")
	for _, want := range []string{"\r\nReply-To: office@example.org\r\n", "\r\nList-Unsubscribe: <https://church.example/u/abc>\r\n", "\r\nList-Unsubscribe-Post: List-Unsubscribe=One-Click\r\n"} {
		if !strings.Contains(head, want) {
			t.Errorf("no %q in\n%s", want, head)
		}
	}
	if _, err := local.Send(context.Background(), Message{To: "pat@example.org", Subject: "s", Text: "x"}); err != nil {
		t.Fatal(err)
	}
	if head, _, _ := strings.Cut(<-srv.msgs, "\r\n\r\n"); strings.Contains(head, "Unsubscribe") || strings.Contains(head, "Reply-To") {
		t.Errorf("required mail has optional headers:\n%s", head)
	}

	var got postmarkEmail
	pm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = postmarkEmail{}
		json.NewDecoder(r.Body).Decode(&got)
		w.Write([]byte(`{"ErrorCode":0,"MessageID":"pm-1"}`))
	}))
	defer pm.Close()
	p := NewPostmark("tok", "office@example.org", "")
	p.API = pm.URL
	if _, err := p.Send(context.Background(), optional); err != nil {
		t.Fatal(err)
	}
	if got.ReplyTo != "office@example.org" || len(got.Headers) != 2 || got.Headers[0] != (postmarkHeader{"List-Unsubscribe", "<https://church.example/u/abc>"}) ||
		got.Headers[1] != (postmarkHeader{"List-Unsubscribe-Post", "List-Unsubscribe=One-Click"}) {
		t.Fatalf("Postmark got %+v", got)
	}
	p.Send(context.Background(), Message{To: "pat@example.org", Subject: "s", Text: "x"})
	if got.ReplyTo != "" || got.Headers != nil {
		t.Fatalf("required mail to Postmark: %+v", got)
	}

	o := &Outbox{}
	for _, bad := range []Message{
		{To: "pat@example.org", ReplyTo: "office@example.org\r\nBcc: x@evil.test"},
		{To: "pat@example.org", ReplyTo: "Office <office@example.org>"},
		{To: "pat@example.org", Unsubscribe: "https://church.example/u/abc\r\nBcc: x@evil.test"},
		{To: "pat@example.org", Unsubscribe: "https://church.example/u/a>b"},
		{To: "pat@example.org", Unsubscribe: "javascript:alert(1)"},
		{To: "pat@example.org", Unsubscribe: "https://church.example/u/ abc"},
	} {
		if _, err := o.Send(context.Background(), bad); !IsPermanent(err) {
			t.Errorf("sent %+v: %v", bad, err)
		}
	}
}

// DEC-114, DEC-116: the foot of optional email says why it came, links to
// turn that kind off and to the settings, and gives the church's address,
// escaped; the message carries the link for its headers.
func TestOptionalFooter(t *testing.T) {
	e := Email{Church: "Grace", Subject: "s", Before: []string{"Hi"}, Footer: "Sent by Grace.",
		Optional: &Optional{Why: "You're getting this because group updates are on in your email settings.", Off: "Turn off group updates",
			Unsubscribe: "https://church.example/u/abc", Settings: "https://church.example/email", Address: "1 Main St <b>"}}
	m, err := e.Message("https://church.example.org", "pat@example.org")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"group updates are on", "Turn off group updates: https://church.example/u/abc", "Email settings: https://church.example/email", "1 Main St <b>"} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("the text lacks %q", want)
		}
	}
	if !strings.Contains(m.HTML, `href="https://church.example/u/abc"`) || !strings.Contains(m.HTML, "1 Main St &lt;b&gt;") || m.Unsubscribe != "https://church.example/u/abc" {
		t.Fatalf("the HTML or headers: %q %q", m.HTML, m.Unsubscribe)
	}
	e.Optional = nil
	if m, _ := e.Message("https://church.example.org", "pat@example.org"); m.Unsubscribe != "" || strings.Contains(m.Text, "Email settings") {
		t.Fatal("required mail has the optional foot")
	}
}

// R78: every email's foot links the church's privacy and terms pages, by
// the site's own address, optional email and required alike.
func TestFooterLinksLegalPages(t *testing.T) {
	optional := &Optional{Kind: "groups", Unsubscribe: "https://church.example.org/u/abc", Settings: "https://church.example.org/email"}
	for _, o := range []*Optional{nil, optional} {
		m, err := Email{Church: "Grace", Subject: "s", Footer: "Sent by Grace.", Optional: o}.Message("https://church.example.org", "pat@example.org")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(m.Text, "Privacy: https://church.example.org/privacy\nTerms: https://church.example.org/terms\n") ||
			!strings.Contains(m.HTML, `<a href="https://church.example.org/privacy" style="color:#57534e;">Privacy</a>`) ||
			!strings.Contains(m.HTML, `<a href="https://church.example.org/terms" style="color:#57534e;">Terms</a>`) {
			t.Errorf("optional %v: the foot lacks the links:\n%s\n%s", o != nil, m.Text, m.HTML)
		}
	}
}

// R67: announcements and reminders go on Postmark's broadcast stream, by
// the name the church set or Postmark's default; everything else on the
// transactional stream.
func TestPostmarkStreams(t *testing.T) {
	var got postmarkEmail
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
		w.Write([]byte(`{"ErrorCode":0,"MessageID":"pm-1"}`))
	}))
	defer srv.Close()
	for _, c := range []struct {
		name      string
		broadcast bool
		want      string
	}{{"", false, "outbound"}, {"", true, "broadcast"}, {"church-news", true, "church-news"}, {"church-news", false, "outbound"}} {
		p := NewPostmark("tok", "office@example.org", c.name)
		p.API = srv.URL
		if _, err := p.Send(context.Background(), Message{To: "pat@example.org", Subject: "s", Text: "x", Broadcast: c.broadcast}); err != nil || got.MessageStream != c.want {
			t.Errorf("%+v: stream %q, %v", c, got.MessageStream, err)
		}
	}
	// An optional email's kind goes as its tag.
	p := NewPostmark("tok", "office@example.org", "")
	p.API = srv.URL
	if _, err := p.Send(context.Background(), Message{To: "pat@example.org", Subject: "s", Text: "x", Tag: "event"}); err != nil || got.Tag != "event" {
		t.Errorf("tag %q, %v", got.Tag, err)
	}
}

// R103: lifting a stop is one POST to the broadcast stream's own
// suppressions, by its id, with the server token and the one address.
// Deleted is success, as Postmark answers too for an address it was not
// stopping; any other answer is checked against the stream's list of
// stops, so an address not on it is success too, and one on it a refusal.
// Only Postmark's limit, its own errors and not reaching it are worth
// trying again. No error names the address.
func TestUnsuppress(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	deleted, dump, dumpStatus := `{"Suppressions":[{"EmailAddress":"pat@example.org","Status":"Deleted","Message":null}]}`, `{"Suppressions":[]}`, http.StatusOK
	status, drop := http.StatusOK, false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery+" "+r.Header.Get("X-Postmark-Server-Token")+" "+string(b))
		mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/dump") {
			if drop {
				c, _, _ := w.(http.Hijacker).Hijack()
				c.Close()
				return
			}
			w.WriteHeader(dumpStatus)
			w.Write([]byte(dump))
			return
		}
		w.WriteHeader(status)
		w.Write([]byte(deleted))
	}))
	defer srv.Close()
	p := NewPostmark("tok", "office@example.org", "church-news")
	p.API = srv.URL
	if err := p.Unsuppress(context.Background(), "pat@example.org"); err != nil || len(seen) != 1 ||
		seen[0] != `POST /message-streams/church-news/suppressions/delete? tok {"Suppressions":[{"EmailAddress":"pat@example.org"}]}` {
		t.Fatalf("%v: %q", err, seen)
	}
	failed := `{"Suppressions":[{"EmailAddress":"pat@example.org","Status":"Failed","Message":"You do not have the required authority to change this suppression."}]}`
	listed := `{"Suppressions":[{"EmailAddress":"Pat@Example.org","SuppressionReason":"SpamComplaint","Origin":"Recipient","CreatedAt":"2026-11-25T10:53:34Z"}]}`
	others := `{"Suppressions":[{"EmailAddress":"bo@example.org","SuppressionReason":"ManualSuppression","Origin":"Recipient","CreatedAt":"2026-11-25T10:53:34Z"}]}`
	for _, c := range []struct {
		name, deleted string
		status        int
		dump          string
		dumpStatus    int
		drop          bool
		ok, permanent bool
	}{
		{"failed, and still on the list", failed, http.StatusOK, listed, http.StatusOK, false, false, true},
		{"failed, and not on the list", failed, http.StatusOK, `{"Suppressions":[]}`, http.StatusOK, false, true, false},
		{"failed, and only others on the list", failed, http.StatusOK, others, http.StatusOK, false, true, false},
		{"no answer for it, and not on the list", `{"Suppressions":[]}`, http.StatusOK, `{"Suppressions":[]}`, http.StatusOK, false, true, false},
		{"an unreadable answer, and on the list", `not json`, http.StatusOK, listed, http.StatusOK, false, false, true},
		{"failed, and the list unreadable", failed, http.StatusOK, `not json`, http.StatusOK, false, false, false},
		{"failed, and the list down", failed, http.StatusOK, ``, http.StatusServiceUnavailable, false, false, false},
		{"failed, and the list not reached", failed, http.StatusOK, ``, http.StatusOK, true, false, false},
		{"a bad token", `{"ErrorCode":10,"Message":"Bad or missing Server API token."}`, http.StatusUnauthorized, ``, 0, false, false, true},
		{"no such stream", `{"ErrorCode":1226,"Message":"The message stream for the provided 'ID' was not found."}`, http.StatusUnprocessableEntity, ``, 0, false, false, true},
		{"a redirect", ``, http.StatusFound, ``, 0, false, false, true},
		{"Postmark's limit", ``, http.StatusTooManyRequests, ``, 0, false, false, false},
		{"Postmark down", ``, http.StatusInternalServerError, ``, 0, false, false, false},
	} {
		mu.Lock()
		deleted, status, dump, dumpStatus, drop, seen = c.deleted, c.status, c.dump, c.dumpStatus, c.drop, nil
		mu.Unlock()
		err := p.Unsuppress(context.Background(), "pat@example.org")
		if (err == nil) != c.ok || (err != nil && IsPermanent(err) != c.permanent) {
			t.Errorf("%s: %v", c.name, err)
		}
		if err != nil && (strings.Contains(err.Error(), "pat") || strings.Contains(err.Error(), "authority")) {
			t.Errorf("%s: the error names the address or Postmark's words: %v", c.name, err)
		}
		// Go's client may send a GET again on a connection that closed.
		if c.dumpStatus != 0 && (len(seen) < 2 || seen[1] != "GET /message-streams/church-news/suppressions/dump?EmailAddress=pat%40example.org tok ") {
			t.Errorf("%s: asked %q", c.name, seen)
		}
	}
}

// An announcement's From name is "author via church", both names people
// typed: a line break in either, or in the subject, adds no header.
func TestAnnouncementHeadersCannotBeInjected(t *testing.T) {
	srv := fakeSMTP(t, false)
	local := &SMTP{Host: "127.0.0.1", Port: srv.port, From: "office@example.org"}
	m := Message{To: "pat@example.org", Subject: "Hi\r\nBcc: a@evil.test", Text: "x", FromName: "Mel\r\nBcc: b@evil.test via Grace\nX-Evil: 1"}
	if _, err := local.Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	head, _, _ := strings.Cut(<-srv.msgs, "\r\n\r\n")
	if strings.Contains(head, "\r\nBcc:") || strings.Contains(head, "\r\nX-Evil:") || strings.Contains(head, "evil.test") && !strings.Contains(head, "From: ") {
		t.Fatalf("headers:\n%s", head)
	}
	for _, line := range strings.Split(head, "\r\n") {
		if strings.HasPrefix(line, "Bcc") || strings.HasPrefix(line, "X-Evil") {
			t.Fatalf("an injected header: %q", line)
		}
	}
}
