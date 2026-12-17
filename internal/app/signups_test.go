package app_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func signupContains(t *testing.T, body string, want ...string) {
	t.Helper()
	for _, s := range want {
		if !strings.Contains(body, s) {
			t.Errorf("missing %q from sign-up page", s)
		}
	}
}

func signupOmits(t *testing.T, body string, unwanted ...string) {
	t.Helper()
	for _, s := range unwanted {
		if strings.Contains(body, s) {
			t.Errorf("unexpected %q on sign-up page", s)
		}
	}
}

// Follow the same redirect a plain form submission would, checking that
// changes made on the date and on the management page return to that page.
func signupPost(b *browser, page, action string, v url.Values) string {
	t := b.s.t
	t.Helper()
	r := b.post(page, action, v)
	loc := r.header.Get("Location")
	if r.status != http.StatusSeeOther || !strings.HasPrefix(loc, page+"?") {
		t.Fatalf("POST %s: %d, location %q, want a redirect to %s", action, r.status, loc, page)
	}
	p := b.get(loc)
	if p.status != http.StatusOK {
		t.Fatalf("GET %s: %d", loc, p.status)
	}
	return p.body
}

func signupSlot(b *browser, date, needed string) string {
	b.s.t.Helper()
	path := "/dates/" + date + "/signup"
	body := signupPost(b, path, path+"/slots", url.Values{"title": {"Bread"}, "needed": {needed}})
	id := between(body, path+"/slots/", "/")
	if id == "" {
		b.s.t.Fatal("no slot controls after adding Bread")
	}
	return id
}

func TestSignupManagementAccess(t *testing.T) {
	s := newSite(t)
	_, leader, member, g := studyGroup(t, s)
	event := s.schedule(leader, g, eventForm("Lunch", "2026-11-25", "11:00", "once"))
	date := firstDate(leader.get("/events/" + event).body)
	path := "/dates/" + date
	manage := path + "/signup"
	slot := signupSlot(leader, date, "4")
	claim := manage + "/slots/" + slot + "/claim"
	body := signupPost(member, path, claim, url.Values{"quantity": {"1"}})
	entry := between(body, manage+"/claims/", "/")
	if entry == "" {
		t.Fatal("missing own claim")
	}
	if r := leader.postRaw(manage+"/template", nil, nil); r.status != http.StatusForbidden {
		t.Fatalf("missing CSRF token returned %d", r.status)
	}
	check := func(b *browser, csrfPage string) {
		t.Helper()
		if r := b.get(manage + "?find=Ann"); r.status != http.StatusNotFound {
			t.Fatalf("management page returned %d", r.status)
		}
		signupOmits(t, b.get(path).body, "Manage sign-up list", "Add sign-up list")
		for _, post := range []string{"/header", "/template", "/slots", "/slots/" + slot + "/edit", "/slots/" + slot + "/move", "/slots/" + slot + "/delete", "/add", "/claims/" + entry + "/remove"} {
			v := url.Values{"direction": {"up"}, "title": {"Surprise"}, "slot": {slot}, "offline_name": {"Devon"}, "quantity": {"1"}}
			if r := b.post(csrfPage, manage+post, v); r.status != http.StatusNotFound {
				t.Errorf("POST %s returned %d", post, r.status)
			}
		}
	}
	check(member, path)
	check(s.member("Oscar Other", "oscar@example.org"), path)
	visitor := s.browser()
	check(visitor, "/signin")
	if r := visitor.post("/signin", claim, url.Values{"quantity": {"1"}}); r.status != http.StatusNotFound {
		t.Fatalf("signed out claim: %d", r.status)
	}
	leader.post(path, path+"/cancel", nil)
	signupContains(t, leader.get(path).body, "This date is cancelled")
	check(leader, path)
	if r := member.post(path, claim, url.Values{"quantity": {"1"}}); r.status != http.StatusNotFound {
		t.Fatalf("cancelled date claim: %d", r.status)
	}
	leader.post(path, path+"/restore", nil)
	signupContains(t, leader.get(path).body, "Manage sign-up list")
	s.Clock.Set(time.Date(2026, 11, 25, 11, 1, 0, 0, boise))
	check(leader, path)
	signupContains(t, member.get(path).body, claim)
	s.Clock.Advance(2 * time.Hour)
	signupOmits(t, member.get(path).body, claim, "/claims/"+entry)
}

func TestSignupManageItems(t *testing.T) {
	s, admin, _, date := publicDate(t, "")
	path := "/dates/" + date
	manage := path + "/signup"
	signupContains(t, admin.get(path).body, "Add sign-up list")
	signupOmits(t, admin.get(path).body, `id="signup"`)
	signupContains(t, admin.get(manage).body, "Start with a potluck list", "Save heading", "Add item")
	body := signupPost(admin, manage, manage+"/template", nil)
	signupOmits(t, body, "Start with a potluck list")
	signupContains(t, body, "Potluck sign-up", "Main dish", "6 needed", "Side or salad", "Dessert", "Drinks", "2 needed")
	signupContains(t, admin.get(path).body, "Manage sign-up list", "6 of 6 left", "4 of 4 left", "2 of 2 left")
	signupPost(admin, manage, manage+"/header", url.Values{"title": {"Lunch together"}, "note": {"No nuts.\r\nBring a serving spoon."}})
	signupContains(t, s.browser().get(path).body, "Lunch together", "No nuts.\nBring a serving spoon.")
	body = signupPost(admin, manage, manage+"/slots", url.Values{"title": {"Bread"}, "note": {"Sliced"}})
	signupContains(t, body, "No limit", "Sliced")
	id := between(body, "Delete Bread?", `<input`)
	slot := between(id, manage+"/slots/", "/")
	if slot == "" {
		t.Fatal("missing delete action")
	}
	item := manage + "/slots/" + slot
	body = signupPost(admin, manage, item+"/move", url.Values{"direction": {"up"}})
	if strings.Index(body, ">Bread<") >= strings.Index(body, ">Drinks<") {
		t.Fatal("Bread did not move up")
	}
	body = signupPost(admin, manage, item+"/move", url.Values{"direction": {"down"}})
	if strings.Index(body, ">Bread<") <= strings.Index(body, ">Drinks<") {
		t.Fatal("Bread did not move down")
	}
	signupPost(admin, path, item+"/claim", url.Values{"quantity": {"3"}, "note": {"Rye"}})
	body = signupPost(admin, manage, item+"/edit", url.Values{"title": {"Loaves"}, "needed": {"2"}, "note": {"Whole"}})
	signupContains(t, body, "2 needed · 3 claimed", "Whole", "also removes 1 entry")
	body = admin.get(path).body
	signupContains(t, body, "Loaves", "Rye ×3", "Full (3 of 2)")
	signupOmits(t, body, item+"/claim")
	body = signupPost(admin, manage, item+"/edit", url.Values{"title": {"Loaves"}, "needed": {"oops"}})
	signupContains(t, body, "Enter a whole number", "2 needed · 3 claimed")
	signupPost(admin, manage, item+"/delete", nil)
	signupOmits(t, admin.get(path).body, "Loaves", "Rye")
}

func TestSignupClaimAndAnswer(t *testing.T) {
	s, admin, _, date := publicDate(t, "1")
	member := s.member("Ann Member", "ann@example.org")
	ben := s.member("Ben Other", "ben@example.org")
	path := "/dates/" + date
	slot := signupSlot(admin, date, "4")
	action := path + "/signup/slots/" + slot + "/claim"
	body := member.get(path).body
	signupContains(t, body, `name="also_going" type="checkbox" value="yes" checked`, "Also mark me as Going",
		"Visible to anyone viewing this date", `name="quantity" type="number" value="1"`, `data-live-hold`)
	body = signupPost(member, path, action, url.Values{"quantity": {"2"}, "note": {"Rye"}, "also_going": {"yes"}})
	signupContains(t, body, "Signed up, and you&#39;re going.", `aria-pressed="true">Going`, "2 of 4 left", "Rye ×2")
	signupOmits(t, body, "also_going")
	entry := between(body, path+"/signup/claims/", "/")
	claim := path + "/signup/claims/" + entry
	signupContains(t, body, claim+"/edit", claim+"/cancel")
	for _, other := range []*browser{ben, admin} {
		for _, op := range []string{"/edit", "/cancel"} {
			if r := other.post(path, claim+op, url.Values{"quantity": {"1"}}); r.status != http.StatusNotFound {
				t.Errorf("another person's %s returned %d", op, r.status)
			}
		}
	}
	body = signupPost(ben, path, action, url.Values{"quantity": {"1"}, "note": {"Rolls"}, "also_going": {"yes"}})
	signupContains(t, body, "Signed up. All seats are taken, so you&#39;re on the waitlist.", "1 of 4 left", `type="hidden" name="quantity" value="1"`)
	body = signupPost(member, path, claim+"/edit", url.Values{"quantity": {"3"}, "note": {"Baguettes"}})
	signupContains(t, body, "Updated.", "Full (4 of 4)", "Baguettes ×3")
	signupOmits(t, body, "Rye", action)
	body = signupPost(admin, path, action, url.Values{"quantity": {"1"}, "note": {"Too late"}, "also_going": {"yes"}})
	signupContains(t, body, "That spot filled up", "Full (4 of 4)")
	signupOmits(t, body, "Too late", "number 2")
	answer(member, date, "cant", "date")
	body = member.getHTMX(path+"?part=signup", "signup").body
	signupContains(t, body, "You said you can&#39;t go", "still signed up", "Baguettes")
	signupOmits(t, ben.get(path).body, "still signed up")
	body = signupPost(member, path, claim+"/cancel", nil)
	signupContains(t, body, "Removed from the sign-up list.", "3 of 4 left", `aria-pressed="true">Can`)
	signupOmits(t, body, "still signed up", "Baguettes")
	body = signupPost(member, path, action, url.Values{"quantity": {"1"}, "note": {"Drop off at noon"}})
	signupContains(t, body, "Signed up.", "still signed up", `aria-pressed="true">Can`)
}

func TestSignupPrivacyAndLive(t *testing.T) {
	s := newSite(t)
	_, leader, member, group := studyGroup(t, s)
	event := s.schedule(leader, group, eventForm("Dinner", "2026-12-01", "18:00", "once"))
	date := firstDate(leader.get("/events/" + event).body)
	path := "/dates/" + date
	manage := path + "/signup"
	teen := s.member("Quinn Miller", "quinn@example.org")
	markTeen(t, s, "quinn@example.org")
	guest := s.guestGoing(date, "Gina Visitor", "gina@example.org")
	visitor := s.browser()
	signupPost(leader, manage, manage+"/header", url.Values{"note": {"Bring enough to share."}})
	signupContains(t, visitor.get(path).body, `id="signup"`, "Sign-up list", "Bring enough to share.")
	slot := signupSlot(leader, date, "")
	action := manage + "/slots/" + slot + "/claim"
	stream := visitor.openSSE("/live/date/" + date)
	body := signupPost(teen, path, action, url.Values{"quantity": {"2"}, "note": {"Cornbread"}})
	stream.expectWake(2 * time.Second)
	stream.close()
	teenClaim := between(body, manage+"/claims/", "/")
	if teenClaim == "" {
		t.Fatal("missing teen edit action")
	}
	signupPost(leader, manage, manage+"/add", url.Values{"slot": {slot}, "offline_name": {"Ollie Baker"}, "quantity": {"3"}})
	signupPost(guest, path, action, url.Values{"quantity": {"2"}, "note": {"Sourdough"}})
	fragment := func(b *browser) string {
		t.Helper()
		r := b.getHTMX(path+"?part=signup", "signup")
		if r.status != http.StatusOK {
			t.Fatalf("sign-up fragment: %d", r.status)
		}
		signupContains(t, r.body, `id="signup"`, `data-live="/live/date/`+date+`"`, `data-live-v="`, `hx-get="`+path+`?part=signup"`, `hx-trigger="live"`, `hx-swap="outerHTML"`, "7 signed up", "Cornbread ×2", "Sourdough ×2")
		signupOmits(t, r.body, "<main", `id="answer"`, "@example.org")
		return r.body
	}
	body = fragment(visitor)
	signupContains(t, body, path+"/guest?slot="+slot, "Sign up as a guest", "/signin?next="+path)
	signupOmits(t, body, "Quinn Miller", "Ollie Baker", "Gina Visitor", ">Teen<", ">Guest<", "×3", "/claims/", action)
	if strings.Count(body, "<li ") != 2 {
		t.Error("anonymous list should contain just two notes")
	}
	body = fragment(member)
	signupContains(t, body, "Quinn Miller", "Ollie Baker ×3", `Gina Visitor <span class="tag">Guest</span>`)
	signupOmits(t, body, ">Teen<", "/claims/")
	body = fragment(leader)
	signupContains(t, body, `Quinn Miller <span class="tag">Teen</span>`, "Ollie Baker ×3", ">Guest<", manage+"/claims/"+teenClaim+"/remove")
	signupOmits(t, body, manage+"/claims/"+teenClaim+"/edit")
	body = fragment(guest)
	signupContains(t, body, "You · Sourdough ×2", "/edit", "/cancel")
	signupOmits(t, body, "Quinn Miller", "Ollie Baker", "Gina Visitor", ">Teen<", ">Guest<", teenClaim, "also_going")
	own := manage + "/claims/" + between(body, manage+"/claims/", "/")
	body = signupPost(guest, path, own+"/edit", url.Values{"note": {"Rolls"}, "quantity": {"1"}})
	signupContains(t, body, "You · Rolls", "6 signed up")
	signupPost(guest, path, own+"/cancel", nil)
	signupOmits(t, guest.get(path).body, "Rolls", own)
	body = visitor.getHTMX(path+"?seq=0", "answer").body
	signupContains(t, body, `id="answer"`)
	signupOmits(t, body, `id="signup"`, "Cornbread")
	signupContains(t, visitor.get(path+"?part=signup").body, "<main", `id="answer"`, `id="signup"`)
}

func TestSignupOpenedDate(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	group := s.start(admin, "Private Group", "invite_only")
	form := eventForm("Dinner", "2026-12-01", "18:00", "once")
	form.Set("visibility", "invite_only")
	event := s.schedule(admin, group, form)
	date := firstDate(admin.get("/events/" + event).body)
	path := "/dates/" + date
	slot := signupSlot(admin, date, "4")
	action := path + "/signup/slots/" + slot + "/claim"
	body := signupPost(admin, path, action, url.Values{"note": {"Pretzels"}, "quantity": {"2"}})
	signupOmits(t, body, "Visible to anyone viewing this date")
	other := s.member("Oscar Other", "oscar@example.org")
	if r := other.getHTMX(path+"?part=signup", "signup"); r.status != http.StatusNotFound || r.header.Get("HX-Refresh") != "true" || strings.Contains(r.body, "Pretzels") {
		t.Fatal("hidden sign-up fragment should return 404 and refresh")
	}
	if r := other.post("/profile", action, url.Values{"quantity": {"1"}}); r.status != http.StatusNotFound {
		t.Fatalf("hidden claim: %d", r.status)
	}
	admin.post(path+"/open", path+"/open", url.Values{"visibility": {"public"}})
	for _, body := range []string{other.get(path).body, other.getHTMX(path+"?part=signup", "signup").body} {
		signupContains(t, body, "Pretzels ×2", "2 of 4 left", "Visible to anyone viewing this date", action)
		signupOmits(t, body, "Pat Admin", "Private Group", "/claims/", ">Teen<", ">Guest<", "Manage sign-up list")
	}
	body = signupPost(other, path, action, url.Values{"note": {"Biscuits"}, "quantity": {"1"}})
	signupContains(t, body, "You · Biscuits", "Pretzels ×2", "/cancel")
	signupOmits(t, body, "Pat Admin")
}

func TestSignupLeaderEntries(t *testing.T) {
	s := newSite(t)
	_, leader, member, g := studyGroup(t, s)
	event := s.schedule(leader, g, eventForm("Lunch", "2026-12-01", "18:00", "once"))
	date := firstDate(leader.get("/events/" + event).body)
	path := "/dates/" + date
	manage := path + "/signup"
	slot := signupSlot(leader, date, "3")
	teen := s.member("Ann Young", teenAddr)
	markTeen(t, s, teenAddr)
	removed := personUID(s, "ann@example.org")
	roster := "/groups/" + g + "/members"
	leader.post(roster, roster+"/"+removed+"/remove", nil)
	s.guestGoing(date, "Ann Visitor", "visitor@example.org")
	signupOmits(t, leader.get(manage+"?find=A").body, "Ann Young", `name="person"`)
	body := leader.get(manage + "?find=Ann").body
	person := personUID(s, teenAddr)
	signupContains(t, body, `Ann Young <span class="tag">Teen</span>`, `name="person" value="`+person+`"`, `name="slot"`, `name="offline_name"`)
	signupOmits(t, body, "@example.org", "Ann Member", "Ann Visitor")
	if r := leader.post(manage, manage+"/add", url.Values{"slot": {slot}, "person": {removed}, "quantity": {"1"}}); r.status != http.StatusNotFound {
		t.Fatalf("adding a removed member: %d", r.status)
	}
	if r := member.post(path, manage+"/slots/"+slot+"/claim", url.Values{"quantity": {"1"}}); r.status != http.StatusNotFound {
		t.Fatalf("claim by a removed member: %d", r.status)
	}
	body = signupPost(leader, manage, manage+"/add", url.Values{"slot": {slot}, "person": {person}, "quantity": {"2"}, "note": {"Bagels"}})
	signupContains(t, body, "Entry added.", "Ann Young", ">Teen<", "Bagels ×2", `name="back" value="manage"`)
	signupOmits(t, body, "@example.org")
	first := between(body, manage+"/claims/", "/")
	signupContains(t, teen.get(path).body, manage+"/claims/"+first+"/edit", "Also mark me as Going")
	body = signupPost(leader, manage, manage+"/add", url.Values{"slot": {slot}, "offline_name": {"Alex Baker"}, "quantity": {"1"}, "note": {"Pita"}})
	signupContains(t, body, "Alex Baker · Pita", "3 claimed", "also removes 2 entries")
	signupOmits(t, body, "Add an entry for someone")
	body = signupPost(leader, manage, manage+"/claims/"+first+"/remove", url.Values{"back": {"manage"}})
	signupContains(t, body, "Removed from the sign-up list.", "Alex Baker", "Add an entry for someone")
	signupOmits(t, body, "Ann Young", "Bagels")
	second := between(body, manage+"/claims/", "/")
	body = signupPost(leader, path, manage+"/claims/"+second+"/remove", nil)
	signupContains(t, body, "Removed from the sign-up list.", "3 of 3 left")
	signupOmits(t, body, "Alex Baker", "Pita")
	if _, err := s.Writer.Exec("UPDATE dates SET needs_room=1 WHERE uid=?", date); err != nil {
		t.Fatal(err)
	}
	signupOmits(t, leader.get(manage+"?find=Ann").body, "Add an entry for someone", "Ann Young")
	signupOmits(t, teen.get(path).body, manage+"/slots/"+slot+"/claim")
	signupOmits(t, s.browser().get(path).body, "Sign up as a guest")
}

func TestSignupGuestOnWaitlist(t *testing.T) {
	s, admin, _, date := publicDate(t, "1")
	path := "/dates/" + date
	slot := signupSlot(admin, date, "2")
	action := path + "/signup/slots/" + slot + "/claim"
	answer(admin, date, "going", "date")
	guest := s.guestGoing(date, "Gina Visitor", "gina@example.org")
	body := guest.get(path).body
	signupContains(t, body, "on the waitlist", action)
	signupOmits(t, body, "also_going")
	body = signupPost(guest, path, action, url.Values{"quantity": {"0"}, "note": {"Uncounted"}})
	signupContains(t, body, "Enter a quantity from 1 to 100.", "2 of 2 left")
	signupOmits(t, body, "Uncounted")
	body = signupPost(guest, path, action, url.Values{"quantity": {"1"}, "note": {"Rolls"}})
	signupContains(t, body, "Signed up.", "You · Rolls", "1 of 2 left", "on the waitlist")
	signupOmits(t, body, "also_going")
}

func signupRequest(b *browser, date, slot, email, qty, note string, going bool) resp {
	b.s.t.Helper()
	page := "/dates/" + date + "/guest"
	form := guestForm("Vera Visitor", email)
	form.Set("slot", slot)
	form.Set("quantity", qty)
	form.Set("note", note)
	if going {
		form.Set("also_going", "yes")
	}
	return b.post(page, page, form)
}

func signupManageLink(t *testing.T, s *site, email string) string {
	t.Helper()
	s.work()
	m := latestMailTo(t, s, email)
	link := managePattern.FindString(m.Text)
	if link == "" {
		t.Fatalf("no manage link in %q", m.Text)
	}
	return link
}

func TestGuestSignupGivesOneAnswer(t *testing.T) {
	s, admin, _, date := publicDate(t, "1")
	slot := signupSlot(admin, date, "3")
	path := "/dates/" + date
	form := path + "/guest?slot=" + slot
	body := s.browser().get(form).body
	signupContains(t, body, "Sign up for Supper", "Bread", "3 of 3 left", "Your name", "Your email", "I am 18 or older",
		"What are you bringing?", "Visible to anyone viewing this date", "name=\"slot\" value=\""+slot+"\"",
		"name=\"quantity\" type=\"number\" value=\"1\"", "name=\"also_going\" type=\"checkbox\" value=\"yes\" checked")
	signupOmits(t, s.browser().get(path+"/guest").body, "also_going", "What are you bringing?")
	r := signupRequest(s.browser(), date, slot, "vera@example.org", "101", strings.Repeat("x", 201), false)
	if r.status != http.StatusUnprocessableEntity {
		t.Fatalf("invalid form returned %d", r.status)
	}
	signupContains(t, r.body, "Enter a quantity", "That note is too long", "Bread")
	signupOmits(t, r.body, "name=\"also_going\" type=\"checkbox\" value=\"yes\" checked")
	s.member("Mia Member", "mia@example.org")
	var page, mail string
	for _, addr := range []string{"new@example.org", "mia@example.org"} {
		b := s.browser()
		r := signupRequest(b, date, slot, addr, "2", "Sesame rolls", false)
		got := strings.ReplaceAll(stripTokens(between(r.body, "<main", "</main>")), addr, "ADDR")
		if r.status != http.StatusOK || page != "" && page != got {
			t.Fatalf("different response for %s: %d %s", addr, r.status, got)
		}
		signupContains(t, got, "Check your email", "confirm your sign-up", form)
		signupOmits(t, got, "waitlist")
		page = got
		s.work()
		m := latestMailTo(t, s, addr)
		got = m.Subject + confirmPattern.ReplaceAllString(m.Text, "LINK")
		signupContains(t, got, "Confirm your sign-up", "Confirm my sign-up")
		signupOmits(t, got+m.HTML, "Vera Visitor", "Sesame rolls", "Mia Member", "waitlist")
		if mail != "" && got != mail {
			t.Fatal("the email reveals whether this address has an account")
		}
		mail = got
	}
	if s.Count(t, "SELECT count(*) FROM links WHERE purpose='guest'") != 2 || s.Count(t, "SELECT count(*) FROM people WHERE email='new@example.org'") != 0 ||
		s.Count(t, "SELECT count(*) FROM signup_claims") != 0 {
		t.Fatal("only the sealed forms should exist before confirmation")
	}
	other := s.browser()
	link := "/l/" + s.confirmLink("mia@example.org")
	preview := other.get(link)
	signupContains(t, preview.body, "Confirm my sign-up")
	if strings.Contains(preview.header.Get("Set-Cookie"), "session=") {
		t.Fatal("opening a link in another browser signed in before confirming")
	}
	if loc := other.post(link, link, nil).header.Get("Location"); loc != path+"?signup=signed#signup" {
		t.Fatalf("member confirmation: %s", loc)
	}
	signupContains(t, admin.get(path).body, "Mia Member · Sesame rolls ×2")
	signupOmits(t, admin.get(path).body, "Vera Visitor")
	signupContains(t, s.browser().get(form).body, "type=\"hidden\" name=\"quantity\" value=\"1\"")
}

func TestGuestSignupFullInTransit(t *testing.T) {
	s, admin, _, date := publicDate(t, "")
	path := "/dates/" + date
	slot := signupSlot(admin, date, "1")
	b := s.browser()
	signupRequest(b, date, slot, "vera@example.org", "1", "Too late", true)
	s.work()
	link := "/l/" + s.confirmLink("vera@example.org")
	signupPost(admin, path, path+"/signup/slots/"+slot+"/claim", url.Values{"quantity": {"1"}})
	want := path + "?signup=full#signup"
	for _, id := range []string{"", "wrong", slot} {
		for _, r := range []resp{s.browser().get(path + "/guest?slot=" + id), signupRequest(s.browser(), date, id, "new@example.org", "1", "No", false)} {
			if r.status != http.StatusSeeOther || r.header.Get("Location") != want {
				t.Errorf("slot %q: %d %s", id, r.status, r.header.Get("Location"))
			}
		}
	}
	if loc := b.get(link).header.Get("Location"); loc != want || b.sessionToken() == "" {
		t.Fatalf("lost sign-in or redirect: %s", loc)
	}
	body := b.get(want).body
	signupContains(t, body, "That spot filled up", "Cancel my RSVP", "Full (1 of 1)")
	signupOmits(t, body, "Too late")
	if s.Count(t, "SELECT count(*) FROM signup_claims") != 1 {
		t.Fatal("a late claim overfilled the slot")
	}
}

func TestGuestSignupManageClaimsOnly(t *testing.T) {
	s, admin, _, date := publicDate(t, "")
	path := "/dates/" + date
	slot := signupSlot(admin, date, "6")
	action := path + "/signup/slots/" + slot + "/claim"
	other := signupPost(admin, path, action, url.Values{"quantity": {"1"}, "note": {"Focaccia"}})
	foreign := between(other, path+"/signup/claims/", "/")
	b := s.browser()
	const email = "vera@example.org"
	signupRequest(b, date, slot, email, "2", "Rolls", false)
	s.work()
	if loc := b.get("/l/" + s.confirmLink(email)).header.Get("Location"); loc != path+"?signup=signed#signup" {
		t.Fatal(loc)
	}
	signupContains(t, b.get(path).body, "You · Rolls ×2")
	manage := signupManageLink(t, s, email)
	mail := latestMailTo(t, s, email)
	signupContains(t, mail.Text, "Bread ×2", "Rolls")
	signupOmits(t, mail.Text, "You're going", "Focaccia")
	if s.Count(t, "SELECT count(*) FROM answers") != 0 {
		t.Fatal("unchecked Going created an RSVP")
	}
	signupPost(b, path, action, url.Values{"quantity": {"1"}, "note": {"Rye"}})
	visitor := s.browser()
	body := visitor.get(manage).body
	signupContains(t, body, "Bread ×2 · Rolls", "Bread · Rye", "cancel_claim")
	signupOmits(t, body, "Focaccia", "Cancel my RSVP", "You're going", "Claim a seat")
	remove := func(uid string) resp {
		t.Helper()
		return visitor.post(manage, manage, url.Values{"action": {"cancel_claim"}, "claim": {uid}})
	}
	if foreign == "" {
		t.Fatal("no other claim to test")
	}
	remove(foreign)
	if s.Count(t, "SELECT count(*) FROM signup_claims") != 3 {
		t.Fatal("the link removed someone else's sign-up")
	}
	id := func(body string) string { return between(body, "name=\"claim\" value=\"", "\"") }
	if loc := remove(id(body)).header.Get("Location"); loc != manage {
		t.Fatalf("remaining claim: %s", loc)
	}
	body = visitor.get(manage).body
	signupContains(t, body, "Bread · Rye")
	signupOmits(t, body, "Rolls")
	last := remove(id(body))
	signupContains(t, last.body, "Removed from the sign-up list")
	signupOmits(t, last.header.Get("Set-Cookie"), "session=")
	if visitor.get(manage).status != http.StatusNotFound || s.Count(t, "SELECT count(*) FROM links WHERE purpose='manage' AND cancelled_at IS NULL") != 0 {
		t.Fatal("last removal should revoke the manage link without signing anyone in")
	}
}

func TestGuestSignupAndRSVPAreIndependent(t *testing.T) {
	for _, tc := range []struct{ result, cancel string }{{"going", "cancel_claim"}, {"waiting", "cancel"}, {"going", "withdraw"}} {
		t.Run(tc.cancel, func(t *testing.T) {
			s, admin, _, date := publicDate(t, "1")
			path := "/dates/" + date
			slot := signupSlot(admin, date, "1")
			if tc.result == "waiting" {
				answer(admin, date, "going", "date")
			}
			b := s.browser()
			const email = "vera@example.org"
			signupRequest(b, date, slot, email, "1", "Rolls", true)
			s.work()
			if loc := b.get("/l/" + s.confirmLink(email)).header.Get("Location"); loc != path+"?signup="+tc.result+"#signup" {
				t.Fatal(loc)
			}
			manage := signupManageLink(t, s, email)
			visitor := s.browser()
			body := visitor.get(manage).body
			signupContains(t, body, "Bread · Rolls", "Cancel my RSVP")
			if tc.result == "waiting" {
				signupContains(t, body, "on the waitlist")
			}
			if tc.cancel == "withdraw" {
				b.post(path, path+"/withdraw", nil)
			} else {
				id := between(body, "name=\"claim\" value=\"", "\"")
				visitor.post(manage, manage, url.Values{"action": {tc.cancel}, "claim": {id}})
			}
			body = visitor.get(manage).body
			if tc.cancel == "cancel_claim" {
				signupContains(t, body, "Cancel my RSVP")
				signupOmits(t, body, "Rolls")
			} else {
				signupContains(t, body, "Bread · Rolls")
				signupOmits(t, body, "Cancel my RSVP")
			}
		})
	}
}

func TestSignupChangesNotifyOnlyAffectedPeople(t *testing.T) {
	s, admin, _, date := publicDate(t, "")
	path := "/dates/" + date
	manage := path + "/signup"
	slot := signupSlot(admin, date, "")
	const addr = "mia@example.org"
	member := s.member("Mia Member", addr)
	add := func() string {
		t.Helper()
		body := signupPost(admin, manage, manage+"/add", url.Values{"slot": {slot}, "person": {personUID(s, addr)}, "quantity": {"1"}, "note": {"Rye"}})
		return between(body, manage+"/claims/", "/")
	}
	check := func(words string) {
		t.Helper()
		s.work()
		signupContains(t, member.get("/notices").body, words, "Supper", "Dec 1")
		m := latestMailTo(t, s, addr)
		signupContains(t, m.Text, words, "Supper", "Dec 1", "Turn off event updates")
		signupOmits(t, m.Text, "Rye", "Bread")
	}
	uid := add()
	check("Pat Admin added you to the sign-up list")
	signupPost(admin, path, manage+"/claims/"+uid+"/remove", nil)
	check("Pat Admin removed your sign-up")
	add()
	add()
	signupPost(admin, path, manage+"/slots/"+slot+"/claim", url.Values{"quantity": {"1"}})
	signupPost(admin, manage, manage+"/slots/"+slot+"/delete", nil)
	check("Pat Admin removed an item you signed up for")
	if s.Count(t, "SELECT count(*) FROM notices WHERE kind='signup.slot_removed'") != 1 {
		t.Fatal("delete should notify the other person once across both entries")
	}
}

func TestSignupCancellationReachesGuestWithoutRSVP(t *testing.T) {
	s, admin, _, date := publicDate(t, "")
	path := "/dates/" + date
	slot := signupSlot(admin, date, "")
	const addr = "vera@example.org"
	b := s.browser()
	signupRequest(b, date, slot, addr, "1", "Rolls", false)
	s.work()
	b.get("/l/" + s.confirmLink(addr))
	s.work()
	action := path + "/signup/slots/" + slot + "/claim"
	signupPost(b, path, action, url.Values{"quantity": {"1"}})
	signupContains(t, admin.get(path).body, "1 other person signed up will be told")
	if _, err := s.Writer.Exec("INSERT INTO mail_off (person_id, kind) SELECT id,'event' FROM people WHERE email=?", addr); err != nil {
		t.Fatal(err)
	}
	admin.post(path, path+"/cancel", nil)
	s.work()
	if n := s.Count(t, "SELECT count(*) FROM notices WHERE kind='date.cancelled'"); n != 1 {
		t.Fatalf("notified %d times", n)
	}
	m := latestMailTo(t, s, addr)
	signupContains(t, m.Text, "Supper", "is cancelled")
	signupOmits(t, m.Text, "Turn off event updates", "Rolls")
}

func TestGuestSignupDeletedInTransit(t *testing.T) {
	s, admin, _, date := publicDate(t, "")
	path := "/dates/" + date
	slot := signupSlot(admin, date, "1")
	b := s.browser()
	signupRequest(b, date, slot, "vera@example.org", "1", "Rye", false)
	s.work()
	confirm := "/l/" + s.confirmLink("vera@example.org")
	signupPost(admin, path+"/signup", path+"/signup/slots/"+slot+"/delete", nil)
	loc := b.get(confirm).header.Get("Location")
	if loc != path+"?signup=full#signup" || s.Count(t, "SELECT count(*) FROM answers") != 0 {
		t.Fatalf("a removed item should leave the guest signed in without an RSVP: %s", loc)
	}
	signupContains(t, b.get(loc).body, "That spot filled up", "Vera Visitor, guest")
	// The verified visitor can pick another item without another email.
	next := signupSlot(admin, date, "2")
	body := signupPost(b, path, path+"/signup/slots/"+next+"/claim", url.Values{"quantity": {"1"}, "note": {"Rolls"}})
	signupContains(t, body, "You · Rolls")
}

func TestSignupGuestNoticeRechecksVisibility(t *testing.T) {
	s, admin, _, date := publicDate(t, "")
	path := "/dates/" + date
	slot := signupSlot(admin, date, "")
	const email = "vera@example.org"
	b := s.guestGoing(date, "Vera Visitor", email)
	remove := func() {
		t.Helper()
		body := signupPost(b, path, path+"/signup/slots/"+slot+"/claim", url.Values{"quantity": {"1"}, "note": {"Rye"}})
		uid := between(body, path+"/signup/claims/", "/")
		signupPost(admin, path, path+"/signup/claims/"+uid+"/remove", nil)
	}
	remove()
	s.work()
	m := latestMailTo(t, s, email)
	signupContains(t, m.Text, "Pat Admin removed your sign-up", "Turn off event updates")
	signupOmits(t, m.Text, "Rye")
	before := len(s.outbox.All())
	remove()
	if _, err := s.Writer.Exec("UPDATE events SET visibility='church'"); err != nil {
		t.Fatal(err)
	}
	s.work()
	if len(s.outbox.All()) != before {
		t.Fatal("guest was emailed about a now hidden date")
	}
}
