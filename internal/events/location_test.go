package events_test

import (
	"errors"
	"strings"
	"testing"

	"fold/internal/events"
	"fold/internal/notices"
	"fold/internal/policy"
	"fold/internal/write"
)

func TestLocationChangeThroughEitherEditor(t *testing.T) {
	for _, editor := range []string{"date", "event"} {
		t.Run(editor, func(t *testing.T) {
			env, event, date := seated(t, 1)
			var err error
			if editor == "event" {
				in := weekly("2026-12-01T19:00")
				in.Pattern.Repeat, in.Seats, in.Place = events.Once, 1, "Room B"
				err = run(t, env, 2, &events.Edit{UID: event, Input: in, Version: 1})
			} else {
				err = run(t, env, 2, events.EditDate{UID: date, StartTime: "19:00", Minutes: 90, Place: "Room B"})
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range []int64{3, 4, 6} {
				got := readAs(t, env, id)
				if len(got) != 1 || !strings.Contains(got[0].Text, "location") || got[0].Href != "/dates/"+date {
					t.Errorf("person %d received %+v", id, got)
				}
			}
		})
	}
}

func TestSeriesUpdatesFollowEachPersonsDates(t *testing.T) {
	env := setup(t)
	addGroup(t, env, 1, policy.GroupActive, policy.Public)
	save := func(by int, cmd write.Command) {
		t.Helper()
		if err := run(t, env, by, cmd); err != nil {
			t.Fatal(err)
		}
	}
	in := weekly("2026-12-01T19:00")
	in.Place = "Hall"
	event := &events.Create{GroupUID: "g1", Input: in}
	save(2, event)
	first := dateUID(t, env, event.UID, "2026-12-01")
	second := dateUID(t, env, event.UID, "2026-12-08")
	third := dateUID(t, env, event.UID, "2026-12-15")
	save(2, events.EditDate{UID: first, StartTime: "19:00", Minutes: 90, Place: ""})
	save(2, events.EditDate{UID: second, StartTime: "18:00", Minutes: 90, Place: "Hall"})
	for id, dates := range map[int][]string{2: {third}, 3: {first}, 4: {second}, 6: {first, second, third}} {
		for _, date := range dates {
			save(id, &events.Answer{DateUID: date, Status: "maybe", Scope: "date"})
		}
	}
	in.Pattern.Start, in.Place = "2026-12-01T20:00", "Chapel"
	save(2, &events.Edit{UID: event.UID, Input: in, Version: 1})
	for _, tc := range []struct {
		id         int64
		kind, date string
	}{
		{3, notices.DatesRetimed, first},
		{4, notices.LocationChanged, second},
		{6, notices.TimeAndPlaceChanged, first},
	} {
		list := readAs(t, env, tc.id)
		if len(list) != 1 || list[0].Kind != tc.kind || list[0].Href != "/dates/"+tc.date {
			t.Errorf("person %d received %+v", tc.id, list)
		}
		if n := mailJobs(t, env, tc.kind)[tc.id]; n != 1 {
			t.Errorf("person %d got %d emails", tc.id, n)
		}
	}
	if list := readAs(t, env, 2); len(list) != 0 {
		t.Errorf("editor received %+v", list)
	}
}

func TestStaleDateCommandsLeaveAnswersAndNoticesAlone(t *testing.T) {
	env, event, date := seated(t, 4)
	if err := run(t, env, 2, events.EditDate{UID: date, StartTime: "18:00", Minutes: 90, Place: "Chapel"}); err != nil {
		t.Fatal(err)
	}
	in := weekly("2026-12-01T20:00")
	in.Pattern.Repeat, in.Seats = events.Once, 4
	if err := run(t, env, 2, &events.Edit{UID: event, Input: in, Version: 1}); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []events.EditDate{
		{UID: date, StartTime: "19:00", Minutes: 90, Note: "Bring a book"},
		{UID: date, Sequence: 1, Reset: true},
	} {
		if err := run(t, env, 1, cmd); !errors.Is(err, write.ErrConflict) {
			t.Fatalf("stale edit (reset %t): %v", cmd.Reset, err)
		}
	}
	if got := readAs(t, env, 3); len(got) != 1 || answerOf(t, env, 3, date) != "going" {
		t.Fatalf("stale changes disturbed RSVP or sent extra updates: %+v", got)
	}
}

func TestMatchingSeriesPlaceAndResetDoNotAnnounceAnotherMove(t *testing.T) {
	env, event, date := seated(t, 4)
	if err := run(t, env, 2, events.EditDate{UID: date, StartTime: "19:00", Minutes: 90, Place: "Chapel"}); err != nil {
		t.Fatal(err)
	}
	in := weekly("2026-12-01T19:00")
	in.Pattern.Repeat, in.Seats, in.Place = events.Once, 4, "Chapel"
	if err := run(t, env, 2, &events.Edit{UID: event, Input: in, Version: 1}); err != nil {
		t.Fatal(err)
	}
	row, _, err := events.DateByUID(t.Context(), env.Writer, date)
	if err != nil {
		t.Fatal(err)
	}
	if err := run(t, env, 2, events.EditDate{UID: date, Sequence: row.Sequence, Reset: true}); err != nil {
		t.Fatal(err)
	}
	if got := readAs(t, env, 3); len(got) != 1 || got[0].Kind != notices.LocationChanged {
		t.Fatalf("expected only the original change to Chapel, got %+v", got)
	}
	in.Place = ""
	if err := run(t, env, 2, &events.Edit{UID: event, Input: in, Version: 2}); err != nil {
		t.Fatal(err)
	}
	if got := readAs(t, env, 3); len(got) != 2 || got[0].Kind != notices.LocationChanged {
		t.Fatalf("date should follow the series after reset: %+v", got)
	}
}

func TestLocationUpdatesRespectVisibilityAndEmailSettings(t *testing.T) {
	env := setup(t)
	addGroup(t, env, 1, policy.GroupActive, policy.Church)
	in := weekly("2026-12-01T19:00")
	in.Visibility = policy.Church
	event := &events.Create{GroupUID: "g1", Input: in}
	save := func(by int, cmd write.Command) {
		t.Helper()
		if err := run(t, env, by, cmd); err != nil {
			t.Fatal(err)
		}
	}
	save(2, event)
	first := dateUID(t, env, event.UID, "2026-12-01")
	second := dateUID(t, env, event.UID, "2026-12-08")
	save(2, &events.OpenDate{UID: second, Visibility: policy.Public, Reason: "Open house"})
	for id, date := range map[int]string{3: first, 4: first, 6: second} {
		save(id, &events.Answer{DateUID: date, Status: "going", Scope: "date"})
	}
	exec(t, env, `INSERT INTO mail_off (person_id, kind) VALUES (3, 'event')`)
	in.Place, in.Visibility = "Hall", policy.InviteOnly
	save(2, &events.Edit{UID: event.UID, Input: in, Version: 1, Private: true})
	in.Place, in.Pattern.Start = "Chapel", "2026-12-01T20:00"
	save(2, &events.Edit{UID: event.UID, Input: in, Version: 2})
	for _, kind := range []string{notices.LocationChanged, notices.TimeAndPlaceChanged} {
		bell, mail := noticesOf(t, env, kind), mailJobs(t, env, kind)
		if len(bell) != 2 || bell[3] != 1 || bell[6] != 1 || len(mail) != 1 || mail[6] != 1 {
			t.Errorf("%s after narrowing visibility: bell %v, mail %v", kind, bell, mail)
		}
	}
}
