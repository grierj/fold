// Package notices is the bell. A notice stores a kind and ids, written in the
// same transaction as the change; its words are written when it is read, through
// the same visibility rules as any page, so a notice can never carry an address
// or a phone number.
package notices

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"fold/internal/db"
	"fold/internal/keys"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/write"
)

// Kinds. Each has a wording in word below.
const (
	GuardianConsent       = "teen.guardian_consent"
	AccountRequested      = "account.requested" // to every admin; subject: the person asking
	GroupInvitationReview = "member.invitation_review"
	GroupRequested        = "group.requested" // to every admin; actor: who asked; group
	GroupApproved         = "group.approved"  // to the group's leaders
	GroupRejected         = "group.rejected"  // to the group's leaders
	GroupDeleted          = "group.deleted"   // to the group's members
	MemberAdded           = "member.added"    // to the person a leader added
	MemberImported        = "member.imported" // to the person an import added to a group: the bell alone
	MadeLeader            = "member.leader"   // to the person made a leader
	Invited               = "member.invited"  // to the person invited; actor: who invited; group, if any
	EventOpened           = "event.opened"    // to a group's other leaders and the admins; actor; event, and date if one date
	RoomQueue             = "room.queue"
	RoomApproved          = "room.approved"
	RoomDeclined          = "room.declined"
	RoomShared            = "room.shared"
	RoomNeeded            = "event.room_needed"
	HostNamed             = "event.host" // to the person made a host; actor; event

	SignupAddedByLeader = "signup.added"
	SignupClaimRemoved  = "signup.claim_removed"
	SignupSlotRemoved   = "signup.slot_removed"

	// To the people with an RSVP or sign-up on a date, about
	// that date; event and date. Where one change touches many dates, each
	// person gets one notice naming the first of theirs.
	Promoted            = "answer.promoted" // moved up off the waitlist
	NoRoom              = "answer.no_room"  // turned back on, and a date said Going to is full
	DateCancelled       = "date.cancelled"  // one date cancelled by hand
	EventDeleted        = "event.deleted"   // the event deleted
	DatesDropped        = "dates.dropped"   // a series edit no longer makes the dates
	DatesMoved          = "dates.moved"     // a series edit moved the dates to other days
	DatesRestored       = "dates.restored"  // dates back on, answers as they were
	DatesRetimed        = "dates.retimed"   // a series edit moved the dates to new times the same day; answers stay
	LocationChanged     = "date.location"
	TimeAndPlaceChanged = "date.time_location"
	DateChanged         = "date.changed"
	// To a person those running an event took off it; actor.
	AnswerRemoved    = "answer.removed"     // off one date
	AnswerRemovedAll = "answer.removed_all" // off every date still to come; date: the first

	// To an announcement's author, when its send found they may no longer
	// write to those people or had sent five that day; message.
	AnnouncementRefused = "announcement.refused"
	// To a person who turned announcements and reminders back on, when Postmark
	// would not lift its own stop.
	BroadcastNotOn = "email.broadcast_not_on"

	// To every admin and to the person it is about, who may no longer be one; actor;
	// subject.
	AdminMade    = "admin.made"
	AdminRemoved = "admin.removed"
	// To every admin: an admin, or the server, started someone's change of email;
	// actor, none for the server; subject.
	EmailChangeStarted = "admin.email_change"
	// To every admin, the person it is about among them: their authenticator app was
	// reset by an admin or from the server; actor, none for the server; subject.
	SecondFactorReset = "admin.second_factor_reset"
	// To an admin who used one of their recovery codes; subject: them.
	RecoveryCodeUsed = "admin.recovery_code"
	// To every admin: an admin set up their authenticator app; actor and subject:
	// them.
	AuthenticatorSetUp = "admin.authenticator_set_up"
	// To every admin: an account's code entry locked for the day; subject.
	CodeEntryLocked = "admin.code_locked"
	// To the admin who asked: the church's data is ready to download, or was not
	// built, their session gone or code too old. To every admin: an admin downloaded
	// it; actor.
	ExportReady      = "admin.export_ready"
	ExportStopped    = "admin.export_stopped"
	ExportDownloaded = "admin.export_downloaded"
	// To every admin: an admin deleted someone's account, or an admin their own;
	// actor; subject, now a tombstone.
	PersonErased = "admin.person_erased"
	// To every admin: the church's office email or where replies go was the
	// address of someone erased, and was cleared.
	SettingCleared = "admin.setting_cleared"
	// To every admin, once: the church's data waiting could not be deleted
	// after an erasure, and the server keeps trying.
	ExportCleanupFailed = "admin.export_cleanup_failed"
	// To every admin, the person it is about among them: made an admin
	// from the server (fold make-admin); subject.
	AdminMadeFromServer = "admin.made_server"
	// A request to open the audit log, worded from the request: to every admin, its
	// asking and how it ended (AuditTold), and to its asker, its release being
	// ready.
	AuditAsked      = "audit.asked"
	AuditApproved   = "audit.approved"
	AuditRefused    = "audit.refused"
	AuditWithdrawn  = "audit.withdrawn"
	AuditLapsed     = "audit.lapsed"
	AuditReady      = "audit.ready"
	AuditDownloaded = "audit.downloaded"
	AuditStopped    = "audit.stopped"
)

type New struct {
	PersonID  int64 // who it is for
	Kind      string
	ActorID   int64 // 0 when nobody in particular
	SubjectID int64 // the person it is about, 0 if none
	GroupID   int64 // 0 if none
	EventID   int64 // 0 if none
	DateID    int64 // 0 if none
	MessageID int64 // 0 if none
	RequestID int64 // a request to open the audit log, 0 if none
	// Answer is the person's answer to the date, or for a group's deletion
	// their Going or Maybe on any of its dates still to come, for the mail
	// rules for mandatory email. It is not stored.
	Answer string
}

func nullID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

func Add(tx *write.Tx, n New) error { return AddMany(tx, []New{n}) }

const batch = 200

func AddMany(tx *write.Tx, ns []New) error {
	type mailKey struct {
		personID int64
		kind     string
	}
	for len(ns) > 0 {
		chunk := ns[:min(batch, len(ns))]
		ns = ns[len(chunk):]
		args := make([]any, 0, len(chunk)*10)
		// RETURNING gives no order, so each row finds its switch by person
		// and kind; told twice, the always-sent one wins.
		switches := map[mailKey]policy.Switch{}
		for _, n := range chunk {
			s, err := MailSwitch(n)
			if err != nil {
				return err
			}
			key := mailKey{n.PersonID, n.Kind}
			if switches[key] != policy.Always {
				switches[key] = s
			}
			args = append(args, n.PersonID, n.Kind, nullID(n.ActorID), nullID(n.SubjectID), nullID(n.GroupID), nullID(n.EventID), nullID(n.DateID), nullID(n.MessageID), nullID(n.RequestID), tx.Now.Unix())
		}
		rows, err := tx.Query(`INSERT INTO notices (person_id, kind, actor_id, subject_id, group_id, event_id, date_id, message_id, request_id, created_at) VALUES `+
			strings.TrimSuffix(strings.Repeat("(?, ?, ?, ?, ?, ?, ?, ?, ?, ?), ", len(chunk)), ", ")+` RETURNING id, person_id, kind`, args...)
		if err != nil {
			return err
		}
		type added struct {
			id int64
			mailKey
		}
		var queue []added
		for rows.Next() {
			var x added
			if err := rows.Scan(&x.id, &x.personID, &x.kind); err != nil {
				rows.Close()
				return err
			}
			queue = append(queue, x)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, x := range queue {
			if err := queueMail(tx, x.id, x.personID, x.kind, switches[x.mailKey]); err != nil {
				return err
			}
		}
	}
	return nil
}

// ToAdmins adds a notice for every active admin.
func ToAdmins(tx *write.Tx, n New) error {
	ids, err := db.Column[int64](tx.Query(`SELECT id FROM people WHERE is_admin = 1 AND status = 'active'`))
	if err != nil {
		return err
	}
	for _, id := range ids {
		n.PersonID = id
		if err := Add(tx, n); err != nil {
			return err
		}
	}
	return nil
}

type Notice struct {
	ID      int64
	Kind    string
	Text    string // worded now, for this reader
	Href    string // where opening it goes
	Subject string // an email subject, for mailed kinds
	Note    string // an admin's note on a group decision, shown beneath
	At      time.Time
	Read    bool
}

type row struct {
	id, personID              int64
	kind                      string
	actorID, subjectID, group sql.NullInt64
	event, date, message      sql.NullInt64
	request                   sql.NullInt64
	at                        int64
	read                      sql.NullInt64
}

type Reader struct {
	ID    int64
	Admin bool
	Guest bool      // reads as a signed-out visitor sees
	Now   time.Time // for whether an invitation is still open
}

// List is a person's notices, newest first, worded for them. A notice whose
// subject they may no longer see is left out.
func List(ctx context.Context, q db.Querier, r Reader, limit int) ([]Notice, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, person_id, kind, actor_id, subject_id, group_id, event_id, date_id, message_id, request_id, created_at, read_at
		FROM notices WHERE person_id = ? ORDER BY created_at DESC, id DESC LIMIT ?`, r.ID, limit)
	if err != nil {
		return nil, err
	}
	var raw []row
	for rows.Next() {
		var x row
		if err := rows.Scan(&x.id, &x.personID, &x.kind, &x.actorID, &x.subjectID, &x.group, &x.event, &x.date, &x.message, &x.request, &x.at, &x.read); err != nil {
			rows.Close()
			return nil, err
		}
		raw = append(raw, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []Notice
	for _, x := range raw {
		n, ok, err := word(ctx, q, r, x)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, n)
		}
	}
	return out, nil
}

// Unread is the bell's one plain count: exactly the unread notices the reader's
// list would show, worded through the same rules.
func Unread(ctx context.Context, q db.Querier, r Reader) (int, error) {
	list, err := List(ctx, q, r, 200)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, x := range list {
		if !x.Read {
			n++
		}
	}
	return n, nil
}

// ErrGone is a notice that is missing, not the reader's, or no longer worded
// for them.
var ErrGone = errors.New("notices: gone")

func One(ctx context.Context, q db.Querier, r Reader, id int64) (Notice, error) {
	var x row
	err := q.QueryRowContext(ctx, `SELECT id, person_id, kind, actor_id, subject_id, group_id, event_id, date_id, message_id, request_id, created_at, read_at
		FROM notices WHERE id = ?`, id).Scan(&x.id, &x.personID, &x.kind, &x.actorID, &x.subjectID, &x.group, &x.event, &x.date, &x.message, &x.request, &x.at, &x.read)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && x.personID != r.ID) {
		return Notice{}, ErrGone
	}
	if err != nil {
		return Notice{}, err
	}
	n, ok, err := word(ctx, q, r, x)
	if err == nil && !ok {
		err = ErrGone
	}
	return n, err
}

// ForMail reads a notice for the email job: the notice, its person's
// address, and the reader to word it for.
func ForMail(ctx context.Context, q db.Querier, id int64, now time.Time) (Notice, string, error) {
	var personID int64
	var email, status string
	var admin bool
	err := q.QueryRowContext(ctx, `SELECT p.id, p.email, p.status, p.is_admin FROM notices n JOIN people p ON p.id = n.person_id WHERE n.id = ?`, id).
		Scan(&personID, &email, &status, &admin)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && status != "active" && status != "guest") {
		return Notice{}, "", ErrGone
	}
	if err != nil {
		return Notice{}, "", err
	}
	n, err := One(ctx, q, Reader{ID: personID, Admin: admin, Guest: status == "guest", Now: now}, id)
	return n, email, err
}

// word writes a notice's words for its reader, or reports it should not be
// shown. Names come from people at read time; nothing is stored.
func word(ctx context.Context, q db.Querier, r Reader, x row) (Notice, bool, error) {
	n := Notice{ID: x.id, Kind: x.kind, At: time.Unix(x.at, 0), Read: x.read.Valid}
	switch x.kind {
	case GroupInvitationReview:
		if !r.Admin {
			return n, false, nil
		}
		n.Subject, n.Text, n.Href = "Group invitation", "A group invitation was submitted for your review.", "/admin/requests"
		return n, true, nil
	case GuardianConsent:
		var name string
		err := q.QueryRowContext(ctx, `SELECT p.name FROM teen_guardians g JOIN people p ON p.id=g.teen_id
			WHERE g.guardian_id=? AND g.teen_id=? AND g.approved_at IS NOT NULL AND g.guardian_at IS NULL AND p.teen_birth_date IS NOT NULL`, r.ID, x.subjectID).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			return n, false, nil
		}
		if err != nil {
			return n, false, err
		}
		n.Subject = "Guardian consent requested"
		n.Text = "Please review the account request for " + name + "."
		n.Href = "/teen-accounts"
		return n, true, nil
	case AccountRequested:
		if !r.Admin || !x.subjectID.Valid {
			return n, false, nil
		}
		var name, status string
		var teen bool
		err := q.QueryRowContext(ctx, `SELECT name, teen_birth_date IS NOT NULL, CASE WHEN status = 'guest' AND requested_at IS NOT NULL THEN 'pending' ELSE status END
			FROM people WHERE id = ?`, x.subjectID.Int64).Scan(&name, &teen, &status)
		if errors.Is(err, sql.ErrNoRows) {
			return n, false, nil // declined: nothing about them is kept
		}
		if err != nil {
			return n, false, err
		}
		if status == "guest" || status == string(people.StatusErased) {
			return n, false, nil // a guest's ask was declined, or they were erased
		}
		n.Subject = "New account request"
		n.Href = "/admin/requests"
		if teen {
			n.Href = "/teen-accounts"
		}
		if status == "pending" {
			n.Text = name + " asked for an account."
		} else {
			n.Text = name + "'s account request was approved."
			n.Href = "/"
		}
		return n, true, nil
	case GroupRequested, GroupApproved, GroupRejected, GroupDeleted:
		return wordGroup(ctx, q, r, x, n)
	case MemberAdded, MemberImported, MadeLeader, Invited:
		return wordMember(ctx, q, r, x, n)
	case RoomQueue:
		return roomQueue(ctx, q, r, n)
	case EventOpened, HostNamed, RoomNeeded, RoomApproved, RoomDeclined, RoomShared:
		return wordEvent(ctx, q, r, x, n)
	case SignupAddedByLeader, SignupClaimRemoved, SignupSlotRemoved, Promoted, NoRoom, DateCancelled, EventDeleted, DatesDropped, DatesMoved, DatesRestored, DatesRetimed, LocationChanged, TimeAndPlaceChanged, DateChanged, AnswerRemoved, AnswerRemovedAll:
		return wordSignedUp(ctx, q, r, x, n)
	case AnnouncementRefused:
		return wordRefused(ctx, q, r, x, n)
	case AdminMade, AdminRemoved, EmailChangeStarted, AdminMadeFromServer:
		return wordAdmin(ctx, q, r, x, n)
	case SecondFactorReset, RecoveryCodeUsed, AuthenticatorSetUp, CodeEntryLocked:
		return wordSecondFactor(ctx, q, r, x, n)
	case ExportReady, ExportStopped, ExportDownloaded:
		return wordExport(ctx, q, r, x, n)
	case PersonErased:
		return wordErased(ctx, q, r, x, n)
	case AuditAsked, AuditApproved, AuditRefused, AuditWithdrawn, AuditLapsed, AuditReady, AuditDownloaded, AuditStopped:
		a, err := AuditWords(ctx, q, x.request.Int64, x.kind)
		if errors.Is(err, sql.ErrNoRows) {
			return n, false, nil
		}
		a.ID, a.At, a.Read = n.ID, n.At, n.Read
		return a, err == nil && r.Admin, err

	case BroadcastNotOn:
		n.Href = "/email"
		n.Text = "Announcements and reminders could not be turned back on. Try again on your Email settings page, or ask an admin."
		return n, true, nil
	case ExportCleanupFailed:
		n.Href, n.Subject = "/admin/export", "An old file of the church's data could not be deleted"
		n.Text = "After an account was deleted, an old file of the church's data could not be deleted from the server. It can't be downloaded, and the server tries again every hour. Whoever looks after the server can check its log."
		return n, r.Admin, nil
	case SettingCleared:
		n.Href, n.Subject = "/admin/settings", "An address in the church's settings was cleared"
		n.Text = "The office email, or where replies go, was the address of someone whose account was deleted, so it was cleared. Give it a new address under Admin, Settings."
		return n, r.Admin, nil
	}
	return n, false, nil
}

// subject reads the person a notice is about: the way to their admin page and
// their name, or once they are erased the list of people and "a former member".
func subject(ctx context.Context, q db.Querier, x row) (page, name string, err error) {
	var uid string
	err = q.QueryRowContext(ctx, `SELECT uid, name FROM people WHERE id = ?`, x.subjectID.Int64).Scan(&uid, &name)
	if page = "/admin/people/" + uid; name == "" {
		page = "/admin/people"
	}
	return page, people.Shown(name), err
}

// actor is who did what a notice is about, to begin its sentence: "You"
// to the reader who did it, "Someone" when nobody in particular did.
func actor(ctx context.Context, q db.Querier, r Reader, x row) string {
	switch {
	case !x.actorID.Valid:
		return "Someone"
	case x.actorID.Int64 == r.ID:
		return "You"
	}
	var name string
	q.QueryRowContext(ctx, `SELECT name FROM people WHERE id = ?`, x.actorID.Int64).Scan(&name)
	return sentence(people.Shown(name))
}

// sentence begins a sentence with a name.
func sentence(name string) string {
	if name == people.FormerMember {
		return "A former member"
	}
	return name
}

// wordErased tells every admin an account was deleted. Nothing about the
// person is left to name.
func wordErased(ctx context.Context, q db.Querier, r Reader, x row, n Notice) (Notice, bool, error) {
	n.Href, n.Subject = "/admin/people", "A person's account was deleted"
	switch {
	case x.actorID == x.subjectID:
		n.Subject, n.Text = "An administrator deleted their account", "An administrator deleted their own account. Their name, email, groups and RSVPs are gone from the site."
	default:
		n.Text = actor(ctx, q, r, x) + " deleted a person's account. Their name, email, groups and RSVPs are gone from the site."
	}
	return n, r.Admin, nil
}

// wordAdmin words an admin made or removed, or a change of email an admin
// started, for every admin, and for the person it is about, whether or not
// they are one now.
func wordAdmin(ctx context.Context, q db.Querier, r Reader, x row, n Notice) (Notice, bool, error) {
	if !x.subjectID.Valid {
		return n, false, nil
	}
	self := x.subjectID.Int64 == r.ID
	if !self && !r.Admin {
		return n, false, nil
	}
	page, name, err := subject(ctx, q, x)
	if errors.Is(err, sql.ErrNoRows) {
		return n, false, nil
	}
	if err != nil {
		return n, false, err
	}
	who := actor(ctx, q, r, x)
	made := x.kind == AdminMade
	if x.kind == EmailChangeStarted {
		whose := name + "'s"
		if self {
			whose = "your"
		}
		n.Text = who + " started a change of " + whose + " email."
		if !x.actorID.Valid {
			n.Text = "A change of " + whose + " email was started from the server."
		}
		n.Text += " Nothing changes until the link sent to the new address is opened."
		n.Subject, n.Href = "An administrator started a change of email", page
		return n, true, nil
	}
	switch {
	case self && x.kind == AdminMadeFromServer:
		n.Text, n.Subject, n.Href = "You were made an administrator from the server.", "You're an administrator now", "/admin/requests"
	case x.kind == AdminMadeFromServer:
		n.Text, n.Subject, n.Href = sentence(name)+" was made an administrator from the server.", "A new administrator", page
	case self && made:
		n.Text, n.Subject, n.Href = who+" made you an administrator.", "You're an administrator now", "/admin/requests"
	case self && who == "You":
		n.Text, n.Subject, n.Href = "You removed yourself as an administrator. You can still use the site as a member.", "You're no longer an administrator", "/"
	case self:
		n.Text, n.Subject, n.Href = who+" removed you as an administrator. You can still use the site as a member.", "You're no longer an administrator", "/"
	case made:
		n.Text, n.Subject, n.Href = who+" made "+name+" an administrator.", "A new administrator", page
	default:
		n.Text, n.Subject, n.Href = who+" removed "+name+" as an administrator.", "An administrator was removed", page
	}
	return n, true, nil
}

// wordSecondFactor words the authenticator app's notices: a reset, a
// recovery code used, one set up, and code entry locked for the day. The
// person it is about reads theirs whether or not they have given a code
// since: after a reset they have none.
func wordSecondFactor(ctx context.Context, q db.Querier, r Reader, x row, n Notice) (Notice, bool, error) {
	if !x.subjectID.Valid {
		return n, false, nil
	}
	self := x.subjectID.Int64 == r.ID
	if !self && (!r.Admin || x.kind == RecoveryCodeUsed) {
		return n, false, nil
	}
	page, name, err := subject(ctx, q, x)
	if errors.Is(err, sql.ErrNoRows) {
		return n, false, nil
	}
	if err != nil {
		return n, false, err
	}
	n.Href = page
	switch x.kind {
	case RecoveryCodeUsed:
		n.Subject, n.Href = "A recovery code was used", "/admin/second-factor"
		n.Text = "One of your recovery codes was used to open the admin pages as you. If it wasn't you, tell another administrator at once."
		return n, true, nil
	case AuthenticatorSetUp:
		n.Subject = "An administrator set up their authenticator app"
		n.Text = sentence(name) + " set up their authenticator app. If they didn't, someone may have their email: reset it from their page."
		if self {
			n.Text, n.Href = "You set up your authenticator app. If you didn't, tell another administrator at once.", "/admin/second-factor"
		}
		return n, true, nil
	case CodeEntryLocked:
		n.Subject = "An administrator's code entry is paused for a day"
		n.Text = "After 20 codes that didn't work today, code entry for " + name + "'s authenticator app is paused for a day. If it wasn't them, someone may have their email: reset their authenticator app from their page."
		if self {
			n.Text, n.Href = "After 20 codes that didn't work today, code entry for your authenticator app is paused for a day. If it wasn't you, someone may have your email: tell another administrator.", "/"
		}
		return n, true, nil
	}
	who := actor(ctx, q, r, x)
	switch {
	case self && !x.actorID.Valid:
		n.Text = "Your authenticator app was reset from the server."
	case self:
		n.Text = who + " reset your authenticator app."
	case !x.actorID.Valid:
		n.Text = sentence(name) + "'s authenticator app was reset from the server."
	default:
		n.Text = who + " reset " + name + "'s authenticator app."
	}
	if self {
		n.Subject, n.Href = "Your authenticator app was reset", "/admin/requests"
		n.Text += " Its codes and your recovery codes no longer work here, and you were signed out everywhere. The next time you open an admin page, you'll set it up again."
		return n, true, nil
	}
	n.Subject = "An administrator's authenticator app was reset"
	n.Text += " They were signed out everywhere, and they'll set it up again the next time they open an admin page."
	return n, true, nil
}

// wordExport words the church's data being ready, for the admin who asked,
// and its download, for every admin.
func wordExport(ctx context.Context, q db.Querier, r Reader, x row, n Notice) (Notice, bool, error) {
	n.Href, n.Subject = "/admin/export", "The church's data was downloaded"
	switch {
	case x.kind == ExportReady:
		n.Subject, n.Text = "The church's data is ready", "The church's data you asked for is ready to download. It's kept for 24 hours, and only you can download it."
	case x.kind == ExportStopped:
		n.Subject, n.Text = "The church's data could not be put together", "The church's data you asked for could not be put together: by the time it started, you had signed out or given your code too long ago. Ask for it again whenever you need it."
	case x.actorID.Int64 == r.ID:
		n.Text = "You downloaded the church's data. If it wasn't you, tell another administrator at once."
	default:
		n.Text = actor(ctx, q, r, x) + " downloaded the church's data: everyone's names and email addresses, groups, events, RSVPs and attendance. If you didn't expect that, ask them about it."
	}
	return n, r.Admin, nil
}

func wordRefused(ctx context.Context, q db.Querier, r Reader, x row, n Notice) (Notice, bool, error) {
	var uid, subject, why string
	err := q.QueryRowContext(ctx, `SELECT uid, subject, refused FROM messages WHERE id = ? AND author_id = ? AND state = 'refused'`,
		x.message.Int64, r.ID).Scan(&uid, &subject, &why)
	if errors.Is(err, sql.ErrNoRows) {
		return n, false, nil
	}
	if err != nil {
		return n, false, err
	}
	n.Href, n.Subject = "/announcements/"+uid, "Your announcement wasn't sent"
	n.Text = "Your announcement \u201c" + subject + "\u201d wasn't sent, because you can no longer write to those people."
	if why == "limit" {
		n.Text = "Your announcement \u201c" + subject + "\u201d wasn't sent, because you'd already sent five to those people that day."
	}
	return n, true, nil
}

// wordGroup words the group notices. A leader's notice about their group's
// decision shows only while they may still see the group (they lead it, or
// they are an admin); the group request only to admins.
func wordGroup(ctx context.Context, q db.Querier, r Reader, x row, n Notice) (Notice, bool, error) {
	if !x.group.Valid {
		return n, false, nil
	}
	var uid, name, status, reason, note string
	err := q.QueryRowContext(ctx, `SELECT uid, name, status, decision_reason, decision_note FROM groups WHERE id = ?`, x.group.Int64).
		Scan(&uid, &name, &status, &reason, &note)
	if errors.Is(err, sql.ErrNoRows) {
		return n, false, nil
	}
	if err != nil {
		return n, false, err
	}
	quoted := "\u201c" + name + "\u201d"
	if x.kind == GroupDeleted {
		n.Text, n.Href, n.Subject = "The group "+quoted+" was deleted.", "/groups", "A group was deleted"
		return n, true, nil
	}
	if status == policy.GroupDeleted {
		return n, false, nil
	}
	if x.kind == GroupRequested {
		if !r.Admin {
			return n, false, nil
		}
		who := actor(ctx, q, Reader{}, x)
		n.Subject = "A new group is waiting"
		if status == policy.GroupPending {
			n.Text, n.Href = who+" asked to start "+quoted+".", "/admin/groups"
		} else {
			n.Text, n.Href = who+"'s group "+quoted+" has been decided.", "/groups/"+uid
		}
		return n, true, nil
	}
	var leads bool
	q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM active_memberships WHERE group_id = ? AND person_id = ? AND role = 'leader')`, x.group.Int64, r.ID).Scan(&leads)
	if !leads && !r.Admin {
		return n, false, nil
	}
	n.Href = "/groups/" + uid
	if x.kind == GroupApproved {
		n.Text, n.Subject = "Your group "+quoted+" was approved.", "Your group was approved"
	} else {
		n.Text, n.Subject = strings.TrimSpace("Your group "+quoted+" wasn't approved. "+policy.GroupReasons[reason]), "About your group"
	}
	n.Note = note
	return n, true, nil
}

// audiences words who an opened event or date now lets in.
var audiences = map[string]string{policy.Public: "everyone", policy.Church: "everyone signed in at the church"}

// wordEvent words the event notices, while the event is not deleted. An opening
// shows to an admin, or to someone who still leads the event's group, with the
// reason given; a host's notice only while they are still its host.
func wordEvent(ctx context.Context, q db.Querier, r Reader, x row, n Notice) (Notice, bool, error) {
	if !x.event.Valid {
		return n, false, nil
	}
	var uid, title, status, visibility, reason string
	var groupID sql.NullInt64
	err := q.QueryRowContext(ctx, `SELECT uid, title, status, visibility, open_reason, group_id FROM events WHERE id = ?`, x.event.Int64).
		Scan(&uid, &title, &status, &visibility, &reason, &groupID)
	if errors.Is(err, sql.ErrNoRows) {
		return n, false, nil
	}
	if err != nil || status != policy.EventActive {
		return n, false, err
	}
	who := actor(ctx, q, Reader{}, x)
	quoted := "\u201c" + title + "\u201d"
	n.Href = "/events/" + uid
	if x.kind == RoomApproved || x.kind == RoomDeclined || x.kind == RoomShared {
		return roomDecision(ctx, q, r, x, n, quoted)
	}
	if x.kind == RoomNeeded {
		var allowed bool
		err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM (SELECT event_id,starts_at FROM room_conflicts UNION ALL SELECT event_id,starts_at FROM dates WHERE needs_room=1 AND status='scheduled') c JOIN events e ON e.id=c.event_id LEFT JOIN groups g ON g.id=e.group_id
 WHERE c.event_id=? AND c.starts_at>? AND (g.id IS NULL OR g.status='active')
 AND (? OR (g.id IS NULL AND EXISTS(SELECT 1 FROM event_hosts WHERE event_id=e.id AND person_id=?))
 OR EXISTS(SELECT 1 FROM active_memberships WHERE group_id=g.id AND person_id=? AND role='leader')))`, x.event.Int64, r.Now.Unix(), r.Admin, r.ID, r.ID).Scan(&allowed)
		if err != nil || !allowed || r.Guest {
			return n, false, err
		}
		n.Text, n.Subject = "Choose a room for "+quoted+".", "An event needs a room"
		return n, true, nil
	}
	if x.kind == HostNamed {
		var hosts bool
		q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM event_hosts WHERE event_id = ? AND person_id = ?)`, x.event.Int64, r.ID).Scan(&hosts)
		if !hosts {
			return n, false, nil
		}
		n.Text, n.Subject = who+" made you a host of "+quoted+".", "You're hosting an event"
		return n, true, nil
	}
	var leads bool
	var groupStatus, groupVis string
	if groupID.Valid {
		q.QueryRowContext(ctx, `SELECT status, visibility, EXISTS (SELECT 1 FROM active_memberships WHERE group_id = g.id AND person_id = ? AND role = 'leader')
			FROM groups g WHERE g.id = ?`, r.ID, groupID.Int64).Scan(&groupStatus, &groupVis, &leads)
	}
	if !groupID.Valid || groupStatus == policy.GroupDeleted || (!leads && !r.Admin) {
		return n, false, nil
	}
	what := quoted
	if x.date.Valid {
		var duid, dvis string
		err := q.QueryRowContext(ctx, `SELECT uid, coalesce(visibility, ''), open_reason FROM dates WHERE id = ?`, x.date.Int64).Scan(&duid, &dvis, &reason)
		if err != nil {
			return n, false, nil
		}
		visibility = policy.Widest(visibility, dvis)
		what, n.Href = "a date of "+quoted, "/dates/"+duid
	}
	if !policy.MoreOpen(visibility, groupVis) {
		return n, false, nil // the opening was undone; the audit row keeps it
	}
	to := audiences[visibility]
	n.Text, n.Subject, n.Note = who+" opened "+what+" to "+to+".", "An event was opened wider", reason
	return n, true, nil
}

type Open struct{ ID int64 }

func (Open) Action() string { return "notice.read" }
func (Open) Upkeep()        {}

func (c Open) Apply(tx *write.Tx) error {
	n, err := tx.ExecCount(`UPDATE notices SET read_at = ? WHERE id = ? AND person_id = ? AND read_at IS NULL`,
		tx.Now.Unix(), c.ID, tx.Actor.Person.ID)
	if err != nil {
		return err
	}
	if n == 0 {
		return write.ErrNothing
	}
	return nil
}

// ReadAll marks every one of the actor's notices read. It is upkeep.
type ReadAll struct{}

func (ReadAll) Action() string { return "notice.read_all" }
func (ReadAll) Upkeep()        {}

func (ReadAll) Apply(tx *write.Tx) error {
	n, err := tx.ExecCount(`UPDATE notices SET read_at = ? WHERE person_id = ? AND read_at IS NULL`, tx.Now.Unix(), tx.Actor.Person.ID)
	if err != nil {
		return err
	}
	if n == 0 {
		return write.ErrNothing
	}
	return nil
}

// JobCleanup deletes old notices daily: read ones after 90 days, unread ones
// after 180. It also deletes unsubscribe links older than UnsubscribeLife, which
// then answer as any dead link, and the mail service's records older than
// ReportLife.
const JobCleanup = "notices.cleanup"

type cleanup struct{}

func (cleanup) Action() string { return "notice.cleanup" }
func (cleanup) Upkeep()        {}

func (cleanup) Apply(tx *write.Tx) error {
	now := tx.Now
	var gone int64
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`DELETE FROM notices WHERE (read_at IS NOT NULL AND read_at < ?) OR (read_at IS NULL AND created_at < ?)`,
			[]any{now.Add(-90 * 24 * time.Hour).Unix(), now.Add(-180 * 24 * time.Hour).Unix()}},
		{`DELETE FROM member_messages WHERE created_at <= ? AND NOT EXISTS
			(SELECT 1 FROM jobs WHERE kind='mail.member' AND ref=member_messages.id AND state='pending')`, []any{now.Add(-24 * time.Hour).Unix()}},
		{`DELETE FROM unsubscribes WHERE created_at < ?`, []any{now.Add(-UnsubscribeLife).Unix()}},
		{`DELETE FROM mail_reports WHERE at < ?`, []any{now.Add(-ReportLife).Unix()}},
	} {
		n, err := tx.ExecCount(q.sql, q.args...)
		if err != nil {
			return err
		}
		gone += n
	}
	if gone == 0 {
		return write.ErrNothing
	}
	return nil
}

func Cleanup(e *write.Executor) write.Handler {
	return func(ctx context.Context, _ write.Job) error { return e.Run(ctx, write.System(), cleanup{}) }
}

// wordMember words the notices to a person about their own membership,
// through the same visibility rule as the group's page: it shows only
// while they may see the group. An invitation notice points at the open
// invitation, and goes once it is answered.
func wordMember(ctx context.Context, q db.Querier, r Reader, x row, n Notice) (Notice, bool, error) {
	who := actor(ctx, q, Reader{}, x)
	if !x.group.Valid {
		return n, false, nil
	}
	var uid, name, status, visibility string
	var rel policy.Rel
	err := q.QueryRowContext(ctx, `SELECT g.uid, g.name, g.status, g.visibility,
		coalesce((SELECT am.role FROM active_memberships am WHERE am.group_id = g.id AND am.person_id = ?), '')
		FROM groups g WHERE g.id = ?`, r.ID, x.group.Int64).Scan(&uid, &name, &status, &visibility, &rel)
	if errors.Is(err, sql.ErrNoRows) {
		return n, false, nil
	}
	if err != nil {
		return n, false, err
	}
	quoted := "\u201c" + name + "\u201d"
	if x.kind == Invited {
		var inv string
		err := q.QueryRowContext(ctx, `SELECT uid FROM live_group_invitations WHERE group_id = ? AND person_id = ? AND expires_at > ?
			ORDER BY id DESC LIMIT 1`, x.group.Int64, r.ID, r.Now.Unix()).Scan(&inv)
		if errors.Is(err, sql.ErrNoRows) || status != policy.GroupActive {
			return n, false, nil
		}
		if err != nil {
			return n, false, err
		}
		n.Text, n.Href, n.Subject = who+" invited you to join "+quoted+".", "/invitations/"+inv, "An invitation"
		return n, true, nil
	}
	if !rel.Member() || !policy.CanSeeGroup(&policy.Person{ID: r.ID, Admin: r.Admin}, policy.Group{Status: status, Visibility: visibility}, rel) {
		return n, false, nil
	}
	n.Href = "/groups/" + uid
	switch x.kind {
	case MemberAdded, MemberImported:
		n.Text, n.Subject = who+" added you to "+quoted+". If it isn't for you, you can leave it from its page.", "You were added to a group"
	case MadeLeader:
		n.Text, n.Subject = who+" made you a leader of "+quoted+".", "You're a group leader"
	}
	return n, true, nil
}

// guestManageLink makes a manage link for a notice's date when its person
// is a guest, and returns its token, or nil for anyone else.
func guestManageLink(tx *write.Tx, noticeID int64) ([]byte, error) {
	var personID, dateID int64
	var guest bool
	if err := tx.QueryRow(`SELECT n.person_id, coalesce(n.date_id, 0), p.status = 'guest' FROM notices n JOIN people p ON p.id = n.person_id WHERE n.id = ?`,
		noticeID).Scan(&personID, &dateID, &guest); err != nil {
		return nil, err
	}
	if !guest || dateID == 0 {
		return nil, nil
	}
	_, token, err := ManageLink(tx, personID, dateID)
	return []byte(token), err
}

// JobManageMail emails a manage link after a person's own answer: the
// "You're going" email. Its ref is the manage link and its secret the token.
const JobManageMail = "mail.guest_going"

// ManageMailsPerDay is how many "You're going" emails a person gets in a
// day; past it their answer still stands, and their latest link works.
const ManageMailsPerDay = 5

// SendManage queues a link to manage the person's RSVP and sign-ups for
// this date, within ManageMailsPerDay.
func SendManage(tx *write.Tx, personID, dateID int64) error {
	var today int
	if err := tx.QueryRow(`SELECT count(*) FROM jobs j JOIN links l ON l.id = j.ref WHERE j.kind = ? AND l.person_id = ? AND j.created_at > ?`,
		JobManageMail, personID, tx.Now.Add(-24*time.Hour).Unix()).Scan(&today); err != nil {
		return err
	}
	if today >= ManageMailsPerDay {
		return nil
	}
	id, token, err := ManageLink(tx, personID, dateID)
	if err != nil {
		return err
	}
	return tx.Enqueue(write.NewJob{Kind: JobManageMail, Ref: id, Secret: []byte(token)})
}

// CappedManageLink is ManageLink for an email that can do without it,
// within ManageMailsPerDay manage links made for the person in a day,
// however they were made; past it, "" and the email links to the date's
// page instead.
func CappedManageLink(tx *write.Tx, personID, dateID int64) (string, error) {
	var today int
	if err := tx.QueryRow(`SELECT count(*) FROM links WHERE purpose = 'manage' AND person_id = ? AND created_at > ?`,
		personID, tx.Now.Add(-24*time.Hour).Unix()).Scan(&today); err != nil || today >= ManageMailsPerDay {
		return "", err
	}
	_, token, err := ManageLink(tx, personID, dateID)
	return token, err
}

// ManageLink makes a standing link to one date for the person who answered it:
// random, stored hashed, never logged, and working until they cancel or the date
// ends (policy.ManageLinkWorks). It lives here because a guest's mail is where
// it travels.
func ManageLink(tx *write.Tx, personID, dateID int64) (int64, string, error) {
	token := keys.Token()
	id, err := tx.InsertID(`INSERT INTO links (purpose, person_id, date_id, token_hash, created_at, expires_at)
		SELECT 'manage', ?, d.id, ?, ?, d.ends_at FROM dates d WHERE d.id = ?`, personID, keys.TokenHash(token), tx.Now.Unix(), dateID)
	if err != nil {
		return 0, "", err
	}
	return id, token, nil
}
