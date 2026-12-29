package app_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func emailInvite(name, email string) url.Values {
	return url.Values{"name": {name}, "email": {email}, "adult": {"yes"}}
}

func TestSentGroupInvitations(t *testing.T) {
	s := newSite(t)
	admin, mel, ann, group := studyGroup(t, s)
	base := "/groups/" + group
	history := base + "/invitations"
	if !strings.Contains(mel.get(base+"/members").body, `href="`+history+`"`) {
		t.Fatal("the sender can't find sent invitations from Members")
	}
	if r := mel.get(history); r.status != http.StatusOK || !strings.Contains(r.body, "No recent email invitations") {
		t.Fatal("an empty history should explain what will appear here")
	}
	for _, b := range []*browser{ann, s.browser()} {
		if r := b.get(history); r.status != http.StatusNotFound || strings.Contains(b.get(base+"/members").body, history) {
			t.Fatal("sent invitations were available without permission to invite")
		}
	}
	// These should look alike even though one address already has an account.
	mia := s.member("Mia Member", "mia@example.org")
	mel.post(base+"/members", base+"/invite", emailInvite("Nia New", "nia@example.org"))
	mel.post(base+"/members", base+"/invite", emailInvite("Mia Guest", "mia@example.org"))
	other := "/groups/" + s.approvedGroup(admin, mel, "Other")
	mel.post(other+"/members", other+"/invite", emailInvite("Other Group", "other@example.org"))
	admin.post(base+"/members", base+"/invite", emailInvite("Admin Guest", "guest@example.org"))
	token := s.inviteLink("mia@example.org")
	mel.post(base+"/members", base+"/members/ask", url.Values{"person": {personUID(s, "mia@example.org")}})
	body := mel.get(history).body
	if !strings.Contains(body, "Mia Guest") || !strings.Contains(body, "Nia New") || strings.Count(body, ">Waiting<") != 2 || strings.Count(body, "Expires ") != 2 {
		t.Fatal("expected both invitations to be waiting with expiry times")
	}
	for _, hidden := range []string{"@example.org", token, "Mia Member", "Other Group", "Admin Guest"} {
		if strings.Contains(body, hidden) {
			t.Fatalf("sent invitations revealed %q", hidden)
		}
	}
	if r := admin.get(history); !strings.Contains(r.body, "Admin Guest") || strings.Contains(r.body, "Mia Guest") {
		t.Fatal("even an admin should see only their own invitations")
	}
	mia.get("/invite/" + token)
	if strings.Contains(mel.get(history).body, ">Accepted<") {
		t.Fatal("opening an invitation was counted as accepting it")
	}
	mia.post("/invite/"+token, "/invite/"+token, url.Values{"name": {"Mia"}, "age": {"adult"}})
	body = mel.get(history).body
	if !strings.Contains(between(body, "Mia Guest", "</li>"), ">Accepted<") || !strings.Contains(between(body, "Nia New", "</li>"), ">Waiting<") {
		t.Fatal("the sender can't tell who accepted")
	}
	if strings.Index(body, "Nia New") > strings.Index(body, "Mia Guest") {
		t.Fatal("outstanding invitations should appear before answered ones")
	}
	mel.post(base+"/members", base+"/members/"+personUID(s, "ann@example.org")+"/leader", nil)
	if r := ann.get(history); r.status != http.StatusOK || strings.Contains(r.body, "Nia New") {
		t.Fatal("a co-leader should see only their own invitations")
	}
	ann.post(base+"/members", base+"/members/"+personUID(s, "mel@example.org")+"/member", nil)
	if r := mel.get(history); r.status != http.StatusNotFound || strings.Contains(r.body, "Nia New") {
		t.Fatal("a former leader can still see invitation history")
	}
	mel.post(other, other+"/archive", nil)
	if r := mel.get(other + "/invitations"); r.status != http.StatusNotFound || strings.Contains(mel.get(other+"/members").body, other+"/invitations") {
		t.Fatal("archiving a group should hide its invitation history and link")
	}
}

func TestReinvitingAfterExpiry(t *testing.T) {
	s := newSite(t)
	admin, mel, _, group := studyGroup(t, s)
	base := "/groups/" + group
	mel.post(base+"/members", base+"/invite", emailInvite("First invite", "alex@example.org"))
	mel.post(base+"/members", base+"/invite", emailInvite("Other invite", "lee@example.org"))
	s.work()
	s.Clock.Advance(24 * time.Hour)
	admin.get("/") // keep admin's 7-day session active across the week
	if strings.Count(mel.get(base+"/invitations").body, ">Waiting<") != 2 {
		t.Fatal("both invitations should still be waiting after 24 hours")
	}
	s.Clock.Advance(6 * 24 * time.Hour)
	if strings.Count(mel.get(base+"/invitations").body, ">Expired<") != 2 {
		t.Fatal("both invitations should expire at the 7-day mark")
	}
	mel.post(base+"/members", base+"/invite", emailInvite("New invite", "alex@example.org"))
	s.Clock.Advance(time.Minute)
	admin.post(base+"/members", base+"/invite", emailInvite("Admin invite", "lee@example.org"))
	body := mel.get(base + "/invitations").body
	if !strings.Contains(between(body, "New invite", "</li>"), ">Waiting<") || !strings.Contains(between(body, "First invite", "</li>"), ">Expired<") {
		t.Error("sending another invitation changed the first invitation's outcome")
	}
	if strings.Contains(body, "Admin invite") || !strings.Contains(between(body, "Other invite", "</li>"), ">Expired<") {
		t.Error("another sender's later invitation changed the leader's history")
	}
	if !strings.Contains(between(admin.get(base+"/invitations").body, "Admin invite", "</li>"), ">Waiting<") {
		t.Error("the admin's new invitation should be waiting")
	}
	if s.Count(t, `SELECT count(*) FROM invitations WHERE decided_at IS NOT NULL`) != 0 {
		t.Error("a new invitation recorded a decision on an expired link")
	}
	// Earlier releases cancelled even expired invitations when sending a new one.
	if _, err := s.Writer.Exec(`UPDATE invitations SET state='cancelled', decided_at=? WHERE expires_at<=?`, s.Clock.Now().Unix(), s.Clock.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if strings.Count(mel.get(base+"/invitations").body, ">Expired<") != 2 {
		t.Error("an invitation cancelled after expiry should still show as expired")
	}
}

func TestSentAccountInvitations(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	const history = "/admin/invitations"
	if !strings.Contains(admin.get("/admin/requests").body, `href="`+history+`"`) {
		t.Fatal("missing sent invitations link on Account requests")
	}
	for _, b := range []*browser{s.browser(), s.member("Member", "member@example.org")} {
		if r := b.get(history); r.status != http.StatusNotFound {
			t.Fatal("account invitations should be hidden from non-admins")
		}
	}
	other := s.admin(admin, "Ann Admin", "ann@example.org")
	if r := other.get(history); r.status != http.StatusSeeOther || r.header.Get("Location") != "/second-factor/setup?next="+url.QueryEscape(history) {
		t.Fatal("the invitation list bypassed authenticator setup")
	}
	other.setUpSecondFactor("ann@example.org")
	group := "/groups/" + s.start(admin, "Study", "public")
	admin.post(group+"/members", group+"/invite", emailInvite("Group Guest", "group@example.org"))
	admin.post("/admin/requests", "/admin/invite", emailInvite("Sue First", "sue@example.org"))
	admin.post("/admin/requests", "/admin/invite", emailInvite("Sue Second", "sue@example.org"))
	admin.post("/admin/requests", "/admin/invite", emailInvite("Still Waiting", "waiting@example.org"))
	if r := other.get(history); r.status != http.StatusOK || strings.Contains(r.body, "Sue Second") {
		t.Fatal("a second administrator should only see their own account invitations")
	}
	if r := s.sessionFor("ann@example.org").get(history); r.status != http.StatusSeeOther || r.header.Get("Location") != askCode+url.QueryEscape(history) {
		t.Fatal("a fresh admin session should need a second factor")
	}
	body := admin.get(history).body
	if strings.Contains(body, "Group Guest") || strings.Contains(body, "sue@example.org") || !strings.Contains(between(body, "Sue First", "</li>"), ">Replaced<") || !strings.Contains(between(body, "Sue Second", "</li>"), ">Waiting<") {
		t.Fatal("the admin's account invitations should distinguish a replacement")
	}
	token := s.inviteLink("sue@example.org")
	s.browser().post("/invite/"+token, "/invite/"+token, url.Values{"name": {"Sue Staff"}, "age": {"adult"}})
	s.Clock.Advance(24 * time.Hour)
	if !strings.Contains(between(admin.get(history).body, "Still Waiting", "</li>"), ">Waiting<") {
		t.Fatal("an unanswered invitation should still be waiting after 24 hours")
	}
	s.Clock.Advance(6 * 24 * time.Hour)
	body = admin.get(history).body
	if strings.Contains(body, "Sue Staff") || strings.Contains(body, "sue@example.org") {
		t.Fatal("accepting revealed the recipient's account details")
	}
	if !strings.Contains(between(body, "Sue First", "</li>"), ">Replaced<") || !strings.Contains(between(body, "Sue Second", "</li>"), ">Accepted<") || !strings.Contains(between(body, "Still Waiting", "</li>"), ">Expired<") {
		t.Fatal("only invitations still waiting at the deadline should expire")
	}
}
