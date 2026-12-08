package app_test

import (
	"bufio"
	"context"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"fold/internal/app"
	"fold/internal/httpx"
	"fold/internal/live"
	"fold/internal/mail"
	"fold/internal/policy"
	"fold/internal/testenv"
	"fold/web"
)

var liveDataLine = regexp.MustCompile(`^data: (\d+)$`)

type sseStream struct {
	t      *testing.T
	resp   *http.Response
	cancel context.CancelFunc
	lines  chan string
	errs   chan error
}

func (b *browser) openSSE(path string) *sseStream {
	b.s.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.s.srv.URL+path, nil)
	if err != nil {
		cancel()
		b.s.t.Fatal(err)
	}
	res, err := b.c.Do(req)
	if err != nil {
		cancel()
		b.s.t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		cancel()
		b.s.t.Fatalf("GET %s: status %d (want 200): %s", path, res.StatusCode, string(body))
	}
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		res.Body.Close()
		cancel()
		b.s.t.Fatalf("GET %s: Content-Type = %q", path, ct)
	}
	if cc := res.Header.Get("Cache-Control"); cc != "no-store" {
		res.Body.Close()
		cancel()
		b.s.t.Fatalf("GET %s: Cache-Control = %q", path, cc)
	}
	if ab := res.Header.Get("X-Accel-Buffering"); ab != "no" {
		res.Body.Close()
		cancel()
		b.s.t.Fatalf("GET %s: X-Accel-Buffering = %q", path, ab)
	}

	st := &sseStream{
		t:      b.s.t,
		resp:   res,
		cancel: cancel,
		lines:  make(chan string, 32),
		errs:   make(chan error, 1),
	}
	go func() {
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			st.lines <- sc.Text()
		}
		st.errs <- sc.Err()
		close(st.lines)
	}()
	st.t.Cleanup(st.close)
	st.expectExact(": ok", 2*time.Second)
	return st
}

// expectExact waits for want and fails on any unexpected non-empty SSE line.
func (st *sseStream) expectExact(want string, timeout time.Duration) {
	st.t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case line, ok := <-st.lines:
			if !ok {
				st.t.Fatalf("SSE stream closed before %q", want)
			}
			if line == "" {
				continue
			}
			if line != want {
				st.t.Fatalf("unexpected SSE line %q (want %q)", line, want)
			}
			return
		case <-deadline:
			st.t.Fatalf("timed out waiting for SSE line %q", want)
		}
	}
}

// expectWake waits for an opaque integer data frame ("data: <n>") and rejects
// any unexpected payload (ensuring zero PII/HTML ever enters the stream).
func (st *sseStream) expectWake(timeout time.Duration) uint64 {
	st.t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case line, ok := <-st.lines:
			if !ok {
				st.t.Fatal("SSE stream closed before wake frame")
			}
			if line == "" || line == ": keepalive" {
				continue
			}
			m := liveDataLine.FindStringSubmatch(line)
			if m == nil {
				st.t.Fatalf("unexpected non-opaque SSE line %q", line)
			}
			v, _ := strconv.ParseUint(m[1], 10, 64)
			return v
		case <-deadline:
			st.t.Fatal("timed out waiting for SSE wake frame")
		}
	}
}

// expectClosedWithoutWake verifies the server closes the stream without sending
// any data frame (for example, after a viewer's access is revoked).
func (st *sseStream) expectClosedWithoutWake(timeout time.Duration) {
	st.t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case line, ok := <-st.lines:
			if !ok {
				return
			}
			if line == "" || line == ": keepalive" {
				continue
			}
			st.t.Fatalf("revoked SSE stream leaked frame %q", line)
		case <-deadline:
			st.t.Fatal("revoked SSE stream did not close on wake")
		}
	}
}

func (st *sseStream) close() {
	st.cancel()
	st.resp.Body.Close()
}

func (b *browser) getHTMX(path, target string) resp {
	b.s.t.Helper()
	req, err := http.NewRequest(http.MethodGet, b.s.srv.URL+path, nil)
	if err != nil {
		b.s.t.Fatal(err)
	}
	req.Header.Set("HX-Request", "true")
	if target != "" {
		req.Header.Set("HX-Target", target)
	}
	r, err := b.c.Do(req)
	if err != nil {
		b.s.t.Fatal(err)
	}
	defer r.Body.Close()
	body, _ := io.ReadAll(r.Body)
	return resp{r.StatusCode, string(body), r.Header}
}

func normalizeCSRF(body string) string {
	return csrfPattern.ReplaceAllString(body, `name="csrf" value="REDACTED"`)
}

func TestNoPollingTriggersRemain(t *testing.T) {
	err := fs.WalkDir(web.Templates, "templates", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".html") {
			return err
		}
		b, err := fs.ReadFile(web.Templates, p)
		if err != nil {
			return err
		}
		if strings.Contains(string(b), `every 3s`) {
			t.Errorf("%s still contains hx-trigger=\"every 3s\" polling", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestLive404Parity(t *testing.T) {
	s := newSite(t)
	stranger := s.browser()

	// Locked setup returns 404 on /live/setup (never 401/403).
	if r := stranger.get("/live/setup"); r.status != http.StatusNotFound {
		t.Fatalf("locked /live/setup: got %d, want 404", r.status)
	}

	admin := s.finishSetup()
	// Completed setup also returns 404 on /live/setup.
	if r := admin.get("/live/setup"); r.status != http.StatusNotFound {
		t.Fatalf("completed /live/setup: got %d, want 404", r.status)
	}

	// Unknown kind or wrong path shape returns 404.
	for _, p := range []string{"/live/unknown", "/live/setup/extra", "/live/export/extra", "/live/date", "/live/attendance", "/live/audit"} {
		if r := admin.get(p); r.status != http.StatusNotFound {
			t.Fatalf("%s: got %d, want 404", p, r.status)
		}
	}

	mia := s.member("Mia Member", "mia@example.org")
	teen := s.member("Tim Teen", "tim@example.org")
	s.Writer.Exec(`UPDATE people SET teen_birth_date = '2011-05-01' WHERE email = 'tim@example.org'`)

	// Non-admins get identical 404 on /live/export and /live/audit/{uid}.
	for _, b := range []*browser{stranger, mia, teen} {
		missingBody := normalizeCSRF(b.get("/live/audit/doesnotexist").body)
		expResp := b.get("/live/export")
		if expResp.status != http.StatusNotFound || normalizeCSRF(expResp.body) != missingBody {
			t.Fatalf("non-admin /live/export did not match missing 404: status=%d", expResp.status)
		}
	}
	if r := admin.get("/live/audit/doesnotexist"); r.status != http.StatusNotFound {
		t.Fatalf("missing /live/audit: got %d, want 404", r.status)
	}

	// Private invite-only group date is 404 to stranger, non-member, and teen
	// with body identical to a missing date.
	privGroup := s.start(admin, "Elders Only", "invite_only")
	privForm := eventForm("Elders Meeting", "2026-11-25", "11:00", "once")
	privForm.Set("visibility", "invite_only")
	privEv := s.schedule(admin, privGroup, privForm)
	privDate := firstDate(admin.get("/events/" + privEv).body)

	churchGroup := s.start(admin, "Church Group", "church")
	churchForm := eventForm("Prayer Night", "2026-11-25", "11:00", "once")
	churchForm.Set("visibility", "church")
	churchEv := s.schedule(admin, churchGroup, churchForm)
	churchDate := firstDate(admin.get("/events/" + churchEv).body)

	// Move into attendance window so admin can take attendance, while non-leaders cannot.
	s.Clock.Advance(90 * time.Minute)

	for _, b := range []*browser{stranger, mia, teen} {
		wantMissing := b.get("/live/date/missingdate")
		if wantMissing.status != http.StatusNotFound {
			t.Fatalf("missing /live/date: got %d", wantMissing.status)
		}
		wantBody := normalizeCSRF(wantMissing.body)
		for _, p := range []string{"/live/date/" + privDate, "/live/attendance/" + privDate, "/live/attendance/" + churchDate} {
			got := b.get(p)
			if got.status != http.StatusNotFound || normalizeCSRF(got.body) != wantBody {
				t.Fatalf("hidden %s did not match missing 404 parity: status=%d", p, got.status)
			}
		}
	}
	if r := stranger.get("/live/date/" + churchDate); r.status != http.StatusNotFound {
		t.Fatalf("signed-out church /live/date: got %d, want 404", r.status)
	}
	if r := admin.get("/live/attendance/missingdate"); r.status != http.StatusNotFound {
		t.Fatalf("missing /live/attendance: got %d, want 404", r.status)
	}

	// Attendance stream returns 404 even for admin once attendance window closes.
	s.Clock.Advance(policy.AttendanceFor + time.Hour)
	if r := admin.get("/live/attendance/" + churchDate); r.status != http.StatusNotFound {
		t.Fatalf("closed window /live/attendance: got %d, want 404", r.status)
	}
}

func TestLiveRevokedViewerReceivesNoPrivateSignals(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	privGroup := s.start(admin, "Elders Only", "invite_only")
	mia := s.member("Mia Member", "mia@example.org")
	if r := admin.post("/groups/"+privGroup+"/members", "/groups/"+privGroup+"/members/add", url.Values{"person": {s.uidOf("mia@example.org")}}); r.status != http.StatusSeeOther {
		t.Fatalf("add mia: %d", r.status)
	}
	privForm := eventForm("Elders Meeting", "2026-12-01", "18:00", "once")
	privForm.Set("visibility", "invite_only")
	privEv := s.schedule(admin, privGroup, privForm)
	privDate := firstDate(admin.get("/events/" + privEv).body)

	// Mia connects while she is a member of the private group.
	stream := mia.openSSE("/live/date/" + privDate)

	// Admin removes Mia from the private group, revoking her access.
	if r := admin.post("/groups/"+privGroup+"/members", "/groups/"+privGroup+"/members/"+s.uidOf("mia@example.org")+"/remove", nil); r.status != http.StatusSeeOther {
		t.Fatalf("remove mia: %d", r.status)
	}

	// Subsequent activity on the private date must NOT emit any wake frame to Mia.
	if r := admin.post("/dates/"+privDate, "/dates/"+privDate+"/answer", url.Values{"answer": {"going"}}); r.status != http.StatusSeeOther {
		t.Fatalf("admin answer: %d", r.status)
	}
	stream.expectClosedWithoutWake(2 * time.Second)

	// Mia's fragment GET returns 404 with HX-Refresh: true so stale content is cleared.
	frag := mia.getHTMX("/dates/"+privDate, "answer")
	if frag.status != http.StatusNotFound || frag.header.Get("HX-Refresh") != "true" {
		t.Fatalf("revoked fragment pull: status=%d HX-Refresh=%q", frag.status, frag.header.Get("HX-Refresh"))
	}
}

func TestLiveBackgroundJobsWakeSetupExportAudit(t *testing.T) {
	// 1. Setup test-email job completion wakes /live/setup.
	s := newSite(t)
	setupBrowser := s.browser()
	setupBrowser.unlock()
	if r := setupBrowser.post("/setup", "/setup", setupForm("pat@cloverdale.example")); r.status != http.StatusSeeOther {
		t.Fatalf("start setup: %d", r.status)
	}
	if p := setupBrowser.get("/setup/sent"); !strings.Contains(p.body, `data-live="/live/setup"`) || !strings.Contains(p.body, `hx-trigger="live"`) {
		t.Fatalf("/setup/sent missing live attrs: %s", p.body)
	}
	setupStream := setupBrowser.openSSE("/live/setup")
	s.work()
	setupStream.expectWake(2 * time.Second)
	setupStream.close()
	if p := setupBrowser.getHTMX("/setup/status", "setup-status"); strings.Contains(p.body, `data-live=`) || !strings.Contains(p.body, "We sent the test message") {
		t.Fatalf("/setup/status after done: %s", p.body)
	}

	// Finish setup + 2FA to test export and audit live streams.
	s2, pat, ann := twoAdmins(t)

	// 2. Church export job wakes /live/export — even when the job finishes
	// between GET /admin/export rendering HTML and EventSource connecting (?v=).
	if r := pat.post("/admin/export", "/admin/export", nil); r.status != http.StatusSeeOther {
		t.Fatalf("ask export: %d", r.status)
	}
	expPage := pat.get("/admin/export")
	verMatch := strings.Split(expPage.body, `data-live-v="`)
	if len(verMatch) < 2 {
		t.Fatalf("/admin/export missing data-live-v: %s", expPage.body)
	}
	expVer, _, _ := strings.Cut(verMatch[1], `"`)
	// Complete the export job BEFORE the SSE client connects!
	s2.work()
	exportStream := pat.openSSE("/live/export?v=" + expVer)
	exportStream.expectWake(2 * time.Second)
	exportStream.close()
	if frag := pat.getHTMX("/admin/export", "export-state"); frag.status != http.StatusOK || strings.Contains(frag.body, "<main") || strings.Contains(frag.body, `data-live=`) || !strings.Contains(frag.body, "Ready to download") {
		t.Fatalf("export fragment after job: %d %s", frag.status, frag.body)
	}

	// 3. Audit request approval + background mail/release jobs wake /live/audit/{uid}.
	if r := pat.post("/admin/audit", "/admin/audit", url.Values{"purpose": {policy.AuditSafeguarding}, "scope": {policy.AuditAll}}); r.status != http.StatusSeeOther {
		t.Fatalf("ask audit: %d %s", r.status, r.body)
	}
	uid, _ := s2.newestRequest()
	if p := pat.get("/admin/audit/" + uid); !strings.Contains(p.body, `data-live="/live/audit/`+uid+`"`) || !strings.Contains(p.body, `hx-trigger="live"`) {
		t.Fatalf("open audit page should subscribe live: %s", between(p.body, "<main", "</main>"))
	}

	auditStream := pat.openSSE("/live/audit/" + uid)
	// Another admin approves -> Pat's stream wakes immediately.
	if r := ann.post("/admin/audit/"+uid, "/admin/audit/"+uid+"/approve", nil); r.status != http.StatusSeeOther {
		t.Fatalf("approve audit: %d %s", r.status, r.body)
	}
	auditStream.expectWake(2 * time.Second)

	// Background mail.audit + audit.advance release jobs wake Pat's stream too.
	s2.work()
	auditStream.expectWake(2 * time.Second)
	auditStream.close()

	frag := pat.getHTMX("/admin/audit/"+uid, "audit-state")
	if frag.status != http.StatusOK || strings.Contains(frag.body, "<main") || !strings.Contains(frag.body, "It&#39;s ready.") || !strings.Contains(frag.body, `data-live="/live/audit/`+uid+`"`) {
		t.Fatalf("released audit fragment: %d %s", frag.status, frag.body)
	}

	// 4. Failed mail.audit job also wakes /live/audit/{uid} via Runner.finish.
	s3, pat3, ann3 := twoAdmins(t)
	if r := pat3.post("/admin/audit", "/admin/audit", url.Values{"purpose": {policy.AuditSafeguarding}, "scope": {policy.AuditAll}}); r.status != http.StatusSeeOther {
		t.Fatalf("ask audit 2: %d", r.status)
	}
	uid3, _ := s3.newestRequest()
	s3.work() // initial asked emails go
	if r := ann3.post("/admin/audit/"+uid3, "/admin/audit/"+uid3+"/approve", nil); r.status != http.StatusSeeOther {
		t.Fatalf("approve audit 2: %d", r.status)
	}
	s3.bounce("ann@example.org")
	failStream := pat3.openSSE("/live/audit/" + uid3)
	s3.work()
	failStream.expectWake(2 * time.Second)
	failStream.close()
	heldFrag := pat3.getHTMX("/admin/audit/"+uid3, "audit-state")
	if heldFrag.status != http.StatusOK || !strings.Contains(heldFrag.body, "could not be sent, so nothing will be released") {
		t.Fatalf("held audit fragment after failed mail job: %d %s", heldFrag.status, heldFrag.body)
	}
}

func TestLiveAttendanceCoLeadersAndFragments(t *testing.T) {
	s, admin, lee, date := attendanceSite(t)
	page := "/dates/" + date + "/attendance"

	// Attendance page subscribes #attendees and #visitors to /live/attendance/{uid}.
	p := lee.get(page)
	if !strings.Contains(p.body, `id="attendees" data-live="/live/attendance/`+date+`"`) {
		t.Fatalf("missing #attendees live attr: %s", between(p.body, "<main", "</main>"))
	}
	if !strings.Contains(p.body, `id="visitors" class="section mt-10" aria-labelledby="visitors-h" data-live="/live/attendance/`+date+`"`) {
		t.Fatalf("missing #visitors live attr: %s", between(p.body, "<main", "</main>"))
	}

	// Co-leader B (admin) opens SSE stream; Co-leader A (lee) marks Mia present.
	stream := admin.openSSE("/live/attendance/" + date)
	markResp := htmxPost(lee, page, page, "", url.Values{"person": {s.uidOf("mia@example.org")}, "present": {"1"}})
	if markResp.status != http.StatusOK || markResp.header.Get("X-Live-V") == "" {
		t.Fatalf("mark present: status=%d X-Live-V=%q", markResp.status, markResp.header.Get("X-Live-V"))
	}
	v1 := stream.expectWake(2 * time.Second)
	if strconv.FormatUint(v1, 10) != markResp.header.Get("X-Live-V") {
		t.Fatalf("SSE version %d != X-Live-V %q", v1, markResp.header.Get("X-Live-V"))
	}
	// Repeating the same mark is a no-op and must omit X-Live-V so it cannot mask a co-leader's write.
	noopResp := htmxPost(lee, page, page, "", url.Values{"person": {s.uidOf("mia@example.org")}, "present": {"1"}})
	if noopResp.status != http.StatusOK || noopResp.header.Get("X-Live-V") != "" {
		t.Fatalf("no-op mark present should omit X-Live-V: status=%d X-Live-V=%q", noopResp.status, noopResp.header.Get("X-Live-V"))
	}

	// Co-leader B pulls #attendees fragment (leaves #find out).
	attFrag := admin.getHTMX(page, "attendees")
	if attFrag.status != http.StatusOK || strings.Contains(attFrag.body, "<main") || strings.Contains(attFrag.body, `id="find"`) || !strings.Contains(attFrag.body, `id="present-`+s.uidOf("mia@example.org")+`" aria-pressed="true"`) {
		t.Fatalf("attendees fragment: %d %s", attFrag.status, attFrag.body)
	}

	// Co-leader A increments visitors -> Co-leader B wakes and pulls #visitors fragment.
	if r := htmxPost(lee, page, page+"/visitors", "", url.Values{"delta": {"1"}}); r.status != http.StatusOK || !strings.Contains(r.body, `data-live="/live/attendance/`+date+`"`) {
		t.Fatalf("post visitors: %d %s", r.status, r.body)
	}
	stream.expectWake(2 * time.Second)

	// Late RSVP while attendance is open also wakes /live/attendance/{uid}.
	nell := s.sessionFor("nell@example.org")
	if r := nell.post("/dates/"+date, "/dates/"+date+"/answer", url.Values{"answer": {"going"}}); r.status != http.StatusSeeOther {
		t.Fatalf("nell late rsvp: %d", r.status)
	}
	stream.expectWake(2 * time.Second)
	stream.close()

	visFrag := admin.getHTMX(page, "visitors")
	if visFrag.status != http.StatusOK || strings.Contains(visFrag.body, "<main") || !strings.Contains(visFrag.body, `value="1"`) || !strings.Contains(visFrag.body, `data-live="/live/attendance/`+date+`"`) {
		t.Fatalf("visitors fragment: %d %s", visFrag.status, visFrag.body)
	}

	// Once attendance window closes, HX-Request refresh returns HX-Refresh: true + 404.
	s.Clock.Advance(policy.AttendanceFor + time.Hour)
	closed := admin.getHTMX(page, "attendees")
	if closed.status != http.StatusNotFound || closed.header.Get("HX-Refresh") != "true" {
		t.Fatalf("closed attendance HX-Request: status=%d HX-Refresh=%q", closed.status, closed.header.Get("HX-Refresh"))
	}
}

func TestLiveDateRSVPWaitlistAndFragments(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	group := s.start(admin, "Small Group", "public")
	evForm := eventForm("Weekly Dinner", "2026-12-01", "18:00", "weekly")
	evForm.Set("seats", "1")
	ev := s.schedule(admin, group, evForm)
	date := firstDate(admin.get("/events/" + ev).body)

	mia := s.member("Mia Member", "mia@example.org")
	ben := s.member("Ben Member", "ben@example.org")
	mia.post("/groups/"+group, "/groups/"+group+"/join", nil)
	ben.post("/groups/"+group, "/groups/"+group+"/join", nil)

	stream := ben.openSSE("/live/date/" + date)

	// Mia answers Going -> wakes Ben's /live/date/{uid}.
	if r := mia.post("/dates/"+date, "/dates/"+date+"/answer", url.Values{"answer": {"going"}}); r.status != http.StatusSeeOther {
		t.Fatalf("mia going: %d", r.status)
	}
	stream.expectWake(2 * time.Second)

	// Ben pulls #answer fragment via HX-Request with current seq and sees seat taken / Join the waitlist.
	frag := ben.getHTMX("/dates/"+date+"?seq=0", "answer")
	if frag.status != http.StatusOK || frag.header.Get("HX-Refresh") != "" || strings.Contains(frag.body, "<main") || !strings.Contains(frag.body, `data-live="/live/date/`+date+`"`) || !strings.Contains(frag.body, "Join the waitlist") {
		t.Fatalf("date answer fragment: status=%d refresh=%q body=%s", frag.status, frag.header.Get("HX-Refresh"), frag.body)
	}

	// Ben joins waitlist, then Mia switches to Can't go (promoting Ben) -> wakes stream.
	if r := ben.post("/dates/"+date, "/dates/"+date+"/answer", url.Values{"answer": {"going"}}); r.status != http.StatusSeeOther {
		t.Fatalf("ben waiting: %d", r.status)
	}
	stream.expectWake(2 * time.Second)
	if r := mia.post("/dates/"+date, "/dates/"+date+"/answer", url.Values{"answer": {"cant"}}); r.status != http.StatusSeeOther {
		t.Fatalf("mia cant: %d", r.status)
	}
	stream.expectWake(2 * time.Second)

	// Multi-date Can't go confirmation prompt omits data-live so live refreshes cannot clobber it.
	conf := htmxPost(ben, "/dates/"+date, "/dates/"+date+"/answer", "", url.Values{"answer": {"cant"}, "scope": {"all"}})
	if conf.status != http.StatusOK || !strings.Contains(conf.body, "Keep my answers") || strings.Contains(conf.body, `data-live=`) {
		t.Fatalf("multi-date confirm should omit data-live: %d %s", conf.status, conf.body)
	}

	// Editing the date wakes stream and triggers HX-Refresh: true when seq advanced.
	editForm := url.Values{"time": {"18:30"}, "hours": {"1"}, "minutes": {"0"}, "place": {"Fellowship Hall"}, "note": {"Moved upstairs"}}
	if r := admin.post("/dates/"+date+"/edit", "/dates/"+date+"/edit", editForm); r.status != http.StatusSeeOther {
		t.Fatalf("edit date: %d", r.status)
	}
	stream.expectWake(2 * time.Second)
	edited := ben.getHTMX("/dates/"+date+"?seq=0", "answer")
	if edited.status != http.StatusOK || edited.header.Get("HX-Refresh") != "true" {
		t.Fatalf("edited date HX-Request should refresh: status=%d HX-Refresh=%q", edited.status, edited.header.Get("HX-Refresh"))
	}
	stalePost := htmxPost(ben, "/dates/"+date, "/dates/"+date+"/answer", "", url.Values{"answer": {"maybe"}, "seq": {"0"}})
	if stalePost.status != http.StatusOK || stalePost.header.Get("HX-Refresh") != "true" {
		t.Fatalf("stale-seq RSVP POST should set HX-Refresh: status=%d HX-Refresh=%q", stalePost.status, stalePost.header.Get("HX-Refresh"))
	}
	stream.expectWake(2 * time.Second)

	// Disabling and re-enabling a member with a Going answer wakes /live/date/{uid}.
	benUID := s.uidOf("ben@example.org")
	if r := admin.post("/admin/people/"+benUID, "/admin/people/"+benUID+"/disable", nil); r.status != http.StatusSeeOther {
		t.Fatalf("disable ben: %d", r.status)
	}
	// Ben's session ended on disable; switch to Mia's stream to verify re-enable wake.
	stream.close()
	miaStream := mia.openSSE("/live/date/" + date)
	if r := admin.post("/admin/people/"+benUID, "/admin/people/"+benUID+"/enable", nil); r.status != http.StatusSeeOther {
		t.Fatalf("enable ben: %d", r.status)
	}
	miaStream.expectWake(2 * time.Second)

	// Cancelling the date wakes stream and causes HX-Request refresh to send HX-Refresh: true.
	if r := admin.post("/dates/"+date, "/dates/"+date+"/cancel", nil); r.status != http.StatusSeeOther {
		t.Fatalf("cancel date: %d", r.status)
	}
	miaStream.expectWake(2 * time.Second)
	miaStream.close()

	cancelled := mia.getHTMX("/dates/"+date, "answer")
	if cancelled.status != http.StatusOK || cancelled.header.Get("HX-Refresh") != "true" {
		t.Fatalf("cancelled date HX-Request: status=%d HX-Refresh=%q", cancelled.status, cancelled.header.Get("HX-Refresh"))
	}
}

func TestLiveWriteTimeoutSurvivalAndShutdown(t *testing.T) {
	env := testenv.New(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse("http://" + ln.Addr().String())
	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	defer lifeCancel()

	const shortWriteTimeout = 150 * time.Millisecond
	broker := live.New(16, 6)
	a, err := app.New(app.Config{SiteURL: u, Dev: true, Proxies: httpx.Proxies{}}, app.Deps{
		Reader: env.Reader, Exec: env.Exec, Keys: env.Keys, Clock: env.Clock, Log: env.Log,
		Outbox: &mail.Outbox{}, DataDir: env.Dir, Live: broker, Life: lifeCtx,
		LiveHeartbeat: 40 * time.Millisecond, LiveWriteTimeout: shortWriteTimeout,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Mount a slow normal route beside the app handler to confirm http.Server.WriteTimeout still applies.
	mux := http.NewServeMux()
	mux.HandleFunc("GET /slow-test", func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(shortWriteTimeout + 100*time.Millisecond)
		w.Write([]byte("late"))
	})
	mux.Handle("/", a.Handler())

	srv := &http.Server{
		Handler:      mux,
		WriteTimeout: shortWriteTimeout,
	}
	go srv.Serve(ln)
	t.Cleanup(func() {
		lifeCancel()
		srv.Close()
	})

	// 1. Verify normal slow route is cut off by http.Server.WriteTimeout.
	slowResp, slowErr := http.Get(u.String() + "/slow-test")
	if slowErr == nil {
		b, readErr := io.ReadAll(slowResp.Body)
		slowResp.Body.Close()
		if readErr == nil && string(b) == "late" {
			t.Fatal("normal route bypassed http.Server.WriteTimeout")
		}
	}

	// 2. Unlock setup and open /live/setup SSE stream; verify it survives >2.5x WriteTimeout via heartbeats and receives wakes.
	s := &site{Env: env, t: t, app: a}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	setupPage, err := client.Get(u.String() + "/setup")
	if err != nil {
		t.Fatal(err)
	}
	setupBody, _ := io.ReadAll(setupPage.Body)
	setupPage.Body.Close()
	cookies := setupPage.Cookies()
	csrf := csrfPattern.FindStringSubmatch(string(setupBody))
	if csrf == nil {
		t.Fatalf("no csrf on /setup: %s", string(setupBody))
	}
	form := url.Values{"csrf": {csrf[1]}, "code": {s.app.SetupCode()}}
	unlockReq, _ := http.NewRequest(http.MethodPost, u.String()+"/setup/code", strings.NewReader(form.Encode()))
	unlockReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range cookies {
		unlockReq.AddCookie(c)
	}
	unlockResp, err := client.Do(unlockReq)
	if err != nil || unlockResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("unlock: err=%v status=%v", err, unlockResp)
	}
	cookies = append(cookies, unlockResp.Cookies()...)
	unlockResp.Body.Close()

	req, _ := http.NewRequest(http.MethodGet, u.String()+"/live/setup", nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	sseResp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("/live/setup status = %d, want 200", sseResp.StatusCode)
	}

	lines := make(chan string, 32)
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(sseResp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()

	// Wait past 2.5x WriteTimeout, confirming keepalives keep the connection alive.
	keepalives := 0
	target := time.Now().Add(shortWriteTimeout*2 + 100*time.Millisecond)
	for time.Now().Before(target) {
		select {
		case line := <-lines:
			if line == ": keepalive" {
				keepalives++
			}
		case <-done:
			t.Fatalf("SSE stream died before WriteTimeout survival target (keepalives=%d)", keepalives)
		case <-time.After(time.Until(target)):
		}
	}
	if keepalives < 3 {
		t.Fatalf("expected >=3 keepalives past WriteTimeout, got %d", keepalives)
	}

	// Publish a wake after surviving past WriteTimeout and confirm delivery.
	broker.Publish("setup")
	gotWake := false
	wakeDeadline := time.After(time.Second)
	for !gotWake {
		select {
		case line := <-lines:
			if liveDataLine.MatchString(line) {
				gotWake = true
			}
		case <-done:
			t.Fatal("SSE stream closed before delivering post-timeout wake")
		case <-wakeDeadline:
			t.Fatal("timed out waiting for post-timeout wake")
		}
	}

	// 3. Cancel lifecycle context right before srv.Shutdown: Shutdown must finish in milliseconds.
	start := time.Now()
	lifeCancel()
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shutCancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		t.Fatalf("srv.Shutdown failed: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("srv.Shutdown took %v with open SSE stream (want <500ms)", elapsed)
	}
}

func TestLivePerClientCapHTTP(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	streams := make([]*sseStream, 0, live.DefaultMaxPerClient)
	for range live.DefaultMaxPerClient {
		streams = append(streams, admin.openSSE("/live/export"))
	}
	if r := admin.get("/live/export"); r.status != http.StatusTooManyRequests {
		t.Fatalf("exceeding per-client SSE cap: got %d, want 429", r.status)
	}
	streams[0].close()
	deadline := time.Now().Add(time.Second)
	for {
		ctx, cancel := context.WithCancel(context.Background())
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, s.srv.URL+"/live/export", nil)
		res, err := admin.c.Do(req)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		code := res.StatusCode
		cancel()
		res.Body.Close()
		if code == http.StatusTooManyRequests && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		if code != http.StatusOK {
			t.Fatalf("after closing one stream: got %d, want 200", code)
		}
		break
	}
}
