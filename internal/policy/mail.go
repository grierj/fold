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

// Mailee is a person as the email choices see them.
type Mailee struct {
	Guest, Admin bool
	Off          map[Switch]bool // the switches they turned off; none means all on
	// Bouncing and Complained are a hard bounce and a spam complaint about
	// the address they have now (DEC-112, DEC-113), until an admin clears it.
	Bouncing, Complained bool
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
)

// WhyNoMail decides whether Fold may email m under s now, and says why
// not: nothing goes to an address that hard bounced, not even a sign-in
// link (DEC-112); only always-sent email goes to one that marked our email
// as spam (DEC-113); and optional email goes only under a switch of theirs
// that is on. Every sender asks it, through MailOn, when the email goes.
func WhyNoMail(s Switch, m Mailee) NoMail {
	switch {
	case m.Bouncing:
		return Bouncing
	case s == Always:
		return Sends
	case m.Complained:
		return Complained
	case !slices.Contains(m.Switches(), s) || m.Off[s] || m.Off[AllOptional]:
		return SwitchedOff
	}
	return Sends
}

// MailOn: an email under s goes to m now (WhyNoMail).
func MailOn(s Switch, m Mailee) bool { return WhyNoMail(s, m) == Sends }

// ProviderUnsubscribe is the switch turned off when someone unsubscribes
// through the mail service's own link: the kind of the email they used it
// on, when that email carried its kind and it is one of theirs, and
// otherwise messages from leaders, the kind on the stream where the
// service offers such a link (R67).
func ProviderUnsubscribe(m Mailee, kind Switch) Switch {
	if kind != AllOptional && slices.Contains(m.Switches(), kind) {
		return kind
	}
	return LeaderMessages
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
