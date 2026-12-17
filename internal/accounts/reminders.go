package accounts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"fold/internal/clock"
	"fold/internal/events"
	"fold/internal/mail"
	"fold/internal/notices"
	"fold/internal/policy"
	"fold/internal/remind"
	"fold/internal/settings"
	"fold/internal/signups"
	"fold/internal/write"
)

// SendReminder emails one person a date's reminder or waitlist note
// (remind.JobMail), asking again when it goes whether their switch is on, they
// may see the date, and what they answered. One not sent, or refused for good,
// takes its unsubscribe link with it.
func (m *Mailer) SendReminder(ctx context.Context, j write.Job) error {
	var sec remind.Secret
	if json.Unmarshal(j.Secret, &sec) != nil || sec.Unsubscribe == "" {
		return write.Permanent(errors.New("the reminder's links are gone"))
	}
	now := m.Clock.Now()
	var r remind.Mail
	var sw policy.Switch
	var goes bool
	var s settings.Settings
	err := m.Reader.Read(ctx, func(q *sql.Tx) error {
		var err error
		if r, goes, err = remind.ForMail(ctx, q, j.Ref, now); err != nil || !goes {
			return err
		}
		if sw, goes, err = notices.OptionalFor(ctx, q, sec.Unsubscribe, policy.Broadcast); err != nil || !goes {
			return err
		}
		s, err = settings.Load(ctx, q)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil // recorded already: a second run of this job
	}
	if err != nil {
		return err
	}
	if goes {
		e := reminderEmail(m.SiteURL, s, r, sec.Manage, now)
		e.Optional = m.optionalFoot(s, sw, sec.Unsubscribe)
		if goes, err = m.send(ctx, s, r.To, e); err != nil {
			if write.IsPermanent(err) {
				err = errors.Join(err, m.Exec.Run(ctx, write.System(), notices.ForgetUnsubscribe{Token: sec.Unsubscribe}))
			}
			return err
		}
	}
	if !goes {
		if err := m.Exec.Run(ctx, write.System(), remind.Delivered{ID: j.Ref, State: "off"}); err != nil {
			return err
		}
		return m.Exec.Run(ctx, write.System(), notices.ForgetUnsubscribe{Token: sec.Unsubscribe})
	}
	m.recordSent(ctx, remind.Delivered{ID: j.Ref, State: "sent"})
	return nil
}

// reminderEmail words a reminder or waitlist note for its one reader: the date
// in their own zone, naming the event's when it differs; the place and its map;
// the video link only for Going and Maybe; and the date's page, or for a guest a
// manage link to cancel in one step. It names nobody else and counts nothing. It
// goes on the broadcast stream.
func reminderEmail(site string, s settings.Settings, r remind.Mail, manage string, now time.Time) mail.Email {
	church := s[settings.ChurchName]
	loc := zoneOr(r.Event.Zone, time.UTC)
	if l, err := clock.LoadZone(r.Zone); err == nil {
		loc = l
	} else if !r.Guest {
		loc = zoneOr(s[settings.ChurchZone], loc)
	}
	t := r.Date.StartsAt.In(loc)
	at, quoted := " at "+t.Format("3:04 pm"), "“"+r.Event.Title+"”"
	when := t.Format("Monday, January 2") + at
	var b body
	subject := "Reminder: "
	switch {
	case r.Kind == policy.ReminderWaiting:
		subject = "Still on the waitlist: "
		if policy.CanPromote(true, false, r.Date.StartsAt, now) {
			b.line(quoted + " on " + when + " is full, and you're still on the waitlist, number " + strconv.Itoa(r.Place) + ".")
			b.line("We'll email you if you get a seat. " + events.WaitlistRule)
		} else {
			b.line("You're still on the waitlist for " + quoted + " on " + when + ".")
			b.line(events.LateWaitlistRule)
		}
	case r.Kind == policy.ReminderSignup:
		b.line("A reminder about what you signed up to bring for " + quoted + " on " + when + ".")
	case r.Answer == policy.AnswerMaybe:
		b.line("You said maybe to " + quoted + " on " + when + ". We hope you can make it.")
	default:
		b.line("You're going to " + quoted + " on " + when + ". See you there!")
	}
	b.signups(r.Claims)
	if loc.String() != r.Event.Zone {
		b.line("This event keeps " + events.ZoneCity(r.Event.Zone) + " time. The time here is " + events.ZoneCity(loc.String()) + " time.")
	}
	if place := r.Date.EffectivePlace(r.Event); place != "" {
		if maps := events.MapsLink(place); maps != "" {
			b.link("Where: "+place, "Open in maps", maps)
		} else {
			b.line("Where: " + place)
		}
	}
	if r.Event.VideoURL != "" && policy.CanSeeVideo(false, r.Answer) {
		b.link("Joining online?", "Join the video call", r.Event.VideoURL)
	}
	e := mail.Email{Church: church, Subject: subject + r.Event.Title + ", " + t.Format("Mon, Jan 2") + at, Body: b.paras, Plain: b.plain,
		Footer: footer(church), ReplyTo: s[settings.ReplyTo], Broadcast: true,
		Button: &mail.Button{Label: "See the date", URL: site + "/dates/" + r.Date.UID},
		After:  []string{"Plans changed? You can change your answer on the date's page."}}
	if len(r.Claims) > 0 {
		e.After = []string{"Plans changed? You can update your sign-ups on the date page."}
	}
	switch {
	case r.Guest && manage != "" && len(r.Claims) > 0:
		e.Button = &mail.Button{Label: "Manage your sign-ups", URL: site + "/g/" + manage}
		e.After = []string{"Plans changed? You can remove an item using this link."}
	case r.Guest && manage != "":
		e.Button = &mail.Button{Label: "See or cancel your RSVP", URL: site + "/g/" + manage}
		e.After = []string{"Plans changed? The button lets you cancel in one step."}
	case r.Guest:
		e.After = []string{"Plans changed? Sign in with this email address to cancel."}
	}
	return e
}

// body is an email's own paragraphs, with links, and its text part, which
// shows each link's raw address.
type body struct {
	paras []mail.Paragraph
	plain string
}

func (b *body) add(p mail.Paragraph, text string) {
	b.paras = append(b.paras, p)
	if b.plain != "" {
		b.plain += "\n\n"
	}
	b.plain += text
}

func (b *body) signups(claims []signups.Mine) {
	if len(claims) == 0 {
		return
	}
	b.line("You signed up to bring:")
	for _, c := range claims {
		item := c.SlotTitle
		if c.Quantity > 1 {
			item += " ×" + strconv.Itoa(c.Quantity)
		}
		if c.Note != "" {
			item += " — " + c.Note
		}
		b.line(item)
	}
}

func (b *body) line(text string) { b.add(mail.Paragraph{{Text: text}}, text) }

func (b *body) link(text, label, url string) {
	b.add(mail.Paragraph{{Text: text}, {Text: label, URL: url, Break: true}}, text+"\n"+label+": "+url)
}

func zoneOr(name string, or *time.Location) *time.Location {
	if loc, err := clock.LoadZone(name); err == nil {
		return loc
	}
	return or
}

// optionalFoot is the foot of an optional email under sw, with its unsubscribe
// link and the church's mailing address.
func (m *Mailer) optionalFoot(s settings.Settings, sw policy.Switch, token string) *mail.Optional {
	name := policy.SwitchName[sw]
	return &mail.Optional{Kind: string(sw), Why: "You're getting this because " + name + " are on in your email settings.",
		Off: "Turn off " + name, Unsubscribe: m.SiteURL + "/u/" + token, Settings: m.SiteURL + "/email", Address: s[settings.MailingAddress]}
}
