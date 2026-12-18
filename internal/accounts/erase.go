package accounts

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"fold/internal/announce"
	"fold/internal/keys"
	"fold/internal/notices"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/settings"
	"fold/internal/write"
)

// Erasing a person. Their row stays as a tombstone, since ids everywhere point
// at it and the sealed audit log holds its uid; the inventory clears everything
// else of theirs, and a test holds it complete against every column the
// migrations make.

// ErrStaleSignIn is a member deleting their own account from a session
// signed in longer ago than policy.FreshCodeFor. Nothing is changed.
var ErrStaleSignIn = errors.New("accounts: sign in again to delete the account")

// JobErasedMail is the one last email to someone an admin deleted. The erasure
// queues it after cancelling their other mail, with the address sealed in its
// secret, which goes when the job ends; its ref is the tombstone.
const JobErasedMail = "mail.erased"

// step is one statement of an erasure: the audit row's name for what it
// counts (a few steps share one, since a row holds few details), the
// columns it clears, and its SQL, where ?1 is the person's id, ?2 the
// time, ?3 the address they had and ?4 its guest MAC.
type step struct{ count, cols, sql string }

// inventory is everything erasure clears, in order: mail waiting for them
// first, while the rows its jobs name still exist.
var inventory = []step{
	{"jobs", "jobs.ref jobs.secret", cancelJobs()},
	{"mail", "member_messages.person_id member_messages.author_id member_messages.guardian_id", `DELETE FROM member_messages WHERE person_id=?1 OR author_id=?1 OR guardian_id=?1`},
	{"guardians", "teen_guardians.teen_id teen_guardians.guardian_id", `DELETE FROM teen_guardians WHERE teen_id = ?1 OR guardian_id = ?1`},
	{"announcements", "", `UPDATE messages SET state = 'cancelled', updated_at = ?2 WHERE author_id = ?1 AND state = 'scheduled'`},
	{"notices", "notices.person_id", `DELETE FROM notices WHERE person_id = ?1`},
	{"answers", "answers.person_id", `DELETE FROM answers WHERE person_id = ?1`},
	{"signups", "signup_claims.person_id signup_claims.note", `DELETE FROM signup_claims WHERE person_id = ?1`},
	{"signups", "signup_claims.added_by", `UPDATE signup_claims SET added_by = NULL WHERE added_by = ?1`},
	{"groups", "memberships.person_id", `DELETE FROM memberships WHERE person_id = ?1`},
	{"groups", "event_hosts.person_id", `DELETE FROM event_hosts WHERE person_id = ?1`},
	{"attendance", "attendance.person_id", `DELETE FROM attendance WHERE person_id = ?1`},
	{"fees", "event_fees.person_id event_fees.note", `DELETE FROM event_fees WHERE person_id = ?1`},
	{"fees", "event_fees.marked_by", `UPDATE event_fees SET marked_by = NULL WHERE marked_by = ?1`},
	{"mail", "recipients.person_id", `DELETE FROM recipients WHERE person_id = ?1`},
	{"mail", "reminders.person_id", `DELETE FROM reminders WHERE person_id = ?1`},
	// A guest link waiting to be confirmed has no person yet, only the MAC
	// of the address it was asked for.
	{"sign_in", "links.person_id links.sealed links.address_mac", `DELETE FROM links WHERE person_id = ?1 OR address_mac = ?4`},
	{"sign_in", "sessions.person_id", `DELETE FROM sessions WHERE person_id = ?1`},
	{"sign_in", "remembered_browsers.person_id", `DELETE FROM remembered_browsers WHERE person_id = ?1`},
	{"sign_in", "second_factors.person_id second_factors.sealed", `DELETE FROM second_factors WHERE person_id = ?1`},
	{"email", "mail_off.person_id", `DELETE FROM mail_off WHERE person_id = ?1`},
	{"email", "unsubscribes.person_id", `DELETE FROM unsubscribes WHERE person_id = ?1`},
	{"email", "mail_stops.person_id mail_stops.address", `DELETE FROM mail_stops WHERE person_id = ?1`},
	{"invitations", "invitations.person_id invitations.name invitations.email", `DELETE FROM invitations WHERE person_id = ?1 OR email = ?3`},
	{"invitations", "", `UPDATE invitations SET state = 'cancelled', decided_at = ?2 WHERE inviter_id = ?1 AND state = 'open'`},
	// Every preview not yet confirmed: any may hold them, and each lasts an
	// hour. A confirmed one deletes itself as its batches finish.
	{"imports", "imports.person_id imports.sealed", `DELETE FROM imports WHERE confirmed_at IS NULL`},
	// The church's own addresses, where one was theirs; admins are told.
	{"settings", "", `UPDATE settings SET value = '', updated_at = ?2 WHERE key IN ('` + settings.ReplyTo + `', '` + settings.OfficeEmail + `') AND lower(value) = ?3`},
}

// tombstone is the person's own row as erasure leaves it, which the
// people table's CHECK holds blank.
const tombstone = "people.name people.email people.status people.is_admin people.admin_since people.zone people.contact_hidden people.requested_at people.disabled_from people.feed_hash people.teen_birth_date"

// kept is what erasure leaves, and why.
var kept = map[string]string{
	"room_requests.day room_requests.reason room_requests.series_start":                      "calendar date and administrator decision on a room",
	"room_closures.starts_local room_closures.repeat room_closures.until room_closures.zone": "church closure schedules",
	"closure_dates":             "dates and times when church rooms are closed",
	"room_conflicts.day":        "a day in the church calendar",
	"rooms.name rooms.features": "church spaces and their features stay",
	"teen_guardians.admin_id":   "the administrator who approved the guardian relationship, whose own row becomes an anonymous tombstone",
	"people.id people.uid people.version people.created_at people.updated_at":                      "the tombstone itself: ids everywhere point at it, and the uid is what the audit log and the erased list hold",
	"audit_log.actor audit_log.subjects audit_log.details audit_log.text":                          "the sealed log is never edited",
	"messages.author_id messages.subject messages.body":                                            "their announcements stay, from a former member; scheduled ones are cancelled",
	"notices.actor_id notices.subject_id":                                                          "others' notices about them say a former member",
	"invitations.inviter_id":                                                                       "an invitee's invitation: open ones are cancelled, and the daily cleanup deletes them",
	"events.fee_note":                                                                              "public description of the event fee",
	"events.created_by events.title events.about events.place events.video_url events.open_reason": "church content they made stays",
	"groups.name groups.about groups.decision_note":                                                "church content; a decision's note is about the group",
	"dates.signup_title dates.signup_note":                                                         "church instructions for a date's sign-up list",
	"signup_slots.title signup_slots.note":                                                         "items and tasks the church needs for the date",
	"signup_claims.guest_name":                                                                     "an offline participant's name belongs to their entry and has no account link",
	"dates.open_reason":                                                                            "about the date, not a person",
	"dates.place_override dates.note":                                                              "church content about one date, not personal data",
	"dates.cancelled_by":                                                                           "who cancelled it as a kind, series or person, never an id",
	"jobs.last_error":                                                                              "addresses are scrubbed before it is stored",
	"settings":                                                                                     "the church's; Reply-To or the office email, when it was their address, is cleared above",
	"mail_reports":                                                                                 "the mail service's record ids, never an address",
	"audit_requests.asker_id audit_requests.person_id audit_requests.decider_id": "a request to open the sealed log names ids it keeps, and goes on",
	"notices.request_id": "a request to open the audit log, about no one person",
}

// erasedJobs are the jobs about one person, by kind, with the rows their
// ref names as a query of ids.
var erasedJobs = func() map[string]string {
	links := `SELECT id FROM links WHERE person_id = ?1 OR address_mac = ?4`
	notice := `SELECT id FROM notices WHERE person_id = ?1`
	out := map[string]string{
		JobAccountExists: `SELECT ?1`, JobRequestReceived: `SELECT ?1`, JobEmailTaken: `SELECT ?1`, announce.JobTest: `SELECT ?1`,
		JobInvitationMail:       `SELECT id FROM invitations WHERE person_id = ?1 OR email = ?3 OR (inviter_id = ?1 AND state = 'open')`,
		notices.JobMail:         notice,
		notices.JobOptionalMail: notice,
		announce.JobMember:      `SELECT id FROM member_messages WHERE person_id=?1 OR author_id=?1 OR guardian_id=?1`,
		announce.JobMail:        `SELECT id FROM recipients WHERE person_id = ?1`,
		notices.JobReminder:     `SELECT id FROM reminders WHERE person_id = ?1`,
		announce.JobSend:        `SELECT id FROM messages WHERE author_id = ?1 AND state = 'scheduled'`,
		JobChurchExport:         `SELECT id FROM sessions WHERE person_id = ?1`,
		notices.JobBroadcastOn:  `SELECT ?1`,
	}
	for _, k := range []string{JobLinkMail, JobApprovedMail, JobWelcomeMail, JobEmailCurrent, JobEmailNew, JobEmailChanged, JobEmailChangedFeedOff, JobGuestConfirm, JobGuestGoing, JobTeenRequest} {
		out[k] = links
	}
	return out
}()

// ErasesJobs reports whether erasing a person cancels the jobs of a kind
// waiting for them.
func ErasesJobs(kind string) bool { _, ok := erasedJobs[kind]; return ok }

// JobChurchExport is export.JobChurch, named here since that package
// imports this one.
const JobChurchExport = "export.church"

func cancelJobs() string {
	var or []string
	for _, k := range slices.Sorted(maps.Keys(erasedJobs)) {
		or = append(or, "(kind = '"+k+"' AND ref IN ("+erasedJobs[k]+"))")
	}
	return `UPDATE jobs SET state = 'cancelled', secret = NULL, finished_at = ?2 WHERE state = 'pending' AND (` + strings.Join(or, " OR ") + `)`
}

// Erase deletes an account, erasing the person: a member's own, confirmed
// by typing their name, or a member's or a guest's by an admin. Their uid
// goes on the erased list before the write commits; should the commit then
// fail, the next start erases them anyway.
type Erase struct {
	PersonUID string // "" for the actor's own account
	Name      string // what they typed to confirm their own
	List      ErasedList
	again     bool // from the list, at start or after a restore
}

func (c Erase) Action() string {
	if c.again {
		return "person.erase_again"
	}
	return "person.erase"
}

func (c Erase) Apply(tx *write.Tx) error {
	self := c.PersonUID == "" && !c.again
	var target people.Person
	var err error
	switch {
	case self && tx.Actor.Person == nil:
		return write.ErrNotAllowed
	case self:
		// Loaded again for the role, which a session's powers hide.
		target, err = people.ByID(tx.Context(), tx, tx.Actor.Person.ID)
	default:
		target, err = byUID(tx, c.PersonUID)
	}
	if c.again && (errors.Is(err, write.ErrNotAllowed) || target.Status == people.StatusErased) {
		return write.ErrNothing
	}
	if err != nil {
		return err
	}
	if !c.again {
		if err := c.allowed(tx, target, self); err != nil {
			return err
		}
	}
	var bouncing bool // read while the stop still matches their address
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM live_mail_stops WHERE person_id = ? AND kind = 'bounce' AND stream = 'transactional')`, target.ID).Scan(&bouncing); err != nil {
		return err
	}
	counts, err := erase(tx, target)
	if err != nil {
		return err
	}
	tx.Subject(target.UID)
	tx.Notify("export")
	for k, n := range counts {
		if n > 0 {
			tx.Detail(k, strconv.FormatInt(n, 10))
		}
	}
	if counts["settings"] > 0 {
		if err := notices.ToAdmins(tx, notices.New{Kind: notices.SettingCleared}); err != nil {
			return err
		}
	}
	if c.again {
		return nil
	}
	if !self && !bouncing {
		if err := tx.Enqueue(write.NewJob{Kind: JobErasedMail, Ref: target.ID, Secret: []byte(target.Email)}); err != nil {
			return err
		}
	}
	// Nobody is told of a member deleting their own account; an admin leaving is an
	// admin removed.
	if !self || target.IsAdmin {
		n := notices.New{Kind: notices.PersonErased, ActorID: tx.Actor.Person.ID, SubjectID: target.ID}
		if err := notices.ToAdmins(tx, n); err != nil {
			return err
		}
	}
	return c.List.Add(target.UID)
}

// allowed asks policy, with the code given just now for anyone with the
// admin role, and for a member a sign-in just now.
func (c Erase) allowed(tx *write.Tx, target people.Person, self bool) error {
	fresh, stale := policy.FreshCode(tx.Actor.CodeAt, tx.Now), write.ErrStaleCode
	if self && !target.IsAdmin {
		fresh, stale = policy.FreshCode(tx.Actor.SignedInAt, tx.Now), ErrStaleSignIn
	}
	if !fresh {
		return stale
	}
	var others int
	if err := tx.QueryRow(`SELECT count(*) FROM people WHERE is_admin = 1 AND status = 'active' AND id <> ?`, target.ID).Scan(&others); err != nil {
		return err
	}
	sole, err := SoleLed(tx.Context(), tx, target.ID)
	if err != nil {
		return err
	}
	e := policy.Erasure{Self: self, Fresh: fresh, Account: target.SignsIn() || target.Status == people.StatusDisabled || (target.Teen && target.Status == people.StatusPending),
		Admin: target.IsAdmin, OtherAdmins: others, SoleLed: len(sole)}
	if (self && !policy.NameConfirms(c.Name, target.Name)) || !policy.CanErase(tx.Actor.Person.Policy(), target.ID, e) {
		return write.ErrNotAllowed
	}
	return nil
}

// erase makes the person a tombstone and runs the inventory, counting what
// each step changed.
func erase(tx *write.Tx, p people.Person) (map[string]int64, error) {
	if err := guardianGone(tx, p.ID); err != nil {
		return nil, err
	}
	mac := tx.MAC(keys.GuestAddress, []byte(p.Email))
	if _, err := tx.Exec(`UPDATE people SET status = 'erased', name = '', email = 'erased-' || uid || '@erased.invalid', is_admin = 0, admin_since = NULL, zone = '',
		contact_hidden = 0, teen_birth_date = NULL, requested_at = NULL, disabled_from = NULL, feed_hash = NULL, version = version + 1, updated_at = ? WHERE id = ?`,
		tx.Now.Unix(), p.ID); err != nil {
		return nil, err
	}
	// Seats they held go to the next people waiting, while their answers
	// are still there to say which. Also wake any attendance sheets that had
	// this person marked present before inventory removes those rows.
	if err := hideCommitments(tx, p.ID); err != nil {
		return nil, err
	}
	attRows, err := tx.Query(`SELECT DISTINCT d.uid FROM attendance a JOIN dates d ON d.id = a.date_id WHERE a.person_id = ?`, p.ID)
	if err != nil {
		return nil, err
	}
	for attRows.Next() {
		var uid string
		if err := attRows.Scan(&uid); err != nil {
			attRows.Close()
			return nil, err
		}
		tx.Notify("attendance:" + uid)
	}
	attRows.Close()
	if err := attRows.Err(); err != nil {
		return nil, err
	}
	counts := map[string]int64{}
	for _, s := range inventory {
		n, err := tx.ExecCount(s.sql, p.ID, tx.Now.Unix(), p.Email, mac)
		if err != nil {
			return nil, fmt.Errorf("accounts: erase %s: %w", s.count, err)
		}
		counts[s.count] += n
	}
	_, err = tx.Exec(`INSERT INTO settings (key, value, updated_at) VALUES (?1, '1', ?2)
		ON CONFLICT (key) DO UPDATE SET value = CAST(CAST(value AS INTEGER) + 1 AS TEXT), updated_at = ?2`, settings.ErasureGeneration, tx.Now.Unix())
	return counts, err
}

// ErasedList is the file of erased people's random ids, beside the database and
// outside every backup, so the built-in restore cannot bring anyone back. It
// holds uids, never row numbers, which a restore can give to someone new.
type ErasedList string

func ErasedListIn(dataDir string) ErasedList {
	return ErasedList(filepath.Join(dataDir, "erased.list"))
}

// Add appends a uid and waits until the disk has it.
func (l ErasedList) Add(uid string) error {
	if l == "" {
		return errors.New("accounts: no erased list")
	}
	f, err := os.OpenFile(string(l), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	// Every line is a uid's length: a line a crash cut short is ended
	// first, so it cannot run into this one.
	line := uid + "\n"
	if st.Size()%int64(len(line)) != 0 {
		line = "\n" + line
	}
	if _, err := f.WriteString(line); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if st.Size() > 0 {
		return nil
	}
	dir, err := os.Open(filepath.Dir(string(l))) // a new file's name must reach the disk too
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// EraseListed erases everyone on the list who is not a tombstone already,
// as the system: at every start, and in a restored database before it goes
// live. A list that is there but cannot be read stops both.
func EraseListed(ctx context.Context, e *write.Executor, l ErasedList) error {
	b, err := os.ReadFile(string(l))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("accounts: read the erased list: %w", err)
	}
	for _, uid := range strings.Fields(string(b)) {
		if err := e.Run(ctx, write.System(), Erase{PersonUID: uid, again: true}); err != nil {
			return err
		}
	}
	return nil
}
