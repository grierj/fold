package notices

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"fold/internal/db"
	"fold/internal/policy"
)

// dateSeen is what the notices to people signed up need about one date,
// worded for its reader.
type dateSeen struct {
	eventUID, title, dateUID, room string
	day                            time.Time
	seesEvent, hasClaims           bool
}

// seeDate loads a date and its event and asks policy whether the reader may
// see the date now, by the same rule as the date page. A deleted event, or
// an event of a deleted group, is asked about as if neither were deleted,
// so the people it was taken from still read why; nothing else about it is
// shown.
func seeDate(ctx context.Context, q db.Querier, r Reader, eventID, dateID int64, deleted bool) (dateSeen, bool, error) {
	var d dateSeen
	var status, vis, dvis, day, groupStatus, groupVis, role, state string
	var groupID sql.NullInt64
	var host bool
	err := q.QueryRowContext(ctx, `SELECT e.uid, e.title, coalesce((SELECT name FROM rooms WHERE uid=d.room_uid),''),e.status, e.visibility, e.group_id, d.uid, d.day, coalesce(d.visibility, ''),
		coalesce(g.status, ''), coalesce(g.visibility, ''), coalesce(m.role, ''), coalesce(m.state, ''),
		EXISTS (SELECT 1 FROM counted_signup_claims c WHERE c.date_id=d.id AND c.person_id=?1),
		EXISTS (SELECT 1 FROM event_hosts h WHERE h.event_id = e.id AND h.person_id = ?1)
		FROM dates d JOIN events e ON e.id = d.event_id LEFT JOIN groups g ON g.id = e.group_id
		LEFT JOIN memberships m ON m.group_id = e.group_id AND m.person_id = ?1
		WHERE d.id = ?2 AND e.id = ?3`, r.ID, dateID, eventID).
		Scan(&d.eventUID, &d.title, &d.room, &status, &vis, &groupID, &d.dateUID, &day, &dvis, &groupStatus, &groupVis, &role, &state, &d.hasClaims, &host)
	if errors.Is(err, sql.ErrNoRows) {
		return d, false, nil
	}
	if err != nil {
		return d, false, err
	}
	gone := status == policy.EventDeleted || groupStatus == policy.GroupDeleted
	if deleted != gone {
		return d, false, nil
	}
	if groupStatus == policy.GroupDeleted {
		groupStatus = policy.GroupActive
	}
	d.day, err = time.Parse(time.DateOnly, day)
	if err != nil {
		return d, false, err
	}
	p := &policy.Person{ID: r.ID, Admin: r.Admin}
	if r.Guest {
		p = nil
	}
	ev := policy.Event{Status: policy.EventActive, Visibility: vis, ChurchWide: !groupID.Valid, Host: host}
	g := policy.Group{Status: groupStatus, Visibility: groupVis}
	rel := policy.MembershipRel(state, role, true)
	d.seesEvent = policy.CanSeeEvent(p, ev, g, rel)
	return d, policy.CanSeeDate(p, ev, dvis, g, rel), nil
}

// wordSignedUp words the notices to the people signed up to a date. Each
// shows only while its reader may still see the date.
func wordSignedUp(ctx context.Context, q db.Querier, r Reader, x row, n Notice) (Notice, bool, error) {
	if !x.event.Valid || !x.date.Valid {
		return n, false, nil
	}
	d, ok, err := seeDate(ctx, q, r, x.event.Int64, x.date.Int64, x.kind == EventDeleted)
	if err != nil {
		return n, false, err
	}
	who := actor(ctx, q, Reader{}, x)
	if !ok {
		// Someone taken off a date they can no longer see is still told, without a word
		// about what it was.
		if x.kind == AnswerRemoved || x.kind == AnswerRemovedAll {
			n.Text, n.Subject, n.Href = who+" took you off the list for a date you'd answered.", "You were taken off a list", "/"
			return n, true, nil
		}
		return n, false, nil
	}
	quoted := "“" + d.title + "”"
	day := d.day.Format("Mon, Jan 2")
	n.Href = "/dates/" + d.dateUID
	if d.seesEvent && (x.kind == DatesDropped || x.kind == DatesMoved || x.kind == AnswerRemovedAll) {
		n.Href = "/events/" + d.eventUID
	}
	unchanged := "Your answer stays as it was."
	if d.hasClaims {
		unchanged = "Your sign-up stays on the list."
	}
	switch x.kind {
	case SignupAddedByLeader:
		n.Subject, n.Text = "You're on the sign-up list", who+" added you to the sign-up list for "+quoted+" on "+day+"."
	case SignupClaimRemoved:
		n.Subject, n.Text = "Your sign-up was removed", who+" removed your sign-up for "+quoted+" on "+day+"."
	case SignupSlotRemoved:
		n.Subject, n.Text = "An item was removed", who+" removed an item you signed up for at "+quoted+" on "+day+"."
	case Promoted:
		n.Text, n.Subject = "A seat opened, so you're going to "+quoted+" on "+day+". If you can't make it now, change your answer so the next person can come.", "You have a seat"
	case NoRoom:
		n.Text, n.Subject = "Your account is on again. "+quoted+" on "+day+" is full now, so your Going there wasn't kept, nor on any later date that filled. Ask a leader if you'd still like to come.", "Some dates are full"
	case DateCancelled:
		n.Text, n.Subject = quoted+" on "+day+" is cancelled.", "A date is cancelled"
	case EventDeleted:
		n.Text, n.Subject, n.Href = quoted+" was deleted, so its dates are off, starting "+day+".", "An event is cancelled", "/"
	case DatesDropped:
		n.Text, n.Subject = quoted+" changed when it meets, so dates you signed up for are off, starting "+day+".", "Dates are cancelled"
	case DatesMoved:
		n.Text, n.Subject = quoted+" moved to new times, so dates you signed up for are off, starting "+day+". RSVPs and sign-ups don't move with it. Check the new dates if you can come.", "An event moved"
	case DatesRestored:
		n.Text, n.Subject = quoted+" is back on, starting "+day+". "+unchanged, "A date is back on"
	case DatesRetimed:
		n.Text, n.Subject = "The time of "+quoted+" changed, starting "+day+". "+unchanged, "A time changed"
	case LocationChanged:
		n.Text, n.Subject = "The location of "+quoted+" changed. Check the details for "+day+" and any other dates you signed up for. "+unchanged, "An event location changed"
		if d.room != "" {
			n.Text = quoted + " on " + day + " will meet in " + d.room + ". " + unchanged
		}
	case TimeAndPlaceChanged:
		n.Text, n.Subject = "The time and location of "+quoted+" changed. Check the details for "+day+" and any other dates you signed up for. "+unchanged, "An event time and location changed"
	case DateChanged:
		n.Text, n.Subject = quoted+" on "+day+" has updated details. Check the date page for the latest time, place or note. "+unchanged, "A date was updated"
	case AnswerRemoved:
		n.Text, n.Subject = who+" took you off the list for "+quoted+" on "+day+".", "You were taken off a list"
	case AnswerRemovedAll:
		n.Text, n.Subject = who+" took you off the list for "+quoted+".", "You were taken off a list"
	}
	return n, true, nil
}
