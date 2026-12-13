package app_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// attendanceSite is a public group led by Lee, not an admin, with a supper
// at 11 in Boise today, an hour after the clock starts: Mia said Going, Max
// Maybe, Cal Can't go, and Gina is a guest going. Nell is a member who did
// not answer, and Olga leads another group. The clock then moves past the
// start.
func attendanceSite(t *testing.T) (s *site, admin, lee *browser, date string) {
	s = newSite(t)
	admin = s.finishSetup()
	lee = s.member("Lee Leader", "lee@example.org")
	group := s.start(lee, "Supper Club", "public")
	admin.post("/admin/groups", "/admin/groups/"+group+"/approve", nil)
	event := s.schedule(lee, group, eventForm("Supper", "2026-11-25", "11:00", "once"))
	date = firstDate(lee.get("/events/" + event).body)
	for name, answer := range map[string]string{"Mia Member": "going", "Max Maybe": "maybe", "Cal Cant": "cant"} {
		b := s.member(name, strings.ToLower(strings.Fields(name)[0])+"@example.org")
		b.post("/groups/"+group, "/groups/"+group+"/join", nil)
		if r := b.post("/dates/"+date, "/dates/"+date+"/answer", url.Values{"answer": {answer}}); r.status != http.StatusSeeOther {
			t.Fatalf("%s answers: %d", name, r.status)
		}
	}
	s.guestGoing(date, "Gina Guest", "gina@example.org")
	s.member("Nell Newcomer", "nell@example.org")
	olga := s.member("Olga Other", "olga@example.org")
	admin.post("/admin/groups", "/admin/groups/"+s.start(olga, "Other Club", "public")+"/approve", nil)
	s.Clock.Advance(90 * time.Minute)
	return s, admin, lee, date
}

func (s *site) present(date string) int {
	return s.Count(s.t, `SELECT count(*) FROM attendance t JOIN dates d ON d.id = t.date_id WHERE d.uid = ?`, date)
}

// The list starts from Going and Maybe, guests marked; each press saves in place
// and says so; marking twice changes nothing; anyone may be added by name;
// visitors are a number from 0 to 500; the date page counts them; and the audit
// log has ids, never names.
func TestTakeAttendance(t *testing.T) {
	s, _, lee, date := attendanceSite(t)
	page := "/dates/" + date + "/attendance"
	if r := lee.get("/dates/" + date); !strings.Contains(r.body, "been taken yet.") || !strings.Contains(r.body, `href="`+page+`"`) {
		t.Fatalf("the date page offers no attendance: %s", between(r.body, "<main", "</main>"))
	}
	r := lee.get(page)
	list := between(r.body, "<ul", "</ul>")
	gina, max, mia := strings.Index(list, "Gina Guest"), strings.Index(list, "Max Maybe"), strings.Index(list, "Mia Member")
	if r.status != http.StatusOK || gina < 0 || !(gina < max && max < mia) || strings.Contains(list, "Cal Cant") || !strings.Contains(list, `Gina Guest <span class="tag">Guest</span>`) {
		t.Fatalf("the list: %d %s", r.status, list)
	}
	mark := func(email, present string, htmx bool) resp {
		form := url.Values{"person": {s.uidOf(email)}, "present": {present}}
		if htmx {
			return htmxPost(lee, page, page, "", form)
		}
		return lee.post(page, page, form)
	}
	h := mark("mia@example.org", "1", true)
	if h.status != http.StatusOK || strings.Contains(h.body, "<main") || !strings.Contains(h.body, `aria-pressed="true"`) || !strings.Contains(h.body, "Saved.") ||
		!strings.Contains(h.body, `value="0"`) || !strings.Contains(h.body, "Mia Member") {
		t.Fatalf("a press: %d %s", h.status, h.body)
	}
	if r := lee.get("/dates/" + date); !strings.Contains(r.body, ">1 came</p>") {
		t.Fatalf("one came: %s", between(r.body, `id="attended-h"`, "</section>"))
	}
	mark("mia@example.org", "1", true)
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'attendance.mark'`); n != 1 || s.present(date) != 1 {
		t.Fatalf("marking twice: %d audit rows, %d present", n, s.present(date))
	}
	if r := mark("gina@example.org", "1", false); r.status != http.StatusSeeOther || !strings.HasSuffix(r.header.Get("Location"), page+"?done=saved") {
		t.Fatalf("without htmx: %d %s", r.status, r.header.Get("Location"))
	}
	if h := mark("mia@example.org", "0", true); !strings.Contains(h.body, `aria-pressed="false"`) || s.present(date) != 1 {
		t.Fatalf("unmarking: %s", h.body)
	}
	mark("mia@example.org", "0", true)
	if r := mark("cal@example.org", "0", false); !strings.HasSuffix(r.header.Get("Location"), "done=saved") {
		t.Fatal("unmarking someone not marked")
	}
	if mark("cal@example.org", "1", false); s.present(date) != 2 {
		t.Fatal("someone who said Can't go but came isn't marked")
	}
	if r := mark("max@example.org", "yes", true); !strings.HasSuffix(r.header.Get("HX-Redirect"), "done=refused") || s.present(date) != 2 {
		t.Fatalf("present=yes: %v", r.header)
	}

	// Someone waiting for an account is neither marked nor named.
	s.Writer.Exec(`INSERT INTO people (uid, name, email, status, created_at, updated_at) VALUES ('paula', 'Paula Pending', 'paula@example.org', 'pending', 0, 0)`)
	for _, present := range []string{"1", "0"} {
		if h := mark("paula@example.org", present, true); strings.Contains(h.body, "Paula") || !strings.HasSuffix(h.header.Get("HX-Redirect"), "done=refused") {
			t.Fatalf("someone pending, %s: %s %v", present, h.body, h.header)
		}
	}
	paula := url.Values{"person": {"paula"}, "present": {"1"}, "find": {"me"}}
	if r := lee.post(page+"?find=me", page, paula); !strings.HasSuffix(r.header.Get("Location"), page+"?done=refused&find=me") {
		t.Fatalf("a refused add loses the search: %s", r.header.Get("Location"))
	}

	// Someone who didn't answer is found by name and added.
	if r := lee.get(page + "?find=m"); !strings.Contains(between(r.body, `id="add-h"`, "</section>"), "Enter at least two letters") {
		t.Fatal("a short search gives no feedback by the search field")
	}
	found := lee.get(page + "?find=me")
	if !strings.Contains(found.body, "Nell Newcomer") || strings.Contains(between(found.body, `id="add-h"`, "</section>"), "Mia Member") {
		t.Fatalf("the search: %s", between(found.body, `id="add-h"`, "</section>"))
	}
	if r := lee.get(page + "?find=" + url.QueryEscape(strings.Repeat("é", 101))); !strings.Contains(r.body, `value="`+strings.Repeat("é", 100)+`"`) {
		t.Fatal("a long search isn't cut at 100 characters")
	}
	lee.post(page+"?find=me", page, url.Values{"person": {s.uidOf("nell@example.org")}, "present": {"1"}, "find": {"me"}})
	if r := lee.get(page); !strings.Contains(between(r.body, "<ul", "</ul>"), "Nell Newcomer") || s.present(date) != 3 {
		t.Fatal("Nell wasn't added")
	}
	if r := lee.get("/dates/" + date); strings.Contains(between(r.body, `id="answer"`, "</section>"), "Nell") {
		t.Fatal("someone added by name shows in who's coming")
	}

	// Visitors are a number from 0 to 500.
	visitors := func(v string) (int, resp) {
		r := htmxPost(lee, page, page+"/visitors", "#visitors", url.Values{"visitors": {v}})
		return s.Count(t, `SELECT visitors FROM dates WHERE uid = ?`, date), r
	}
	if n, r := visitors("2"); n != 2 || !strings.Contains(r.body, "Saved.") || !strings.Contains(r.body, `value="2"`) || !strings.Contains(r.body, `name="delta" value="1"`) {
		t.Fatalf("2 visitors: %d %s", n, r.body)
	}
	for _, v := range []string{"900", "-3", "lots"} {
		if n, r := visitors(v); n != 2 || !strings.HasSuffix(r.header.Get("HX-Redirect"), "done=number") {
			t.Fatalf("%s visitors: %d %v", v, n, r.header)
		}
	}
	if tally := between(lee.get(page).body, `id="tally"`, "</div>"); !strings.Contains(tally, `id="total">5</span> here`) ||
		!strings.Contains(tally, `id="marked-count">3</span>`) || !strings.Contains(tally, `id="visitor-total">2</span>`) {
		t.Fatalf("attendance total on full page: %s", tally)
	}
	visitors("1")
	if r := lee.get("/dates/" + date); !strings.Contains(r.body, ">3 came · 1 visitor</p>") {
		t.Fatalf("the count: %s", between(r.body, `id="attended-h"`, "</section>"))
	}

	// The audit log names the date and the person by id, never by name.
	rows, _ := s.Writer.Query(`SELECT coalesce(subjects, '') || coalesce(details, '') || coalesce(text, '') FROM audit_log WHERE action LIKE 'attendance.%'`)
	defer rows.Close()
	n := 0
	for rows.Next() {
		var row string
		rows.Scan(&row)
		if !strings.Contains(row, date) || strings.Contains(row, "Mia") || strings.Contains(row, "Gina") || strings.Contains(row, "Nell") || strings.Contains(row, "@") {
			t.Errorf("an audit row: %s", row)
		}
		n++
	}
	if n != 7 { // Mia, Gina, Mia off, Cal, Nell; 2 and 1 visitors
		t.Errorf("%d audit rows", n)
	}
	if s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'attendance.mark' AND subjects = json_array(?, ?)`, date, s.uidOf("nell@example.org")) != 1 {
		t.Error("the mark isn't audited by the date's and the person's ids")
	}
}

// A member, a guest, a leader of another group and a stranger get the not-found
// page and every POST refused, and the date page shows them no attendance at
// all.
func TestAttendanceIsHiddenFromEveryoneElse(t *testing.T) {
	s, _, lee, date := attendanceSite(t)
	page := "/dates/" + date + "/attendance"
	lee.post(page, page, url.Values{"person": {s.uidOf("mia@example.org")}, "present": {"1"}})
	for name, b := range map[string]*browser{"a member": s.sessionFor("mia@example.org"), "a guest": s.sessionFor("gina@example.org"),
		"a leader of another group": s.sessionFor("olga@example.org"), "a stranger": s.browser()} {
		if r := b.get(page); r.status != http.StatusNotFound {
			t.Errorf("%s opens the page: %d", name, r.status)
		}
		if name == "a guest" && !strings.Contains(b.get("/dates/"+date).body, "Cancel my RSVP") {
			t.Fatal("the guest isn't signed in as the guest")
		}
		if r := b.get("/dates/" + date); r.status != http.StatusOK || strings.Contains(r.body, " came") || strings.Contains(r.body, "attendance") ||
			strings.Contains(r.body, "Attendance") {
			t.Errorf("%s sees attendance on the date page: %d %s", name, r.status, between(r.body, "<main", "</main>"))
		}
		for path, form := range map[string]url.Values{page: {"person": {s.uidOf("nell@example.org")}, "present": {"1"}}, page + "/visitors": {"visitors": {"9"}}} {
			if r := b.post(map[bool]string{true: "/signin", false: "/dates/" + date}[name == "a stranger"], path, form); r.status != http.StatusNotFound {
				t.Errorf("%s posts %s: %d", name, path, r.status)
			}
		}
	}
	if s.present(date) != 1 || s.Count(t, `SELECT visitors FROM dates WHERE uid = ?`, date) != 0 {
		t.Fatal("a refused post changed something")
	}
}

// Those running the event take attendance from its start until a week after it
// ends, and then see only the count; admins take it any time after the start.
// Nobody takes it before the start or on a cancelled date.
func TestAttendanceWindow(t *testing.T) {
	s, _, lee, date := attendanceSite(t)
	page := "/dates/" + date + "/attendance"
	lee.post(page, page, url.Values{"person": {s.uidOf("mia@example.org")}, "present": {"1"}})
	s.Clock.Advance(7*24*time.Hour + time.Hour - time.Minute) // it is 11:30, and the supper ends at 12:30
	lee = s.sessionFor("lee@example.org")
	if r := lee.get(page); r.status != http.StatusOK {
		t.Fatalf("a day inside the week: %d", r.status)
	}
	if r := lee.get("/calendar?view=week&date=2026-11-25"); !strings.Contains(r.body, `href="/dates/`+date+`"`) {
		t.Fatal("the ended date isn't in its leader's calendar week")
	}
	s.Clock.Advance(2 * time.Minute)
	if r := lee.get(page); r.status != http.StatusNotFound {
		t.Fatalf("after the week: %d", r.status)
	}
	if r := htmxPost(lee, "/dates/"+date, page, "", url.Values{"person": {s.uidOf("max@example.org")}, "present": {"1"}}); r.status != http.StatusNotFound || r.header.Get("HX-Refresh") != "true" {
		t.Fatalf("a press after the week: %d %v", r.status, r.header)
	}
	if r := lee.get("/dates/" + date); !strings.Contains(r.body, "1 came") || strings.Contains(r.body, page) {
		t.Fatalf("the leader's date page after the week: %s", between(r.body, `id="attended-h"`, "</section>"))
	}
	s.Clock.Advance(300 * 24 * time.Hour)
	pat := s.sessionFor("pat@cloverdale.example")
	pat.giveCode("pat@cloverdale.example")
	if r := pat.get(page); r.status != http.StatusOK {
		t.Fatalf("an admin, months on: %d", r.status)
	}
	if r := pat.post(page, page, url.Values{"person": {s.uidOf("max@example.org")}, "present": {"1"}}); r.status != http.StatusSeeOther || s.present(date) != 2 {
		t.Fatalf("an admin's correction: %d", r.status)
	}
}

func TestNoAttendanceBeforeTheStartOrOnACancelledDate(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	group := s.start(admin, "Supper Club", "public")
	soon := firstDate(admin.get("/events/" + s.schedule(admin, group, eventForm("Supper", "2026-11-25", "11:00", "once"))).body)
	off := firstDate(admin.get("/events/" + s.schedule(admin, group, eventForm("Lunch", "2026-11-25", "12:00", "once"))).body)
	admin.post("/dates/"+off, "/dates/"+off+"/cancel", nil)
	if r := admin.get("/dates/" + soon + "/attendance"); r.status != http.StatusNotFound {
		t.Fatalf("before the start: %d", r.status)
	}
	if r := admin.get("/dates/" + soon); strings.Contains(r.body, "Attendance") {
		t.Fatal("the date page shows attendance before the start")
	}
	s.Clock.Advance(3 * time.Hour)
	if r := admin.get("/dates/" + soon + "/attendance"); r.status != http.StatusOK {
		t.Fatalf("after the start: %d", r.status)
	}
	admin.post("/dates/"+soon+"/attendance", "/dates/"+soon+"/attendance/visitors", url.Values{"visitors": {"2"}})
	if r := admin.get("/dates/" + soon); !strings.Contains(r.body, ">2 visitors</p>") {
		t.Fatalf("visitors alone: %s", between(r.body, `id="attended-h"`, "</section>"))
	}
	if r := admin.get("/dates/" + off + "/attendance"); r.status != http.StatusNotFound {
		t.Fatalf("a cancelled date: %d", r.status)
	}
	if r := admin.post("/dates/"+off, "/dates/"+off+"/attendance/visitors", url.Values{"visitors": {"3"}}); r.status != http.StatusNotFound {
		t.Fatalf("visitors on a cancelled date: %d", r.status)
	}
	if r := admin.get("/dates/" + off); strings.Contains(r.body, "Attendance") {
		t.Fatal("a cancelled date's page shows attendance")
	}
}

func TestWaitlistedPeopleAreOnTheList(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	group := s.start(admin, "Supper Club", "public")
	form := eventForm("Supper", "2026-11-25", "11:00", "once")
	form.Set("seats", "1")
	date := firstDate(admin.get("/events/" + s.schedule(admin, group, form)).body)
	for _, name := range []string{"Mia Member", "Will Waiting"} {
		b := s.member(name, strings.ToLower(strings.Fields(name)[0])+"@example.org")
		b.post("/groups/"+group, "/groups/"+group+"/join", nil)
		b.post("/dates/"+date, "/dates/"+date+"/answer", url.Values{"answer": {"going"}})
	}
	s.guestGoing(date, "Wanda Guest", "wanda@example.org")
	s.Clock.Advance(90 * time.Minute)
	page := "/dates/" + date + "/attendance"
	list := between(admin.get(page).body, "<ul", "</ul>")
	if !strings.Contains(list, `Will Waiting <span class="tag">On the waitlist</span>`) ||
		!strings.Contains(list, `Wanda Guest <span class="tag">Guest</span> <span class="tag">On the waitlist</span>`) {
		t.Fatalf("the list: %s", list)
	}
	for _, email := range []string{"will@example.org", "wanda@example.org"} {
		if r := admin.post(page, page, url.Values{"person": {s.uidOf(email)}, "present": {"1"}}); !strings.HasSuffix(r.header.Get("Location"), "done=saved") {
			t.Fatalf("%s: %s", email, r.header.Get("Location"))
		}
	}
	if s.present(date) != 2 {
		t.Fatalf("%d present", s.present(date))
	}
}

func TestAHostTakesAttendance(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	hana := s.member("Hana Host", "hana@example.org")
	mia := s.member("Mia Member", "mia@example.org")
	r := admin.post("/events/new", "/events/new", eventForm("Family supper", "2026-11-25", "11:00", "once"))
	event := strings.TrimPrefix(strings.SplitN(r.header.Get("Location"), "?", 2)[0], "/events/")
	admin.post("/events/"+event+"/hosts", "/events/"+event+"/hosts/add", url.Values{"person": {s.uidOf("hana@example.org")}})
	date := firstDate(admin.get("/events/" + event).body)
	s.Clock.Advance(90 * time.Minute)
	page := "/dates/" + date + "/attendance"
	if r := hana.get(page); r.status != http.StatusOK {
		t.Fatalf("the host opens the page: %d", r.status)
	}
	if r := hana.post(page, page, url.Values{"person": {s.uidOf("mia@example.org")}, "present": {"1"}}); !strings.HasSuffix(r.header.Get("Location"), "done=saved") || s.present(date) != 1 {
		t.Fatalf("the host marks Mia: %s", r.header.Get("Location"))
	}
	if r := mia.get(page); r.status != http.StatusNotFound {
		t.Fatalf("a member opens the page: %d", r.status)
	}
}

func TestAMultiDayDatesWeekRunsFromItsEnd(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	lee := s.member("Lee Leader", "lee@example.org")
	group := s.start(lee, "Retreat Team", "public")
	admin.post("/admin/groups", "/admin/groups/"+group+"/approve", nil)
	form := eventForm("Retreat", "2026-11-25", "11:00", "once")
	form.Set("hours", "72")
	form.Set("minutes", "0")
	page := "/dates/" + firstDate(lee.get("/events/"+s.schedule(lee, group, form)).body) + "/attendance"
	s.Clock.Advance(9 * 24 * time.Hour) // nine days after it began, six after it ended
	lee = s.sessionFor("lee@example.org")
	if r := lee.get(page); r.status != http.StatusOK {
		t.Fatalf("six days after the end: %d", r.status)
	}
	s.Clock.Advance(26 * time.Hour)
	if r := lee.get(page); r.status != http.StatusNotFound {
		t.Fatalf("a week and an hour after the end: %d", r.status)
	}
}

// The event page lists the dates that ended in the last 8 weeks to those
// who run its attendance, an admin outside the group included, so they can
// find them again; nobody else sees the list.
func TestRecentDatesOnTheEventPage(t *testing.T) {
	s, _, lee, date := attendanceSite(t)
	event := "/events/" + between(lee.get("/dates/"+date).body, `href="/events/`, `"`)
	link := `href="/dates/` + date + `"`
	if strings.Contains(lee.get(event).body, "Recent dates") {
		t.Fatal("a date still going on is recent")
	}
	s.Clock.Advance(2 * time.Hour)
	pat := s.sessionFor("pat@cloverdale.example")
	pat.giveCode("pat@cloverdale.example")
	for name, b := range map[string]*browser{"the leader": lee, "an admin outside the group": pat} {
		if r := b.get(event); !strings.Contains(between(r.body, `id="recent-h"`, "</section>"), link) {
			t.Errorf("%s has no recent dates: %s", name, between(r.body, "<main", "</main>"))
		}
	}
	if r := s.sessionFor("mia@example.org").get(event); strings.Contains(r.body, "Recent dates") {
		t.Error("a member sees recent dates")
	}
	s.Clock.Advance(8 * 7 * 24 * time.Hour)
	pat = s.sessionFor("pat@cloverdale.example")
	pat.giveCode("pat@cloverdale.example")
	if r := pat.get(event); strings.Contains(r.body, "Recent dates") {
		t.Error("a date that ended more than 8 weeks ago is recent")
	}
}
