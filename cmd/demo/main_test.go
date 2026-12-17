package main

import (
	"context"
	"database/sql"
	"io"
	"strings"
	"testing"
	"time"

	"fold/internal/accounts"
	"fold/internal/audit"
	"fold/internal/db"
	"fold/internal/notices"
	"fold/internal/people"
	"fold/internal/server"
)

func TestSeed(t *testing.T) {
	for _, k := range []string{"SITE_URL", "LISTEN", "SECRET_KEY", "SECRET_KEY_PREVIOUS", "TRUSTED_PROXIES"} {
		t.Setenv(k, "") // the developer's shell must not change the result
	}
	ctx := context.Background()
	dir := t.TempDir()
	if err := seed(ctx, dir, io.Discard); err != nil {
		t.Fatal(err)
	}
	r, err := db.OpenReader(server.DBPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	count := func(q *sql.Tx, query string, args ...any) int {
		var n int
		if err := q.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	err = r.Read(ctx, func(q *sql.Tx) error {
		if done, err := accounts.IsSetupDone(ctx, q); err != nil || !done {
			t.Errorf("setup done = %v, %v", done, err)
		}
		rep, err := audit.Verify(ctx, q)
		if err != nil || !rep.Intact() {
			t.Errorf("audit log: %v %s", err, rep.Problem)
		}
		wantPeople := map[string]int{"active": 1 + len(invitedPeople) + len(requestedPeople) - 1, "pending": len(waitingPeople), "disabled": 1}
		for status, want := range wantPeople {
			if n := count(q, `SELECT count(*) FROM people WHERE status = ?`, status); n != want {
				t.Errorf("%d %s people, want %d", n, status, want)
			}
		}
		if n := count(q, `SELECT count(*) FROM people WHERE is_admin = 1 AND status = 'active'`); n != 2 {
			t.Errorf("%d admins, want 2", n)
		}
		// The second admin is made by the first, through the real command.
		if n := count(q, `SELECT count(*) FROM audit_log WHERE action = 'admin.make' AND actor = (SELECT uid FROM people WHERE email = ?)
			AND subjects = json_array((SELECT uid FROM people WHERE email = ?))`, adminEmail, email(secondAdmin)); n != 1 {
			t.Error("the second admin was not made by the first")
		}
		// Both admins open the admin pages with the demo secret's codes.
		if n := count(q, `SELECT count(*) FROM second_factors f JOIN people p ON p.id = f.person_id WHERE p.is_admin = 1 AND f.live_at IS NOT NULL`); n != 2 {
			t.Errorf("%d admins with a second factor, want 2", n)
		}
		if n := count(q, `SELECT count(*) FROM settings WHERE key = 'church.office_email' AND value <> ''`); n != 1 {
			t.Error("the demo has no office email")
		}
		if n := count(q, `SELECT count(*) FROM events WHERE title = 'Game night and chili supper' AND about <> ''`); n != 1 {
			t.Error("game night should include an invitation")
		}
		if n := count(q, `SELECT count(*) FROM counted_signup_claims c JOIN dates d ON c.date_id=d.id
			WHERE d.signup_title='Family potluck' AND d.starts_at>? AND c.note<>''`, time.Now().Unix()); n != 3 {
			t.Errorf("family potluck has %d dishes", n)
		}
		wantGroups := map[string]int{}
		for _, g := range groupList {
			wantGroups[g.status]++
		}
		for status, want := range wantGroups {
			if n := count(q, `SELECT count(*) FROM groups WHERE status = ?`, status); n != want {
				t.Errorf("%d %s groups, want %d", n, status, want)
			}
		}
		if n := count(q, `SELECT count(*) FROM groups g WHERE g.status = 'active' AND
			(SELECT count(*) FROM active_memberships am WHERE am.group_id = g.id) NOT BETWEEN 3 AND 15`); n != 0 {
			t.Errorf("%d active groups with fewer than 3 or more than 15 members", n)
		}
		for _, name := range []string{demoLeader, demoMember, demoInvitee} {
			p, err := people.ByEmail(ctx, q, email(name))
			if err != nil {
				t.Fatal(err)
			}
			if n, err := notices.Unread(ctx, q, notices.Reader{ID: p.ID, Now: time.Now()}); err != nil || n == 0 {
				t.Errorf("%s has %d unread notices (%v), want some", name, n, err)
			}
		}
		if n := count(q, `SELECT count(*) FROM events`); n != len(eventList)+2 {
			t.Errorf("%d events, want %d", n, len(eventList)+2)
		}
		if n := count(q, `SELECT count(*) FROM dates d WHERE d.ends_at < ? AND d.visitors = 2
			AND (SELECT count(*) FROM attendance t WHERE t.date_id = d.id) = 5`, time.Now().Unix()); n != 1 {
			t.Errorf("%d past dates with attendance taken, want 1", n)
		}
		if n := count(q, `SELECT count(*) FROM event_hosts h JOIN events e ON e.id = h.event_id WHERE e.group_id IS NULL`); n != len(churchHosts) {
			t.Errorf("%d church-wide hosts", n)
		}
		for _, status := range []string{"going", "maybe", "cant"} {
			if n := count(q, `SELECT count(*) FROM answers WHERE status = ?`, status); n == 0 {
				t.Errorf("no %s answers", status)
			}
		}
		if n := count(q, `SELECT count(*) FROM answers a JOIN dates d ON d.id = a.date_id JOIN events e ON e.id = d.event_id
			WHERE e.seats = 3 AND a.status = 'waiting'`); n != 2 {
			t.Errorf("%d waiting on the full event, want 2", n)
		}
		if n := count(q, `SELECT count(*) FROM answers a JOIN dates d ON d.id = a.date_id JOIN events e ON e.id = d.event_id
			WHERE e.seats = 3 AND a.status = 'going'`); n != 3 {
			t.Errorf("%d going on the full event, want 3", n)
		}
		if n := count(q, `SELECT count(*) FROM people p JOIN answers a ON a.person_id = p.id WHERE p.status = 'guest' AND a.status = 'going'`); n != 1 {
			t.Errorf("%d guest answers, want 1", n)
		}
		if n := count(q, `SELECT count(*) FROM events WHERE video_url <> ''`); n != 1 {
			t.Errorf("%d events with a video link", n)
		}
		if n := count(q, `SELECT count(*) FROM events WHERE remind = 'off'`); n != 1 {
			t.Errorf("%d events with reminders off, want 1", n)
		}
		// One date's 1-day reminder is due within the next day, to people
		// who answered it; the sweep never ran while seeding.
		if n := count(q, `SELECT count(*) FROM dates d JOIN events e ON e.id = d.event_id WHERE e.remind = '1d' AND d.starts_at BETWEEN ? AND ?
			AND EXISTS (SELECT 1 FROM answers a WHERE a.date_id = d.id AND a.status IN ('going', 'maybe'))`,
			time.Now().Add(24*time.Hour).Unix(), time.Now().Add(48*time.Hour).Unix()); n == 0 || count(q, `SELECT count(*) FROM reminders`) != 0 {
			t.Error("no date whose reminder is due within the day, or one reminded while seeding")
		}
		if n := count(q, `SELECT count(*) FROM dates WHERE cancelled_by = 'person'`); n != 1 {
			t.Errorf("%d dates cancelled by hand", n)
		}
		if n := count(q, `SELECT count(*) FROM dates WHERE visibility = 'church' AND open_reason <> ''`); n != 1 {
			t.Errorf("%d dates opened wider", n)
		}
		if n := count(q, `SELECT count(*) FROM dates d JOIN events e ON e.id = d.event_id WHERE e.repeat = 'monthly' AND d.status = 'scheduled'`); n < 30 {
			t.Errorf("%d monthly dates, want 18 months of two monthly events", n)
		}
		if n := count(q, `SELECT count(*) FROM settings WHERE key IN ('church.address', 'mail.reply_to') AND value <> ''`); n != 2 {
			t.Errorf("%d of the church's email settings", n)
		}
		if n := count(q, `SELECT count(*) FROM mail_off m JOIN people p ON p.id = m.person_id WHERE p.email = ? AND m.kind = 'event'`, email(demoMember)); n != 1 {
			t.Error("the demo member's event updates are on")
		}
		if n := count(q, `SELECT count(*) FROM live_mail_stops s JOIN people p ON p.id = s.person_id WHERE p.email = ? AND s.kind = 'bounce'`, email(bouncingPerson)); n != 1 {
			t.Error("the bouncing member isn't bouncing")
		}
		if n := count(q, `SELECT count(*) FROM messages WHERE state = 'sent'`); n != 3 || count(q, `SELECT count(*) FROM messages WHERE state = 'scheduled'`) != 1 {
			t.Errorf("%d announcements sent", n)
		}
		if n := count(q, `SELECT count(*) FROM recipients WHERE state = 'sent'`); n == 0 {
			t.Error("no announcement reached anyone")
		}
		if n := count(q, `SELECT count(*) FROM jobs WHERE state IN ('pending', 'failed') AND kind LIKE 'mail.%'`); n != 1 {
			t.Errorf("%d emails unsent, want only the emailed invitation", n)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := seed(ctx, dir, io.Discard); err == nil || !strings.Contains(err.Error(), "delete the folder") {
		t.Fatalf("a second run into the same folder: %v", err)
	}
}
