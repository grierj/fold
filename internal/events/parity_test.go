package events_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"fold/internal/events"
	"fold/internal/groups"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/testenv"
)

// TestSQLMatchesPolicyVisibility verifies that the SQL list filters in
// groups.Directory, events.Upcoming and events.Calendar return the exact same
// rows as evaluating the pure functions in internal/policy row by row.
func TestSQLMatchesPolicyVisibility(t *testing.T) {
	env := testenv.New(t)
	ctx := context.Background()
	now := env.Clock.Now()
	starts := now.Add(48 * time.Hour).Unix()
	ends := now.Add(50 * time.Hour).Unix()

	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := env.Writer.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}

	// People: adult non-member, member, leader, removed, teen, host, admin, guest, disabled.
	type actor struct {
		name     string
		person   *policy.Person
		viewer   events.Viewer
		answerer int64
	}
	exec(`INSERT INTO people (id, uid, name, email, status, is_admin, teen_birth_date, created_at, updated_at) VALUES
		(1, 'p1', 'Admin',    'admin@ex.org',    'active',   1, NULL, 0, 0),
		(2, 'p2', 'Leader',   'leader@ex.org',   'active',   0, NULL, 0, 0),
		(3, 'p3', 'Member',   'member@ex.org',   'active',   0, NULL, 0, 0),
		(4, 'p4', 'Outsider', 'outsider@ex.org', 'active',   0, NULL, 0, 0),
		(5, 'p5', 'Removed',  'removed@ex.org',  'active',   0, NULL, 0, 0),
		(6, 'p6', 'Teen',     'teen@ex.org',     'active',   0, '2010-05-01', 0, 0),
		(7, 'p7', 'Host',     'host@ex.org',     'active',   0, NULL, 0, 0),
		(8, 'p8', 'Guest',    'guest@ex.org',    'guest',    0, NULL, 0, 0),
		(9, 'p9', 'Disabled', 'disabled@ex.org', 'disabled', 0, NULL, 0, 0)`)

	// Groups across every status and visibility.
	groupSpecs := []struct {
		id         int64
		uid        string
		status     string
		visibility string
	}{
		{1, "g1", policy.GroupActive, policy.Public},
		{2, "g2", policy.GroupActive, policy.Church},
		{3, "g3", policy.GroupActive, policy.InviteOnly},
		{4, "g4", policy.GroupPending, policy.Public},
		{5, "g5", policy.GroupArchived, policy.Public},
		{6, "g6", policy.GroupArchived, policy.InviteOnly},
		{7, "g7", policy.GroupDeleted, policy.Public},
	}
	for _, g := range groupSpecs {
		exec(`INSERT INTO groups (id, uid, name, about, visibility, status, created_at, updated_at) VALUES (?, ?, ?, '', ?, ?, 0, 0)`,
			g.id, g.uid, "Group "+g.uid, g.visibility, g.status)
		// Leader leads every group; Member and Teen belong to every group; Removed was removed; Disabled has an active row hidden by status.
		exec(`INSERT INTO memberships (group_id, person_id, role, state, created_at, updated_at) VALUES
			(?, 2, 'leader', 'active', 0, 0),
			(?, 3, 'member', 'active', 0, 0),
			(?, 5, 'member', 'removed', 0, 0),
			(?, 6, 'member', 'active', 0, 0),
			(?, 9, 'member', 'active', 0, 0)`, g.id, g.id, g.id, g.id, g.id)
	}

	// Events & dates covering group visibilities, church-wide events, opened-wider events,
	// opened-wider single dates (P7), deleted events, and cancelled dates.
	type dateSpec struct {
		id, eventID, groupID int64
		uid                  string
		eventStatus          string
		eventVis             string
		dateVis              string
		dateStatus           string
	}
	var allDates []dateSpec
	eid, did := int64(0), int64(0)
	addEvent := func(groupID int64, status, evVis, dateVis, dateStatus string) {
		eid++
		did++
		var gid any
		if groupID > 0 {
			gid = groupID
		}
		exec(`INSERT INTO events (id, uid, group_id, title, about, place, visibility, zone, starts_local, minutes, repeat, status, created_by, created_at, updated_at)
			VALUES (?, ?, ?, ?, '', '', ?, 'America/Boise', '2026-11-27T17:00', 120, 'once', ?, 1, 0, 0)`,
			eid, fmt.Sprintf("e%d", eid), gid, fmt.Sprintf("Event %d", eid), evVis, status)
		var dv any
		if dateVis != "" {
			dv = dateVis
		}
		var cancelBy any
		if dateStatus == "cancelled" {
			cancelBy = "person"
		}
		uid := fmt.Sprintf("d%d", did)
		exec(`INSERT INTO dates (id, uid, event_id, day, starts_at, ends_at, starts_local, status, cancelled_by, visibility, updated_at)
			VALUES (?, ?, ?, '2026-11-27', ?, ?, '2026-11-27T17:00', ?, ?, ?, 0)`,
			did, uid, eid, starts, ends, dateStatus, cancelBy, dv)
		allDates = append(allDates, dateSpec{
			id: did, eventID: eid, groupID: groupID, uid: uid,
			eventStatus: status, eventVis: evVis, dateVis: dateVis, dateStatus: dateStatus,
		})
	}

	// Church-wide events (hosted by person 7).
	for _, evVis := range []string{policy.Public, policy.Church} {
		addEvent(0, policy.EventActive, evVis, "", "scheduled")
		exec(`INSERT INTO event_hosts (event_id, person_id, created_at) VALUES (?, 7, 0)`, eid)
	}
	addEvent(0, policy.EventActive, policy.Church, policy.Public, "scheduled")
	addEvent(0, policy.EventDeleted, policy.Public, "", "scheduled")

	// Group events across active, pending, archived, and deleted groups.
	for _, g := range groupSpecs {
		for _, evVis := range []string{policy.Public, policy.Church, policy.InviteOnly} {
			addEvent(g.id, policy.EventActive, evVis, "", "scheduled")
		}
		// Single date opened wider than an invite-only event (P7).
		addEvent(g.id, policy.EventActive, policy.InviteOnly, policy.Public, "scheduled")
		addEvent(g.id, policy.EventActive, policy.InviteOnly, policy.Church, "scheduled")
		// Cancelled date on an active public event.
		if g.id == 1 {
			addEvent(g.id, policy.EventActive, policy.Public, "", "cancelled")
		}
	}

	// Guest (8) has a Going answer on the first public church-wide date (d1).
	exec(`INSERT INTO answers (date_id, person_id, status, created_at, updated_at) VALUES (1, 8, 'going', 0, 0)`)
	// Outsider (4) has a Can't go answer on d1.
	exec(`INSERT INTO answers (date_id, person_id, status, created_at, updated_at) VALUES (1, 4, 'cant', 0, 0)`)

	loadPolicyPerson := func(id int64) *policy.Person {
		p, err := people.ByID(ctx, env.Writer, id)
		if err != nil {
			t.Fatal(err)
		}
		return p.Policy()
	}

	actors := []actor{
		{name: "signed-out", person: nil, viewer: events.Viewer{}},
		{name: "guest", person: loadPolicyPerson(8), viewer: events.Viewer{}, answerer: 8},
		{name: "admin", person: loadPolicyPerson(1), viewer: events.Viewer{ID: 1, Admin: true}, answerer: 1},
		{name: "leader", person: loadPolicyPerson(2), viewer: events.Viewer{ID: 2}, answerer: 2},
		{name: "member", person: loadPolicyPerson(3), viewer: events.Viewer{ID: 3}, answerer: 3},
		{name: "outsider", person: loadPolicyPerson(4), viewer: events.Viewer{ID: 4}, answerer: 4},
		{name: "removed", person: loadPolicyPerson(5), viewer: events.Viewer{ID: 5}, answerer: 5},
		{name: "teen", person: loadPolicyPerson(6), viewer: events.Viewer{ID: 6}, answerer: 6},
		{name: "host", person: loadPolicyPerson(7), viewer: events.Viewer{ID: 7}, answerer: 7},
	}

	groupByID := map[int64]policy.Group{}
	for _, g := range groupSpecs {
		groupByID[g.id] = policy.Group{Status: g.status, Visibility: g.visibility}
	}

	for _, a := range actors {
		// 1. groups.Directory vs policy.CanSeeGroup (active groups only)
		gotGroups, err := groups.Directory(ctx, env.Writer, groups.Viewer(a.viewer), groups.Find{}, now, 100)
		if err != nil {
			t.Fatalf("%s directory: %v", a.name, err)
		}
		var gotGUIDs, wantGUIDs []string
		for _, g := range gotGroups {
			gotGUIDs = append(gotGUIDs, g.UID)
		}
		for _, g := range groupSpecs {
			if g.status != policy.GroupActive {
				continue
			}
			var rel policy.Rel
			if a.viewer.ID > 0 {
				rel, err = groups.RelOf(ctx, env.Writer, g.id, a.viewer.ID)
				if err != nil {
					t.Fatal(err)
				}
			}
			if policy.CanSeeGroup(a.person, groupByID[g.id], rel) {
				wantGUIDs = append(wantGUIDs, g.uid)
			}
		}
		slices.Sort(gotGUIDs)
		slices.Sort(wantGUIDs)
		if !slices.Equal(gotGUIDs, wantGUIDs) {
			t.Errorf("%s Directory mismatch:\n got  %v\n want %v", a.name, gotGUIDs, wantGUIDs)
		}

		// 2. events.Upcoming (scheduled) vs policy.CanSeeDate
		gotUpcoming, err := events.Upcoming(ctx, env.Writer, a.viewer, events.Filter{}, now, 200)
		if err != nil {
			t.Fatalf("%s upcoming: %v", a.name, err)
		}
		var gotDUIDs, wantDUIDs []string
		for _, d := range gotUpcoming {
			gotDUIDs = append(gotDUIDs, d.UID)
		}
		for _, d := range allDates {
			if d.dateStatus != "scheduled" {
				continue
			}
			var rel policy.Rel
			var host bool
			if a.viewer.ID > 0 {
				if d.groupID > 0 {
					rel, err = groups.RelOf(ctx, env.Writer, d.groupID, a.viewer.ID)
				} else {
					host, err = events.IsHost(ctx, env.Writer, d.eventID, a.viewer.ID)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			ev := policy.Event{Status: d.eventStatus, Visibility: d.eventVis, ChurchWide: d.groupID == 0, Host: host}
			if policy.CanSeeDate(a.person, ev, d.dateVis, groupByID[d.groupID], rel) {
				wantDUIDs = append(wantDUIDs, d.uid)
			}
		}
		slices.Sort(gotDUIDs)
		slices.Sort(wantDUIDs)
		if !slices.Equal(gotDUIDs, wantDUIDs) {
			t.Errorf("%s Upcoming mismatch:\n got  %v\n want %v", a.name, gotDUIDs, wantDUIDs)
		}

		// 3. events.Calendar (Everything and JustMine) vs policy.CanSeeDate + policy.InScope
		for _, justMine := range []bool{false, true} {
			s := events.Scope{Viewer: a.viewer, Answerer: a.answerer, JustMine: justMine}
			gotCal, err := events.Calendar(ctx, env.Writer, s, now, now.Add(7*24*time.Hour), now, now, 200)
			if err != nil {
				t.Fatalf("%s calendar(mine=%v): %v", a.name, justMine, err)
			}
			var gotC, wantC []string
			for _, d := range gotCal {
				gotC = append(gotC, d.UID)
			}
			for _, d := range allDates {
				if d.dateStatus != "scheduled" {
					continue
				}
				var rel policy.Rel
				var host bool
				if a.viewer.ID > 0 {
					if d.groupID > 0 {
						rel, err = groups.RelOf(ctx, env.Writer, d.groupID, a.viewer.ID)
					} else {
						host, err = events.IsHost(ctx, env.Writer, d.eventID, a.viewer.ID)
					}
					if err != nil {
						t.Fatal(err)
					}
				}
				ev := policy.Event{Status: d.eventStatus, Visibility: d.eventVis, ChurchWide: d.groupID == 0, Host: host}
				if !policy.CanSeeDate(a.person, ev, d.dateVis, groupByID[d.groupID], rel) {
					continue
				}
				var ans string
				if a.answerer > 0 {
					_ = env.Writer.QueryRow(`SELECT status FROM answers WHERE date_id = ? AND person_id = ?`, d.id, a.answerer).Scan(&ans)
				}
				cf := policy.CalendarFacts{
					Seen: true, Viewer: s.Kind(), InGroup: rel.Member(), ChurchWide: d.groupID == 0, Host: host,
					Answer: ans, Public: d.eventVis == policy.Public || d.dateVis == policy.Public,
					StartsAt: time.Unix(starts, 0).UTC(), EndsAt: time.Unix(ends, 0).UTC(),
				}
				if show, _ := policy.InScope(justMine, cf, now); show {
					wantC = append(wantC, d.uid)
				}
			}
			slices.Sort(gotC)
			slices.Sort(wantC)
			if !slices.Equal(gotC, wantC) {
				t.Errorf("%s Calendar(mine=%v) mismatch:\n got  %v\n want %v", a.name, justMine, gotC, wantC)
			}
		}
	}
}
