package app_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestCancelAndRestoreOneDate(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	group := s.start(admin, "Study", "public")
	uid := s.schedule(admin, group, eventForm("Study", "2026-12-01", "19:00", "weekly"))
	date := firstDate(admin.get("/events/" + uid).body)
	mia := s.member("Mia Member", "mia@example.org")
	mia.post("/groups/"+group, "/groups/"+group+"/join", nil)
	if r := mia.get("/dates/" + date); strings.Contains(r.body, "Manage this date") || strings.Contains(r.body, "Cancel this date") {
		t.Fatal("a member is offered date management")
	}
	if r := mia.post("/dates/"+date, "/dates/"+date+"/cancel", nil); r.status != http.StatusNotFound {
		t.Fatalf("a member cancelled: %d", r.status)
	}
	tools := between(admin.get("/dates/"+date).body, `aria-label="Date tools"`, "</section>")
	for _, want := range []string{"Manage this date", "Edit this date", "Who can see this date", "Cancel this date", "Only this date is cancelled"} {
		if !strings.Contains(tools, want) {
			t.Errorf("date tools missing %q", want)
		}
	}
	if r := admin.get("/dates/" + date + "/open"); !strings.Contains(r.body, "This event is public") || strings.Contains(r.body, `name="visibility"`) {
		t.Fatal("a public date should explain why it has no other visibility choices")
	}
	r := admin.post("/dates/"+date, "/dates/"+date+"/cancel", nil)
	if r.header.Get("Location") != "/dates/"+date+"?done=cancelled" {
		t.Fatalf("cancel: %d %s", r.status, r.header.Get("Location"))
	}
	if r := mia.get("/dates/" + date); !strings.Contains(r.body, "The people running the event cancelled this date.") {
		t.Fatal("the date page doesn't say it was cancelled by hand")
	}
	if r := mia.get("/events/" + uid); strings.Contains(r.body, "/dates/"+date) {
		t.Fatal("a member's list shows the cancelled date")
	}
	cancelled := between(admin.get("/events/"+uid).body, `href="/dates/`+date+`"`, "</a>")
	if !strings.Contains(cancelled, "Tue, Dec 1, ") || !strings.Contains(cancelled, "7:00 to 8:30 pm") || !strings.Contains(cancelled, "Cancelled") {
		t.Fatal("the leader has no way back to the cancelled date")
	}
	if r := admin.post("/dates/"+date, "/dates/"+date+"/cancel", nil); !strings.HasSuffix(r.header.Get("Location"), "done=gone") {
		t.Fatalf("a second cancel: %s", r.header.Get("Location"))
	}
	r = admin.post("/dates/"+date, "/dates/"+date+"/restore", nil)
	if !strings.HasSuffix(r.header.Get("Location"), "done=restored") {
		t.Fatalf("restore: %s", r.header.Get("Location"))
	}
	if r := mia.get("/events/" + uid); !strings.Contains(r.body, "/dates/"+date) {
		t.Fatal("the restored date is not back")
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action IN ('date.cancel', 'date.restore')`); n != 2 {
		t.Fatalf("%d audit rows", n)
	}
}

func TestOpenOneDateWider(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	mel := s.member("Mel Leader", "mel@example.org")
	group := s.start(mel, "Elders Prayer", "invite_only")
	admin.post("/admin/groups", "/admin/groups/"+group+"/approve", nil)
	form := eventForm("Prayer night", "2026-12-02", "19:00", "weekly")
	form.Set("visibility", "invite_only")
	uid := s.schedule(mel, group, form)
	date := firstDate(mel.get("/events/" + uid).body)
	open := "/dates/" + date + "/open"
	if r := mel.get(open); !strings.Contains(r.body, "The same as the event") || strings.Contains(r.body, `value="invite_only"`) {
		t.Fatal("the form offers narrower than the event")
	}
	if r := mel.post(open, open, url.Values{"visibility": {"invite_only"}}); r.status != http.StatusNotFound {
		t.Fatalf("a narrower date: %d", r.status)
	}
	if r := mel.post(open, open, url.Values{"visibility": {"public"}, "reason": {"Our open night."}}); !strings.HasSuffix(r.header.Get("Location"), "done=opened") {
		t.Fatalf("open: %d %s", r.status, r.header.Get("Location"))
	}
	stranger := s.browser()
	path := "/dates/" + date
	for _, step := range []resp{stranger.get(path), stranger.get(path + "/guest"), stranger.rsvp(date, "Gina Guest", "gina@example.org")} {
		if step.status != http.StatusOK || !strings.Contains(step.body, "Prayer night") ||
			!strings.Contains(step.body, `href="/signin?next=`+path+`"`) {
			t.Fatalf("visitor lost the opened date: %d", step.status)
		}
		for _, leak := range []string{"Elders Prayer", group, uid, "Mel Leader", "Event details", "Bring a Bible.", "Coffee at 6:45.", `name="scope"`} {
			if strings.Contains(step.body, leak) {
				t.Errorf("the opened date shows %q", leak)
			}
		}
	}
	mia := s.member("Mia Member", "mia@example.org")
	answer(mia, date, "going", "date")
	home := mia.get("/").body
	if !strings.Contains(home, "Prayer night") || strings.Contains(home, "Elders Prayer") || strings.Contains(home, group) ||
		strings.Contains(home, uid) || strings.Contains(home, "Bring a Bible.") || len(dateUIDs(home)) != 1 {
		t.Fatal("Home should show only the open date, without private group or series details")
	}
	if r := stranger.get("/events/" + uid); r.status != http.StatusNotFound {
		t.Fatal("the event shows to a stranger")
	}
	if r := admin.get("/notices"); !strings.Contains(r.body, "Mel Leader opened a date of “Prayer night” to everyone.") || !strings.Contains(r.body, "Our open night.") {
		t.Fatalf("the admin's notice: %s", between(r.body, "<main", "</main>"))
	}
	if r := mel.get("/dates/" + date); !strings.Contains(r.body, "open wider than the rest of the event") {
		t.Fatal("the leader is not told the date is opened")
	}
}

func TestPublicDateOfChurchWideEvent(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	form := eventForm("Christmas service", "2026-12-24", "18:00", "once")
	form.Set("visibility", "church")
	loc := admin.post("/events/new", "/events/new", form).header.Get("Location")
	path := "/dates/" + firstDate(admin.get(loc).body)
	admin.post(path+"/open", path+"/open", url.Values{"visibility": {"public"}})
	public := s.browser().get(path)
	if public.status != http.StatusOK || !strings.Contains(public.body, "Christmas service") {
		t.Fatal("the visitor cannot see the open invitation")
	}
	member := s.member("Mia Member", "mia@example.org").get(path)
	for _, detail := range []string{"Church-wide", "Bring a Bible.", "Event details"} {
		if strings.Contains(public.body, detail) || !strings.Contains(member.body, detail) {
			t.Errorf("only the member should see %q", detail)
		}
	}
}

func TestChurchWideEventAndHosts(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	if r := mia.get("/events/new"); r.status != http.StatusNotFound {
		t.Fatal("a member reached the church-wide form")
	}
	if r := admin.get("/admin/events"); !strings.Contains(r.body, "No church-wide events yet") || !strings.Contains(r.body, `href="/events/new"`) {
		t.Fatal("no way in from the admin pages")
	}
	form := eventForm("Christmas Eve service", "2026-12-24", "18:00", "once")
	form.Set("visibility", "invite_only")
	if r := admin.post("/events/new", "/events/new", form); r.status != http.StatusNotFound {
		t.Fatalf("an invite-only church-wide event: %d", r.status)
	}
	form.Set("visibility", "church")
	r := admin.post("/events/new", "/events/new", form)
	loc := r.header.Get("Location")
	if !strings.HasPrefix(loc, "/events/") {
		t.Fatalf("create: %d %s", r.status, between(r.body, "<main", "</main>"))
	}
	uid := strings.TrimPrefix(strings.SplitN(loc, "?", 2)[0], "/events/")
	if r := mia.get("/events/" + uid); r.status != http.StatusOK || !strings.Contains(r.body, "Church-wide") || strings.Contains(r.body, "Edit the event") {
		t.Fatalf("a member's view: %d", r.status)
	}
	if r := s.browser().get("/events/" + uid); r.status != http.StatusNotFound {
		t.Fatal("a church-only event shows to a stranger")
	}
	if r := mia.get("/events/" + uid + "/hosts"); r.status != http.StatusNotFound {
		t.Fatal("a member reached the hosts page")
	}
	hosts := "/events/" + uid + "/hosts"
	r = admin.get(hosts + "?find=Mia")
	if !strings.Contains(r.body, "Mia Member") || strings.Contains(r.body, "mia@example.org") {
		t.Fatal("the search doesn't find a name, or shows an address")
	}
	admin.post(hosts, hosts+"/add", url.Values{"person": {personUID(s, "mia@example.org")}})
	if r := admin.post(hosts, hosts+"/add", url.Values{"person": {personUID(s, "mia@example.org")}}); !strings.Contains(r.header.Get("Location"), "done=same") {
		t.Fatalf("adding a host twice says it happened: %s", r.header.Get("Location"))
	}
	if r := mia.get("/notices"); !strings.Contains(r.body, "Pat Admin made you a host of “Christmas Eve service”.") {
		t.Fatal("the host was not told")
	}
	if r := s.browser().get("/admin/events"); r.status != http.StatusNotFound {
		t.Fatal("the admin list shows to a stranger")
	}
	if r := mia.get("/events/" + uid); !strings.Contains(r.body, "Hosted by Mia Member") || !strings.Contains(r.body, "Edit the event") {
		t.Fatal("the host can't run it")
	}
	edit := "/events/" + uid + "/edit"
	changed := editForm(eventForm("Christmas Eve candlelight", "2026-12-24", "18:00", "once"), "1")
	changed.Set("visibility", "public")
	if r := mia.post(edit, edit, changed); r.status != http.StatusSeeOther {
		t.Fatalf("the host's edit: %d", r.status)
	}
	if r := mia.get(hosts); !strings.Contains(r.body, "Remove Mia Member as a host?") {
		t.Fatal("the host can't see the hosts")
	}
	s.Writer.Exec(`UPDATE people SET status = 'disabled' WHERE email = 'mia@example.org'`)
	if r := admin.get("/events/" + uid); strings.Contains(r.body, "Hosted by") {
		t.Fatal("a disabled host is still named")
	}
	s.Writer.Exec(`UPDATE people SET status = 'active' WHERE email = 'mia@example.org'`)
	admin.post(hosts, hosts+"/"+personUID(s, "mia@example.org")+"/remove", nil)
	if r := mia.get(edit); r.status != http.StatusNotFound {
		t.Fatal("a removed host can still edit")
	}
	r = admin.post("/events/"+uid, "/events/"+uid+"/delete", nil)
	if r.header.Get("Location") != "/?done=event-deleted" {
		t.Fatalf("after deleting a church-wide event: %s", r.header.Get("Location"))
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action IN ('event.host_add', 'event.host_remove')`); n != 2 {
		t.Fatalf("%d host audit rows", n)
	}
}

// The reason box offers itself only for a change that would open the event
// or date wider than it already is and than its group: a reason typed for
// anything else would be kept nowhere.
func TestReasonOnlyForANewOpening(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	group := s.start(admin, "Elders Prayer", "invite_only")
	form := eventForm("Open house", "2026-12-02", "19:00", "weekly")
	form.Set("visibility", "church")
	uid := s.schedule(admin, group, form)
	if r := admin.get("/events/" + uid + "/edit"); !strings.Contains(r.body, `data-group="church"`) {
		t.Fatal("the edit form measures openings from the group, not from the event's own wider visibility")
	}
	date := firstDate(admin.get("/events/" + uid).body)
	open := "/dates/" + date + "/open"
	admin.post(open, open, url.Values{"visibility": {"public"}})
	if r := admin.get(open); !strings.Contains(r.body, `data-group="public"`) {
		t.Fatal("the date form offers a reason for a date already open to everyone")
	}
}

func TestDateVisibilityAfterSeriesOpens(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	group := s.start(admin, "Study", "public")
	form := eventForm("Study", "2026-12-02", "19:00", "weekly")
	form.Set("visibility", "church")
	event := "/events/" + s.schedule(admin, group, form)
	date := firstDate(admin.get(event).body)
	open := "/dates/" + date + "/open"
	if r := admin.post(open, open, url.Values{"visibility": {"public"}}); r.status != http.StatusSeeOther {
		t.Fatal("couldn't open one date")
	}
	form.Set("visibility", "public")
	if r := admin.post(event+"/edit", event+"/edit", editForm(form, "1")); r.status != http.StatusSeeOther {
		t.Fatal("couldn't open the series")
	}
	r := admin.get(open)
	if !strings.Contains(between(r.body, `id="vis-series"`, ">"), "checked") || !strings.Contains(r.body, "Saving clears") {
		t.Fatal("the date should show the event's visibility and explain how to clear its previous setting")
	}
	if s.Count(t, `SELECT count(*) FROM dates WHERE uid=? AND visibility='public'`, date) != 1 {
		t.Fatal("the date's setting changed without saving it")
	}
	if r := admin.post(open, open, url.Values{"visibility": {""}}); r.status != http.StatusSeeOther || !strings.Contains(admin.get(open).body, "This event is public") {
		t.Fatal("saving should return the date to the event's visibility")
	}
}

// An opening notice goes when its group is deleted, rather than pointing at
// a missing page.
func TestOpeningNoticeGoesWithItsGroup(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	mel := s.member("Mel Leader", "mel@example.org")
	group := s.start(mel, "Elders Prayer", "invite_only")
	admin.post("/admin/groups", "/admin/groups/"+group+"/approve", nil)
	s.schedule(mel, group, eventForm("Open house", "2026-12-02", "19:00", "once"))
	if r := admin.get("/notices"); !strings.Contains(r.body, "opened “Open house”") {
		t.Fatal("no opening notice")
	}
	admin.post("/groups/"+group, "/groups/"+group+"/delete", nil)
	if r := admin.get("/notices"); r.status != http.StatusOK || strings.Contains(r.body, "Open house") {
		t.Fatalf("after the group was deleted: %d", r.status)
	}
}

func TestUndoneOpeningLeavesTheBell(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	mel := s.member("Mel Leader", "mel@example.org")
	group := s.start(mel, "Elders Prayer", "invite_only")
	admin.post("/admin/groups", "/admin/groups/"+group+"/approve", nil)
	uid := s.schedule(mel, group, eventForm("Open house", "2026-12-02", "19:00", "once"))
	if r := admin.get("/notices"); !strings.Contains(r.body, "opened “Open house”") {
		t.Fatal("no opening notice")
	}
	edit := "/events/" + uid + "/edit"
	narrowed := editForm(eventForm("Open house", "2026-12-02", "19:00", "once"), "1")
	narrowed.Set("visibility", "invite_only")
	if r := mel.post(edit, edit, narrowed); r.status != http.StatusOK || !strings.Contains(r.body, "Nobody is removed.") {
		t.Fatalf("narrowing didn't ask first: %d", r.status)
	}
	narrowed.Set("private", "yes")
	if r := mel.post(edit, edit, narrowed); r.status != http.StatusSeeOther {
		t.Fatalf("narrowing: %d", r.status)
	}
	if r := admin.get("/notices"); strings.Contains(r.body, "Open house") {
		t.Fatal("the bell still says the event was opened")
	}
}

func TestLongInvitationKeepsTheRestWithinReach(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	group := s.start(admin, "Young Adults", "public")
	form := eventForm("Potluck", "2026-12-01", "19:00", "once")
	rest := strings.Repeat("🥘 Bring a dish. ", 20) + "We'll have plates."
	form.Set("about", "Come for dinner.\n"+rest)
	uid := s.schedule(admin, group, form)
	date := firstDate(admin.get("/events/" + uid).body)
	body := s.browser().get("/dates/" + date).body
	intro := between(body, "<main", "Read the rest")
	extra := between(body, "Read the rest", "</details>")
	if !strings.Contains(intro, "Come for dinner.") || !strings.Contains(extra, strings.ReplaceAll(rest, "'", "&#39;")) {
		t.Fatal("the invitation should keep the introduction visible and offer the rest before the RSVP")
	}
	if !strings.Contains(body, "Event details</a>") || strings.Contains(body, "and other dates") {
		t.Error("a one-time event should not promise other dates")
	}
}

func TestInvitationIncludesDescriptionAndScopedRSVP(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	group := s.start(admin, "Young Adults", "public")
	form := eventForm("Game night", "2026-12-01", "19:00", "weekly")
	form.Set("about", "Bring a friend & a game.\nWe’ll teach you to play.")
	form.Set("place", "1200 Elm St - Youth room")
	uid := s.schedule(admin, group, form)
	date := firstDate(admin.get("/events/" + uid).body)
	path := "/dates/" + date
	for _, b := range []*browser{admin, s.browser()} {
		body := b.get(path).body
		intro, answer := strings.Index(body, "Bring a friend &amp; a game."), strings.Index(body, `id="answer"`)
		if intro < 0 || intro >= answer || !strings.Contains(body, "We’ll teach you to play.") {
			t.Error("the invitation should explain the event before asking for a response")
		}
		for _, want := range []string{"1200 Elm St - Youth room", "query=1200&#43;Elm&#43;St", `src="/static/covers/games.png?v=`, `href="/events/` + uid + `"`} {
			if !strings.Contains(body, want) {
				t.Errorf("invitation missing %q", want)
			}
		}
	}
	if body := admin.get(path).body; !strings.Contains(body, `<select class="input" id="scope" name="scope"`) || !strings.Contains(body, `value="date" selected>Just this date`) {
		t.Error("series RSVP must default visibly to this date")
	}
	if body := s.browser().get(path).body; strings.Contains(body, `name="scope"`) || !strings.Contains(body, "RSVP as a guest") {
		t.Error("visitors should see a guest RSVP without series options")
	}
}
