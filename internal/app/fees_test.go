package app_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestEventFeeForm(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	group := s.start(admin, "Study group", "public")
	page := "/groups/" + group + "/events/new"
	form := eventForm("Class", "2026-12-01", "18:00", "once")
	for _, c := range []struct{ amount, note, message string }{
		{"", "Workbook", "Enter a fee amount, or leave the fee note blank if this event is free."},
		{"0", "", "Enter a fee from"},
		{"10000.01", "", "Enter a fee from"},
		{"25", strings.Repeat("é", 201), "Keep the fee note"},
	} {
		form.Set("fee", c.amount)
		form.Set("fee_note", c.note)
		r := admin.post(page, page, form)
		if r.status != http.StatusUnprocessableEntity || !strings.Contains(r.body, c.message) || !strings.Contains(between(r.body, `<details class="section vis-settings"`, ">"), "open") {
			t.Fatalf("invalid fee: %d %s", r.status, between(r.body, "<main", "</main>"))
		}
	}
	form.Set("fee", "25.50")
	form.Set("fee_note", "Workbook")
	event := "/events/" + s.schedule(admin, group, form)
	date := "/dates/" + firstDate(admin.get(event).body)
	edit, fees := event+"/edit", event+"/fees"
	if body := admin.get(edit).body; !strings.Contains(body, `value="25.50"`) || !strings.Contains(body, `value="Workbook"`) || !strings.Contains(between(body, `<details class="section vis-settings"`, ">"), "open") {
		t.Error("fee missing on edit")
	}
	form.Set("fee", "35")
	form.Set("fee_note", "Lunch")
	if r := admin.post(edit, edit, editForm(form, "1")); r.status != http.StatusSeeOther {
		t.Fatal("edit", r.status)
	}
	for _, path := range []string{event, date} {
		body := s.browser().get(path).body
		if !strings.Contains(body, "Fee: $35") || !strings.Contains(body, "Lunch") || strings.Contains(body, "Unpaid") || strings.Contains(body, "Track fees") {
			t.Errorf("public fee on %s", path)
		}
	}
	s.member("Ann Young", "ann@example.org")
	if _, err := s.Writer.Exec(`UPDATE people SET teen_birth_date='2011-02-17' WHERE email='ann@example.org'`); err != nil {
		t.Fatal(err)
	}
	search := fees + "?find=Ann"
	if body := admin.get(search).body; !strings.Contains(body, `Ann Young <span class="tag">Teen</span>`) || strings.Contains(body, "ann@example.org") {
		t.Errorf("teen name search: %s", between(body, `id="add-h"`, "</section>"))
	}
	admin.post(search, fees, url.Values{"person": {s.uidOf("ann@example.org")}, "status": {"paid"}, "note": {"cash desk"}})
	if body := admin.get(search).body; !strings.Contains(body, "$35 collected of $35 expected") || !strings.Contains(body, "No RSVP") || strings.Contains(between(body, `id="add-h"`, "</section>"), "Ann Young") || strings.Contains(body, "ann@example.org") {
		t.Fatalf("walk-in: %s", between(body, "<main", "</main>"))
	}
	form.Del("fee")
	form.Del("fee_note")
	if r := admin.post(edit, edit, editForm(form, "2")); r.status != http.StatusSeeOther {
		t.Fatal("clear", r.status)
	}
	for _, path := range []string{event, date} {
		if body := admin.get(path).body; !strings.Contains(body, "Track fees") || strings.Contains(body, "Fee:") || strings.Contains(s.browser().get(path).body, "Track fees") {
			t.Errorf("cleared fee on %s", path)
		}
	}
	if body := admin.get(fees).body; !strings.Contains(body, "cash desk") || strings.Contains(body, "collected") || strings.Contains(body, "Find someone by name") {
		t.Error("missing history or misleading totals")
	}
	admin.post(fees, fees, url.Values{"person": {s.uidOf("ann@example.org")}, "status": {"unpaid"}, "note": {"refunded"}})
	if !strings.Contains(admin.get(fees).body, "refunded") {
		t.Error("could not correct a record after clearing the fee")
	}
	if s.Count(t, `SELECT count(*) FROM events WHERE fee_cents IS NULL AND fee_note=''`) != 1 || s.Count(t, `SELECT count(*) FROM audit_log WHERE action IN ('event.create','event.edit') AND json_extract(details,'$.fee_cents') IN ('2550','3500','0')`) != 3 {
		t.Error("fee creation, edit or clearing not recorded")
	}
}

func TestFeesPrivateToEachAttendee(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	lee := s.member("Lee Leader", "lee@example.org")
	group := s.start(lee, "Class", "public")
	admin.post("/admin/groups", "/admin/groups/"+group+"/approve", nil)
	form := eventForm("Study", "2026-12-01", "18:00", "weekly")
	form.Set("fee", "25")
	event := "/events/" + s.schedule(lee, group, form)
	fees := event + "/fees"
	uid := firstDate(lee.get(event).body)
	date := "/dates/" + uid
	mia := s.member("Mia Member", "mia@example.org")
	mia.post("/groups/"+group, "/groups/"+group+"/join", nil)
	mia.post(date, date+"/answer", url.Values{"answer": {"going"}})
	gina := s.guestGoing(uid, "Gina Guest", "gina@example.org")
	m, _ := s.outbox.LatestTo("gina@example.org")
	manage := managePattern.FindString(m.Text)
	if manage == "" {
		t.Fatal("no guest link")
	}
	for _, path := range []string{event, date} {
		body := mia.get(path).body
		if !strings.Contains(lee.get(path).body, "Track fees") || !strings.Contains(body, "— Unpaid") || !strings.Contains(body, "One fee covers all dates.") {
			t.Errorf("missing fee on %s", path)
		}
	}
	if body := lee.get(fees).body; !strings.Contains(body, `Gina Guest <span class="tag">Guest</span>`) || !strings.Contains(body, "$0 collected of $50 expected") {
		t.Fatal("guest not counted")
	}
	mark := func(person, status, note string) url.Values {
		return url.Values{"person": {s.uidOf(person + "@example.org")}, "status": {status}, "note": {note}}
	}
	for name, b := range map[string]*browser{"member": mia, "guest": gina, "outsider": s.member("Other Member", "other@example.org"), "visitor": s.browser()} {
		from := date
		if name == "visitor" {
			from = "/signin"
		}
		for _, method := range []string{"GET", "POST"} {
			request := func(path string) resp {
				if method == "GET" {
					return b.get(path)
				}
				return b.post(from, path, mark("mia", "paid", ""))
			}
			r, missing := request(fees), request("/events/missing/fees")
			if r.status != http.StatusNotFound || missing.status != r.status || noisePattern.ReplaceAllString(r.body, "") != noisePattern.ReplaceAllString(missing.body, "") {
				t.Errorf("%s %s: %d, different from missing", name, method, r.status)
			}
		}
	}
	if s.Count(t, "SELECT count(*) FROM event_fees") != 0 {
		t.Error("unauthorized write")
	}
	lee.post(fees, fees, mark("gina", "unpaid", "paid $10 of $25"))
	lee.post(fees, fees, url.Values{"person": {s.uidOf("gina@example.org")}, "status": {"paid"}, "keep_note": {"1"}})
	lee.post(fees, fees, mark("mia", "waived", "private exception"))
	if body := lee.get(fees).body; !strings.Contains(body, "$25 collected of $25 expected") || !strings.Contains(body, "paid $10 of $25") || !strings.Contains(body, "Marked by Lee Leader") {
		t.Fatal("marker, partial payment or totals missing")
	}
	check := func(b *browser, path, want, other string) {
		t.Helper()
		r := b.get(path)
		if r.status != http.StatusOK || !strings.Contains(r.body, "— "+want) {
			t.Errorf("missing %q on %s", want, path)
		}
		for _, hidden := range []string{other, "Track fees", "paid $10 of $25", "private exception", "Marked by Lee Leader"} {
			if strings.Contains(r.body, hidden) {
				t.Errorf("leaked %q on %s", hidden, path)
			}
		}
	}
	check(mia, event, "Waived", "Marked paid")
	check(mia, date, "Waived", "Marked paid")
	check(gina, date, "Marked paid", "Waived")
	check(s.browser(), manage, "Marked paid", "Waived")
	lee.post(date, date+"/cancel", nil)
	if body := lee.get(fees + "?find=mi").body; !strings.Contains(body, "Plus 1 paid but no longer going ($25)") || !strings.Contains(body, "See earlier record") || !strings.Contains(body, "No longer going") {
		t.Errorf("cancelled roster: %s", between(body, "<main", "</main>"))
	}
	if !strings.Contains(lee.get(date).body, "Track fees") {
		t.Error("cancelled date hides tracker")
	}
	lee.post(fees, fees, mark("gina", "unpaid", "refunded cash"))
	if !strings.Contains(lee.get(fees).body, "refunded cash") || strings.Contains(gina.get(date).body, "— Unpaid") {
		t.Error("correction after cancellation")
	}
}

func TestOpenedDateHidesPrivateSeriesFeeHint(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	group := s.start(admin, "Private study", "invite_only")
	form := eventForm("Weekly study", "2026-12-01", "18:00", "weekly")
	form.Set("visibility", "invite_only")
	form.Set("fee", "25")
	form.Set("fee_note", "Workbook")
	event := "/events/" + s.schedule(admin, group, form)
	uid := firstDate(admin.get(event).body)
	date := "/dates/" + uid
	admin.post(date+"/open", date+"/open", url.Values{"visibility": {"public"}, "reason": {"Guest welcome night"}})

	if body := s.browser().get(date).body; !strings.Contains(body, "Fee: $25") || strings.Contains(body, "One fee covers all dates.") {
		t.Errorf("opened single date leaked repeating series: %s", between(body, "<main", "</main>"))
	}
	gina := s.guestGoing(uid, "Gina Guest", "gina@example.org")
	m, _ := s.outbox.LatestTo("gina@example.org")
	manage := managePattern.FindString(m.Text)
	if manage == "" {
		t.Fatal("no guest manage link")
	}
	for _, body := range []string{gina.get(date).body, s.browser().get(manage).body} {
		if !strings.Contains(body, "Fee: $25") || strings.Contains(body, "One fee covers all dates.") {
			t.Errorf("guest flow leaked repeating series")
		}
	}
}
