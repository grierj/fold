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
	// Each admin's authenticator secret and recovery codes, read from the
	// setup pages, and the newest step a code was made for, so no code is
	// made twice.
	secrets  map[string][]byte
	recovery map[string][]string
	steps    map[string]int64
}

func newSite(t *testing.T) *site {
	t.Helper()
	return newSiteOn(t, testenv.New(t))
}

// newSiteOn is newSite over env, whose log a test may have replaced, with
// any changes to what its jobs are given.
func newSiteOn(t *testing.T, env *testenv.Env, jobs ...func(*server.JobDeps)) *site {
	t.Helper()
	outbox := &mail.Outbox{}
	queue := accounts.NewQueue(env.Exec, env.Log)
	srv := httptest.NewUnstartedServer(nil)
	u, _ := url.Parse("http://" + srv.Listener.Addr().String())
	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	a, err := app.New(app.Config{SiteURL: u, Dev: true, Proxies: httpx.Proxies{}},
		app.Deps{Reader: env.Reader, Exec: env.Exec, Queue: queue, Keys: env.Keys, Clock: env.Clock, Log: env.Log, Outbox: outbox, DataDir: env.Dir, Life: lifeCtx})
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = a.Handler()
	srv.Start()
	t.Cleanup(func() {
		lifeCancel()
		srv.Close()
	})
	runner := write.NewRunner(env.Exec, env.Log)
	deps := server.JobDeps{Exec: env.Exec, Reader: env.Reader, Keys: env.Keys, SiteURL: u.String(),
		Outbox: outbox, Dev: true, Clock: env.Clock, DataDir: env.Dir, Log: env.Log}
	for _, j := range jobs {
		j(&deps)
	}
	server.RegisterJobs(runner, deps)
	return &site{Env: env, t: t, app: a, srv: srv, runner: runner, queue: queue, outbox: outbox,
		secrets: map[string][]byte{}, recovery: map[string][]string{}, steps: map[string]int64{}}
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
	// Setting it up tells every admin (R87), Pat himself here: that email
	// goes, and its notice is read, so a test starts with an empty bell.
	s.work()
	b.post("/notices", "/notices/read", nil)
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
	r := b.post("/second-factor/setup", "/second-factor/setup/confirm", url.Values{"code": {b.s.code(email)}})
	if r.status != http.StatusOK || !strings.Contains(r.body, "Your recovery codes") {
		b.s.t.Fatalf("confirm setup: %d %s", r.status, r.body)
	}
	b.s.recovery[email] = recoveryCodes(b.s.t, r.body)
}

var recoveryPattern = regexp.MustCompile(`<li>([A-Z2-9]{5}-[A-Z2-9]{5})</li>`)

// recoveryCodes are the ten recovery codes on the page that shows them.
func recoveryCodes(t *testing.T, body string) []string {
	t.Helper()
	var out []string
	for _, m := range recoveryPattern.FindAllStringSubmatch(body, -1) {
		out = append(out, m[1])
	}
	if len(out) != 10 {
		t.Fatalf("%d recovery codes shown", len(out))
	}
	return out
}

// sessionFor is a new browser signed in as email, as if by a sign-in
// link, without giving any code. It skips the link, whose limits several
// sign-ins in one test would reach.
func (s *site) sessionFor(email string) *browser {
	s.t.Helper()
	token, now := accounts.NewToken(), s.Clock.Now().Unix()
	if _, err := s.Writer.Exec(`INSERT INTO sessions (token_hash, person_id, created_at, renewed_at, expires_at)
		SELECT ?, id, ?, ?, ? FROM people WHERE email = ?`, accounts.Hash(token), now, now, now+int64(accounts.SessionLife.Seconds()), email); err != nil {
		s.t.Fatal(err)
	}
	b := s.browser()
	u, _ := url.Parse(s.srv.URL)
	b.c.Jar.SetCookies(u, []*http.Cookie{{Name: "session", Value: token, Path: "/"}})
	return b
}

// sessionToken is the session cookie b holds.
func (b *browser) sessionToken() string {
	u, _ := url.Parse(b.s.srv.URL)
	for _, c := range b.c.Jar.Cookies(u) {
		if c.Name == "session" {
			return c.Value
		}
	}
	b.s.t.Fatal("not signed in")
	return ""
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
