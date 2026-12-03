package app_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// End state: an admin disables and re-enables an account, choosing a
// successor first when it is a group's only leader (DEC-36).
func TestDisableNeedsASuccessorAndEnableRestores(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	mel := s.member("Mel Leader", "mel@example.org")
	uid := s.approvedGroup(admin, mel, "Study")
	mia := s.member("Mia Member", "mia@example.org")
	mia.post("/groups/"+uid, "/groups/"+uid+"/join", nil)
	melUID, miaUID := personUID(s, "mel@example.org"), personUID(s, "mia@example.org")

	page := admin.get("/admin/people/" + melUID)
	if !strings.Contains(page.body, "Who leads Study next?") || !strings.Contains(page.body, "Mia Member") {
		t.Fatal("no successor choice for the group Mel alone leads")
	}
	r := admin.post("/admin/people/"+melUID, "/admin/people/"+melUID+"/disable", nil)
	if r.status != http.StatusUnprocessableEntity || !strings.Contains(r.body, "Choose who leads Study next.") {
		t.Fatalf("disable without a successor: %d", r.status)
	}
	if r := mel.get("/"); !greeted(r.body, "Mel") {
		t.Fatal("refused disable still signed Mel out")
	}
	admin.post("/admin/people/"+melUID, "/admin/people/"+melUID+"/disable", url.Values{"successor-" + uid: {miaUID}})
	if r := mel.get("/"); greeted(r.body, "Mel") {
		t.Fatal("a disabled person is still signed in")
	}
	if n := s.Count(t, `SELECT count(*) FROM active_memberships WHERE role = 'leader' AND person_id = (SELECT id FROM people WHERE email = 'mia@example.org')`); n != 1 {
		t.Fatal("the successor does not lead")
	}
	if r := mia.get("/groups/" + uid + "/members"); strings.Contains(r.body, "Mel Leader") {
		t.Fatal("a disabled person still shows on the roster (DEC-38)")
	}
	// A disabled person gets no sign-in link.
	b := s.browser()
	b.post("/signin", "/signin", url.Values{"email": {"mel@example.org"}})
	s.work()
	if s.Count(t, `SELECT count(*) FROM links WHERE used_at IS NULL AND cancelled_at IS NULL AND person_id = (SELECT id FROM people WHERE email = 'mel@example.org')`) != 0 {
		t.Fatal("a disabled person was sent a sign-in link")
	}
	admin.post("/admin/people/"+melUID, "/admin/people/"+melUID+"/enable", nil)
	if r := mia.get("/groups/" + uid + "/members"); !strings.Contains(r.body, "Mel Leader") {
		t.Fatal("re-enabling did not restore their membership")
	}
}

func TestLastAdminCannotBeDisabled(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	other := s.member("Ann Admin", "ann@example.org")
	s.Writer.Exec(`UPDATE people SET is_admin = 1 WHERE email = 'ann@example.org'`)
	annUID := personUID(s, "ann@example.org")
	admin.post("/admin/people/"+annUID, "/admin/people/"+annUID+"/disable", nil)
	// Now Pat is the only active admin: Ann (disabled) cannot disable anyone,
	// and nobody can disable Pat.
	if r := other.get("/admin/people"); r.status != http.StatusNotFound {
		t.Fatalf("a disabled admin still reaches admin pages: %d", r.status)
	}
	patUID := personUID(s, "pat@cloverdale.example")
	if r := admin.post("/admin/people/"+patUID, "/admin/people/"+patUID+"/disable", nil); r.status != http.StatusUnprocessableEntity && r.status != http.StatusOK {
		t.Fatalf("self-disable: %d", r.status)
	}
	if s.Count(t, `SELECT count(*) FROM people WHERE email = 'pat@cloverdale.example' AND status = 'active'`) != 1 {
		t.Fatal("the last admin was disabled")
	}
}

// Check: a group's leader who is disabled mid-request cannot finish.
func TestDisabledLeaderCannotFinish(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	mel := s.member("Mel Leader", "mel@example.org")
	uid := s.approvedGroup(admin, mel, "Study")
	s.member("Ann Other", "ann@example.org")
	page := mel.get("/groups/" + uid + "/members")
	tok := csrfPattern.FindStringSubmatch(page.body)[1]
	s.Writer.Exec(`UPDATE people SET status = 'disabled' WHERE email = 'mel@example.org'`)
	mel.postRaw("/groups/"+uid+"/members/add", url.Values{"csrf": {tok}, "person": {personUID(s, "ann@example.org")}}, nil)
	if n := s.Count(t, `SELECT count(*) FROM memberships WHERE person_id = (SELECT id FROM people WHERE email = 'ann@example.org')`); n != 0 {
		t.Fatal("a disabled leader added someone")
	}
}

func TestProfile(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	mel := s.member("Mel Leader", "mel@example.org")
	uid := s.approvedGroup(admin, mel, "Study")
	mia := s.member("Mia Member", "mia@example.org")
	mia.post("/groups/"+uid, "/groups/"+uid+"/join", nil)
	// Mia hides her address from leaders (P5).
	if r := mel.get("/groups/" + uid + "/members"); !strings.Contains(r.body, "mia@example.org") {
		t.Fatal("the leader should see it before")
	}
	mia.post("/profile", "/profile/contact", url.Values{"hide": {"1"}})
	if r := mel.get("/groups/" + uid + "/members"); strings.Contains(r.body, "mia@example.org") {
		t.Fatal("a hidden address still shows to a leader")
	}
	// She renames herself; a stale form is a conflict (P16).
	stale := mia.get("/profile")
	tok := csrfPattern.FindStringSubmatch(stale.body)[1]
	mia.post("/profile", "/profile/name", url.Values{"name": {"Mia M."}, "version": {"1"}})
	r := mia.postRaw("/profile/name", url.Values{"csrf": {tok}, "name": {"Mia X"}, "version": {"1"}}, nil)
	if r.status != http.StatusConflict {
		t.Fatalf("stale profile save: %d", r.status)
	}
	if r := mel.get("/groups/" + uid + "/members"); !strings.Contains(r.body, "Mia M.") {
		t.Fatal("the new name does not show")
	}
}

func TestPhonesGetATabBar(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	if r := admin.get("/"); !strings.Contains(r.body, `aria-label="Tabs"`) {
		t.Fatal("no tab bar for a signed-in person")
	}
}

func TestEnableTwiceSaysNothing(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	s.member("Mia Member", "mia@example.org")
	uid := personUID(s, "mia@example.org")
	if r := admin.post("/admin/people/"+uid, "/admin/people/"+uid+"/enable", nil); strings.Contains(r.header.Get("Location"), "done=enabled") {
		t.Fatal("enabling an active account reports success")
	}
}

// A group that takes no members needs no successor.
func TestArchivedGroupNeedsNoSuccessor(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	mel := s.member("Mel Leader", "mel@example.org")
	uid := s.approvedGroup(admin, mel, "Study")
	mel.post("/groups/"+uid, "/groups/"+uid+"/archive", nil)
	melUID := personUID(s, "mel@example.org")
	if r := admin.post("/admin/people/"+melUID, "/admin/people/"+melUID+"/disable", nil); !strings.Contains(r.header.Get("Location"), "done=disabled") {
		t.Fatalf("disabling the leader of only an archived group: %d", r.status)
	}
}

func TestCurrentTabIsMarked(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	if r := admin.get("/groups"); !strings.Contains(r.body, `href="/groups" aria-current="page">Groups`) {
		t.Fatal("the Groups tab is not marked on the groups page")
	}
}

func TestAdminPeopleAlertsAndBadge(t *testing.T) {
	s, admin, _, date := publicDate(t, "")
	ann := s.member("Ann Member", "ann@example.org")
	s.member("Ben Member", "ben@example.org")
	s.member("Mel Member", "mel@example.org")
	s.member("Ivy Member", "ivy@example.org")
	s.member("Kai Member", "kai@example.org")
	s.guestGoing(date, "Gina Guest", "gina@example.org")
	user, password, _ := s.hookSecret(admin, "")

	// 1. Baseline: no alerts section and no bouncing badge.
	page := admin.get("/admin/people")
	if strings.Contains(page.body, "Needs attention") || strings.Contains(page.body, `<span class="sr-only"> bouncing</span>`) {
		t.Fatalf("unexpected alert or badge before any bounce: %s", between(page.body, "<main", "</main>"))
	}

	// 2. Transactional hard bounce on an active member.
	s.hook(user, password, hardBounce(1, "ann@example.org"))
	page = admin.get("/admin/people")
	if !strings.Contains(page.body, `People <span class="admin-badge">1<span class="sr-only"> bouncing</span></span>`) {
		t.Fatalf("missing 1 bouncing badge: %s", between(page.body, `<nav aria-label="Admin"`, "</nav>"))
	}
	alertIdx := strings.Index(page.body, "Needs attention")
	searchIdx := strings.Index(page.body, `role="search"`)
	if alertIdx == -1 || searchIdx == -1 || alertIdx >= searchIdx {
		t.Fatalf("Needs attention section missing or not above search (alert=%d search=%d)", alertIdx, searchIdx)
	}
	annUID := personUID(s, "ann@example.org")
	alertsHTML := page.body[alertIdx:searchIdx]
	listHTML := page.body[searchIdx:]
	if !strings.Contains(alertsHTML, `/admin/people/`+annUID) ||
		!strings.Contains(alertsHTML, "Email bouncing since ") ||
		!strings.Contains(alertsHTML, "The site has stopped emailing them, sign-in links included.") {
		t.Fatalf("unexpected transactional bounce alert: %s", alertsHTML)
	}
	if !strings.Contains(listHTML, `<span class="tag">Email bouncing</span>`) {
		t.Fatalf("directory list missing Email bouncing tag: %s", listHTML)
	}

	// 3. Broadcast-only hard bounce on a second active member orders after transactional.
	s.hook(user, password, `{"RecordType":"Bounce","MessageStream":"broadcast","ID":2,"Type":"HardBounce","MessageID":"m-2","Email":"ben@example.org","BouncedAt":"2026-11-25T16:33:54Z"}`)
	page = admin.get("/admin/people")
	if !strings.Contains(page.body, `People <span class="admin-badge">2<span class="sr-only"> bouncing</span></span>`) {
		t.Fatalf("missing 2 bouncing badge: %s", between(page.body, `<nav aria-label="Admin"`, "</nav>"))
	}
	alertsHTML = between(page.body, "Needs attention", `role="search"`)
	annPos := strings.Index(alertsHTML, "Ann Member")
	benPos := strings.Index(alertsHTML, "Ben Member")
	if annPos == -1 || benPos == -1 || annPos >= benPos {
		t.Fatalf("expected Ann before Ben in alerts: %s", alertsHTML)
	}
	benAlert := alertsHTML[benPos:]
	if !strings.Contains(benAlert, "Announcements and reminders bouncing since ") ||
		!strings.Contains(benAlert, "Sign-in links and notices still go.") {
		t.Fatalf("unexpected broadcast-only alert summary: %s", benAlert)
	}

	// 4. Mixed streams on different dates: an earlier broadcast bounce followed
	// by a later transactional bounce reports the transactional date (not the
	// earlier broadcast date) on both /admin/people and /admin/people/{uid},
	// and deduplicates the badge count.
	s.member("Dan Member", "dan@example.org")
	s.hook(user, password, `{"RecordType":"Bounce","MessageStream":"broadcast","ID":3,"Type":"HardBounce","MessageID":"m-3","Email":"dan@example.org","BouncedAt":"2026-11-25T16:33:54Z"}`)
	s.Clock.Advance(48 * time.Hour)
	s.hook(user, password, `{"RecordType":"Bounce","MessageStream":"broadcast","ID":9,"Type":"HardBounce","MessageID":"m-9","Email":"ann@example.org","BouncedAt":"2026-11-27T16:33:54Z"}`)
	s.hook(user, password, hardBounce(10, "dan@example.org"))
	danUID := personUID(s, "dan@example.org")
	page = admin.get("/admin/people")
	if !strings.Contains(page.body, `People <span class="admin-badge">3<span class="sr-only"> bouncing</span></span>`) {
		t.Fatalf("expected deduped badge count 3: %s", between(page.body, `<nav aria-label="Admin"`, "</nav>"))
	}
	alertsHTML = between(page.body, "Needs attention", `role="search"`)
	annSection := alertsHTML[strings.Index(alertsHTML, "Ann Member"):strings.Index(alertsHTML, "Dan Member")]
	if !strings.Contains(annSection, "Email bouncing since Wed, Nov 25, 2026.") || strings.Contains(annSection, "Announcements and reminders bouncing since ") {
		t.Fatalf("expected Ann to keep transactional date Wed, Nov 25, 2026: %s", annSection)
	}
	danSection := alertsHTML[strings.Index(alertsHTML, "Dan Member"):strings.Index(alertsHTML, "Ben Member")]
	if !strings.Contains(danSection, "Email bouncing since Fri, Nov 27, 2026.") || strings.Contains(danSection, "Nov 25, 2026") {
		t.Fatalf("expected Dan to show transactional date Fri, Nov 27, 2026 (not earlier broadcast date): %s", danSection)
	}
	danPage := admin.get("/admin/people/" + danUID)
	if !strings.Contains(danPage.body, "Email bouncing since Fri, Nov 27, 2026") || strings.Contains(danPage.body, "Nov 25, 2026") {
		t.Fatalf("expected Dan's person page to show transactional date Fri, Nov 27, 2026: %s", between(danPage.body, "<main", "</main>"))
	}
	// Clear Dan's bounce so the remaining steps check Ann, Ben, and Gina cleanly.
	admin.post("/admin/people/"+danUID, "/admin/people/"+danUID+"/email/clear?kind=bounce", nil)

	// 5. Confirmed guest hard bounce increments badge to 3 and shows Guest tag in Needs attention.
	s.hook(user, password, hardBounce(4, "gina@example.org"))
	ginaUID := personUID(s, "gina@example.org")
	page = admin.get("/admin/people")
	if !strings.Contains(page.body, `People <span class="admin-badge">3<span class="sr-only"> bouncing</span></span>`) {
		t.Fatalf("expected badge count 3 with guest: %s", between(page.body, `<nav aria-label="Admin"`, "</nav>"))
	}
	alertsHTML = between(page.body, "Needs attention", `role="search"`)
	if !strings.Contains(alertsHTML, `/admin/people/`+ginaUID+`">Gina Guest</a> <span class="tag">Guest</span>`) {
		t.Fatalf("expected Gina Guest with Guest tag in alerts: %s", alertsHTML)
	}

	// 6. Pending adult request hard bounce stays off /admin/people and out of badge.
	s.browser().post("/request", "/request", requestForm("Sam Typo", "sam@exmaple.org"))
	s.work()
	s.hook(user, password, hardBounce(5, "sam@exmaple.org"))
	page = admin.get("/admin/people")
	if !strings.Contains(page.body, `People <span class="admin-badge">3<span class="sr-only"> bouncing</span></span>`) {
		t.Fatalf("pending request changed People badge: %s", between(page.body, `<nav aria-label="Admin"`, "</nav>"))
	}
	if strings.Contains(page.body, "Sam Typo") || strings.Contains(page.body, "sam@exmaple.org") {
		t.Fatal("pending bouncing request appeared on /admin/people")
	}
	if reqBody := admin.get("/admin/requests").body; !strings.Contains(reqBody, "We can't email this address (it bounced)") {
		t.Fatal("pending bouncing request missing on /admin/requests")
	}

	// 7. Spam complaint, broadcast unsubscribe, and Postmark broadcast block stay out of badge and Needs attention.
	s.hook(user, password, spamComplaint(6, "mel@example.org"))
	s.hook(user, password, unsubscribed(7, "ivy@example.org"))
	s.hook(user, password, subscriptionChange(8, "kai@example.org", "broadcast", "ManualSuppression", "Customer", true))
	page = admin.get("/admin/people")
	if !strings.Contains(page.body, `People <span class="admin-badge">3<span class="sr-only"> bouncing</span></span>`) {
		t.Fatalf("non-bounce stops changed People badge: %s", between(page.body, `<nav aria-label="Admin"`, "</nav>"))
	}
	alertsHTML = between(page.body, "Needs attention", `role="search"`)
	for _, hidden := range []string{"Mel Member", "Ivy Member", "Kai Member"} {
		if strings.Contains(alertsHTML, hidden) {
			t.Fatalf("%s unexpectedly appeared in Needs attention: %s", hidden, alertsHTML)
		}
	}

	// 8. Search hides Needs attention while keeping the inline Email bouncing tag.
	searchPage := admin.get("/admin/people?q=ann%40example.org")
	if strings.Contains(searchPage.body, "Needs attention") {
		t.Fatal("Needs attention should not render during search")
	}
	if !strings.Contains(searchPage.body, "Ann Member") || !strings.Contains(searchPage.body, `<span class="tag">Email bouncing</span>`) {
		t.Fatalf("search result missing Email bouncing tag: %s", between(searchPage.body, "<main", "</main>"))
	}

	// 9. Disabling Ben drops badge to 2 and removes Ben from Needs attention; re-enabling restores both.
	benUID := personUID(s, "ben@example.org")
	admin.post("/admin/people/"+benUID, "/admin/people/"+benUID+"/disable", nil)
	page = admin.get("/admin/people")
	if !strings.Contains(page.body, `People <span class="admin-badge">2<span class="sr-only"> bouncing</span></span>`) {
		t.Fatalf("disabling Ben did not drop badge to 2: %s", between(page.body, `<nav aria-label="Admin"`, "</nav>"))
	}
	if alertsHTML = between(page.body, "Needs attention", `role="search"`); strings.Contains(alertsHTML, "Ben Member") {
		t.Fatalf("disabled Ben still in Needs attention: %s", alertsHTML)
	}
	admin.post("/admin/people/"+benUID, "/admin/people/"+benUID+"/enable", nil)
	page = admin.get("/admin/people")
	if !strings.Contains(page.body, `People <span class="admin-badge">3<span class="sr-only"> bouncing</span></span>`) {
		t.Fatalf("re-enabling Ben did not restore badge to 3: %s", between(page.body, `<nav aria-label="Admin"`, "</nav>"))
	}
	if alertsHTML = between(page.body, "Needs attention", `role="search"`); !strings.Contains(alertsHTML, "Ben Member") {
		t.Fatalf("re-enabled Ben missing from Needs attention: %s", alertsHTML)
	}

	// 10. Clearing all three bounces removes Needs attention and the People badge.
	for _, uid := range []string{annUID, benUID, ginaUID} {
		admin.post("/admin/people/"+uid, "/admin/people/"+uid+"/email/clear?kind=bounce", nil)
	}
	page = admin.get("/admin/people")
	if strings.Contains(page.body, "Needs attention") || strings.Contains(page.body, `<span class="sr-only"> bouncing</span>`) || strings.Contains(page.body, `<span class="tag">Email bouncing</span>`) {
		t.Fatalf("alerts or badge remained after clearing all bounces: %s", between(page.body, "<main", "</main>"))
	}

	// 11. Non-admin member requesting /admin/people still gets 404.
	if r := ann.get("/admin/people"); r.status != http.StatusNotFound {
		t.Fatalf("non-admin GET /admin/people = %d, want 404", r.status)
	}
}
