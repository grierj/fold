package signups_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"fold/internal/accounts"
	"fold/internal/events"
	"fold/internal/groups"
	"fold/internal/policy"
	"fold/internal/signups"
	"fold/internal/write"
)

func TestOrganizerSearchAndAddition(t *testing.T) {
	s := setup(t)
	d, e, err := events.DateByUID(t.Context(), s.Writer, "d")
	if err != nil {
		t.Fatal(err)
	}
	g, err := groups.ByID(t.Context(), s.Writer, e.GroupID)
	if err != nil {
		t.Fatal(err)
	}
	find := func(visibility, term string, limit int, want ...string) {
		t.Helper()
		names, err := signups.FindPeople(t.Context(), s.Writer, e, g, visibility, term, limit)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, n := range names {
			if n.Teen != (n.UID == "teen") {
				t.Errorf("wrong teen marker: %+v", n)
			}
			got = append(got, n.UID)
		}
		if !slices.Equal(got, want) {
			t.Errorf("search %q on %q: %v, want %v", term, visibility, got, want)
		}
	}
	find("", "", 1, "leader")
	find("", "", 10, "leader", "admin", "member", "teen")
	find(d.Visibility, "", 10, "outside", "leader", "admin", "member", "teen")
	find(policy.Church, "%_", 10, "teen")
	find(d.Visibility, "private@example.org", 10)
	e.GroupID, e.Visibility = 0, policy.Church
	find("", "", 10, "outside", "removed", "leader", "admin", "member", "teen")

	s.run("leader", signups.AddPotluckTemplate{DateUID: "next"}, nil)
	l, err := signups.ListForDate(t.Context(), s.Writer, 2)
	if err != nil {
		t.Fatal(err)
	}
	s.run("leader", &signups.LeaderAddClaim{DateUID: "next", SlotUID: l.Slots[0].UID, PersonUID: "outside", Quantity: 1}, write.ErrNotAllowed)
	slot := s.slot(0)
	for _, uid := range []string{"removed", "guest", "off", "missing"} {
		s.run("leader", &signups.LeaderAddClaim{DateUID: "d", SlotUID: slot, PersonUID: uid, Quantity: 1}, write.ErrNotAllowed)
	}
	teen := &signups.LeaderAddClaim{DateUID: "d", SlotUID: slot, PersonUID: "teen", Quantity: 2, Note: "Punch"}
	offline := &signups.LeaderAddClaim{DateUID: "d", SlotUID: slot, OfflineName: "Lee", Quantity: 1}
	s.run("member", teen, write.ErrNotAllowed)
	s.run("leader", teen, nil)
	s.run("leader", offline, nil)
	got := s.list().Slots[0]
	if teen.TargetPersonID != 4 || offline.TargetPersonID != 0 || got.Claimed != 3 || len(got.Claims) != 2 ||
		!got.Claims[0].Teen || got.Claims[0].PersonUID != "teen" || got.Claims[0].AddedByID != 2 ||
		!got.Claims[1].Offline || got.Claims[1].Guest || got.Claims[1].Name != "Lee" || got.Claims[1].AddedByID != 2 {
		t.Fatalf("organizer additions: %+v", got)
	}
	if s.Count(t, `SELECT count(*) FROM audit_log WHERE details LIKE '%Lee%' OR text LIKE '%Punch%' OR subjects LIKE '%Lee%'`) != 0 {
		t.Error("personal text in audit log")
	}
	s.run("teen", signups.UpdateClaim{DateUID: "d", ClaimUID: teen.ClaimUID, Quantity: 3}, nil)
	remove := &signups.RemoveClaim{DateUID: "d", ClaimUID: teen.ClaimUID}
	s.run("member", remove, write.ErrNotAllowed)
	s.run("leader", remove, nil)
	if remove.SlotTitle != "Drinks" || remove.RemovedPersonID != 4 || s.list().Slots[0].Claimed != 1 {
		t.Fatalf("removal: %+v", remove)
	}
	for _, who := range []string{"member", "guest", "member", "outside"} {
		s.run(who, &signups.Claim{DateUID: "d", SlotUID: slot, Quantity: 1}, nil)
	}
	s.run("admin", accounts.Disable{PersonUID: "outside"}, nil)
	del := &signups.DeleteSlot{DateUID: "d", SlotUID: slot}
	s.run("leader", del, nil)
	if !slices.Equal(del.RemovedPersonIDs, []int64{3, 7}) || del.SlotTitle != "Drinks" ||
		len(s.list().Slots) != 0 || s.Count(t, `SELECT count(*) FROM signup_claims`) != 0 {
		t.Fatalf("slot deletion: %+v", del)
	}
}

func TestClaimAccessAtWriteTime(t *testing.T) {
	s := setup(t)
	slot := s.slot(0)
	c := &signups.Claim{DateUID: "d", SlotUID: slot, Quantity: 1}
	for _, who := range []string{"", "removed"} {
		s.run(who, c, write.ErrNotAllowed)
	}
	s.run("guest", c, nil)
	cancel := signups.CancelClaim{DateUID: "d", ClaimUID: c.ClaimUID}
	s.sql(`UPDATE dates SET visibility = NULL WHERE id = 1`)
	s.run("guest", cancel, write.ErrNotAllowed)
	s.run("outside", c, write.ErrNotAllowed)
	s.sql(`UPDATE dates SET needs_room = 1 WHERE id = 1`)
	s.run("member", c, write.ErrNotAllowed)
	s.run("leader", &signups.LeaderAddClaim{DateUID: "d", SlotUID: slot, OfflineName: "Al", Quantity: 1}, write.ErrNotAllowed)
	s.sql(`UPDATE dates SET needs_room = 0 WHERE id = 1`)
	for _, cmd := range []write.Command{
		&signups.Claim{DateUID: "next", SlotUID: slot, Quantity: 1},
		signups.EditSlot{DateUID: "next", SlotUID: slot, Title: "Wrong"},
		&signups.DeleteSlot{DateUID: "next", SlotUID: slot},
		&signups.RemoveClaim{DateUID: "next", ClaimUID: cancel.ClaimUID},
	} {
		s.run("leader", cmd, write.ErrNotAllowed)
	}
	s.sql(`UPDATE dates SET status = 'cancelled', cancelled_by = 'person' WHERE id = 1`)
	s.run("leader", signups.UpdateHeader{DateUID: "d"}, write.ErrNotAllowed)
	s.run("member", c, write.ErrNotAllowed)
	s.run("leader", &signups.RemoveClaim{DateUID: "d", ClaimUID: cancel.ClaimUID}, nil)
	s.sql(`UPDATE dates SET status = 'scheduled', cancelled_by = NULL WHERE id = 1`)
	s.Clock.Advance(time.Hour)
	s.run("leader", &signups.AddSlot{DateUID: "d", Title: "Late"}, write.ErrNotAllowed)
	s.run("member", c, nil)
	s.run("leader", &signups.RemoveClaim{DateUID: "d", ClaimUID: c.ClaimUID}, write.ErrNotAllowed)
	s.Clock.Advance(time.Hour)
	s.run("member", signups.CancelClaim{DateUID: "d", ClaimUID: c.ClaimUID}, write.ErrNotAllowed)
	s.run("member", c, write.ErrNotAllowed)
}

func TestChurchHostAndAdminSession(t *testing.T) {
	s := setup(t)
	s.sql(`UPDATE events SET group_id = NULL, visibility = 'church'`)
	s.sql(`INSERT INTO event_hosts (event_id,person_id,created_at) VALUES (1,5,0)`)
	s.sql(`UPDATE sessions SET code_at = NULL WHERE person_id = 1`)
	template := signups.AddPotluckTemplate{DateUID: "d"}
	s.run("admin", template, write.ErrNotAllowed)
	s.run("leader", template, write.ErrNotAllowed)
	s.run("outside", template, nil)
	s.sql(`DELETE FROM event_hosts`)
	s.run("outside", template, write.ErrNotAllowed)
}

func TestLeavingAndRemovalWithdrawFutureClaims(t *testing.T) {
	for _, who := range []string{"leader", "member"} {
		t.Run(who, func(t *testing.T) {
			s := setup(t)
			slot := s.slot(0)
			s.run("member", &signups.Claim{DateUID: "d", SlotUID: slot, Quantity: 2}, nil)
			s.run("leader", signups.AddPotluckTemplate{DateUID: "next"}, nil)
			l, err := signups.ListForDate(t.Context(), s.Writer, 2)
			if err != nil {
				t.Fatal(err)
			}
			for _, slot := range l.Slots[:2] {
				s.run("member", &signups.Claim{DateUID: "next", SlotUID: slot.UID, Quantity: 2}, nil)
			}
			s.Clock.Advance(time.Hour)
			if n, err := signups.StandingOnGroup(t.Context(), s.Writer, 1, 3, s.Clock.Now()); err != nil || n != 2 {
				t.Fatalf("standing: %d %v", n, err)
			}
			s.sql(`UPDATE dates SET status = 'cancelled', cancelled_by = 'series' WHERE id = 2`)
			if n, err := signups.StandingOnGroup(t.Context(), s.Writer, 1, 3, s.Clock.Now()); err != nil || n != 0 {
				t.Fatalf("cancelled: %d %v", n, err)
			}
			if who == "member" {
				s.sql(`UPDATE dates SET status = 'scheduled', cancelled_by = NULL WHERE id = 2`)
				s.run(who, groups.Leave{UID: "g"}, nil)
			} else {
				s.run(who, groups.Remove{GroupUID: "g", PersonUID: "member"}, nil)
			}
			if s.Count(t, `SELECT count(*) FROM signup_claims WHERE date_id = 2`) != 0 || s.list().Slots[0].Claimed != 2 ||
				!slices.Contains(s.topics, "date:next") || slices.Contains(s.topics, "date:d") {
				t.Fatalf("wrong dates withdrawn or notified: %v", s.topics)
			}
		})
	}
}

type confirmation struct {
	person    int64
	guest     bool
	slot, uid string
	ok        bool
}

func (*confirmation) Action() string { return "test.confirm" }

func (c *confirmation) Apply(tx *write.Tx) error {
	var err error
	c.uid, c.ok, err = signups.ClaimForPerson(tx, c.person, c.guest, 1, c.slot, 1, "Tea")
	return err
}

func TestClaimForPerson(t *testing.T) {
	s := setup(t)
	slot := s.slot(1)
	for _, c := range []*confirmation{{person: 6, slot: slot}, {person: 6, guest: true, slot: slot}, {person: 8, slot: slot}, {person: 7, slot: slot}} {
		s.run("", c, write.ErrNotAllowed)
	}
	c := &confirmation{person: 7, guest: true, slot: slot}
	s.run("", c, nil)
	if !c.ok || c.uid == "" || s.list().Slots[0].Claims[0].UID != c.uid || !slices.Contains(s.topics, "date:d") {
		t.Fatal("guest claim missing")
	}
	for _, uid := range []string{slot, "gone"} {
		c := &confirmation{person: 3, slot: uid}
		s.run("", c, nil)
		if c.ok || c.uid != "" || len(s.topics) != 0 {
			t.Errorf("lost slot: %+v, notified %v", c, s.topics)
		}
	}
}

func TestFailedRSVPRollsBackClaim(t *testing.T) {
	s := setup(t)
	slot := s.slot(1)
	s.sql(`CREATE TRIGGER fail_answer BEFORE INSERT ON answers BEGIN SELECT RAISE(ABORT,'failed RSVP'); END`)
	s.topics = nil
	err := s.Exec.Run(t.Context(), write.Session([]byte("member")), &signups.Claim{DateUID: "d", SlotUID: slot, Quantity: 1, AlsoGoing: true})
	if err == nil || !strings.Contains(err.Error(), "failed RSVP") || len(s.topics) != 0 || s.list().Slots[0].Claimed != 0 ||
		s.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'signup.claim'`) != 0 {
		t.Fatalf("failed RSVP should roll back the whole write: %v, notified %v", err, s.topics)
	}
}
