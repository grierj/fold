package notices

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"fold/internal/db"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/settings"
	"fold/internal/write"
)

// JobAuditMail emails one person, or the church office, about a request to
// open the audit log. Its ref is the request; its secret, an AuditMail.
const JobAuditMail = "mail.audit"

// AuditMail is who one such email is for, and what it tells. The office's
// address is sealed in it when the email is queued, so changing the
// setting afterwards cannot send it elsewhere.
type AuditMail struct {
	What   string `json:"what"` // the notice kind
	Person int64  `json:"person,omitempty"`
	Office string `json:"office,omitempty"`
}

// AuditTold tells of a step in a request: every admin at the bell, and by
// email every admin, the office (R79) and the leaders given (R16). These
// are security notices that must not be suppressible: they go whatever
// anyone's switches, and outside the day's caps (amending R64 for these
// kinds only), so no one can be kept from hearing by being sent other
// mail first.
func AuditTold(tx *write.Tx, kind string, requestID, actorID int64, leaders []int64) error {
	rows, err := tx.Query(`SELECT id FROM people WHERE is_admin = 1 AND status = 'active' ORDER BY id`)
	if err != nil {
		return err
	}
	var admins []int64
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		admins = append(admins, id)
	}
	rows.Close()
	var ns []New
	for _, id := range admins {
		ns = append(ns, New{PersonID: id, Kind: kind, ActorID: actorID, RequestID: requestID})
	}
	if err := AddMany(tx, ns); err != nil {
		return err
	}
	var office string
	tx.QueryRow(`SELECT value FROM settings WHERE key = ?`, settings.OfficeEmail).Scan(&office)
	mails := []AuditMail{{What: kind, Office: office}}
	if office == "" {
		mails = nil
	}
	// Once each: a leader who is also an admin gets the admin's email.
	told := map[int64]bool{}
	for _, id := range append(admins, leaders...) {
		if !told[id] {
			told[id] = true
			mails = append(mails, AuditMail{What: kind, Person: id})
		}
	}
	for _, m := range mails {
		secret, _ := json.Marshal(m)
		if err := tx.Enqueue(write.NewJob{Kind: JobAuditMail, Ref: requestID, Secret: secret}); err != nil {
			return err
		}
	}
	return nil
}

// AuditWords words one step of a request, for the bell, its emails and its
// page alike: who asked, when, why and for what, and what then happened.
// Times are on the church's clock as it was when it was asked. kind may
// also be "audit.expired", which tells nobody but is shown on the page.
func AuditWords(ctx context.Context, q db.Querier, requestID int64, kind string) (Notice, error) {
	var n Notice
	var uid, purpose, scope, asker, about, decider, zone string
	var from, to, asked sql.NullInt64
	var lone bool
	err := q.QueryRowContext(ctx, `SELECT r.uid, r.purpose, r.scope, r.from_at, r.to_at, r.created_at, r.lone, a.name,
		coalesce(s.name, ''), coalesce(d.name, ''), r.zone
		FROM audit_requests r JOIN people a ON a.id = r.asker_id LEFT JOIN people s ON s.id = r.person_id LEFT JOIN people d ON d.id = r.decider_id
		WHERE r.id = ?`, requestID).Scan(&uid, &purpose, &scope, &from, &to, &asked, &lone, &asker, &about, &decider, &zone)
	if err != nil {
		return n, err
	}
	loc, err := time.LoadLocation(zone)
	if err != nil || zone == "" || zone == "Local" {
		loc = time.UTC
	}
	day := func(at int64) string { return time.Unix(at, 0).In(loc).Format("Mon, Jan 2, 2006") }
	who, by := sentence(people.Shown(asker)), sentence(people.Shown(decider))
	when := " on " + time.Unix(asked.Int64, 0).In(loc).Format("Monday, January 2, 2006 at 3:04 pm")
	what := "everything in the log"
	switch scope {
	case policy.AuditPerson:
		what = "the entries about " + people.Shown(about)
	case policy.AuditDates:
		what = "the entries from " + day(from.Int64) + " to " + day(to.Int64-1)
	}
	why := policy.AuditPurposes[purpose]
	theirs := who + "'s request to open the audit log, made" + when + ", for " + why
	n.Kind, n.Href, n.At = kind, "/admin/audit/"+uid, time.Unix(asked.Int64, 0)
	switch kind {
	case AuditAsked:
		n.Subject = "Someone asked to open the audit log"
		n.Text = who + " asked to open the church's sealed audit log" + when + ", for " + why + ". They asked for " + what + "."
		if lone {
			n.Text += " No other administrator has been one for 30 days or more to approve it, so every leader of an active group is told too, and it's released to them once these emails have gone."
		} else {
			n.Text += " Nothing is released unless another administrator approves it within 7 days."
		}
		n.Text += " If this is unexpected, talk with them about it."
	case AuditApproved:
		n.Subject = "The request to open the audit log was approved"
		n.Text = by + " approved " + theirs + ". " + who + " alone can download " + what + ", once, within 24 hours."
	case AuditRefused:
		n.Subject = "The request to open the audit log was refused"
		n.Text = by + " refused " + theirs + ". Nothing was released."
	case AuditWithdrawn:
		n.Subject = "The request to open the audit log was withdrawn"
		n.Text = who + " withdrew their request to open the audit log, made" + when + ". Nothing was released."
		if decider != "" { // their role ended: whoever removed them is its decider
			n.Text = who + " is no longer an administrator, so their request to open the audit log, made" + when + ", was withdrawn. Nothing was released."
		}
	case AuditStopped:
		n.Subject = "The request to open the audit log was stopped"
		n.Text = "The site was restored from a backup, so " + theirs + ", was stopped: the emails telling of it may not have gone. Nothing was released. It can be asked for again."
	case AuditLapsed:
		n.Subject = "The request to open the audit log lapsed"
		n.Text = theirs + ", lapsed after 7 days. Nothing was released."
	case AuditReady:
		n.Subject = "The audit log you asked for is ready"
		n.Text = "The audit log entries you asked for are ready. Only you can download them, once, within 24 hours, from the request's page."
	case AuditDownloaded:
		n.Subject = "The audit log was downloaded"
		n.Text = who + " downloaded " + what + ", as they asked" + when + ", for " + why + ". The file is no longer on the server."
	case "audit.expired":
		n.Text = "The file is no longer on the server: it wasn't downloaded within 24 hours, or it could no longer be opened."
	}
	return n, nil
}
