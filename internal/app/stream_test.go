package app_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"fold/internal/app"
	"fold/internal/testenv"
)

// fakeStream is Postmark's message stream API, answering with handling,
// or failing when handling is "".
type fakeStream struct {
	mu       sync.Mutex
	handling string
	calls    int
}

func (f *fakeStream) set(handling string) { f.mu.Lock(); f.handling = handling; f.mu.Unlock() }
func (f *fakeStream) count() int          { f.mu.Lock(); defer f.mu.Unlock(); return f.calls }

func (f *fakeStream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	switch {
	case r.Method != http.MethodGet || r.URL.Path != "/message-streams/broadcast" || r.Header.Get("X-Postmark-Server-Token") != "pm-token":
		w.WriteHeader(http.StatusUnprocessableEntity)
	case f.handling == "":
		w.WriteHeader(http.StatusInternalServerError)
	default:
		fmt.Fprintf(w, `{"ID":"broadcast","SubscriptionManagementConfiguration":{"UnsubscribeHandlingType":%q}}`, f.handling)
	}
}

// R102: with Postmark, setup's sent page and the admin's settings read the
// broadcast stream's unsubscribe handling and say plainly what to change.
// "None" says nothing; a check that fails warns and stops nothing; a church
// on another mail service is never checked.
func TestBroadcastStreamCheck(t *testing.T) {
	pm := &fakeStream{handling: "Postmark"}
	srv := httptest.NewServer(pm)
	defer srv.Close()
	s := newSiteOn(t, testenv.New(t), func(c *app.Config) { c.PostmarkAPI = srv.URL })
	b := s.browser()
	b.unlock()
	// No job runs while Postmark is the provider: the test message would go
	// to the real Postmark.
	form := setupForm("pat@cloverdale.example")
	form.Set("provider", "postmark")
	form.Set("postmark_token", "pm-token")
	if r := b.post("/setup", "/setup", form); r.status != http.StatusSeeOther {
		t.Fatalf("setup with Postmark: %d", r.status)
	}
	const fix = "In Postmark, open the broadcast stream&#39;s Settings, and set Unsubscribe handling to None, so Fold&#39;s own unsubscribe link is used."
	if r := b.get("/setup/sent"); !strings.Contains(r.body, "Postmark&#39;s own unsubscribe link is on") || !strings.Contains(r.body, fix) {
		t.Fatal("setup doesn't say to set the stream's unsubscribe handling to None")
	}
	calls := pm.count()
	if r := b.get("/setup/status"); r.status != http.StatusOK || pm.count() != calls || strings.Contains(r.body, "Unsubscribe handling") {
		t.Fatal("the polled status asks Postmark again")
	}
	pm.set("None")
	if r := b.get("/setup/sent"); strings.Contains(r.body, "Unsubscribe handling") {
		t.Fatal("a stream set to None still warns")
	}
	pm.set("")
	if r := b.get("/setup/sent"); r.status != http.StatusOK || !strings.Contains(r.body, "The broadcast stream could not be checked") || !strings.Contains(r.body, fix) {
		t.Fatal("a failed check doesn't warn")
	}

	// Sent again on the outbox, the saved token stays; nothing is checked.
	calls = pm.count()
	if r := b.post("/setup?edit=1", "/setup", setupForm("pat@cloverdale.example")); r.status != http.StatusSeeOther {
		t.Fatalf("setup with the outbox: %d", r.status)
	}
	if r := b.get("/setup/sent"); pm.count() != calls || strings.Contains(r.body, "Unsubscribe handling") {
		t.Fatal("a church off Postmark is checked")
	}
	s.work()
	b.post("/signin", "/l/"+s.linkIn("pat@cloverdale.example"), nil)
	b.setUpSecondFactor("pat@cloverdale.example")
	if r := b.get("/admin/settings"); pm.count() != calls || strings.Contains(r.body, "Unsubscribe handling") {
		t.Fatal("the settings of a church off Postmark are checked")
	}
	s.Writer.Exec(`UPDATE settings SET value = 'postmark' WHERE key = 'mail.provider'`)
	pm.set("Custom")
	if r := b.get("/admin/settings"); !strings.Contains(r.body, "Postmark&#39;s own unsubscribe link is on") || !strings.Contains(r.body, fix) {
		t.Fatal("the admin's settings don't say to set the stream to None")
	}
	pm.set("None")
	if r := b.get("/admin/settings"); strings.Contains(r.body, "Unsubscribe handling") {
		t.Fatal("the admin's settings warn about a stream set to None")
	}
	pm.set("")
	if r := b.get("/admin/settings"); r.status != http.StatusOK || !strings.Contains(r.body, "The broadcast stream could not be checked") {
		t.Fatal("the admin's settings don't warn when the check fails")
	}
}
