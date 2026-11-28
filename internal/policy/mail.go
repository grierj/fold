package policy

import "slices"

// Email choices (DEC-115, R56, R57). A Switch is a kind of optional email a
// person can turn off; Always is mail that has none.
type Switch string

const (
	Always         Switch = "always" // account mail, and the event mail of R59 and R62
	GroupUpdates   Switch = "group"
	EventUpdates   Switch = "event"
	LeaderMessages Switch = "leaders" // announcements (DEC-119)
	AdminNotices   Switch = "admin"
	// AllOptional is "Turn off all optional email". Each switch keeps its
	// own choice under it.
	AllOptional Switch = "all"
)

// SwitchName is what email and the settings page call each switch.
var SwitchName = map[Switch]string{
	GroupUpdates: "group updates", EventUpdates: "event updates", LeaderMessages: "messages from leaders", AdminNotices: "admin notices",
}

// Mailee is a person as the email choices see them.
type Mailee struct {
	Guest, Admin bool
	Off          map[Switch]bool // the switches they turned off; none means all on
}

// Switches are the kinds a person can turn off, in the settings page's
// order: a guest has only event updates and messages from leaders (R57),
// and only an admin gets admin notices.
func (m Mailee) Switches() []Switch {
	switch {
	case m.Guest:
		return []Switch{EventUpdates, LeaderMessages}
	case m.Admin:
		return []Switch{GroupUpdates, EventUpdates, LeaderMessages, AdminNotices}
	}
	return []Switch{GroupUpdates, EventUpdates, LeaderMessages}
}

// MailOn: an email under s goes to m when it is always sent, or when s is
// one of their switches and neither it nor all optional email is off.
func MailOn(s Switch, m Mailee) bool {
	return s == Always || (slices.Contains(m.Switches(), s) && !m.Off[s] && !m.Off[AllOptional])
}

// MayChoose: a person sets one of their own switches, or all optional
// email, on or off.
func MayChoose(m Mailee, s Switch) bool {
	return s == AllOptional || slices.Contains(m.Switches(), s)
}

// Unsubscribe is what an unsubscribe link knows, read when it is opened.
type Unsubscribe struct {
	Found    bool
	Status   string // its person's account: active, guest, or anything else
	Admin    bool
	Upcoming bool // they are Going, Maybe or waiting on a date that has not ended
	Switch   Switch
}

// UnsubscribeWorks: a link turns off its one kind while its person is
// active, or is a guest with a date still to come, and the kind is still
// one of theirs. Anything else answers as a link never made (DEC-114).
func UnsubscribeWorks(u Unsubscribe) bool {
	m := Mailee{Guest: u.Status == "guest", Admin: u.Admin}
	live := u.Status == "active" || (m.Guest && u.Upcoming)
	return u.Found && live && slices.Contains(m.Switches(), u.Switch)
}
