package accounts

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"fold/internal/announce"
	"fold/internal/brand"
	"fold/internal/clock"
	"fold/internal/db"
	"fold/internal/events"
	"fold/internal/keys"
	"fold/internal/mail"
	"fold/internal/notices"
	"fold/internal/policy"
	"fold/internal/remind"
	"fold/internal/settings"
	"fold/internal/write"
)

// Mailer sends the account emails. The words are written here, when the job
// runs, from the job's kind and ids.
type Mailer struct {
	Exec    *write.Executor
	Log     *slog.Logger
	Reader  *db.Reader
	Keys    *keys.Keys
	SiteURL string
	Outbox  *mail.Outbox
	Dev     bool
	Clock   interface{ Now() time.Time }
	// PostmarkAPI is Postmark's root for its API beyond sending; "" is
	// Postmark's own. Tests point it at a fake.
	PostmarkAPI string
}

func (m *Mailer) Register(r *write.Runner) {
	r.Handle(JobLinkMail, m.SendLink)
	r.Handle(JobApprovedMail, m.SendLink)
	r.Handle(JobWelcomeMail, m.SendWelcome)
	r.Handle(JobInvitationMail, m.SendInvitation)
	r.Handle(JobAccountExists, m.toPerson(existsEmail))
	r.Handle(JobRequestReceived, m.toPerson(receivedEmail))
	r.Handle(JobTeenRequest, m.sendTeenRequest)
	r.Handle(notices.JobMail, m.SendNotice)
	r.Handle(notices.JobOptionalMail, m.SendNotice)
	r.Handle(JobGuestConfirm, m.SendGuestConfirm)
	r.Handle(JobGuestGoing, m.SendGuestGoing)
	r.Handle(announce.JobMember, m.sendMemberMessage)
	r.Handle(announce.JobMail, m.SendAnnouncement)
	r.Handle(announce.JobTest, m.SendAnnouncementTest)
	r.Handle(remind.JobMail, m.SendReminder)
	r.Handle(JobEmailCurrent, m.SendEmailChange)
	r.Handle(JobEmailNew, m.SendEmailChange)
	r.Handle(JobEmailChanged, m.SendEmailChange)
	r.Handle(JobEmailChangedFeedOff, m.SendEmailChange)
	r.Handle(JobEmailTaken, m.toPerson(takenEmail))
	r.Handle(JobErasedMail, m.SendErased)
	r.Handle(notices.JobAuditMail, m.SendAuditMail)
	r.Handle(notices.JobBroadcastOn, m.LiftBroadcastStop)
}

// guestWhen words a date for a guest's email in the event's own zone:
// "Tuesday, December 8 at 7:00 pm (Boise time)". A guest has no zone.
func guestWhen(d events.Row, e events.Event) string {
	loc, err := clock.LoadZone(e.Zone)
	if err != nil {
		loc = time.UTC
	}
	t := d.StartsAt.In(loc)
	return t.Format("Monday, January 2") + " at " + t.Format("3:04 pm") + " (" + events.ZoneCity(e.Zone) + " time)"
}

// SendGuestConfirm emails a guest's confirm link (JobGuestConfirm). Its
// address is unproven, so nothing the asker typed is in it: only the
// church, the event and the date. A link since replaced, used or expired,
// or a date no longer open to guests, sends nothing.
func (m *Mailer) SendGuestConfirm(ctx context.Context, j write.Job) error {
	if j.Secret == nil {
		return write.Permanent(errors.New("the link's token is gone"))
	}
	var to, what string
	var send, limited, signup bool
	var s settings.Settings
	err := m.Reader.Read(ctx, func(q *sql.Tx) error {
		var sealed []byte
		var dateUID string
		var expires int64
		var cancelled sql.NullInt64
		err := q.QueryRowContext(ctx, `SELECT l.sealed, l.expires_at, l.cancelled_at, d.uid FROM links l JOIN dates d ON d.id = l.date_id
			WHERE l.id = ? AND l.purpose = 'guest'`, j.Ref).Scan(&sealed, &expires, &cancelled, &dateUID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		g, err := openGuest(m.Keys, sealed)
		if err != nil || cancelled.Valid || !m.Clock.Now().Before(time.Unix(expires, 0)) {
			return nil
		}
		d, e, err := events.DateByUID(ctx, q, dateUID)
		if err != nil {
			return err
		}
		_, _, _, open, err := dateFacts(ctx, q, d, e, m.Clock.Now())
		if err != nil || !open {
			return err
		}
		signup = g.SlotUID != ""
		limited = d.Seats(e) > 0 && (!signup || g.AlsoGoing)
		to, what, send = g.Email, "\u201c"+e.Title+"\u201d on "+guestWhen(d, e), true
		s, err = settings.Load(ctx, q)
		return err
	})
	if err != nil || !send {
		return err
	}
	church := s[settings.ChurchName]
	request, label := "RSVP to ", "RSVP"
	if signup {
		request, label = "sign up for ", "sign-up"
	}
	instruction := "Use the link below to confirm your " + label + "."
	if signup {
		instruction += " If the spot has filled, you can choose another item on the list."
	}
	if limited {
		instruction += " If the event is full when you confirm, you'll join the waitlist."
	}
	return m.sendRequired(ctx, s, to, mail.Email{Church: church, Subject: "Confirm your " + label + " at " + church, Footer: footer(church),
		Before: []string{"Someone, probably you, asked to " + request + what + " at " + church + ".", instruction},
		Button: &mail.Button{Label: "Confirm my " + label, URL: m.SiteURL + "/l/" + string(j.Secret)},
		After: []string{"The link works once, within 24 hours.",
			"If you didn't ask, you can ignore this message. What was typed is erased within a day."}})
}

// SendGuestGoing emails the manage link after a confirm (JobGuestGoing), saying
// what the person signed up for and where their RSVP stands.
func (m *Mailer) SendGuestGoing(ctx context.Context, j write.Job) error {
	if j.Secret == nil {
		return write.Permanent(errors.New("the link's token is gone"))
	}
	var to, what string
	var mg Manage
	var s settings.Settings
	err := m.Reader.Read(ctx, func(q *sql.Tx) error {
		var err error
		if mg, err = LookUpManage(ctx, q, string(j.Secret), m.Clock.Now()); err != nil || !mg.Works {
			return err
		}
		if err := q.QueryRowContext(ctx, `SELECT email FROM people WHERE id = ?`, mg.PersonID).Scan(&to); err != nil {
			return err
		}
		what = "\u201c" + mg.Event.Title + "\u201d on " + guestWhen(mg.Date, mg.Event)
		s, err = settings.Load(ctx, q)
		return err
	})
	if err != nil || !mg.Works {
		return err
	}
	church := s[settings.ChurchName]
	var b body
	subject, button := "You're going", "See or cancel your RSVP"
	if mg.Answer == policy.AnswerWaiting {
		subject = "You're on the waitlist"
		b.line(what + " — you're on the waitlist.")
		switch {
		case mg.Date.Cancelled():
			b.line("This date is cancelled.")
		case policy.CanPromote(true, false, mg.Date.StartsAt, m.Clock.Now()):
			b.line("We'll email you if you get a seat. " + events.WaitlistRule)
		case mg.guest:
			b.line(events.LateWaitlistRule + " Use your RSVP link to check for a seat.")
		default:
			b.link(events.LateWaitlistRule+" Sign in to claim a seat on the date page.", "Check for a seat", m.SiteURL+"/dates/"+mg.Date.UID)
		}
	} else if mg.Answer == policy.AnswerGoing {
		b.line("You're going to " + what + ". See you there!")
	} else {
		subject = "Your sign-up"
		b.line("Thanks for signing up for " + what + ".")
	}
	if len(mg.Claims) > 0 {
		button = "Manage your sign-ups"
		b.signups(mg.Claims)
	}
	return m.sendRequired(ctx, s, to, mail.Email{Church: church, Subject: subject + " at " + church, Footer: footer(church),
		Body: b.paras, Plain: b.plain,
		Button: &mail.Button{Label: button, URL: m.SiteURL + "/g/" + string(j.Secret)},
		After:  []string{"Keep this email: the button works until you cancel or the date is over."}})
}

// send writes one email through the church's mail settings, when Fold may email
// its address now under the email's own kind, on the stream it goes on
// (notices.MayEmail): a hard bounce stops everything to it, a spam complaint
// everything optional, and the person's own unsubscribe from the broadcast
// stream everything on it. Every email goes through here, so none can skip the
// question. It reports whether the email went.
func (m *Mailer) send(ctx context.Context, s settings.Settings, to string, e mail.Email) (bool, error) {
	kind := policy.Always
	if e.Optional != nil {
		kind = policy.Switch(e.Optional.Kind)
	}
	var may bool
	if err := m.Reader.Read(ctx, func(q *sql.Tx) error {
		var err error
		may, err = notices.MayEmail(ctx, q, to, kind, policy.Stream(e.Broadcast))
		return err
	}); err != nil || !may {
		return false, err
	}
	sender, err := s.Sender(m.Keys, m.Outbox, m.Dev)
	if err != nil {
		return false, err
	}
	if e.Accent == "" {
		e.Accent = settings.PaletteFor(s).Primary
	}
	msg, err := e.Message(m.SiteURL, to)
	if err != nil {
		return false, err
	}
	if _, err := sender.Send(ctx, msg); err != nil {
		if mail.IsPermanent(err) {
			return false, write.Permanent(err)
		}
		return false, err
	}
	return true, nil
}

// sendRequired is send for an email with nothing to record when it does
// not go.
func (m *Mailer) sendRequired(ctx context.Context, s settings.Settings, to string, e mail.Email) error {
	_, err := m.send(ctx, s, to, e)
	return err
}

func footer(church string) string {
	return fmt.Sprintf("Sent by %s, powered by %s.", church, brand.Name)
}

// sentLink is what a link's email needs, read when it is sent.
type sentLink struct {
	purpose, to string
	personID    int64
	s           settings.Settings
}

// liveLink reads a link's email inside q; ok is false for one replaced,
// used, expired or gone, which sends nothing.
func (m *Mailer) liveLink(ctx context.Context, q *sql.Tx, id int64) (sentLink, bool, error) {
	var l sentLink
	var expires int64
	var used, cancelled sql.NullInt64
	err := q.QueryRowContext(ctx, `SELECT l.purpose, l.expires_at, l.used_at, l.cancelled_at, p.email, p.id
		FROM links l JOIN people p ON p.id = l.person_id WHERE l.id = ?`, id).
		Scan(&l.purpose, &expires, &used, &cancelled, &l.to, &l.personID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (used.Valid || cancelled.Valid || !m.Clock.Now().Before(time.Unix(expires, 0)))) {
		return l, false, nil
	}
	if err != nil {
		return l, false, err
	}
	l.s, err = settings.Load(ctx, q)
	return l, err == nil, err
}

// SendLink emails a link (JobLinkMail, JobApprovedMail).
func (m *Mailer) SendLink(ctx context.Context, j write.Job) error {
	if j.Secret == nil {
		return write.Permanent(errors.New("the link's token is gone"))
	}
	var l sentLink
	var ok bool
	err := m.Reader.Read(ctx, func(q *sql.Tx) error {
		var err error
		l, ok, err = m.liveLink(ctx, q, j.Ref)
		return err
	})
	if err != nil || !ok {
		return err
	}
	token, code, _ := strings.Cut(string(j.Secret), "\n")
	church, url := l.s[settings.ChurchName], m.SiteURL+"/l/"+token
	e := linkEmail(l.purpose, church, url, code)
	if j.Kind == JobApprovedMail {
		e = approvedEmail(church, url, m.SiteURL, code)
	}
	return m.sendRequired(ctx, l.s, l.to, e)
}

// SendWelcome emails an imported person their one welcome (JobWelcomeMail),
// naming the groups the import put them in that they are still in.
func (m *Mailer) SendWelcome(ctx context.Context, j write.Job) error {
	var w welcomeJob
	if err := json.Unmarshal(j.Secret, &w); err != nil || !ValidTokenShape(w.Token) {
		return write.Permanent(errors.New("the welcome's token is gone"))
	}
	var l sentLink
	var ok bool
	var names []string
	err := m.Reader.Read(ctx, func(q *sql.Tx) error {
		var err error
		if l, ok, err = m.liveLink(ctx, q, j.Ref); err != nil || !ok {
			return err
		}
		for _, id := range w.Groups {
			var name string
			err := q.QueryRowContext(ctx, `SELECT g.name FROM groups g JOIN memberships m ON m.group_id = g.id
				WHERE g.id = ? AND g.status = 'active' AND m.person_id = ? AND m.state = 'active'`, id, l.personID).Scan(&name)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			names = append(names, name)
		}
		return nil
	})
	if err != nil || !ok {
		return err
	}
	church := l.s[settings.ChurchName]
	return m.sendRequired(ctx, l.s, l.to, welcomeEmail(church, m.SiteURL+"/l/"+w.Token, m.SiteURL, names))
}

// toPerson is a handler for an email to a person, by id, whatever their
// status, worded by f. A person who is gone is nothing to send.
func (m *Mailer) toPerson(f func(church, site string) mail.Email) write.Handler {
	return func(ctx context.Context, j write.Job) error {
		var to string
		var teenWaiting bool
		var s settings.Settings
		err := m.Reader.Read(ctx, func(q *sql.Tx) error {
			if err := q.QueryRowContext(ctx, `SELECT email, status = 'pending' AND teen_birth_date IS NOT NULL FROM people WHERE id = ? AND status <> 'erased'`, j.Ref).Scan(&to, &teenWaiting); err != nil {
				return err
			}
			var err error
			s, err = settings.Load(ctx, q)
			return err
		})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		message := f(s[settings.ChurchName], m.SiteURL)
		if j.Kind == JobRequestReceived && teenWaiting {
			message.Before = []string{"Your account needs permission from your parent or guardian and a church administrator before you can sign in. Please contact the church office if you need help."}
		}
		return m.sendRequired(ctx, s, to, message)
	}
}

// SendNotice emails a notice to its person, worded when sent and through
// the same visibility rules as the bell. A notice that no longer reads (its
// subject declined, say) sends nothing, nor does an optional one whose
// switch its person turned off since it was queued. An optional email that
// is not sent, or is refused for good, takes its unsubscribe link with it.
func (m *Mailer) SendNotice(ctx context.Context, j write.Job) error {
	optional := j.Kind == notices.JobOptionalMail
	if optional && j.Secret == nil {
		return write.Permanent(errors.New("the unsubscribe link's token is gone"))
	}
	var n notices.Notice
	var to string
	var sw policy.Switch
	var s settings.Settings
	err := m.Reader.Read(ctx, func(q *sql.Tx) error {
		var err error
		if n, to, err = notices.ForMail(ctx, q, j.Ref, m.Clock.Now()); err != nil {
			return err
		}
		if optional {
			var on bool
			if sw, on, err = notices.OptionalFor(ctx, q, string(j.Secret), policy.Transactional); err != nil || !on {
				return cmp.Or(err, notices.ErrGone)
			}
		}
		s, err = settings.Load(ctx, q)
		return err
	})
	if errors.Is(err, notices.ErrGone) {
		if optional {
			return m.Exec.Run(ctx, write.System(), notices.ForgetUnsubscribe{Token: string(j.Secret)})
		}
		return nil
	}
	if err != nil {
		return err
	}
	church := s[settings.ChurchName]
	e := mail.Email{Church: church, Subject: n.Subject + " at " + church, Footer: footer(church), Before: []string{n.Text},
		Button: &mail.Button{Label: "Open " + church, URL: m.SiteURL + n.Href}}
	switch {
	case optional:
		e.Optional = m.optionalFoot(s, sw, string(j.Secret))
	case j.Secret != nil:
		e.Button = &mail.Button{Label: "See your answer", URL: m.SiteURL + "/g/" + string(j.Secret)}
	}
	sent, err := m.send(ctx, s, to, e)
	if optional && ((err == nil && !sent) || write.IsPermanent(err)) {
		err = errors.Join(err, m.Exec.Run(ctx, write.System(), notices.ForgetUnsubscribe{Token: string(j.Secret)}))
	}
	return err
}

// errNotSent is an email the site may not send to its address now.
var errNotSent = errors.New("the address is stopped")

// SendAuditMail emails an admin, a leader or the church office about a request
// to open the audit log (notices.JobAuditMail), whatever their choices. One that
// cannot go to its address fails, so a lone admin's request is never released on
// an email that did not go.
func (m *Mailer) SendAuditMail(ctx context.Context, j write.Job) error {
	var a notices.AuditMail
	if err := json.Unmarshal(j.Secret, &a); err != nil {
		return write.Permanent(errors.New("who it is for is gone"))
	}
	to, admin := a.Office, false
	var n notices.Notice
	var s settings.Settings
	err := m.Reader.Read(ctx, func(q *sql.Tx) error {
		if a.Person != 0 {
			var status string
			if err := q.QueryRowContext(ctx, `SELECT email, status, is_admin FROM people WHERE id = ?`, a.Person).Scan(&to, &status, &admin); err != nil {
				return err
			}
			if status != "active" {
				to = ""
			}
		}
		var err error
		if n, err = notices.AuditWords(ctx, q, j.Ref, a.What); err != nil {
			return err
		}
		s, err = settings.Load(ctx, q)
		return err
	})
	if err != nil || to == "" {
		return cmp.Or(err, write.Permanent(errNotSent))
	}
	church := s[settings.ChurchName]
	e := mail.Email{Church: church, Subject: n.Subject + " at " + church, Footer: footer(church), Before: []string{n.Text}}
	if admin {
		e.Button = &mail.Button{Label: "See the request", URL: m.SiteURL + n.Href}
	}
	sent, err := m.send(ctx, s, to, e)
	if err == nil && !sent {
		err = write.Permanent(errNotSent)
	}
	return err
}

// announcement is an announcement's email: From "author via church" on the
// church's address, Reply-To where the church's replies go or else its own
// address, on the broadcast stream. The author's own address is never in it.
func announcement(s settings.Settings, author, subject, body string) mail.Email {
	church := s[settings.ChurchName]
	from := []rune(author + " via " + church)
	return mail.Email{Church: church, From: string(from[:min(len(from), 200)]), Subject: subject, Body: mail.Paragraphs(body), Plain: body,
		Footer: footer(church), ReplyTo: cmp.Or(s[settings.ReplyTo], s[settings.MailFrom]), Broadcast: true}
}

// SendAnnouncement emails one recipient (announce.JobMail), reading again
// whether their switch is on and they may still read it. One not sent, or
// refused for good, takes its unsubscribe link with it; one whose job gives up
// counts as failed, for Try again.
func (m *Mailer) SendAnnouncement(ctx context.Context, j write.Job) error {
	if j.Secret == nil {
		return write.Permanent(errors.New("the unsubscribe link's token is gone"))
	}
	token := string(j.Secret)
	var a announce.Mail
	var sw policy.Switch
	var on bool
	var s settings.Settings
	err := m.Reader.Read(ctx, func(q *sql.Tx) error {
		var err error
		if a, err = announce.ForMail(ctx, q, j.Ref); err != nil {
			return err
		}
		if sw, on, err = notices.OptionalFor(ctx, q, token, policy.Broadcast); err != nil || !on {
			return err
		}
		// Still one of its people, who may read it now.
		if on, err = announce.ReadableBy(ctx, q, a.UID, a.PersonID, m.Clock.Now()); err != nil {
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
	if on {
		e := announcement(s, a.Author, a.Subject, a.Body)
		e.Optional = m.optionalFoot(s, sw, token)
		if on, err = m.send(ctx, s, a.To, e); err != nil {
			if write.IsPermanent(err) {
				err = errors.Join(err, m.Exec.Run(ctx, write.System(), notices.ForgetUnsubscribe{Token: token}))
			}
			return err
		}
	}
	if !on {
		if err := m.Exec.Run(ctx, write.System(), announce.Delivered{ID: j.Ref, State: "off"}); err != nil {
			return err
		}
		return m.Exec.Run(ctx, write.System(), notices.ForgetUnsubscribe{Token: token})
	}
	m.recordSent(ctx, announce.Delivered{ID: j.Ref, State: "sent"})
	return nil
}

// SendAnnouncementTest emails an author the test of their announcement.
func (m *Mailer) SendAnnouncementTest(ctx context.Context, j write.Job) error {
	var w announce.TestWords
	if err := json.Unmarshal(j.Secret, &w); err != nil {
		return write.Permanent(errors.New("the test's words are gone"))
	}
	var to, name string
	var s settings.Settings
	err := m.Reader.Read(ctx, func(q *sql.Tx) error {
		if err := q.QueryRowContext(ctx, `SELECT email, name FROM people WHERE id = ? AND status = 'active'`, j.Ref).Scan(&to, &name); err != nil {
			return err
		}
		var err error
		s, err = settings.Load(ctx, q)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	e := announcement(s, name, "Test: "+w.Subject, w.Body)
	e.Broadcast = false // a test to its author alone, without the foot only real recipients get
	e.After = []string{"This is a test, sent only to you. The people it goes to also get a line saying why they got it, and a link to turn these emails off."}
	return m.sendRequired(ctx, s, to, e)
}

func linkEmail(purpose, church, url, code string) mail.Email {
	switch purpose {
	case "setup":
		return mail.Email{Church: church, Subject: "Finish setting up " + church, Footer: footer(church),
			Before: []string{
				"This is the test message from your new site, so your mail settings work.",
				"Press the button to finish setup. You will be signed in as the first administrator.",
			},
			Button: &mail.Button{Label: "Finish setup", URL: url},
			After: []string{
				"The button works once, within 24 hours.",
				"If you did not set up a site, you can ignore this message.",
			}}
	default:
		after := []string{}
		if len(code) == 6 {
			after = append(after, "Signing in on another device? Enter this 6-digit code on the page instead: "+code[:3]+" "+code[3:]+" (works for 15 minutes).")
		}
		after = append(after,
			"The link works once, within 24 hours. Asking for another link cancels this one.",
			"If you did not ask to sign in, you can ignore this message. Nobody can sign in without it.",
		)
		return mail.Email{Church: church, Subject: "Your sign-in link for " + church, Footer: footer(church),
			Before: []string{"Press the button to sign in."},
			Button: &mail.Button{Label: "Sign in", URL: url},
			After:  after}
	}
}

func approvedEmail(church, url, site, code string) mail.Email {
	after := []string{}
	if len(code) == 6 {
		after = append(after, "Signing in on another device? Enter this 6-digit code at "+site+"/signin instead: "+code[:3]+" "+code[3:]+" (works for 15 minutes).")
	}
	after = append(after, "The button works once, within 24 hours. After that, ask for a new sign-in link at "+site+"/signin.")
	return mail.Email{Church: church, Subject: "Your account at " + church + " is ready", Footer: footer(church),
		Before: []string{"Good news: an administrator approved your account. Press the button to sign in."},
		Button: &mail.Button{Label: "Sign in", URL: url},
		After:  after}
}

// welcomeEmail is an imported person's one welcome, naming their groups. It
// names no person, so no name typed into a spreadsheet reaches its headers or
// its words.
func welcomeEmail(church, url, site string, groups []string) mail.Email {
	before := []string{"An administrator at " + church + " made you a member of the site " + church + " uses for its small groups and what's coming up."}
	if len(groups) > 0 {
		quoted := make([]string, len(groups))
		for i, g := range groups {
			quoted[i] = "\u201c" + g + "\u201d"
		}
		list := quoted[len(quoted)-1]
		if len(quoted) > 1 {
			list = strings.Join(quoted[:len(quoted)-1], ", ") + " and " + list
		}
		before = append(before, "You're in "+list+". If a group isn't for you, you can leave it from its page.")
	}
	return mail.Email{Church: church, Subject: "Welcome to " + church, Footer: footer(church),
		Before: append(before, "Press the button to sign in."),
		Button: &mail.Button{Label: "Sign in", URL: url},
		After: []string{
			"The button works once, within 24 hours. After that, ask for a new sign-in link at " + site + "/signin.",
			"If you don't know " + church + ", you can ignore this message.",
		}}
}

func existsEmail(church, site string) mail.Email {
	return mail.Email{Church: church, Subject: "You already have an account at " + church, Footer: footer(church),
		Before: []string{"Someone, probably you, asked for a new account with this address. You already have one, so nothing changed."},
		Button: &mail.Button{Label: "Sign in", URL: site + "/signin"},
		After:  []string{"If it wasn't you, you can ignore this message."}}
}

// SendErased tells someone an admin deleted their account, at the address the
// job keeps sealed, since their row no longer has it.
func (m *Mailer) SendErased(ctx context.Context, j write.Job) error {
	if j.Secret == nil {
		return write.Permanent(errors.New("the address is gone"))
	}
	var s settings.Settings
	if err := m.Reader.Read(ctx, func(q *sql.Tx) error {
		var err error
		s, err = settings.Load(ctx, q)
		return err
	}); err != nil {
		return err
	}
	church := s[settings.ChurchName]
	return m.sendRequired(ctx, s, string(j.Secret), mail.Email{Church: church, Subject: "Your account at " + church + " was deleted", Footer: footer(church),
		Before: []string{"Your account at " + church + " was deleted by an admin."}})
}

func receivedEmail(church, _ string) mail.Email {
	return mail.Email{Church: church, Subject: "We got your request for an account at " + church, Footer: footer(church),
		Before: []string{"Thanks for asking. An administrator will look at your request, and you'll get an email when your account is ready."},
		After:  []string{"If you didn't ask for an account, you can ignore this message."}}
}

// SendInvitation emails an invitation (JobInvitationMail), worded when sent
// from the inviter's and the group's current names. An invitation since
// replaced, answered or expired sends nothing.
func (m *Mailer) SendInvitation(ctx context.Context, j write.Job) error {
	if j.Secret == nil {
		return write.Permanent(errors.New("the invitation's token is gone"))
	}
	var v Invitation
	var to string
	var ok bool
	var s settings.Settings
	err := m.Reader.Read(ctx, func(q *sql.Tx) error {
		var err error
		if v, ok, err = InvitationForToken(ctx, q, string(j.Secret), m.Clock.Now()); err != nil || !ok {
			return err
		}
		if err := q.QueryRowContext(ctx, `SELECT email FROM invitations WHERE id = ?`, j.Ref).Scan(&to); err != nil {
			return err
		}
		s, err = settings.Load(ctx, q)
		return err
	})
	if err != nil {
		return err
	}
	if !ok || !v.Open {
		return nil
	}
	church := s[settings.ChurchName]
	what := church + "'s groups"
	if v.GroupName != "" {
		what = "\u201c" + v.GroupName + "\u201d at " + church
	}
	return m.sendRequired(ctx, s, to, mail.Email{Church: church, Subject: v.Inviter + " invited you to " + what, Footer: footer(church),
		Before: []string{
			v.Inviter + " invited you to " + what + ". " + church + " uses this site for its small groups and what's coming up.",
			"Press the button to accept. You won't need an administrator's approval.",
		},
		Button: &mail.Button{Label: "Accept the invitation", URL: m.SiteURL + "/invite/" + string(j.Secret)},
		After: []string{
			"The link works for 24 hours. If you don't know " + v.Inviter + ", you can ignore this message.",
		}})
}

// The provider already accepted the message. A bookkeeping failure must
// be visible to the operator without retrying delivery.
func (m *Mailer) recordSent(ctx context.Context, c write.Command) {
	if err := m.Exec.Run(ctx, write.System(), c); err != nil {
		log := m.Log
		if log == nil {
			log = slog.Default()
		}
		log.Error("could not record sent mail", "action", c.Action(), "err", err)
	}
}
