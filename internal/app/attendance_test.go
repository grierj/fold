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

// R75, DEC-98: the list starts from Going and Maybe, guests marked; each
// press saves in place and says so; marking twice changes nothing; anyone
// may be added by name; visitors are a number kept from 0 to 500; and the
// audit log has ids, never names.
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

	// Someone waiting for an account is neither marked nor named.
	s.Writer.Exec(`INSERT INTO people (uid, name, email, status, created_at, updated_at) VALUES ('paula', 'Paula Pending', 'paula@example.org', 'pending', 0, 0)`)
	for _, present := range []string{"1", "0"} {
		if h := mark("paula@example.org", present, true); strings.Contains(h.body, "Paula") || !strings.HasSuffix(h.header.Get("HX-Redirect"), "done=refused") {
			t.Fatalf("someone pending, %s: %s %v", present, h.body, h.header)
		}
	}

	// Someone who didn't answer is found by name and added.
	found := lee.get(page + "?find=me")
	if !strings.Contains(found.body, "Nell Newcomer") || strings.Contains(between(found.body, `id="add-h"`, "</section>"), "Mia Member") {
		t.Fatalf("the search: %s", between(found.body, `id="add-h"`, "</section>"))
	}
	lee.post(page+"?find=me", page, url.Values{"person": {s.uidOf("nell@example.org")}, "present": {"1"}})
	if r := lee.get(page); !strings.Contains(between(r.body, "<ul", "</ul>"), "Nell Newcomer") || s.present(date) != 2 {
		t.Fatal("Nell wasn't added")
	}
	if r := lee.get("/dates/" + date); strings.Contains(between(r.body, `id="answer"`, "</section>"), "Nell") {
		t.Fatal("someone added by name shows in who's coming")
	}

	// Visitors are a number, kept from 0 to 500.
	visitors := func(v string) (int, resp) {
		r := htmxPost(lee, page, page+"/visitors", "#visitors", url.Values{"visitors": {v}})
		return s.Count(t, `SELECT visitors FROM dates WHERE uid = ?`, date), r
	}
	if n, r := visitors("2"); n != 2 || !strings.Contains(r.body, "Saved.") || !strings.Contains(r.body, `value="2"`) || !strings.Contains(r.body, `name="visitors" value="3"`) {
		t.Fatalf("2 visitors: %d %s", n, r.body)
	}
	if n, _ := visitors("900"); n != 500 {
		t.Fatalf("900 visitors kept as %d", n)
	}
	if n, _ := visitors("-3"); n != 0 {
		t.Fatalf("-3 visitors kept as %d", n)
	}
	if n, r := visitors("lots"); n != 0 || !strings.HasSuffix(r.header.Get("HX-Redirect"), "done=number") {
		t.Fatalf("not a number: %d %v", n, r.header)
	}
	visitors("2")
	if r := lee.get("/dates/" + date); !strings.Contains(r.body, "2 came · 2 visitors") {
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
	if n != 8 { // Mia, Gina, Mia off, Nell; 2, 500, 0, 2 visitors
		t.Errorf("%d audit rows", n)
	}
	if s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'attendance.mark' AND subjects = json_array(?, ?)`, date, s.uidOf("nell@example.org")) != 1 {
		t.Error("the mark isn't audited by the date's and the person's ids")
	}
}

// DEC-63, DEC-64, docs/HAZARDS.md section 2: a member, a guest, a leader of
// another group and a stranger get the not-found page and every POST
// refused, and the date page shows them no attendance at all.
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

// R75: those running the event take attendance from its start until a week
// after it ends, and then see only the count; admins take it any time
// after the start. Nobody takes it before the start or on a cancelled date.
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
