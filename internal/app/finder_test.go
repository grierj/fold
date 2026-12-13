package app_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func found(body, name string) bool { return strings.Contains(body, ">"+name+"</a>") }

// A group's picture follows its visible name, even when different viewers
// and filters see different first meetings.
func TestGroupCoverAcrossViews(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	group := s.start(admin, "Choir", "public")
	page := "/groups/" + group
	visitor := s.browser()
	src := between(visitor.get(page).body, `class="invitation-cover" src="`, `"`)
	if !strings.HasPrefix(src, "/static/covers/music.png?v=") {
		t.Fatalf("Choir without meetings got %q", src)
	}
	private := eventForm("Game night", "2026-12-01", "19:00", "once")
	private.Set("visibility", "invite_only")
	s.schedule(admin, group, private)
	s.schedule(admin, group, eventForm("Potluck", "2026-12-03", "18:00", "once"))
	mia := s.member("Mia Member", "mia@example.org")
	for _, tc := range []struct {
		who  *browser
		path string
	}{
		{visitor, page}, {visitor, "/groups?day=thu"}, {admin, page + "?day=tue"}, {admin, "/groups"},
		{visitor, "/"}, {mia, "/"}, {admin, "/"}, {admin, "/admin/people/" + s.uidOf("pat@cloverdale.example")},
	} {
		r := tc.who.get(tc.path)
		if r.status != http.StatusOK || !strings.Contains(r.body, `src="`+src+`"`) {
			t.Errorf("%s missing Choir artwork %s (status %d)", tc.path, src, r.status)
		}
	}
}

// The finder filters by day and time of day from the dates the viewer may see. A
// group whose only Tuesday meeting is invite-only is not under Tuesday for an
// outsider, and its card gives the hidden date's time to nobody who may not see
// it.
func TestFinderUsesOnlyVisibleDates(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	group := s.start(admin, "Supper Club", "public")
	private := eventForm("Leaders' supper", "2026-12-01", "19:00", "once") // a Tuesday
	private.Set("visibility", "invite_only")
	s.schedule(admin, group, private)
	s.schedule(admin, group, eventForm("Supper", "2026-12-03", "18:00", "once")) // a Thursday
	mia := s.member("Mia Member", "mia@example.org")
	for _, b := range []*browser{mia, s.browser()} {
		if r := b.get("/groups?day=tue"); r.status != http.StatusOK || found(r.body, "Supper Club") || !strings.Contains(r.body, "No groups meet then") {
			t.Error("an outsider finds the group by its invite-only Tuesday")
		}
		r := b.get("/groups?day=thu&time=evening")
		if !found(r.body, "Supper Club") || !strings.Contains(r.body, "Next match: Thu, Dec 3, 6:00 pm") || strings.Contains(r.body, "Dec 1") {
			t.Error("the group's card is not by its visible Thursday")
		}
	}
	if r := admin.get("/groups?day=tue"); !found(r.body, "Supper Club") || !strings.Contains(r.body, "Next match: Tue, Dec 1, 7:00 pm") {
		t.Fatal("the leader does not find their own group by its Tuesday")
	}
	if r := mia.get("/groups?q=supper&day=tue"); !strings.Contains(r.body, "No groups match that search on those days and times") ||
		!strings.Contains(r.body, `href="/groups?q=supper">Clear filters`) {
		t.Error("a search with filters and no results does not say so, or offer to clear the filters")
	}
	if r := mia.get("/groups?day=funday&time=midnight"); !found(r.body, "Supper Club") {
		t.Fatal("an unknown filter is not ignored")
	}
}

// The day and time are the viewer's: an 11:30 pm Boise meeting is a
// Wednesday morning in New York. Noon is afternoon and 5 pm is evening, and
// days stay whole across the night the clocks change.
func TestFinderDaysAndTimesAreTheViewers(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	for _, g := range []struct{ name, day, at string }{
		{"Night Owls", "2026-12-01", "23:30"}, {"Lunch Bunch", "2026-12-02", "12:00"}, {"Supper Club", "2026-12-02", "17:00"},
		{"Early Risers", "2027-03-15", "00:30"},
	} {
		group := s.start(admin, g.name, "public")
		s.schedule(admin, group, eventForm(g.name, g.day, g.at, "once"))
	}
	mia := s.member("Mia Member", "mia@example.org")
	setZone(s, "mia@example.org", "America/New_York")
	cases := []struct {
		b       *browser
		query   string
		in, out []string
	}{
		{admin, "day=tue&time=evening", []string{"Night Owls"}, []string{"Lunch Bunch"}},
		{mia, "day=wed&time=morning", []string{"Night Owls"}, []string{"Lunch Bunch", "Supper Club"}},
		{mia, "day=tue", nil, []string{"Night Owls"}},
		{admin, "time=afternoon", []string{"Lunch Bunch"}, []string{"Supper Club", "Night Owls"}},
		{admin, "time=evening", []string{"Supper Club", "Night Owls"}, []string{"Lunch Bunch"}},
		{admin, "time=morning", nil, []string{"Lunch Bunch"}},
	}
	for _, c := range cases {
		r := c.b.get("/groups?" + c.query)
		for _, name := range c.in {
			if !found(r.body, name) {
				t.Errorf("%s: %s missing", c.query, name)
			}
		}
		for _, name := range c.out {
			if found(r.body, name) {
				t.Errorf("%s: %s listed", c.query, name)
			}
		}
	}
	// A time in the viewer's zone names it when the event keeps another, on the
	// group's card and on Home.
	if r := mia.get("/groups"); !strings.Contains(r.body, "Next: Wed, Dec 2, 1:30 am New York time") {
		t.Error("New York's card does not name its zone")
	}
	if r := admin.get("/groups"); !strings.Contains(r.body, "Next: Tue, Dec 1, 11:30 pm</p>") {
		t.Error("Boise's card names a zone it shares with the event")
	}
	if r := mia.get("/"); !strings.Contains(r.body, "Meets next Wed, Dec 2, 1:30 am New York time") {
		t.Error("Home's groups meeting soon do not name the zone")
	}
	var night string
	s.Writer.QueryRow(`SELECT d.uid FROM dates d JOIN events e ON e.id = d.event_id WHERE e.title = 'Night Owls'`).Scan(&night)
	answer(mia, night, "going", "date")
	if r := mia.get("/"); !strings.Contains(r.body, "Wed, Dec 2, 1:30 to 3:00 am New York time") {
		t.Errorf("Home's Coming up does not name the zone: %q %s", night, between(r.body, "Coming up", "</section>"))
	}
	// Eight weeks before Monday 15 March 2027, the Sunday before it is 23
	// hours long.
	s.Clock.Set(time.Date(2027, 3, 8, 17, 0, 0, 0, time.UTC))
	if r := admin.get("/groups?day=mon&time=morning"); !found(r.body, "Early Risers") {
		t.Error("a Monday 12:30 am meeting after the change is not on Monday")
	}
	if r := admin.get("/groups?day=sun"); found(r.body, "Early Risers") {
		t.Error("a Monday 12:30 am meeting after the change is on Sunday")
	}
}

func TestGroupsSortByNextMeeting(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	links := map[string]string{}
	for _, g := range []struct{ name, day string }{{"Alpha", "2026-12-10"}, {"Bravo", "2026-12-01"}, {"Charlie", ""}} {
		group := s.start(admin, g.name, "public")
		links[g.name] = `href="/groups/` + group + `"`
		if g.day != "" {
			s.schedule(admin, group, eventForm(g.name, g.day, "19:00", "once"))
		}
	}
	for _, page := range []string{"/groups", "/"} {
		body := admin.get(page).body
		b, a, c := strings.Index(body, links["Bravo"]), strings.Index(body, links["Alpha"]), strings.Index(body, links["Charlie"])
		if b < 0 || !(b < a && a < c) {
			t.Errorf("%s is not by next meeting: Bravo %d, Alpha %d, Charlie %d", page, b, a, c)
		}
	}
}

func TestFinderShowsAndSortsByNextMatch(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	group := s.start(admin, "Young Adults", "public")
	s.schedule(admin, group, eventForm("Coffee", "2026-12-01", "08:00", "once"))
	s.schedule(admin, group, eventForm("Game night", "2026-12-04", "18:30", "once"))
	choir := s.start(admin, "Choir", "public")
	s.schedule(admin, choir, eventForm("Rehearsal", "2026-12-02", "19:00", "once"))
	b := s.browser()
	body := b.get("/groups?time=evening").body
	if !strings.Contains(body, "Next match: Fri, Dec 4, 6:30 pm") || strings.Contains(body, "Dec 1") ||
		!found(body, "Choir") || strings.Index(body, ">Choir</a>") > strings.Index(body, ">Young Adults</a>") ||
		!strings.Contains(body, "Clear filters") {
		t.Fatal("expected Wednesday rehearsal then Friday game night, with a way to clear the filter")
	}
	if !strings.Contains(b.get("/groups").body, "Next: Tue, Dec 1, 8:00 am") {
		t.Fatal("clearing filters should bring back the earlier coffee meeting")
	}
}

// Filtering must happen before the group page takes its first five meetings.
// Use the viewer's clock and that meeting's actual place, even after an edit.
func TestFinderFollowsTheMatchingMeeting(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	group := s.start(admin, "Choir", "public")
	path := "/groups/" + group
	s.schedule(admin, group, eventForm("Rehearsal", "2026-11-26", "08:00", "weekly"))
	event := s.schedule(admin, group, eventForm("Late prayer", "2027-01-01", "23:30", "once"))
	date := firstDate(admin.get("/events/" + event).body)
	if r := admin.submitDate("/dates/"+date+"/edit", url.Values{"time": {"23:30"}, "hours": {"1"}, "minutes": {"30"}, "place": {"Sanctuary"}}); r.status != http.StatusSeeOther {
		t.Fatal("couldn't move prayer to the sanctuary")
	}
	mia := s.member("Mia Member", "mia@example.org")
	setZone(s, "mia@example.org", "America/New_York")
	filter := "?day=sat&time=morning"
	if r := mia.get("/groups" + filter + "&q=Choir"); !strings.Contains(r.body, "1 group</h2>") ||
		!strings.Contains(r.body, "Next match: Sat, Jan 2, 2027, 1:30 am New York time") ||
		!strings.Contains(r.body, `href="`+path+`?day=sat&amp;time=morning"`) {
		t.Fatal("the group card should keep only the valid schedule filters")
	}
	if body := mia.get(path).body; strings.Contains(body, date) || !strings.Contains(body, "Rehearsal") {
		t.Fatal("test needs more than five earlier meetings")
	}
	body := mia.get(path + filter).body
	for _, want := range []string{"Saturdays · Morning", "Late prayer", "Sanctuary", "1:30 to 3:00 am New York time", `href="/dates/` + date + `"`, `href="` + path + `">Clear filters`} {
		if !strings.Contains(body, want) {
			t.Errorf("matching meeting missing %q", want)
		}
	}
	if strings.Contains(body, "Rehearsal") || strings.Contains(body, "Room 4") || strings.Contains(body, "/members") {
		t.Fatal("saw unrelated dates, stale place or member list before joining")
	}
	if r := admin.get(path + filter); !strings.Contains(r.body, "No meetings match") || strings.Contains(r.body, date) {
		t.Fatal("a shared link should apply the filter in the new viewer's time zone")
	}
	if _, err := s.Writer.Exec(`UPDATE events SET visibility='invite_only' WHERE uid=?`, event); err != nil {
		t.Fatal(err)
	}
	body = mia.get(path + filter).body
	if !strings.Contains(body, "No meetings match") || strings.Contains(body, date) || strings.Contains(body, "Sanctuary") || strings.Contains(body, "Late prayer") {
		t.Fatal("a private meeting stayed on the filtered group page")
	}
}

func TestGroupGuestAndNewcomer(t *testing.T) {
	s, _, event, date := publicDate(t, "")
	path := "/groups/" + s.groupOf(event)
	g := s.guestGoing(date, "Gina Guest", "gina@example.org")
	if body := g.get(path).body; !strings.Contains(body, "as a guest") || !strings.Contains(body, `href="/request"`) || strings.Contains(body, "/join") || strings.Contains(body, "/members") {
		t.Fatal("guest needs an account request and no member actions")
	}
	if body := s.browser().get(path + "?time=invalid&day=holiday").body; !strings.Contains(body, "Sign in to join") ||
		!strings.Contains(body, `href="/request"`) || strings.Contains(body, "Matching meetings") || !strings.Contains(body, "Supper") {
		t.Fatal("newcomer needs both ways in and unrecognized filters ignored")
	}
	if _, err := s.Writer.Exec(`UPDATE groups SET visibility='church'`); err != nil {
		t.Fatal(err)
	}
	if body := g.get("/groups").body; !strings.Contains(body, `href="/request"`) || strings.Contains(body, "Sign in to see") {
		t.Fatal("an empty directory should offer a guest an account, not another sign-in")
	}
	if body := s.browser().get("/groups").body; !strings.Contains(body, `href="/signin?next=/groups"`) {
		t.Fatal("a visitor should return to the empty directory after sign-in")
	}
}

func TestFinderSearchKeepsWholeCharacters(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	name := strings.Repeat("音", 35)
	s.start(admin, name, "public")
	if body := s.browser().get("/groups?q=" + url.QueryEscape("  "+name+"  ")).body; !found(body, name) || !strings.Contains(body, `value="`+name+`"`) {
		t.Fatal("a short search should trim spaces and keep the whole name")
	}
}
