package events_test

import (
	"errors"
	"testing"
	"time"

	"fold/internal/events"
	"fold/internal/notices"
	"fold/internal/policy"
	"fold/internal/write"
)

func TestRoomConcurrentBookingAndRelease(t *testing.T) {
	env := setup(t)
	addGroup(t, env, 1, policy.GroupActive, policy.Public)
	exec(t, env, `INSERT INTO rooms(uid,name,capacity,hidden,approval) VALUES('hall','Hall',20,0,0)`)
	in := weekly("2026-12-01T19:00")
	in.Pattern.Repeat = events.Once
	in.Booking = events.Booking{RoomUID: "hall", ExtraSetup: 15}
	results := make(chan error, 2)
	for _, by := range []int{1, 2} {
		go func() { results <- env.Exec.Run(t.Context(), as(by), &events.Create{GroupUID: "g1", Input: in}) }()
	}
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, events.ErrRoomBusy) || env.Count(t, "SELECT count(*) FROM events") != 1 || env.Count(t, "SELECT count(*) FROM dates") != 1 {
		t.Fatal(first, second)
	}
	var uid string
	if err := env.Writer.QueryRow("SELECT uid FROM events").Scan(&uid); err != nil {
		t.Fatal(err)
	}
	if err := run(t, env, 1, events.Delete{UID: uid}); err != nil {
		t.Fatal(err)
	}
	if err := run(t, env, 2, &events.Create{GroupUID: "g1", Input: in}); err != nil {
		t.Fatal("deleted event blocked room", err)
	}
}

func TestRoomSeriesExtension(t *testing.T) {
	env := setup(t)
	addGroup(t, env, 1, policy.GroupActive, policy.Public)
	exec(t, env, `INSERT INTO rooms(uid,name,capacity,hidden,approval,setup_minutes) VALUES('hall','Hall',20,0,1,15)`)
	in := weekly("2026-12-01T19:00")
	in.Booking = events.Booking{RoomUID: "hall", ExtraSetup: 5}
	series := &events.Create{GroupUID: "g1", Input: in}
	if err := run(t, env, 1, series); err != nil {
		t.Fatal(err)
	}
	if env.Count(t, "SELECT count(*) FROM dates WHERE room_setup<>20 OR substr(starts_local,12)<>'19:00'") != 0 {
		t.Fatal("reservation drifted at DST")
	}
	exec(t, env, "UPDATE rooms SET setup_minutes=30")
	in.Pattern = events.Pattern{Start: "2028-06-13T19:00", Repeat: events.Once, Minutes: 60}
	if err := run(t, env, 1, &events.Create{GroupUID: "g1", Input: in}); err != nil {
		t.Fatal(err)
	}
	env.Clock.Advance(30 * 24 * time.Hour)
	for range 2 {
		if err := events.Extend(env.Exec)(t.Context(), write.Job{}); err != nil {
			t.Fatal(err)
		}
	}
	if env.Count(t, "SELECT count(*) FROM room_conflicts WHERE day='2028-06-13'") != 1 || env.Count(t, "SELECT count(*) FROM dates WHERE day='2028-06-13'") != 1 || env.Count(t, "SELECT count(*) FROM notices WHERE kind='event.room_needed' AND person_id=2") != 1 {
		t.Fatal("extension did not isolate conflict and notify once")
	}
	alerts := func() []notices.Notice {
		list, err := notices.List(t.Context(), env.Writer, notices.Reader{ID: 2, Now: env.Clock.Now()}, 10)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	if list := alerts(); len(list) != 1 || list[0].Href != "/events/"+series.UID || list[0].Kind != notices.RoomNeeded {
		t.Fatal("leader cannot reach the conflict", list)
	}
	exec(t, env, "UPDATE memberships SET role='member' WHERE person_id=2")
	if list := alerts(); len(list) != 0 {
		t.Fatal("former leader can see room conflict", list)
	}
	if env.Count(t, "SELECT count(*) FROM dates WHERE day='2028-06-20' AND room_setup=35 AND room_uid='hall'") != 1 || env.Count(t, "SELECT count(*) FROM dates WHERE day='2026-12-01' AND room_setup=20") != 1 {
		t.Fatal("minimum applied to wrong dates")
	}
}

func TestRoomApprovalWindow(t *testing.T) {
	env := setup(t)
	addGroup(t, env, 1, policy.GroupActive, policy.Public)
	exec(t, env, `INSERT INTO rooms(uid,name,capacity,hidden,approval) VALUES('hall','Hall',20,0,1)`)
	in := weekly("2026-12-01T19:00")
	in.Pattern.Repeat = events.Once
	in.Booking = events.Booking{RoomUID: "hall"}
	c := &events.Create{GroupUID: "g1", Input: in}
	if err := run(t, env, 1, c); err != nil {
		t.Fatal(err)
	}
	in.Pattern.Minutes = 60
	if err := run(t, env, 2, &events.Edit{UID: c.UID, Input: in, Version: 1}); err != nil {
		t.Fatal("shortening", err)
	}
	in.Booking.ExtraSetup = 1
	if err := run(t, env, 2, &events.Edit{UID: c.UID, Input: in, Version: 2}); !errors.Is(err, events.ErrRoomApproval) {
		t.Fatal("unapproved expansion", err)
	}
	if env.Count(t, "SELECT count(*) FROM dates WHERE room_setup=0 AND ends_at-starts_at=3600") != 1 {
		t.Fatal("lost original approval")
	}
}

func TestRoomShorteningPreservesApprovedWindow(t *testing.T) {
	env := setup(t)
	addGroup(t, env, 1, policy.GroupActive, policy.Public)
	exec(t, env, "INSERT INTO rooms(uid,name,capacity,hidden,approval) VALUES('hall','Hall',20,0,1)")
	in := weekly("2026-12-01T19:00")
	in.Pattern.Repeat = events.Once
	in.Booking.RoomUID = "hall"
	c := &events.Create{GroupUID: "g1", Input: in}
	if err := run(t, env, 1, c); err != nil {
		t.Fatal(err)
	}
	for i, length := range []int{60, 80} {
		in.Pattern.Minutes = length
		if err := run(t, env, 2, &events.Edit{UID: c.UID, Input: in, Version: int64(i + 1)}); err != nil {
			t.Fatal("inside original approval", err)
		}
	}
}

func TestHiddenSeriesScope(t *testing.T) {
	env := setup(t)
	addGroup(t, env, 1, policy.GroupActive, policy.Public)
	exec(t, env, "INSERT INTO rooms(uid,name,capacity,hidden,approval) VALUES('hall','Hall',20,1,1)")
	in := weekly("2026-12-01T19:00")
	in.Booking.RoomUID = "hall"
	in.Pattern.Until = "2026-12-08"
	c := &events.Create{GroupUID: "g1", Input: in}
	if err := run(t, env, 1, c); err != nil {
		t.Fatal(err)
	}
	in.Pattern.Until = ""
	if err := run(t, env, 2, &events.Edit{UID: c.UID, Input: in, Version: 1}); !errors.Is(err, write.ErrNotAllowed) {
		t.Fatal("extended hidden booking", err)
	}
}

func TestRoomSummaryAndWindowRequest(t *testing.T) {
	env := setup(t)
	addGroup(t, env, 1, policy.GroupActive, policy.Public)
	exec(t, env, "INSERT INTO rooms(uid,name,capacity,hidden,approval) VALUES('hall','Hall',20,0,1)")
	in := weekly("2026-12-01T19:00")
	in.Pattern.Until = "2026-12-08"
	in.Booking.RoomUID = "hall"
	c := &events.Create{GroupUID: "g1", Input: in}
	if err := run(t, env, 1, c); err != nil {
		t.Fatal(err)
	}
	in.Booking.ExtraSetup = 15
	if err := run(t, env, 2, &events.Edit{UID: c.UID, Input: in, Version: 1, Request: true}); err != nil {
		t.Fatal(err)
	}
	if env.Count(t, "SELECT count(*) FROM dates WHERE room_setup=0") != 2 || env.Count(t, "SELECT count(*) FROM room_requests WHERE setup=15") != 2 {
		t.Fatal("requests changed the original events")
	}
	if err := events.RoomSummary(env.Exec)(t.Context(), write.Job{}); err != nil {
		t.Fatal(err)
	}
	if env.Count(t, "SELECT count(*) FROM notices WHERE kind='room.queue' AND person_id=1") != 2 {
		t.Fatal("expected one initial notice and one summary")
	}
	var ids []string
	rows, err := env.Writer.Query("SELECT uid FROM room_requests")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, uid)
	}
	rows.Close()
	if err := run(t, env, 1, events.DecideRoom{Requests: ids, Decision: "approve"}); err != nil {
		t.Fatal(err)
	}
	if env.Count(t, "SELECT count(*) FROM dates WHERE room_setup=15") != 2 || env.Count(t, "SELECT count(*) FROM events WHERE extra_setup=15") != 1 {
		t.Fatal("series approval did not apply")
	}
}

func TestRoomPendingEditsKeepHoldsAndConflicts(t *testing.T) {
	env := setup(t)
	addGroup(t, env, 1, policy.GroupActive, policy.Public)
	exec(t, env, "INSERT INTO rooms(uid,name,capacity,hidden,approval) VALUES('hall','Hall',20,0,1)")
	in := weekly("2026-12-08T19:00")
	in.Pattern.Repeat = events.Once
	in.Booking.RoomUID = "hall"
	if err := run(t, env, 1, &events.Create{GroupUID: "g1", Input: in}); err != nil {
		t.Fatal(err)
	}
	in.Pattern.Repeat = events.Weekly
	in.Pattern.Start = "2026-12-01T19:00"
	in.Pattern.Until = "2026-12-08"
	c := &events.Create{GroupUID: "g1", Input: in}
	if err := run(t, env, 2, c); err != nil {
		t.Fatal(err)
	}
	exec(t, env, "UPDATE rooms SET setup_minutes=15")
	in.Title = "Edited"
	for i := range 2 {
		if i == 1 {
			in.Seats = 5
		}
		if err := run(t, env, 2, &events.Edit{UID: c.UID, Input: in, Version: int64(i + 1)}); err != nil {
			t.Fatal(err)
		}
		if env.Count(t, "SELECT count(*) FROM dates") != 1 || env.Count(t, "SELECT count(*) FROM room_requests WHERE setup=0") != 1 || env.Count(t, "SELECT count(*) FROM room_conflicts") != 1 {
			t.Fatal("pending room was published, lost or retimed", i)
		}
	}
}
