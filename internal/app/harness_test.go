package app_test

import (
	"context"
	"encoding/base32"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"fold/internal/accounts"
	"fold/internal/app"
	"fold/internal/httpx"
	"fold/internal/mail"
	"fold/internal/server"
	"fold/internal/testenv"
	"fold/internal/totp"
	"fold/internal/write"
)

// site is a running server over a fresh database, with the job runner and
// the sign-in queue driven by the test, never by timers.
type site struct {
	*testenv.Env
	t      *testing.T
	app    *app.App
	srv    *httptest.Server
	runner *write.Runner
	queue  *accounts.Queue
	outbox *mail.Outbox
	// Each admin's authenticator secret, read from the setup page, and the
	// newest step a code was made for, so no code is made twice.
	secrets map[string][]byte
	steps   map[string]int64
}

func newSite(t *testing.T) *site {
	t.Helper()
	return newSiteOn(t, testenv.New(t))
}

// newSiteOn is newSite over env, whose log a test may have replaced.
func newSiteOn(t *testing.T, env *testenv.Env) *site {
	t.Helper()
	outbox := &mail.Outbox{}
	queue := accounts.NewQueue(env.Exec, env.Log)
	srv := httptest.NewUnstartedServer(nil)
	u, _ := url.Parse("http://" + srv.Listener.Addr().String())
	a, err := app.New(app.Config{SiteURL: u, Dev: true, Proxies: httpx.Proxies{}},
		app.Deps{Reader: env.Reader, Exec: env.Exec, Queue: queue, Keys: env.Keys, Clock: env.Clock, Log: env.Log, Outbox: outbox})
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = a.Handler()
	srv.Start()
	t.Cleanup(srv.Close)
	runner := write.NewRunner(env.Exec, env.Log)
	server.RegisterJobs(runner, server.JobDeps{Exec: env.Exec, Reader: env.Reader, Keys: env.Keys, SiteURL: u.String(),
		Outbox: outbox, Dev: true, Clock: env.Clock, DataDir: env.Dir, Log: env.Log})
	return &site{Env: env, t: t, app: a, srv: srv, runner: runner, queue: queue, outbox: outbox,
		secrets: map[string][]byte{}, steps: map[string]int64{}}
}

// work runs everything queued: sign-in requests, then due jobs.
func (s *site) work() {
	s.t.Helper()
	s.queue.Drain(context.Background())
	if _, err := s.runner.RunDue(context.Background()); err != nil {
		s.t.Fatal(err)
	}
}

// browser is one person's browser: its own cookies.
type browser struct {
	s *site
	c *http.Client
}

func (s *site) browser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{s: s, c: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

type resp struct {
	status int
	body   string
	header http.Header
}

func (b *browser) get(path string) resp {
	b.s.t.Helper()
	r, err := b.c.Get(b.s.srv.URL + path)
	if err != nil {
		b.s.t.Fatal(err)
	}
	defer r.Body.Close()
	body, _ := io.ReadAll(r.Body)
	return resp{r.StatusCode, string(body), r.Header}
}

var csrfPattern = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

// post submits a form from page, with the CSRF token that page carried.
func (b *browser) post(page, path string, form url.Values) resp {
	b.s.t.Helper()
	p := b.get(page)
	m := csrfPattern.FindStringSubmatch(p.body)
	if m == nil {
		b.s.t.Fatalf("no CSRF token on %s (status %d)", page, p.status)
	}
	if form == nil {
		form = url.Values{}
	}
	form.Set("csrf", m[1])
	return b.postRaw(path, form, nil)
}

func (b *browser) postRaw(path string, form url.Values, header http.Header) resp {
	b.s.t.Helper()
	req, _ := http.NewRequest("POST", b.s.srv.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for k, v := range header {
		req.Header[k] = v
	}
	r, err := b.c.Do(req)
	if err != nil {
		b.s.t.Fatal(err)
	}
	defer r.Body.Close()
	body, _ := io.ReadAll(r.Body)
	return resp{r.StatusCode, string(body), r.Header}
}

var linkPattern = regexp.MustCompile(`/l/([A-Za-z0-9_-]{43})`)

// linkIn is the token in the newest email to addr.
func (s *site) linkIn(addr string) string {
	s.t.Helper()
	m, ok := s.outbox.LatestTo(addr)
	if !ok {
		s.t.Fatalf("no email to %s", addr)
	}
	l := linkPattern.FindStringSubmatch(m.Text)
	if l == nil {
		s.t.Fatalf("no link in %q", m.Text)
	}
	return l[1]
}

// signInAs signs a new browser in with the address.
func (s *site) signInAs(email string) *browser {
	s.t.Helper()
	b := s.browser()
	b.post("/signin", "/signin", url.Values{"email": {email}})
	s.work()
	if r := b.get("/l/" + s.linkIn(email)); r.status != http.StatusSeeOther {
		s.t.Fatalf("sign in %s: %d", email, r.status)
	}
	return b
}

func setupForm(email string) url.Values {
	return url.Values{
		"church_name": {"Cloverdale Church of God"}, "zone": {"America/Boise"},
		"name": {"Pat Admin"}, "email": {email}, "adult": {"yes"},
		"provider": {"outbox"}, "from": {"office@cloverdale.example"},
	}
}

// unlock enters the setup code in b.
func (b *browser) unlock() {
	b.s.t.Helper()
	r := b.post("/setup", "/setup/code", url.Values{"code": {b.s.app.SetupCode()}})
	if r.status != http.StatusSeeOther {
		b.s.t.Fatalf("unlock: %d %s", r.status, r.body)
	}
}

// finishSetup runs the whole setup and returns the admin's browser.
func (s *site) finishSetup() *browser {
	s.t.Helper()
	b := s.browser()
	b.unlock()
	if r := b.post("/setup", "/setup", setupForm("pat@cloverdale.example")); r.status != http.StatusSeeOther {
		s.t.Fatalf("setup: %d %s", r.status, r.body)
	}
	s.work()
	tok := s.linkIn("pat@cloverdale.example")
	if r := b.post("/signin", "/l/"+tok, nil); r.status != http.StatusSeeOther {
		s.t.Fatalf("finish: %d %s", r.status, r.body)
	}
	b.setUpSecondFactor("pat@cloverdale.example")
	return b
}

var secretPattern = regexp.MustCompile(`id="secret">([A-Z2-7 ]+)<`)

// setUpSecondFactor sets up the second factor for the admin signed in to
// b, as they would from the setup page, and keeps its secret.
func (b *browser) setUpSecondFactor(email string) {
	b.s.t.Helper()
	if r := b.post("/second-factor/setup", "/second-factor/setup", nil); r.status != http.StatusSeeOther {
		b.s.t.Fatalf("start setup: %d %s", r.status, r.body)
	}
	page := b.get("/second-factor/setup")
	m := secretPattern.FindStringSubmatch(page.body)
	if m == nil {
		b.s.t.Fatalf("no secret on the setup page: %d %s", page.status, page.body)
	}
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ReplaceAll(m[1], " ", ""))
	if err != nil {
		b.s.t.Fatal(err)
	}
	b.s.secrets[email], b.s.steps[email] = secret, 0
	if r := b.post("/second-factor/setup", "/second-factor/setup/confirm", url.Values{"code": {b.s.code(email)}}); r.status != http.StatusOK || !strings.Contains(r.body, "Your recovery codes") {
		b.s.t.Fatalf("confirm setup: %d %s", r.status, r.body)
	}
}

// code is the admin's next code: the one for now, or for the step after
// the newest made, which the app's clock drift allows; past that the clock
// moves on a step.
func (s *site) code(email string) string {
	s.t.Helper()
	secret, ok := s.secrets[email]
	if !ok {
		s.t.Fatalf("no second factor for %s", email)
	}
	at := totp.StepAt(s.Clock.Now())
	step := max(at, s.steps[email]+1)
	if step > at+1 {
		s.Clock.Advance(totp.Period)
	}
	s.steps[email] = step
	return totp.Code(secret, step)
}

// giveCode gives the admin's code in b, as the code's page would.
func (b *browser) giveCode(email string) {
	b.s.t.Helper()
	if r := b.post("/second-factor", "/second-factor", url.Values{"code": {b.s.code(email)}}); r.status != http.StatusSeeOther {
		b.s.t.Fatalf("give code: %d %s", r.status, r.body)
	}
}

// greeted reports whether a home page greets someone by name (DEC-94),
// whatever the time of day.
func greeted(body, name string) bool {
	return regexp.MustCompile(`Good (morning|afternoon|evening), ` + regexp.QuoteMeta(name)).MatchString(body)
}
