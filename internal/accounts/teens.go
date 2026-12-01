package accounts

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"fold/internal/answers"
	"fold/internal/db"
	"fold/internal/keys"
	"fold/internal/notices"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/settings"
	"fold/internal/write"
)

func churchToday(tx *write.Tx) (time.Time, error) {
	var zone string
	if err := tx.QueryRow("SELECT value FROM settings WHERE key = ?", settings.ChurchZone).Scan(&zone); err != nil {
		return time.Time{}, err
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return time.Time{}, err
	}
	return tx.Now.In(loc), nil
}

func ageAt(birth string, today time.Time) (int, bool) {
	d, err := time.Parse(time.DateOnly, birth)
	if err != nil || d.Year() < 1 || birth > today.Format(time.DateOnly) {
		return 0, false
	}
	age := today.Year() - d.Year()
	if today.Month() < d.Month() || (today.Month() == d.Month() && today.Day() < d.Day()) {
		age--
	}
	return age, true
}

// registerTeen runs only after proof of the teen's inbox. A repeated request can
// nominate a guardian again while waiting, but cannot replace a verified link or DOB.
func registerTeen(tx *write.Tx, name, email, birthDate, guardianEmail string) error {
	p, err := people.ByEmail(tx.Context(), tx, email)
	switch {
	case errors.Is(err, people.ErrNotFound):
		p.UID = people.NewUID()
		res, err := tx.Exec(`INSERT INTO people(uid,name,email,status,teen_birth_date,contact_hidden,created_at,updated_at) VALUES (?,?,?,'pending',?,1,?,?)`, p.UID, name, email, birthDate, tx.Now.Unix(), tx.Now.Unix())
		if err != nil {
			return err
		}
		p.ID, err = res.LastInsertId()
		if err != nil {
			return err
		}
	case err != nil:
		return err
	case p.Status == people.StatusPending || p.Guest():
		var verified bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM teen_guardians WHERE teen_id=? AND approved_at IS NOT NULL)`, p.ID).Scan(&verified); err != nil {
			return err
		}
		if verified {
			return nil
		}
		if _, err := tx.Exec(`UPDATE people SET disabled_from=CASE WHEN status='guest' THEN status ELSE disabled_from END,status='pending',teen_birth_date=coalesce(teen_birth_date,?), contact_hidden=1, name=?, requested_at=NULL WHERE id=?`, birthDate, name, p.ID); err != nil {
			return err
		}
		if err := suspendConsent(tx, p.ID); err != nil {
			return err
		}
	default:
		return nil
	}
	guardian, err := people.ByEmail(tx.Context(), tx, guardianEmail)
	if err != nil && !errors.Is(err, people.ErrNotFound) {
		return err
	}
	if _, err := tx.Exec("DELETE FROM teen_guardians WHERE teen_id=?", p.ID); err != nil {
		return err
	}
	if err == nil && policy.AdultMember(guardian.Policy()) {
		if _, err := tx.Exec("INSERT INTO teen_guardians(teen_id,guardian_id) VALUES(?,?)", p.ID, guardian.ID); err != nil {
			return err
		}
		tx.Subject(guardian.UID)
	}
	tx.Subject(p.UID)
	if err := notices.ToAdmins(tx, notices.New{Kind: notices.AccountRequested, SubjectID: p.ID}); err != nil {
		return err
	}
	return tx.Enqueue(write.NewJob{Kind: JobRequestReceived, Ref: p.ID})
}

type TeenReview struct {
	UID, Name, Guardian, GuardianEmail, Email, BirthDate string
	Version                                              int64
	policy.TeenConsent
	CanVerify, CanGrant, CanWithdraw, CanDecline bool
}

const teenReviewsSQL = `SELECT t.uid,t.name,t.email,t.teen_birth_date,t.version,coalesce(g.name,''),coalesce(g.email,''),coalesce(g.id,0),t.status='pending' AND t.disabled_from IS NULL,r.approved_at IS NOT NULL,r.guardian_at IS NOT NULL,
	(SELECT count(*) FROM people WHERE is_admin AND status='active')=1
	FROM people t LEFT JOIN teen_guardians r ON t.id=r.teen_id LEFT JOIN people g ON g.id=r.guardian_id AND g.status='active' AND g.teen_birth_date IS NULL
	WHERE t.teen_birth_date IS NOT NULL`

func scanTeen(row interface{ Scan(...any) error }, actor *policy.Person) (TeenReview, error) {
	var v TeenReview
	var firstApplication bool
	err := row.Scan(&v.UID, &v.Name, &v.Email, &v.BirthDate, &v.Version, &v.Guardian, &v.GuardianEmail, &v.GuardianID, &firstApplication, &v.Verified, &v.Granted, &v.SoleAdmin)
	v.CanDecline = firstApplication && policy.CanDecideAccount(actor)
	v.CanVerify, v.CanGrant, v.CanWithdraw = v.MayVerify(actor), v.MayGrant(actor), v.MayWithdraw(actor)
	if !policy.IsAdmin(actor) {
		v.Email, v.BirthDate, v.GuardianEmail = "", "", ""
	}
	return v, err
}

func TeenReviews(ctx context.Context, q db.Querier, actor *policy.Person) ([]TeenReview, error) {
	if !policy.AdultMember(actor) {
		return nil, nil
	}
	rows, err := q.QueryContext(ctx, teenReviewsSQL+` AND (? OR (g.id=? AND r.approved_at IS NOT NULL)) ORDER BY t.name COLLATE NOCASE,t.id`, policy.IsAdmin(actor), actor.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TeenReview
	for rows.Next() {
		v, err := scanTeen(rows, actor)
		if err != nil {
			return nil, err
		}
		if v.MayReview(actor) {
			out = append(out, v)
		}
	}
	return out, rows.Err()
}

type DecideTeen struct {
	UID, Decision string
	Version       int64
}

func (c DecideTeen) Action() string { return "teen." + c.Decision }
func (c DecideTeen) Apply(tx *write.Tx) error {
	if tx.Actor.Person == nil {
		return write.ErrNotAllowed
	}
	actor := tx.Actor.Person.Policy()
	p, err := byUID(tx, c.UID)
	if err != nil {
		return err
	}
	v, err := scanTeen(tx.QueryRow(teenReviewsSQL+" AND t.id=?", p.ID), actor)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !v.MayReview(actor)) {
		return write.ErrNotAllowed
	}
	if err != nil {
		return err
	}
	if v.Version != c.Version {
		return write.ErrConflict
	}
	now := tx.Now.Unix()
	switch c.Decision {
	case "decline":
		if !v.CanDecline {
			return write.ErrNotAllowed
		}
		tx.Subject(p.UID)
		// A link created before this decision must not re-create the
		// declined teen as a guest or redeem an old adult invitation.
		mac := tx.MAC(keys.GuestAddress, []byte(p.Email))
		if _, err := tx.Exec(cancelJobs(), p.ID, tx.Now.Unix(), p.Email, mac); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM links WHERE address_mac=?", mac); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM invitations WHERE email=?", p.Email); err != nil {
			return err
		}
		return deleteApplication(tx, p.ID)
	case "verify":
		if !v.CanVerify {
			return write.ErrNotAllowed
		}
		if _, err := tx.Exec("UPDATE teen_guardians SET admin_id=?, approved_at=? WHERE teen_id=?", actor.ID, now, p.ID); err != nil {
			return err
		}
		if actor.ID == v.GuardianID {
			tx.Detail("sole_admin_self_confirmation", "1")
		}
		err = notices.Add(tx, notices.New{PersonID: v.GuardianID, Kind: notices.GuardianConsent, SubjectID: p.ID})
	case "grant":
		if !v.CanGrant {
			return write.ErrNotAllowed
		}
		if _, err := tx.Exec("UPDATE teen_guardians SET guardian_at=? WHERE teen_id=?", now, p.ID); err != nil {
			return err
		}
		if p.Status == people.StatusPending {
			if _, err := tx.Exec("UPDATE people SET status='active',disabled_from=NULL WHERE id=?", p.ID); err != nil {
				return err
			}
			if _, err := answers.Restored(tx, p.ID); err != nil {
				return err
			}
			_, err = issueLinkAs(tx, p.ID, "signin", JobApprovedMail)
		}
	case "withdraw":
		if !v.CanWithdraw {
			return write.ErrNotAllowed
		}
		if err := suspendConsent(tx, p.ID); err != nil {
			return err
		}
		_, err = tx.Exec("DELETE FROM teen_guardians WHERE teen_id=?", p.ID)
	default:
		return write.ErrNotAllowed
	}
	if err != nil {
		return err
	}
	tx.Subject(p.UID)
	var guardianUID string
	if err := tx.QueryRow("SELECT uid FROM people WHERE id=?", v.GuardianID).Scan(&guardianUID); err != nil {
		return err
	}
	tx.Subject(guardianUID)
	_, err = tx.Exec("UPDATE people SET version=version+1,updated_at=? WHERE id=?", now, p.ID)
	return err
}

func teenConsentCurrent(tx *write.Tx, id int64) (bool, error) {
	var ok bool
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM teen_guardians r JOIN people g ON r.guardian_id=g.id WHERE r.teen_id=? AND g.status='active' AND g.teen_birth_date IS NULL AND r.guardian_at IS NOT NULL AND r.approved_at IS NOT NULL)`, id).Scan(&ok)
	return ok, err
}

func suspendConsent(tx *write.Tx, id int64) error {
	if _, err := tx.Exec(`UPDATE people SET disabled_from=CASE WHEN status='active' THEN status ELSE disabled_from END,status=CASE WHEN status='disabled' THEN status ELSE 'pending' END, requested_at=NULL,feed_hash=NULL,version=version+1,updated_at=? WHERE id=?`, tx.Now.Unix(), id); err != nil {
		return err
	}
	return closeAccountAccess(tx, id)
}

func guardianGone(tx *write.Tx, guardianID int64) error {
	rows, err := tx.Query(`SELECT t.id,t.uid FROM teen_guardians r JOIN people t ON t.id=r.teen_id WHERE r.guardian_id=? AND t.teen_birth_date IS NOT NULL`, guardianID)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		var uid string
		if err := rows.Scan(&id, &uid); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
		tx.Subject(uid)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if err := suspendConsent(tx, id); err != nil {
			return err
		}
	}
	_, err = tx.Exec("DELETE FROM teen_guardians WHERE guardian_id=? AND teen_id IN (SELECT id FROM people WHERE teen_birth_date IS NOT NULL)", guardianID)
	return err
}

// Birthdays leaves consent decisions in the sealed audit trail. An account
// still waiting now appears in the usual adult approval queue. A suspension
// survives a birthday.
type Birthdays struct{}

func (Birthdays) Action() string { return "teen.adulthood" }
func (Birthdays) Apply(tx *write.Tx) error {
	today, err := churchToday(tx)
	if errors.Is(err, sql.ErrNoRows) {
		return write.ErrNothing
	}
	if err != nil {
		return err
	}
	// Construct year-month-day as text so leap day never normalizes to March 1.
	cutoff := fmt.Sprintf("%04d-%02d-%02d", today.Year()-18, today.Month(), today.Day())
	rows, err := tx.Query(`SELECT id,uid,CASE WHEN status='pending' THEN coalesce(disabled_from,'') ELSE '' END FROM people WHERE teen_birth_date<=? ORDER BY id`, cutoff)
	if err != nil {
		return err
	}
	type birthday struct {
		id    int64
		prior string
	}
	var due []birthday
	for rows.Next() {
		var b birthday
		var uid string
		if err := rows.Scan(&b.id, &uid, &b.prior); err != nil {
			rows.Close()
			return err
		}
		due = append(due, b)
		tx.Subject(uid)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(due) == 0 {
		return write.ErrNothing
	}
	for _, b := range due {
		// Waiting for consent suspends an existing guest or member. At 18
		// they regain that standing. An independent suspension stays in force.
		if _, err := tx.Exec(`UPDATE people SET teen_birth_date=NULL,status=coalesce(nullif(?1,''),status),
			requested_at=CASE WHEN ?1='guest' THEN ?2 ELSE requested_at END,
			disabled_from=CASE WHEN status='disabled' THEN disabled_from END,
			version=version+1,updated_at=?2 WHERE id=?3`, b.prior, tx.Now.Unix(), b.id); err != nil {
			return err
		}
		// They can now answer the open invitation themselves as an adult.
		if _, err := tx.Exec(`UPDATE invitations SET teen_agreement=NULL WHERE person_id=? AND state='open' AND teen_agreement='teen'`, b.id); err != nil {
			return err
		}
		if b.prior != "" {
			if _, err := answers.Restored(tx, b.id); err != nil {
				return err
			}
			if _, err := issueLinkAs(tx, b.id, "signin", JobLinkMail); err != nil {
				return err
			}
		}
	}
	return nil
}
