package signups_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"fold/internal/accounts"
	"fold/internal/answers"
	"fold/internal/policy"
	"fold/internal/signups"
	"fold/internal/testenv"
	"fold/internal/write"
)

type site struct {
	*testenv.Env
	t      *testing.T
	topics []string
}

// A private group's first dinner is opened to the public. The next stays private.
func setup(t *testing.T) *site {
	t.Helper()
	s := &site{Env: testenv.New(t), t: t}
	s.Exec.OnNotify(func(topics ...string) { s.topics = append(s.topics, topics...) })
	s.sql(`INSERT INTO people (id,uid,name,email,status,is_admin,teen_birth_date,created_at,updated_at) VALUES
		(1,'admin','Pat','admin@example.org','active',1,NULL,0,0),
		(2,'leader','Jo','leader@example.org','active',0,NULL,0,0),
		(3,'member','Sam','member@example.org','active',0,NULL,0,0),
		(4,'teen','Zoe %_','private@example.org','active',0,'2011-05-01',0,0),
		(5,'outside','Abe','outside@example.org','active',0,NULL,0,0),
		(6,'removed','Bea','removed@example.org','active',0,NULL,0,0),
		(7,'guest','Chris','guest@example.org','guest',0,NULL,0,0),
		(8,'off','Dee','off@example.org','disabled',0,NULL,0,0)`)
	s.sql(`INSERT INTO sessions (token_hash,person_id,created_at,renewed_at,expires_at,code_at)
		SELECT CAST(uid AS BLOB),id,0,0,?,0 FROM people`, s.Clock.Now().Add(24*time.Hour).Unix())
	s.sql(`INSERT INTO second_factors (person_id,sealed,session_id,live_at,recovery,created_at) VALUES (1,x'00',0,0,zeroblob(320),0)`)
	s.sql(`INSERT INTO groups (id,uid,name,visibility,status,created_at,updated_at) VALUES (1,'g','Study','invite_only','active',0,0)`)
	s.sql(`INSERT INTO memberships (group_id,person_id,role,state,created_at,updated_at) VALUES
		(1,2,'leader','active',0,0),(1,3,'member','active',0,0),(1,4,'member','active',0,0),(1,6,'member','removed',0,0)`)
	s.sql(`INSERT INTO events (id,uid,group_id,title,visibility,zone,starts_local,minutes,repeat,seats,created_at,updated_at)
		VALUES (1,'e',1,'Dinner','invite_only','UTC','2026-11-25T18:00',60,'weekly',1,0,0)`)
	s.sql(`INSERT INTO dates (id,uid,event_id,day,starts_at,ends_at,starts_local,visibility) VALUES
		(1,'d',1,'2026-11-25',?1+3600,?1+7200,'2026-11-25T18:00','public'),
		(2,'next',1,'2026-12-02',?1+608400,?1+612000,'2026-12-02T18:00',NULL)`, s.Clock.Now().Unix())
	return s
}

func (s *site) sql(query string, args ...any) {
	s.t.Helper()
	if _, err := s.Writer.Exec(query, args...); err != nil {
		s.t.Fatalf("%s: %v", query, err)
	}
}

func (s *site) run(who string, c write.Command, want error) {
	s.t.Helper()
	as := write.Anonymous()
	if who != "" {
		as = write.Session([]byte(who))
	}
	s.topics = nil
	err := s.Exec.Run(s.t.Context(), as, c)
	if !errors.Is(err, want) {
		s.t.Fatalf("%s by %s: got %v, want %v", c.Action(), who, err, want)
	}
	if err != nil && len(s.topics) > 0 {
		s.t.Fatalf("failed write notified %v", s.topics)
	}
	if err == nil && strings.HasPrefix(c.Action(), "signup.") && !slices.Contains(s.topics, "date:d") && !slices.Contains(s.topics, "date:next") {
		s.t.Errorf("%s did not notify the date", c.Action())
	}
}

func (s *site) slot(needed int) string {
	s.t.Helper()
	c := &signups.AddSlot{DateUID: "d", Title: "Drinks", Needed: needed}
	s.run("leader", c, nil)
	return c.SlotUID
}

func (s *site) list() signups.List {
	s.t.Helper()
	l, err := signups.ListForDate(s.t.Context(), s.Writer, 1)
	if err != nil {
		s.t.Fatal(err)
	}
	return l
}

func TestTemplateAndSlotOrder(t *testing.T) {
	s := setup(t)
	template := signups.AddPotluckTemplate{DateUID: "d"}
	s.run("member", template, write.ErrNotAllowed)
	s.run("leader", template, nil)
	s.run("leader", template, signups.ErrUnchanged)
	l := s.list()
	if l.Title != "Potluck sign-up" || len(l.Slots) != 4 {
		t.Fatalf("template: %+v", l)
	}
	for i, title := range []string{"Main dish", "Side or salad", "Dessert", "Drinks"} {
		if l.Slots[i].Title != title || l.Slots[i].Needed != []int{6, 4, 4, 2}[i] {
			t.Errorf("starter slot %d: %+v", i, l.Slots[i])
		}
	}
	s.run("admin", signups.UpdateHeader{DateUID: "next", Title: "Lunch", Note: "At noon"}, nil)
	s.run("leader", signups.AddPotluckTemplate{DateUID: "next"}, nil)
	next, err := signups.ListForDate(t.Context(), s.Writer, 2)
	if err != nil || next.Title != "Lunch" || next.Note != "At noon" {
		t.Fatalf("lost header: %+v, %v", next, err)
	}
	first, second, third := l.Slots[0].UID, l.Slots[1].UID, l.Slots[2].UID
	s.run("leader", signups.MoveSlot{DateUID: "d", SlotUID: first, Up: true}, signups.ErrUnchanged)
	s.run("leader", &signups.DeleteSlot{DateUID: "d", SlotUID: second}, nil)
	s.run("leader", signups.MoveSlot{DateUID: "d", SlotUID: third, Up: true}, nil)
	if got := s.list().Slots; got[0].UID != third || got[1].UID != first {
		t.Fatalf("move over a gap: %+v", got)
	}
	s.run("leader", signups.MoveSlot{DateUID: "d", SlotUID: third}, nil)
	last := s.slot(0)
	s.run("leader", signups.MoveSlot{DateUID: "d", SlotUID: last}, signups.ErrUnchanged)
	if got := s.list().Slots; got[0].UID != first || got[1].UID != third || got[3].UID != last || got[3].Needed != 0 {
		t.Fatalf("after append: %+v", got)
	}
}

func TestLimits(t *testing.T) {
	s := setup(t)
	long := strings.Repeat("é", 501)
	for _, cmd := range []write.Command{
		signups.UpdateHeader{DateUID: "d", Title: long}, signups.UpdateHeader{DateUID: "d", Note: long},
		&signups.AddSlot{DateUID: "d", Title: " "}, &signups.AddSlot{DateUID: "d", Title: "Food", Needed: -1},
		&signups.AddSlot{DateUID: "d", Title: long}, &signups.AddSlot{DateUID: "d", Title: "Food", Note: long},
	} {
		s.run("leader", cmd, signups.ErrInvalid)
	}
	for range policy.MaxSlotsPerDate {
		s.run("leader", &signups.AddSlot{DateUID: "d", Title: strings.Repeat("é", policy.MaxSlotTitle)}, nil)
	}
	s.run("leader", &signups.AddSlot{DateUID: "d", Title: "More"}, signups.ErrLimit)
	slot := s.list().Slots[0].UID
	s.run("leader", signups.EditSlot{DateUID: "d", SlotUID: slot, Title: "Tea", Needed: 1001}, signups.ErrInvalid)
	for _, cmd := range []write.Command{
		&signups.Claim{DateUID: "d", SlotUID: slot, Quantity: 0},
		&signups.Claim{DateUID: "d", SlotUID: slot, Quantity: 101},
		&signups.Claim{DateUID: "d", SlotUID: slot, Quantity: 1, Note: long},
		&signups.LeaderAddClaim{DateUID: "d", SlotUID: slot, Quantity: 1, OfflineName: long},
		&signups.LeaderAddClaim{DateUID: "d", SlotUID: slot, Quantity: 1, OfflineName: " "},
		&signups.LeaderAddClaim{DateUID: "d", SlotUID: slot, Quantity: 1, OfflineName: "Joe", PersonUID: "member"},
	} {
		s.run("leader", cmd, signups.ErrInvalid)
	}
}

func TestClaimsAndSeats(t *testing.T) {
	s := setup(t)
	slot := s.slot(6)
	c := &signups.Claim{DateUID: "d", SlotUID: slot, Quantity: 2, Note: " Tea ", AlsoGoing: true}
	s.run("member", c, nil)
	if !c.RSVPWritten || c.RSVPWaiting || c.ClaimUID == "" {
		t.Fatalf("first claim: %+v", c)
	}
	again := &signups.Claim{DateUID: "d", SlotUID: slot, Quantity: 1, AlsoGoing: true}
	s.run("member", again, nil)
	if again.RSVPWritten || again.RSVPWaiting {
		t.Error("wrote an existing Going")
	}
	guest := &signups.Claim{DateUID: "d", SlotUID: slot, Quantity: 2, AlsoGoing: true}
	s.run("guest", guest, nil)
	if !guest.RSVPWritten || !guest.RSVPWaiting {
		t.Error("guest should keep the claim and wait for a seat")
	}
	s.run("teen", &signups.Claim{DateUID: "d", SlotUID: slot, Quantity: 2, AlsoGoing: true}, signups.ErrSlotFull)
	if answer, err := answers.Mine(t.Context(), s.Writer, 1, 4); err != nil || answer != "" {
		t.Fatalf("failed claim changed RSVP: %q %v", answer, err)
	}
	edit := signups.UpdateClaim{DateUID: "d", ClaimUID: guest.ClaimUID, Quantity: 3, Note: "Juice"}
	s.run("member", edit, write.ErrNotAllowed)
	s.run("guest", edit, nil)
	edit.Quantity = 4
	s.run("guest", edit, signups.ErrSlotFull)
	s.run("leader", signups.EditSlot{DateUID: "d", SlotUID: slot, Title: "Beverages", Note: "Cold", Needed: 1}, nil)
	got := s.list().Slots[0]
	if got.Claimed != 6 || len(got.Claims) != 3 || got.Claims[0].PersonID != 3 || got.Claims[0].Name != "Sam" ||
		got.Claims[0].AddedByID != 0 || !got.Claims[2].Guest || got.Claims[2].Note != "Juice" || got.Note != "Cold" {
		t.Fatalf("claims after reducing the limit: %+v", got)
	}
	s.run("leader", &signups.LeaderAddClaim{DateUID: "d", SlotUID: slot, OfflineName: "Ada", Quantity: 1}, signups.ErrSlotFull)
	mine, err := signups.MineOnDate(t.Context(), s.Writer, 1, 3)
	if err != nil || len(mine) != 2 || mine[0] != (signups.Mine{ClaimUID: c.ClaimUID, SlotUID: slot, SlotTitle: "Beverages", Quantity: 2, Note: "Tea"}) {
		t.Fatalf("my claims: %+v %v", mine, err)
	}
	ids, err := signups.ClaimantIDs(t.Context(), s.Writer, 1)
	if err != nil || !slices.Equal(ids, []int64{3, 7}) {
		t.Fatalf("claimants: %v %v", ids, err)
	}
	cancel := signups.CancelClaim{DateUID: "d", ClaimUID: guest.ClaimUID}
	s.run("leader", cancel, write.ErrNotAllowed)
	s.run("guest", cancel, nil)
	if got := s.list().Slots[0].Claimed; got != 3 {
		t.Fatalf("%d items after cancellation", got)
	}
	if answer, err := answers.Mine(t.Context(), s.Writer, 1, 7); err != nil || answer != policy.AnswerWaiting {
		t.Fatalf("taking back a claim changed RSVP: %q %v", answer, err)
	}
}

func TestAccountStatusChanges(t *testing.T) {
	s := setup(t)
	slot := s.slot(1)
	s.run("member", &signups.Claim{DateUID: "d", SlotUID: slot, Quantity: 1}, nil)
	s.run("admin", accounts.Disable{PersonUID: "member"}, nil)
	if !slices.Contains(s.topics, "date:d") || s.list().Slots[0].Claimed != 0 {
		t.Fatal("disabled claim still counted or date not refreshed")
	}
	if mine, err := signups.MineOnDate(t.Context(), s.Writer, 1, 3); err != nil || len(mine) != 0 {
		t.Fatalf("disabled claims: %v %v", mine, err)
	}
	s.run("teen", &signups.Claim{DateUID: "d", SlotUID: slot, Quantity: 1}, nil)
	s.run("admin", &accounts.Enable{PersonUID: "member"}, nil)
	if !slices.Contains(s.topics, "date:d") || s.list().Slots[0].Claimed != 2 {
		t.Fatal("restoration should show both claims and refresh the date")
	}
}

func TestLastItemCanOnlyBeClaimedOnce(t *testing.T) {
	s := setup(t)
	slot := s.slot(1)
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, who := range []string{"member", "guest"} {
		go func() {
			<-start
			results <- s.Exec.Run(t.Context(), write.Session([]byte(who)), &signups.Claim{DateUID: "d", SlotUID: slot, Quantity: 1})
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a == nil {
		a, b = b, a
	}
	if !errors.Is(a, signups.ErrSlotFull) || b != nil || s.list().Slots[0].Claimed != 1 {
		t.Fatalf("expected one claim and one full slot, got %v and %v", a, b)
	}
}
