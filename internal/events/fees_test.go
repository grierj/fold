package events_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"fold/internal/events"
	"fold/internal/policy"
	"fold/internal/write"
)

func TestFeeAmounts(t *testing.T) {
	for raw, want := range map[string]int{"": 0, "  ": 0, ".01": 1, "0.3": 30, "0002.10": 210, " $25 ": 2500, "$10000.00": 1000000, "9999.99": 999999} {
		if got, ok := events.ParseFee(raw); !ok || got != want {
			t.Errorf("%q: %d, %t", raw, got, ok)
		}
	}
	for _, raw := range []string{"0", "0.00", "$", "-1", "+1", "1.", "1.005", "1e2", "1,000", "1.0.2", "$ 1", "1 2", "$10000.01", "10001", strings.Repeat("9", 80)} {
		if _, ok := events.ParseFee(raw); ok {
			t.Errorf("accepted %q", raw)
		}
	}
	for cents, want := range map[int]string{0: "$0", 1: "$0.01", 10: "$0.10", 2500: "$25", 2505: "$25.05", 1000000: "$10000"} {
		if got := events.FormatFee(cents); got != want {
			t.Errorf("%d: %q", cents, got)
		}
	}
}

func TestSeriesFees(t *testing.T) {
	env := setup(t)
	addGroup(t, env, 1, policy.GroupActive, policy.Public)
	in := weekly("2026-12-01T19:00")
	in.FeeCents, in.FeeNote, in.Seats = 2500, "Workbook", 2
	c := &events.Create{GroupUID: "g1", Input: in}
	do := func(by int, cmd write.Command) {
		t.Helper()
		if err := run(t, env, by, cmd); err != nil {
			t.Fatalf("%s: %v", cmd.Action(), err)
		}
	}
	do(2, c)
	e, err := events.ByUID(t.Context(), env.Writer, c.UID)
	if err != nil || !e.HasFee() || e.FeeNote != "Workbook" {
		t.Fatalf("%+v %v", e, err)
	}
	first, second := dateUID(t, env, c.UID, "2026-12-01"), dateUID(t, env, c.UID, "2026-12-08")
	answer := func(person int, date, status string) {
		t.Helper()
		do(person, &events.Answer{DateUID: date, Status: status, Scope: "date"})
	}
	roster := func() events.FeeSummary {
		t.Helper()
		s, err := events.FeeRoster(t.Context(), env.Writer, e.ID)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	mark := func(person, status, note string) {
		t.Helper()
		do(2, events.SetFeeStatus{EventUID: e.UID, PersonUID: person, Status: status, Note: note})
	}
	answer(3, first, "going")
	answer(3, second, "going")
	answer(4, second, "going")
	answer(6, second, "going") // waits
	answer(1, first, "maybe")
	if s := roster(); len(s.Unpaid) != 2 || s.Expected != 5000 || s.Unpaid[0].UID != "p3" || s.Unpaid[1].UID != "p4" {
		t.Fatalf("going once or twice: %+v", s)
	}
	if status, recorded, err := events.MyFee(t.Context(), env.Writer, e.ID, 4); err != nil || recorded || status != "unpaid" {
		t.Fatalf("implicit status: %q, recorded %t, %v", status, recorded, err)
	}
	mark("p3", "unpaid", "")
	if env.Count(t, "SELECT count(*) FROM event_fees") != 0 {
		t.Error("implicit unpaid was saved")
	}
	mark("p3", "paid", "cash")
	mark("p3", "paid", "cash")
	mark("p4", "waived", "")
	if s := roster(); s.Collected != 2500 || s.Expected != 2500 || len(s.Waived) != 1 || len(s.Paid) != 1 || s.Paid[0].MarkedBy != "Person 2" || !s.Paid[0].MarkedAt.Equal(env.Clock.Now()) {
		t.Fatalf("totals and marker: %+v", s)
	}
	if env.Count(t, `SELECT count(*) FROM audit_log WHERE action='fee.set'`) != 2 ||
		env.Count(t, `SELECT count(*) FROM audit_log WHERE action='fee.set' AND subjects=json_array(?,'p3') AND json_extract(details,'$.status')='paid' AND details NOT LIKE '%cash%' AND coalesce(text,'')=''`, e.UID) != 1 {
		t.Error("duplicate or unsafe audit")
	}
	do(2, events.CancelDate{UID: second})
	if s := roster(); len(s.Paid) != 1 || len(s.NoLongerGoing) != 1 || s.NoLongerGoing[0].Status != "waived" {
		t.Fatalf("one date left: %+v", s)
	}
	answer(3, first, "cant")
	if status, recorded, err := events.MyFee(t.Context(), env.Writer, e.ID, 3); err != nil || !recorded || status != "paid" {
		t.Fatalf("paid after withdrawal: %q, recorded %t, %v", status, recorded, err)
	}
	if s := roster(); len(s.NoLongerGoing) != 2 || s.FormerPaid != 1 || s.Collected != 0 || s.Expected != 0 || s.NoLongerGoing[0].Note != "cash" {
		t.Fatalf("dropped out: %+v", s)
	}
	env.Clock.Advance(time.Hour)
	do(1, events.SetFeeStatus{EventUID: e.UID, PersonUID: "p3", Status: "unpaid", Note: "refunded cash"})
	if s := roster(); len(s.NoLongerGoing) != 2 || s.FormerPaid != 0 || s.NoLongerGoing[0].MarkedBy != "Person 1" || s.NoLongerGoing[0].Note != "refunded cash" || !s.NoLongerGoing[0].MarkedAt.Equal(env.Clock.Now()) {
		t.Fatalf("corrected after leaving: %+v", s)
	}
	if env.Count(t, `SELECT count(*) FROM audit_log WHERE action='fee.set' AND json_extract(details,'$.status')='unpaid'`) != 1 {
		t.Error("unmark not audited")
	}
	mark("p4", "unpaid", "")
	answer(3, first, "going")
	if s := roster(); len(s.NoLongerGoing) != 0 || len(s.Unpaid) != 1 || s.Unpaid[0].Note != "refunded cash" {
		t.Fatalf("back on list: %+v", s)
	}
	do(2, &events.RemoveAnswer{DateUID: first, PersonUID: "p3"})
	if s := roster(); len(s.NoLongerGoing) != 1 || len(s.Unpaid) != 0 {
		t.Fatalf("removed: %+v", s)
	}
	mark("p3", "unpaid", "")
	if s := roster(); len(s.NoLongerGoing) != 0 || len(s.Unpaid) != 0 || env.Count(t, "SELECT count(*) FROM event_fees") != 2 {
		t.Fatalf("empty notes after withdrawal: %+v", s)
	}
	// Unmarking a walk-in or Maybe attendee back to unpaid with no note removes
	// them from Expected and returns them to name search.
	mark("p5", "paid", "cash")
	mark("p1", "paid", "check")
	if s := roster(); len(s.Paid) != 2 || s.Expected != 5000 {
		t.Fatalf("walk-in and maybe paid: %+v", s)
	}
	mark("p5", "unpaid", "")
	mark("p1", "unpaid", "")
	if s := roster(); len(s.Unpaid) != 0 || len(s.Paid) != 0 || s.Expected != 0 {
		t.Fatalf("unmarked walk-in/maybe should not stay unpaid: %+v", s)
	}
	found, err := events.FindFeePeople(t.Context(), env.Writer, e.ID, "Person", 20)
	if err != nil {
		t.Fatal(err)
	}
	var seenP5, seenP1 bool
	for _, p := range found {
		if p.UID == "p5" {
			seenP5 = true
		}
		if p.UID == "p1" {
			seenP1 = true
		}
	}
	if !seenP5 || !seenP1 {
		t.Fatalf("unmarked walk-in/maybe should be searchable again: %+v", found)
	}
	if has, err := events.HasFeeRecords(t.Context(), env.Writer, e.ID); err != nil || has {
		t.Fatalf("all records unmarked without notes: has=%t err=%v", has, err)
	}
}

func TestFeeWriteRefused(t *testing.T) {
	env, uid, _ := seated(t, 1)
	exec(t, env, `UPDATE events SET fee_cents=2500`)
	exec(t, env, `UPDATE people SET status='pending' WHERE uid='p5'`)
	for _, c := range []struct {
		by                   int
		person, status, note string
	}{
		{3, "p3", "paid", ""}, {2, "p5", "paid", ""}, {2, "unknown", "paid", ""}, {2, "p3", "refunded", ""}, {2, "p3", "paid", strings.Repeat("é", 201)},
	} {
		if err := run(t, env, c.by, events.SetFeeStatus{EventUID: uid, PersonUID: c.person, Status: c.status, Note: c.note}); !errors.Is(err, write.ErrNotAllowed) {
			t.Errorf("%+v: %v", c, err)
		}
	}
	if env.Count(t, "SELECT count(*) FROM event_fees") != 0 {
		t.Fatal("invalid marks persisted")
	}
}
