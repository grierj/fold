package app_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"fold/internal/accounts"
)

func teenAsk(name, email string) url.Values {
	form := requestForm(name, email)
	form.Set("age", "teen")
	return form
}

func teenDetails(birthDate, guardian string) url.Values {
	return url.Values{"birth_date": {birthDate}, "guardian_email": {guardian}}
}

func TestTeenRequestNeedsInboxProof(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	if _, err := s.Writer.Exec(`INSERT INTO people (uid, name, email, status, created_at, updated_at) VALUES ('guardian', 'Chris', 'chris@example.org', 'active', 0, 0)`); err != nil {
		t.Fatal(err)
	}
	visitor := s.browser()
	before := len(s.outbox.All())
	ask := teenAsk("Jamie Teen", "jamie@example.org")
	ask.Set("birth_date", "2010-11-25")
	ask.Set("guardian_email", "chris@example.org")
	if r := visitor.post("/request", "/request", ask); r.status != http.StatusOK || !strings.Contains(r.body, "for a link to finish your request") {
		t.Fatalf("answer to a teen applicant: %d", r.status)
	}
	s.work()
	m, ok := s.outbox.LatestTo("jamie@example.org")
	if !ok || strings.Contains(m.Text, "Jamie Teen") || strings.Contains(m.Text, "chris@example.org") || len(s.outbox.All()) != before+1 {
		t.Fatal("the inbox proof carried information from the public form or someone else was told")
	}
	path := "/l/" + s.linkIn("jamie@example.org")
	scanner := s.browser()
	for _, viewer := range []*browser{visitor, scanner} {
		r := viewer.get(path)
		if r.status != http.StatusOK || !strings.Contains(r.body, "Your birth date") || strings.Contains(r.header.Get("Set-Cookie"), "session=") {
			t.Fatalf("opening the link should only show the form: %d", r.status)
		}
	}
	details := teenDetails("2010-11-25", "chris@example.org")
	if r := scanner.postRaw(path, details, nil); r.status != http.StatusForbidden {
		t.Fatalf("submitting without CSRF: %d", r.status)
	}
	if n := s.Count(t, `SELECT count(*) FROM people WHERE email = 'jamie@example.org'`); n != 0 ||
		s.Count(t, `SELECT count(*) FROM teen_guardians`) != 0 ||
		s.Count(t, `SELECT count(*) FROM notices WHERE kind = 'account.requested'`) != 0 {
		t.Fatal("the account request reached people, consent, or notices before the form was submitted")
	}
	if r := scanner.post(path, path, details); r.status != http.StatusOK || !strings.Contains(r.body, "Thanks for asking") || strings.Contains(r.header.Get("Set-Cookie"), "session=") {
		t.Fatalf("confirmed request: %d", r.status)
	}
	if n := s.Count(t, `SELECT count(*) FROM people t JOIN teen_guardians r ON r.teen_id = t.id JOIN people g ON g.id = r.guardian_id
		WHERE t.email = 'jamie@example.org' AND t.status = 'pending' AND t.teen_birth_date = '2010-11-25' AND g.email = 'chris@example.org' AND r.guardian_at IS NULL AND r.approved_at IS NULL`); n != 1 {
		t.Fatalf("pending teen with requested guardian: %d", n)
	}
	if r := visitor.post("/request", path, details); !strings.Contains(r.body, deadLink) {
		t.Fatal("the email link was usable twice")
	}
	visitor.post("/request", "/request", requestForm("Jamie Adult", "jamie@example.org"))
	visitor.post("/signin", "/signin", url.Values{"email": {"jamie@example.org"}})
	s.work()
	if r := admin.get("/admin/requests"); strings.Contains(r.body, "Jamie Adult") {
		t.Fatal("an adult request replaced the teen's pending request")
	}
	if n := s.Count(t, `SELECT count(*) FROM people WHERE email = 'jamie@example.org' AND status = 'pending' AND teen_birth_date IS NOT NULL`); n != 1 {
		t.Fatal("an adult request changed a pending teen's status")
	}
	if m, ok := s.outbox.LatestTo("jamie@example.org"); !ok || linkPattern.MatchString(m.Text) || !strings.Contains(strings.ToLower(m.Text), "guardian") {
		t.Fatal("a pending teen should only be emailed that they need a guardian's consent")
	}
}

func TestTeenRequestBirthDateAndGuardianEmail(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	s.Clock.Advance(10 * time.Hour) // Thursday UTC, still Wednesday at the church.
	b := s.browser()
	b.post("/request", "/request", teenAsk("Jamie", "jamie@example.org"))
	s.work()
	path := "/l/" + s.linkIn("jamie@example.org")
	for _, tt := range []struct{ birth, guardian, want string }{
		{"2010-02-30", "care@example.org", "Enter a birth date"},
		{"2008-11-25", "care@example.org", "Enter a birth date"},
		{"2008-11-26", "jamie+home@example.org", "Use a different email address"},
		{"2013-11-25", "care", "Enter an email address"},
	} {
		if r := b.post(path, path, teenDetails(tt.birth, tt.guardian)); r.status != http.StatusUnprocessableEntity || !strings.Contains(r.body, tt.want) {
			t.Errorf("%s and %s: expected %q, got %d", tt.birth, tt.guardian, tt.want, r.status)
		}
	}
	if n := s.Count(t, `SELECT count(*) FROM people WHERE email = 'jamie@example.org'`); n != 0 {
		t.Fatal("invalid details created an account")
	}
	if r := b.post(path, path, teenDetails("2013-11-26", "care@example.org")); !strings.Contains(r.body, "Accounts are for ages 13 and up") {
		t.Fatal("someone who has not turned 13 in the church's time zone was not turned away")
	}
	if s.Count(t, `SELECT count(*) FROM links WHERE purpose = 'teen_request'`) != 0 || s.Count(t, `SELECT count(*) FROM people WHERE email = 'jamie@example.org'`) != 0 {
		t.Fatal("details were retained for the under-13 applicant")
	}
	if r := b.post("/request", path, teenDetails("2013-11-25", "care@example.org")); !strings.Contains(r.body, deadLink) {
		t.Fatal("under-13 applicant could reuse the earlier link with a different birth date")
	}
}

func TestTeenRequestDoesNotRevealAccountOrGuardian(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	b := s.browser()
	known := b.post("/request", "/request", teenAsk("Jamie", "pat@cloverdale.example"))
	unknown := b.post("/request", "/request", teenAsk("Jamie", "new@example.org"))
	strip := func(r resp) string {
		return noisePattern.ReplaceAllString(strings.NewReplacer("pat@cloverdale.example", "address", "new@example.org", "address").Replace(r.body), "")
	}
	if known.status != unknown.status || strip(known) != strip(unknown) {
		t.Fatal("the request page disclosed account existence")
	}
	s.work()
	knownPath := "/l/" + s.linkIn("pat@cloverdale.example")
	unknownPath := "/l/" + s.linkIn("new@example.org")
	known = b.post(knownPath, knownPath, teenDetails("2012-11-25", "nobody@example.org"))
	unknown = b.post(unknownPath, unknownPath, teenDetails("2012-11-25", "nobody@example.org"))
	if known.status != http.StatusOK || known.status != unknown.status || strip(known) != strip(unknown) {
		t.Fatal("the completed request disclosed existing account state")
	}
	s.work()
	if _, ok := s.outbox.LatestTo("nobody@example.org"); ok {
		t.Fatal("a nominated address that does not belong to a member was emailed")
	}
	if n := s.Count(t, `SELECT count(*) FROM people WHERE email = 'pat@cloverdale.example' AND status = 'active' AND is_admin = 1 AND teen_birth_date IS NULL`); n != 1 {
		t.Fatal("the teen request changed an existing adult account")
	}
	if n := s.Count(t, `SELECT count(*) FROM people WHERE email = 'new@example.org' AND status = 'pending' AND teen_birth_date IS NOT NULL`); n != 1 {
		t.Fatal("an absent guardian prevented an otherwise valid request")
	}
}

func TestTeenRequestReplacementAndExpiration(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	b := s.browser()
	form := teenAsk("Jamie", "jamie@example.org")
	b.post("/request", "/request", form)
	s.work()
	first := "/l/" + s.linkIn("jamie@example.org")
	b.post("/request", "/request", form)
	s.work()
	second := "/l/" + s.linkIn("jamie@example.org")
	if first == second || !strings.Contains(b.get(first).body, deadLink) || !strings.Contains(b.get(second).body, "Your birth date") {
		t.Fatal("asking again should replace the earlier link")
	}
	s.Clock.Advance(accounts.LinkLife)
	if r := b.post("/request", second, teenDetails("2010-11-25", "care@example.org")); !strings.Contains(r.body, deadLink) {
		t.Fatal("the expired link was accepted")
	}
	s.work()
	if n := s.Count(t, `SELECT count(*) FROM links WHERE purpose = 'teen_request'`); n != 0 {
		t.Fatal("expired teen request details were not cleaned up")
	}
}
