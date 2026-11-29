package app_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Step 3 turns the calendar feed off, so a leaked feed link dies with the
// change, and says so where a feed was on: its page, and the email to the
// old address. The undo does the same.
func TestEmailChangeTurnsTheFeedOff(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	feed := turnOnFeed(t, mia)
	const said = "Your calendar feed was turned off. You can turn it on again from your profile."

	s.proveEmail(s.askEmail(mia, "mia@example.org", "mia.new@example.org"))
	confirm := s.linkIn("mia.new@example.org")
	if r := s.browser().post("/l/"+confirm, "/l/"+confirm, nil); !strings.Contains(r.body, said) {
		t.Fatal("the change's page doesn't say the feed is off")
	}
	gone(t, s, feed, "a feed from before the change")
	s.work()
	if m, _ := s.outbox.LatestTo("mia@example.org"); !strings.Contains(m.Text, said) {
		t.Fatal("the old address isn't told the feed is off")
	}
	undo := s.linkIn("mia@example.org")

	// Back on, then undone: the undo turns it off too, and says so.
	mia = s.signInAs("mia.new@example.org")
	feed = turnOnFeed(t, mia)
	if r := s.browser().post("/l/"+undo, "/l/"+undo, nil); !strings.Contains(r.body, said) {
		t.Fatal("the undo's page doesn't say the feed is off")
	}
	gone(t, s, feed, "a feed from before the undo")

	// With no feed on, nothing is said about one, in the person's own
	// browser either.
	mia = s.signInAs("mia@example.org")
	s.Clock.Advance(time.Hour)
	s.proveEmail(s.askEmail(mia, "mia@example.org", "mia.new@example.org"))
	confirm = s.linkIn("mia.new@example.org")
	r := mia.post("/l/"+confirm, "/l/"+confirm, nil)
	if r.header.Get("Location") != "/profile?done=email-changed" || strings.Contains(mia.get(r.header.Get("Location")).body, said) {
		t.Fatalf("a change with no feed: %s", r.header.Get("Location"))
	}
	s.work()
	if m, _ := s.outbox.LatestTo("mia@example.org"); strings.Contains(m.Text, said) {
		t.Fatal("the email speaks of a feed that wasn't on")
	}
}

// A change and its undo keep unsubscribe links: one in email sent before
// still turns its kind off, as after a restore.
func TestEmailChangeKeepsUnsubscribeLinks(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	s.addTo(admin, s.start(admin, "Study", "church"), "mia@example.org")
	group := s.unsubscribeIn("mia@example.org")
	s.addTo(admin, s.start(admin, "Supper", "church"), "mia@example.org")
	second := s.unsubscribeIn("mia@example.org")

	undo := s.changeEmail(mia, "mia@example.org", "mia.new@example.org")
	if r := s.oneClick(group, nil); r.status != http.StatusOK || strings.Join(s.off("mia.new@example.org"), ",") != "group" {
		t.Fatalf("after the change: %d %v", r.status, s.off("mia.new@example.org"))
	}
	s.browser().post("/l/"+undo, "/l/"+undo, nil)
	if n := s.Count(t, `SELECT count(*) FROM unsubscribes u JOIN people p ON p.id = u.person_id WHERE p.email = 'mia@example.org'`); n != 2 {
		t.Fatalf("%d unsubscribe links after the undo", n)
	}
	s.browser().get("/u/" + second)
	if r := s.browser().get("/u/" + second); !strings.Contains(r.body, "Turn off") {
		t.Fatal("an unsubscribe link died with the undo")
	}
}

// Turning an account off cancels its undo links with every other link.
func TestDisableCancelsUndoLinks(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	miaUID := personUID(s, "mia@example.org")
	undo := s.changeEmail(mia, "mia@example.org", "mia.new@example.org")
	admin.post("/admin/people/"+miaUID, "/admin/people/"+miaUID+"/disable", nil)
	if r := s.browser().get("/l/" + undo); !strings.Contains(r.body, deadLink) {
		t.Fatal("the undo link works on a turned-off account")
	}
	if r := s.browser().press(undo); !strings.Contains(r.body, deadLink) || s.emailOf(miaUID) != "mia.new@example.org" {
		t.Fatal("the undo acted on a turned-off account")
	}
}

// docs/HAZARDS.md section 3: asking while the current address bounces
// answers as usual; the email the bounce stops is not sent.
func TestEmailChangeWhileTheCurrentAddressBounces(t *testing.T) {
	s := newSite(t)
	s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	if _, err := s.Writer.Exec(`INSERT INTO mail_stops (person_id, kind, stream, address, since) SELECT id, 'bounce', 'transactional', 'mia@example.org', 0 FROM people WHERE email = 'mia@example.org'`); err != nil {
		t.Fatal(err)
	}
	before := len(s.outbox.All())
	r := mia.post("/profile", "/profile/email", url.Values{"email": {"mia.new@example.org"}})
	if r.status != http.StatusSeeOther || r.header.Get("Location") != "/profile?done=email-sent" {
		t.Fatalf("ask: %d", r.status)
	}
	s.work()
	if r := mia.get("/profile?done=email-sent"); !strings.Contains(r.body, "Sent. Check your inbox.") || !strings.Contains(r.body, "Waiting for you to confirm") {
		t.Fatal("the profile answers differently")
	}
	if len(s.outbox.All()) != before {
		t.Fatal("email went to a bouncing address")
	}
}

// R77: a removed admin keeps the groups they lead and the events they host.
func TestRemovedAdminKeepsTheirGroupsAndEvents(t *testing.T) {
	s := newSite(t)
	pat := s.finishSetup()
	s.member("Mia Member", "mia@example.org")
	miaUID := personUID(s, "mia@example.org")
	pat.post("/admin/people/"+miaUID, "/admin/people/"+miaUID+"/admin/make", nil)
	mia := s.sessionFor("mia@example.org")
	group := s.start(mia, "Study", "church")
	form := eventForm("Christmas Eve service", "2026-12-24", "18:00", "once")
	form.Set("visibility", "church")
	loc := pat.post("/events/new", "/events/new", form).header.Get("Location")
	event := strings.TrimPrefix(strings.SplitN(loc, "?", 2)[0], "/events/")
	hosts := "/events/" + event + "/hosts"
	pat.post(hosts, hosts+"/add", url.Values{"person": {miaUID}})

	pat.post("/admin/people/"+miaUID, "/admin/people/"+miaUID+"/admin/remove", nil)
	if r := mia.get("/groups/" + group + "/edit"); r.status != http.StatusOK {
		t.Fatalf("a removed admin no longer leads their group: %d", r.status)
	}
	if r := mia.get("/events/" + event); !strings.Contains(r.body, "Hosted by Mia Member") || !strings.Contains(r.body, "Edit the event") {
		t.Fatal("a removed admin no longer hosts their event")
	}
	if r := mia.get("/admin/events"); r.status != http.StatusNotFound {
		t.Fatal("a removed admin still reaches admin pages")
	}
}

// Saving with nothing changed, and cancelling with nothing waiting, are
// answered like any save: the executor makes them no-ops, not failures.
func TestSavingNothingIsNotAFailure(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	f := churchForm("Cloverdale Church of God", "America/Boise", "")
	for range 2 {
		if r := admin.post("/admin/settings", "/admin/settings/church", f); r.status != http.StatusSeeOther {
			t.Fatalf("church settings, saved unchanged: %d", r.status)
		}
		if r := admin.post("/admin/settings", "/admin/settings", url.Values{"address": {"1 Main St"}}); r.status != http.StatusSeeOther {
			t.Fatalf("email settings, saved unchanged: %d", r.status)
		}
	}
	mia := s.member("Mia Member", "mia@example.org")
	s.askEmail(mia, "mia@example.org", "mia.new@example.org")
	for range 2 {
		if r := mia.post("/profile", "/profile/email/cancel", nil); r.status != http.StatusSeeOther || r.header.Get("Location") != "/profile?done=email-cancelled" {
			t.Fatalf("cancel: %d", r.status)
		}
	}
	if n := s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'email.change_cancel'`); n != 1 {
		t.Fatalf("%d cancels audited", n)
	}
}
