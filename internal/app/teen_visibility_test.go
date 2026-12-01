package app_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// These are an already-approved teen's reads and writes after signing in.
func TestTeenContactAndRoles(t *testing.T) {
	s := newSite(t)
	admin, leader, member, group := studyGroup(t, s)
	const email = "quinn@example.org"
	teen := s.member("Quinn Miller", email)
	if _, err := s.Writer.Exec("UPDATE people SET teen_birth_date = '2011-02-17' WHERE email = ?", email); err != nil {
		t.Fatal(err)
	}
	uid := personUID(s, email)
	page := "/groups/" + group
	roster := page + "/members"
	const badge = `Quinn Miller <span class="tag">Teen</span>`
	if got := leader.get(roster + "?find=Quinn"); !strings.Contains(got.body, badge) || strings.Contains(got.body, email) {
		t.Fatal("the leader's name search should show Quinn's name and teen badge, and keep their email private")
	}
	teen.post(page, page+"/join", nil)
	if got := leader.get(roster); !strings.Contains(got.body, badge) || strings.Contains(got.body, email) || strings.Contains(got.body, roster+"/"+uid+"/leader") {
		t.Fatal("the leader's roster should badge Quinn, keep their email private, and omit leader promotion")
	}
	if got := member.get(roster); !strings.Contains(got.body, "Quinn Miller") || strings.Contains(got.body, badge) || strings.Contains(got.body, email) {
		t.Fatal("a fellow member should see Quinn's name alone")
	}
	if got := admin.get(roster); !strings.Contains(got.body, badge) || !strings.Contains(got.body, email) {
		t.Fatal("the administrator should see Quinn's badge and email")
	}
	if got := teen.get("/profile"); strings.Contains(got.body, "/profile/contact") || !strings.Contains(got.body, "private from group leaders") {
		t.Fatal("the profile should explain the contact restriction")
	}
	if got := teen.post("/profile", "/profile/contact", url.Values{"hide": {"0"}}); got.status != http.StatusNotFound {
		t.Fatalf("changing a teen's contact setting returned %d", got.status)
	}
	if got := teen.get("/groups"); strings.Contains(got.body, "/groups/new") {
		t.Fatal("the group directory offers the teen a leadership role")
	}
	if got := teen.get("/groups/new"); got.status != http.StatusNotFound {
		t.Fatalf("a teen opened the propose-a-group form: %d", got.status)
	}
	leader.post(roster, roster+"/"+uid+"/leader", nil)
	if got := admin.post("/admin/people/"+uid, "/admin/people/"+uid+"/admin/make", nil); got.status != http.StatusUnprocessableEntity {
		t.Fatalf("attempting to give administrator rights returned %d", got.status)
	}
	if s.Count(t, `SELECT count(*) FROM people p JOIN memberships m ON m.person_id = p.id
		WHERE p.uid = ? AND (p.is_admin OR m.role = 'leader')`, uid) != 0 {
		t.Fatal("the teen was made a leader or administrator")
	}
	leaderPage := "/admin/people/" + personUID(s, "mel@example.org")
	if got := admin.get(leaderPage); strings.Contains(got.body, `value="`+uid+`"`) {
		t.Fatal("the teen is offered as a successor to the group's leader")
	}
	if got := admin.post(leaderPage, leaderPage+"/disable", url.Values{"successor-" + group: {uid}}); got.status != http.StatusUnprocessableEntity {
		t.Fatalf("choosing a teen as the successor returned %d", got.status)
	}
	r := admin.post("/events/new", "/events/new", eventForm("Christmas service", "2026-12-24", "18:00", "once"))
	event, _, _ := strings.Cut(r.header.Get("Location"), "?")
	hosts := event + "/hosts"
	if got := admin.get(hosts + "?find=Quinn"); got.status != http.StatusOK || strings.Contains(got.body, "Quinn Miller") {
		t.Fatal("the teen was found as a possible host")
	}
	admin.post(hosts, hosts+"/add", url.Values{"person": {uid}})
	if s.Count(t, "SELECT count(*) FROM event_hosts WHERE person_id = (SELECT id FROM people WHERE uid = ?)", uid) != 0 {
		t.Fatal("the teen became a host")
	}
}

func TestTeenAtAnEvent(t *testing.T) {
	s := newSite(t)
	_, leader, member, group := studyGroup(t, s)
	const email = "quinn@example.org"
	teen := s.member("Quinn Miller", email)
	if _, err := s.Writer.Exec("UPDATE people SET teen_birth_date = '2011-02-17' WHERE email = ?", email); err != nil {
		t.Fatal(err)
	}
	teen.post("/groups/"+group, "/groups/"+group+"/join", nil)
	const badge = `Quinn Miller <span class="tag">Teen</span>`
	preview := func(audience string) string {
		form := announceForm("preview", "Sunday", "See you there.")
		if strings.HasPrefix(audience, "date=") {
			form.Set("answer", "going")
		}
		return leader.write(audience, form).body
	}
	if got := preview("group=" + group); !strings.Contains(got, badge) || strings.Contains(got, email) {
		t.Fatal("the group announcement preview should badge the teen and keep their email private")
	}
	event := s.schedule(leader, group, eventForm("Lunch", "2026-11-25", "11:00", "once"))
	date := firstDate(leader.get("/events/" + event).body)
	dp := "/dates/" + date
	answer(teen, date, "going", "date")
	if got := leader.get(dp); !strings.Contains(got.body, badge) {
		t.Fatal("the leader's attendee list is missing the teen badge")
	}
	if got := member.get(dp); !strings.Contains(got.body, "Quinn Miller") || strings.Contains(got.body, badge) {
		t.Fatal("the signed-in member should see the attendee's name alone")
	}
	if got := s.browser().get(dp); strings.Contains(got.body, "Quinn Miller") {
		t.Fatal("a signed-out visitor saw the attendee's name")
	}
	if got := preview("date=" + date); !strings.Contains(got, badge) || strings.Contains(got, email) {
		t.Fatal("the date announcement preview should badge the teen and keep their email private")
	}
	s.Clock.Advance(90 * time.Minute)
	attendance := dp + "/attendance"
	if got := leader.get(attendance); !strings.Contains(got.body, badge) {
		t.Fatal("the attendance list is missing the teen badge")
	}
	if got := htmxPost(leader, attendance, attendance, "", url.Values{"person": {personUID(s, email)}, "present": {"1"}}); !strings.Contains(got.body, badge) {
		t.Fatal("marking someone present dropped their teen badge")
	}
}
