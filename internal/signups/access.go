package signups

import (
	"errors"
	"unicode/utf8"

	"fold/internal/events"
	"fold/internal/groups"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/write"
)

// access holds the facts for one person on one date inside the write.
type access struct {
	date   events.Row
	event  policy.Event
	group  policy.Group
	rel    policy.Rel
	person people.Person
	ended  bool
}

func forPerson(tx *write.Tx, d events.Row, e events.Event, p people.Person) (access, error) {
	a := access{date: d, person: p, ended: !d.EndsAt.After(tx.Now)}
	if e.ChurchWide() {
		host, err := events.IsHost(tx.Context(), tx, e.ID, p.ID)
		a.event = e.Policy(host)
		return a, err
	}
	g, err := groups.ByID(tx.Context(), tx, e.GroupID)
	if err != nil {
		return access{}, err
	}
	a.event, a.group = e.Policy(false), g.Policy()
	a.rel, err = groups.RelOf(tx.Context(), tx, g.ID, p.ID)
	return a, err
}

// Keep the session's second-factor check when acting as an admin.
func forActor(tx *write.Tx, uid string) (access, error) {
	p := tx.Actor.Person
	if p == nil || !p.SignsIn() {
		return access{}, write.ErrNotAllowed
	}
	d, e, err := events.DateByUID(tx.Context(), tx, uid)
	if errors.Is(err, events.ErrNotFound) {
		return access{}, write.ErrNotAllowed
	}
	if err != nil {
		return access{}, err
	}
	return forPerson(tx, d, e, *p)
}

func (a access) manages() bool {
	return policy.CanManageEvent(a.person.Policy(), a.event, a.group, a.rel)
}

func managedDate(tx *write.Tx, uid string) (events.Row, error) {
	a, err := forActor(tx, uid)
	if err != nil {
		return events.Row{}, err
	}
	if !policy.CanManageSignups(a.manages(), a.date.State(tx.Now)) {
		return events.Row{}, write.ErrNotAllowed
	}
	return a.date, nil
}

func (a access) canClaim() bool {
	if a.date.NeedsRoom {
		return false
	}
	if a.person.Guest() {
		return policy.GuestCanClaimSignup(a.event, a.date.Visibility, a.group, a.date.Cancelled(), a.ended)
	}
	return policy.CanClaimSignup(a.person.Policy(), a.event, a.date.Visibility, a.group, a.rel, a.date.Cancelled(), a.ended)
}

func changed(tx *write.Tx, d events.Row, subjects ...string) {
	tx.Subject(d.UID)
	for _, uid := range subjects {
		tx.Subject(uid)
	}
	tx.Notify("date:" + d.UID)
}

func fits(s string, limit int) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= limit
}
