package app_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// The privacy and terms pages are for anyone, signed in, a guest or neither.
// Until an admin edits one, it is the template, filled in with the church's name
// and where replies go, never the office's address, dated no earlier than its
// words and moving with what fills it in.
func TestLegalPagesShowTheTemplate(t *testing.T) {
	s := newSite(t)
	if r := s.browser().get("/privacy"); r.status != http.StatusSeeOther || r.header.Get("Location") != "/setup" {
		t.Fatalf("before setup: %d %s", r.status, r.header.Get("Location"))
	}
	s.Clock.Advance(16 * 24 * time.Hour) // December 11
	admin := s.finishSetup()
	stranger := s.browser()
	for path, want := range map[string]string{
		"/privacy": "Cloverdale Church of God runs this site for its groups and events. This page says what the site keeps",
		"/terms":   "Cloverdale Church of God runs this site for its groups and events. These are the few things",
	} {
		r := stranger.get(path)
		if r.status != http.StatusOK || !strings.Contains(r.body, want) || !strings.Contains(r.body, "Last updated December 16, 2026") ||
			!strings.Contains(r.body, "Write to the church office with any question") || !strings.Contains(r.body, "It isn&#39;t legal advice.") {
			t.Fatalf("%s signed out: %d %s", path, r.status, between(r.body, "<main", "</main>"))
		}
	}
	if r := between(stranger.get("/privacy").body, "<main", "</main>"); !strings.Contains(r, "for up to 14 days") || strings.Contains(r, "{") {
		t.Fatalf("the template is not filled in: %s", r)
	}
	s.office("office@cloverdale.example")
	s.Clock.Advance(6 * 24 * time.Hour) // December 17
	admin.post("/admin/settings", "/admin/settings", url.Values{"reply_to": {"replies@cloverdale.example"}})
	for _, path := range []string{"/privacy", "/terms"} {
		r := stranger.get(path)
		if !strings.Contains(r.body, "Write to replies@cloverdale.example with any question") || !strings.Contains(r.body, "Last updated December 17, 2026") {
			t.Errorf("%s doesn't name where replies go, from that day", path)
		}
		if strings.Contains(r.body, "office@cloverdale.example") {
			t.Errorf("%s shows the office's address", path)
		}
	}
}

func TestGuestsReadTheLegalPages(t *testing.T) {
	s, _, _, date := publicDate(t, "")
	g := s.guestGoing(date, "Gina Guest", "gina@example.org")
	for _, path := range []string{"/privacy", "/terms"} {
		if r := g.get(path); r.status != http.StatusOK || !strings.Contains(r.body, "Gina Guest, guest") || !strings.Contains(r.body, "It isn&#39;t legal advice.") {
			t.Fatalf("%s as a guest: %d", path, r.status)
		}
	}
}

func legalForm(text string) url.Values { return url.Values{"text": {text}} }

// An admin edits a page as plain text with links. Everything is escaped and only
// http and https addresses become links; the length and control-character limits
// hold; the audit row says the page changed and never what it says; using the
// template again puts it back.
func TestAdminEditsALegalPage(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	for _, path := range []string{"/admin/pages/privacy", "/admin/pages/privacy/reset"} {
		if r := mia.post("/profile", path, legalForm("Taken over")); r.status != http.StatusNotFound {
			t.Fatalf("a member posted %s: %d", path, r.status)
		}
	}
	if r := mia.get("/admin/pages/privacy"); r.status != http.StatusNotFound {
		t.Fatalf("a member opened the form: %d", r.status)
	}
	if r := admin.get("/admin/pages/nothing"); r.status != http.StatusNotFound {
		t.Fatalf("a page that isn't one: %d", r.status)
	}
	if r := admin.get("/admin/settings"); !strings.Contains(r.body, `href="/admin/pages/privacy"`) || !strings.Contains(r.body, `href="/admin/pages/terms"`) {
		t.Fatal("settings doesn't lead to the pages")
	}
	form := admin.get("/admin/pages/privacy")
	if !strings.Contains(form.body, "This is the template") || !strings.Contains(form.body, "Cloverdale Church of God runs this site") ||
		!strings.Contains(form.body, `maxlength="20000"`) || strings.Contains(form.body, "Use the template again") {
		t.Fatalf("the form: %s", between(form.body, "<main", "</main>"))
	}

	refused := map[string]string{
		"   \r\n ":                 "Write the page, or use the template again.",
		strings.Repeat("x", 20001): "Keep the page to 20,000 characters or fewer.",
		"Our \x00 page":            "characters that can&#39;t be shown",
		"Our \x1b[31m page":        "characters that can&#39;t be shown",
		"Our\rpage":                "characters that can&#39;t be shown",
		"Our \u2028 page":          "characters that can&#39;t be shown",
		"Our \u0085 page":          "characters that can&#39;t be shown",
		"Our \xff page":            "characters that can&#39;t be shown",
	}
	for text, want := range refused {
		if r := admin.post("/admin/pages/privacy", "/admin/pages/privacy", legalForm(text)); r.status != http.StatusUnprocessableEntity || !strings.Contains(r.body, want) {
			t.Errorf("%.20q: %d", text, r.status)
		}
	}
	if s.setting("page.privacy") != "" || s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'settings.page'`) != 0 {
		t.Fatal("a refused page was saved")
	}
	if r := admin.post("/admin/pages/privacy", "/admin/pages/privacy", legalForm(strings.Repeat("x", 20000))); r.status != http.StatusSeeOther {
		t.Fatalf("20,000 characters: %d", r.status)
	}

	s.Clock.Advance(5 * 24 * time.Hour) // November 30, within the session's week
	text := "Our privacy\r\n\r\nWe keep <script>alert(1)</script> nothing.\r\nSee https://example.org/a?b=1&c=2. Or javascript:alert(1)\r\n\tand ftp://example.org/x."
	r := admin.post("/admin/pages/privacy", "/admin/pages/privacy", legalForm(text))
	if r.status != http.StatusSeeOther || r.header.Get("Location") != "/admin/pages/privacy?done=saved" {
		t.Fatalf("save: %d %s", r.status, between(r.body, "<main", "</main>"))
	}
	if got := s.setting("page.privacy"); strings.Contains(got, "\r") || !strings.HasPrefix(got, "Our privacy\n\nWe keep") {
		t.Fatalf("stored as %q", got)
	}
	if r := admin.get("/admin/pages/privacy?done=saved"); !strings.Contains(r.body, "Saved.") || strings.Contains(r.body, "This is the template") ||
		!strings.Contains(r.body, "Use the template again") || !strings.Contains(r.body, "We keep &lt;script&gt;") {
		t.Fatal("the form after saving")
	}
	page := s.browser().get("/privacy")
	body := between(page.body, "<main", "</main>")
	for _, want := range []string{"Last updated November 30, 2026", "<p>Our privacy</p>", "We keep &lt;script&gt;alert(1)&lt;/script&gt; nothing.<br>See ",
		`<a href="https://example.org/a?b=1&amp;c=2" rel="noopener noreferrer">https://example.org/a?b=1&amp;c=2</a>. Or javascript:alert(1)<br>`, "ftp://example.org/x."} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "<script>") || strings.Contains(body, `href="javascript`) || strings.Contains(body, `href="ftp`) || strings.Count(body, "<a ") != 1 {
		t.Fatalf("markup or a link that isn't http got through:\n%s", body)
	}
	if strings.Contains(s.browser().get("/terms").body, "We keep") {
		t.Fatal("the terms page changed too")
	}

	s.Clock.Advance(4 * 24 * time.Hour) // December 4
	if r := admin.post("/admin/pages/privacy", "/admin/pages/privacy/reset", nil); r.status != http.StatusSeeOther || r.header.Get("Location") != "/admin/pages/privacy?done=template" {
		t.Fatalf("reset: %d", r.status)
	}
	if r := admin.get("/admin/pages/privacy?done=template"); !strings.Contains(r.body, "Saved. The page shows the template again.") || !strings.Contains(r.body, "This is the template") {
		t.Fatal("the form after reset")
	}
	if r := s.browser().get("/privacy"); !strings.Contains(r.body, "This page says what the site keeps") || !strings.Contains(r.body, "Last updated December 16, 2026") {
		t.Fatalf("the template isn't back: %s", between(r.body, "<main", "</main>"))
	}
	// Using the template again when it already shows, or saving the words
	// already saved, changes nothing and says so.
	same := func(path string, form url.Values) {
		t.Helper()
		r := admin.post("/admin/pages/privacy", path, form)
		if loc := r.header.Get("Location"); loc != "/admin/pages/privacy?done=same" ||
			!strings.Contains(admin.get(loc).body, "That&#39;s what the page already says, so nothing changed.") {
			t.Errorf("%s with nothing to change: %d %s", path, r.status, loc)
		}
	}
	same("/admin/pages/privacy/reset", nil)
	admin.post("/admin/pages/privacy", "/admin/pages/privacy", legalForm("Ours"))
	same("/admin/pages/privacy", legalForm("Ours\r\n"))

	rows, err := s.Writer.Query(`SELECT details, text FROM audit_log WHERE action = 'settings.page' ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var details, text string
		rows.Scan(&details, &text)
		got = append(got, details+text)
	}
	rows.Close()
	if strings.Join(got, " ") != `{"changed":"page.privacy"} {"changed":"page.privacy"} {"changed":"page.privacy","template":"yes"} {"changed":"page.privacy"}` {
		t.Fatalf("the audit rows: %q", got)
	}
}
