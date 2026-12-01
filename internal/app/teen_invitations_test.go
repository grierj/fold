package app_test

import (
	"net/url"
	"strings"
	"testing"
)

const teenAddr = "skye@example.org"

func markTeen(t *testing.T, s *site, email string) {
	t.Helper()
	if _, err := s.Writer.Exec("UPDATE people SET teen_birth_date = '2011-07-09' WHERE email = ?", email); err != nil {
		t.Fatal(err)
	}
}

func TestTeenGroupInvitation(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	leader := s.member("Mel Leader", "mel@example.org")
	group := s.approvedGroup(admin, leader, "Youth")
	teen := s.member("Skye Young", teenAddr)
	markTeen(t, s, teenAddr)
	roster := "/groups/" + group + "/members"
	form := url.Values{"person": {personUID(s, teenAddr)}}
	if strings.Contains(admin.get(roster+"?find=Skye").body, "Add now") {
		t.Fatal("admin was offered a direct add")
	}
	admin.post(roster, roster+"/add", form)
	if s.inGroup(teenAddr, "Youth") {
		t.Fatal("admin could add teen directly")
	}
	invite := func(inviter *browser) string {
		inviter.post(roster, roster+"/ask", form)
		var uid string
		if err := s.Writer.QueryRow("SELECT uid FROM invitations WHERE state='open'").Scan(&uid); err != nil {
			t.Fatal(err)
		}
		return uid
	}
	review := func(b *browser, uid, decision string) resp {
		return b.post("/signin", "/admin/group-invitations/"+uid, url.Values{"decision": {decision}})
	}
	uid := invite(leader)
	review(admin, uid, "approve")
	if s.inGroup(teenAddr, "Youth") {
		t.Fatal("admin approved before teen agreed")
	}
	path := "/invitations/" + uid
	teen.post(path, path+"/accept", nil)
	if s.inGroup(teenAddr, "Youth") || !strings.Contains(teen.get(path).body, "administrator will review") {
		t.Fatal("leader invitation did not wait for review")
	}
	if !strings.Contains(admin.get("/admin/requests").body, "Skye Young accepted an invitation to Youth") {
		t.Fatal("missing admin review")
	}
	review(leader, uid, "approve")
	if s.inGroup(teenAddr, "Youth") {
		t.Fatal("leader could approve")
	}
	teen.post(path, path+"/decline", nil)
	review(admin, uid, "approve")
	if s.inGroup(teenAddr, "Youth") {
		t.Fatal("withdrawn agreement remained usable")
	}
	uid = invite(leader)
	path = "/invitations/" + uid
	teen.post(path, path+"/accept", nil)
	review(admin, uid, "approve")
	if !s.inGroup(teenAddr, "Youth") {
		t.Fatal("both agreements did not add teen")
	}
	teen.post("/groups/"+group, "/groups/"+group+"/leave", nil)
	uid = invite(admin)
	if s.inGroup(teenAddr, "Youth") {
		t.Fatal("admin's invitation added teen")
	}
	path = "/invitations/" + uid
	teen.post(path, path+"/accept", nil)
	if !s.inGroup(teenAddr, "Youth") {
		t.Fatal("admin's invitation needed another admin after teen accepted")
	}
}

func TestAdultAccountDoorsKeepPendingTeenOut(t *testing.T) {
	s, admin := importChurch(t)
	s.person("Skye Young", teenAddr, "pending")
	markTeen(t, s, teenAddr)
	_, uid := admin.preview("name,email,groups\nSkye Young," + teenAddr + ",Youth\nLee Adult,lee@example.org,Youth\n")
	admin.confirmImport(uid, true)
	admin.post("/admin/requests", "/admin/invite", url.Values{"adult": {"yes"}, "email": {teenAddr}, "name": {"Skye Young"}})
	token := s.inviteLink(teenAddr)
	stranger := s.browser()
	path := "/invite/" + token
	stranger.post(path, path, url.Values{"name": {"Skye Young"}, "age": {"adult"}})
	if s.inGroup(teenAddr, "Youth") || s.Count(t, "SELECT count(*) FROM people WHERE email = ? AND status='pending'", teenAddr) != 1 ||
		s.Count(t, "SELECT count(*) FROM sessions WHERE person_id=(SELECT id FROM people WHERE email=?)", teenAddr) != 0 {
		t.Fatal("import or adult email invitation admitted a teen")
	}
	stranger.post("/signin", "/signin", url.Values{"email": {teenAddr}})
	s.work()
	m, ok := s.outbox.LatestTo(teenAddr)
	if !ok || !strings.Contains(m.Text, "parent or guardian") || strings.Contains(m.Text, "/l/") {
		t.Fatalf("waiting account sign-in email: %s", m.Text)
	}
}

func TestTeenExportAndGuardianErasureDuringSuspension(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	teen := s.member("Skye Young", teenAddr)
	markTeen(t, s, teenAddr)
	s.member("Casey Guardian", "casey@example.org")
	_, err := s.Writer.Exec(`INSERT INTO teen_guardians(teen_id,guardian_id,guardian_at,admin_id,approved_at)
		SELECT t.id,g.id,?1,a.id,?1 FROM people t, people g, people a WHERE t.email=?2 AND g.email='casey@example.org' AND a.is_admin`, s.Clock.Now().Unix(), teenAddr)
	if err != nil {
		t.Fatal(err)
	}
	mine := unzip(t, teen.post("/profile", "/profile/data", nil))
	if !strings.Contains(mine["people.csv"], "2011-07-09") || strings.Contains(mine["people.csv"], "Casey Guardian") {
		t.Fatalf("personal export: %s", mine["people.csv"])
	}
	target := "/admin/people/" + personUID(s, teenAddr)
	guardian := "/admin/people/" + personUID(s, "casey@example.org")
	admin.post(target, target+"/disable", nil)
	admin.post(target, target+"/enable", nil)
	if s.Count(t, "SELECT count(*) FROM people WHERE email=? AND status='active'", teenAddr) != 1 {
		t.Fatal("current consent lost on enable")
	}
	admin.post(target, target+"/disable", nil)
	admin.post(guardian, guardian+"/delete", nil)
	if s.Count(t, `SELECT count(*) FROM audit_log,json_each(audit_log.subjects) subj WHERE action='person.erase' AND subj.value=?`, personUID(s, teenAddr)) != 1 {
		t.Fatal("guardian erasure missing from teen’s person-scoped audit trail")
	}
	if s.Count(t, "SELECT count(*) FROM teen_guardians") != 0 || s.Count(t, "SELECT count(*) FROM people WHERE email=? AND status='disabled'", teenAddr) != 1 {
		t.Fatal("guardian erasure removed the independent suspension or kept the relationship")
	}
	admin.post(target, target+"/enable", nil)
	if s.Count(t, "SELECT count(*) FROM people WHERE email=? AND status='pending'", teenAddr) != 1 {
		t.Fatal("enabling admitted teen after guardian was erased")
	}
	admin.post(target, target+"/delete", nil)
	if s.Count(t, "SELECT count(*) FROM people WHERE teen_birth_date IS NOT NULL") != 0 || s.Count(t, "SELECT count(*) FROM people WHERE status='erased'") != 2 {
		t.Fatal("deleting the waiting teen retained personal data")
	}
}

func TestTeenInvitationLosesDemotedAdminsAgreement(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	const leaderAddr = "mel@example.org"
	leader := s.member("Mel Leader", leaderAddr)
	group := s.approvedGroup(admin, leader, "Youth group")
	person := "/admin/people/" + personUID(s, leaderAddr)
	admin.post(person, person+"/admin/make", nil)
	leader = s.sessionFor(leaderAddr)
	leader.setUpSecondFactor(leaderAddr)
	teen := s.member("Skye Young", teenAddr)
	markTeen(t, s, teenAddr)
	roster := "/groups/" + group + "/members"
	leader.post(roster, roster+"/ask", url.Values{"person": {personUID(s, teenAddr)}})
	var uid string
	if err := s.Writer.QueryRow("SELECT uid FROM invitations WHERE teen_agreement='admin'").Scan(&uid); err != nil {
		t.Fatal(err)
	}
	admin.post(person, person+"/admin/remove", nil)
	path := "/invitations/" + uid
	teen.post(path, path+"/accept", nil)
	if s.inGroup(teenAddr, "Youth group") || !strings.Contains(admin.get("/admin/requests").body, "Skye Young accepted an invitation") {
		t.Fatal("the former admin's invitation should now need administrator approval")
	}
}
