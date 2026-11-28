package policy

// Announcements (R55, R61, R63, DEC-7, DEC-88): who may write to whom, and
// who may read one afterwards.

const (
	AudienceGroup  = "group"  // a group's active members and leaders
	AudienceEvent  = "event"  // the people signed up to an event's dates still to come
	AudienceDate   = "date"   // the people signed up to one date
	AudienceChurch = "church" // every active member; never guests
)

// Announce is what deciding about an audience needs: the group (an event's
// group, or the zero group for a church-wide event), the author's relation
// to it, and for an event or date audience the event and whether the date
// is cancelled or over by the time the announcement would go.
type Announce struct {
	Kind          string
	Group         Group
	Rel           Rel
	Event         Event
	DateCancelled bool
	DateEnded     bool
}

// CanAnnounce: a group's leaders and admins write to its members while it is
// active; those running an event (its group's leaders, its hosts, admins)
// write to its sign-ups, or to one date's while that date is on and not
// over; only admins
// write to the whole church. Nobody whose account is not active writes. It
// is asked when an announcement is saved and again when it is sent.
func CanAnnounce(p *Person, a Announce) bool {
	if p == nil || p.Inactive {
		return false
	}
	switch a.Kind {
	case AudienceChurch:
		return IsAdmin(p)
	case AudienceGroup:
		return CanScheduleEvent(p, a.Group, a.Rel)
	case AudienceDate:
		return !a.DateCancelled && !a.DateEnded && CanManageEvent(p, a.Event, a.Group, a.Rel)
	case AudienceEvent:
		return CanManageEvent(p, a.Event, a.Group, a.Rel)
	}
	return false
}

// AnnouncementsPerDay is how many announcements a leader or host may send
// in a day to one group's or one event's people (R61).
const AnnouncementsPerDay = 5

// WithinAnnounceLimit: admins have no daily limit; everyone else has R61's.
func WithinAnnounceLimit(p *Person, sentToday int) bool {
	return IsAdmin(p) || sentToday < AnnouncementsPerDay
}

// AnnouncementRead is what deciding who may read an announcement needs.
type AnnouncementRead struct {
	Kind     string
	Sent     bool
	Author   bool // the reader wrote it
	Guest    bool // the reader is signed in as a guest
	Member   bool // a current member or leader of its group
	SignedUp bool // Going, Maybe or waiting now on its date, or on a date still to come of its event
	Sees     bool // may see its group, event or date now
	Runs     bool // runs its event
}

// CanReadAnnouncement (R55, R63): its author and admins always; once sent,
// for a group's, its current members and leaders; for an event's or a
// date's, those signed up now and those running it, while they may see it;
// for the church's, every active member. Anyone else reads it as missing.
func CanReadAnnouncement(p *Person, r AnnouncementRead) bool {
	switch {
	case IsAdmin(p) || (p != nil && r.Author):
		return true
	case !r.Sent || (p == nil && !r.Guest):
		return false
	}
	switch r.Kind {
	case AudienceChurch:
		return p != nil && !p.Inactive
	case AudienceGroup:
		return p != nil && r.Member && r.Sees
	case AudienceEvent, AudienceDate:
		return r.Sees && (r.SignedUp || (p != nil && r.Runs))
	}
	return false
}
