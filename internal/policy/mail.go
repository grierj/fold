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
	// Bell is a notice the bell alone shows: it is never emailed (R92).
	Bell Switch = "bell"
)

// SwitchName is what email and the settings page call each switch.
var SwitchName = map[Switch]string{
	GroupUpdates: "group updates", EventUpdates: "event updates", LeaderMessages: "messages from leaders", AdminNotices: "admin notices",
}

// Stream is the mail service's stream an email goes on (R67):
// announcements and reminders on the broadcast stream, the rest on the
// transactional one.
type Stream bool

const (
	Transactional Stream = false
	Broadcast     Stream = true
)

// Mailee is a person as the email choices see them.
type Mailee struct {
	Guest, Admin bool
	Off          map[Switch]bool // the switches they turned off; none means all on
	// Bouncing and Complained are a hard bounce and a spam complaint about
	// the address they have now (DEC-112, DEC-113), until an admin clears it.
	Bouncing, Complained bool
	// BroadcastStopped is their own unsubscribe from the broadcast stream,
	// in their email app (R103), until they turn it back on.
	BroadcastStopped bool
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

// NoMail is why an email does not go to someone; "" is that it goes.
type NoMail string

const (
	Sends       NoMail = ""
	SwitchedOff NoMail = "off" // their switch, or all optional email, is off; or s is not theirs
	Bouncing    NoMail = "bouncing"
	Complained  NoMail = "complained"
	// BroadcastStopped: they unsubscribed from announcements and reminders
	// in their email app (R103).
	BroadcastStopped NoMail = "broadcast"
)

// WhyNoMail decides whether Fold may email m under s, on the stream on,
// now, and says why not: nothing goes to an address that hard bounced, not
// even a sign-in link (DEC-112); nothing goes on the broadcast stream to
// someone who unsubscribed from it (R103); only always-sent email goes to
// one that marked our email as spam (DEC-113); and optional email goes only
// under a switch of theirs that is on. Every sender asks it, through
// MailOn, when the email goes.
func WhyNoMail(s Switch, on Stream, m Mailee) NoMail {
	switch {
	case m.Bouncing:
		return Bouncing
	case on == Broadcast && m.BroadcastStopped:
		return BroadcastStopped
	case s == Always:
		return Sends
	case m.Complained:
		return Complained
	case !slices.Contains(m.Switches(), s) || m.Off[s] || m.Off[AllOptional]:
		return SwitchedOff
	}
	return Sends
}

// MailOn: an email under s, on the stream on, goes to m now (WhyNoMail).
func MailOn(s Switch, on Stream, m Mailee) bool { return WhyNoMail(s, on, m) == Sends }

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
