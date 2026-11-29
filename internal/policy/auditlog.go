package policy

import "time"

// Asking for the sealed audit log (P17, R6, R7, R16, R17, R79), the most
// abusable thing an admin can do (docs/HAZARDS.md section 9).

// Why a request is made, and its words.
const (
	AuditSafeguarding = "safeguarding"
	AuditLegal        = "legal"
	AuditSecurity     = "security"
)

var AuditPurposes = map[string]string{
	AuditSafeguarding: "a safeguarding concern",
	AuditLegal:        "a legal request",
	AuditSecurity:     "a security incident",
}

// What a request covers.
const (
	AuditPerson = "person"
	AuditDates  = "dates"
	AuditAll    = "all"
)

// A request's states. Open, approved and released are unfinished.
const (
	AuditOpen       = "open"
	AuditApproved   = "approved"
	AuditReleased   = "released"
	AuditDownloaded = "downloaded"
	AuditExpired    = "expired"
	AuditRefused    = "refused"
	AuditWithdrawn  = "withdrawn"
	AuditLapsed     = "lapsed"
)

const (
	AuditAskEvery = 24 * time.Hour      // one request a day for each admin
	AuditLapse    = 7 * 24 * time.Hour  // an undecided or unreleased request lapses
	AuditKept     = 24 * time.Hour      // the release waits this long for its download
	AuditBanner   = 30 * 24 * time.Hour // admin pages say a request was made
)

// AuditUnfinished: a request in this state holds the church's one request
// at a time.
func AuditUnfinished(state string) bool {
	return state == AuditOpen || state == AuditApproved || state == AuditReleased
}

// AuditAsk is what asking depends on.
type AuditAsk struct {
	Office      bool      // the office email is set (R79)
	Unfinished  bool      // some admin's request is unfinished
	LastAsked   time.Time // this admin's last request; zero if none
	OtherAdmins int       // active admins besides the asker
	// OtherLeaders counts the leaders of approved, active groups besides
	// the asker whom the site may email (R17).
	OtherLeaders int
}

// Why an admin may not ask now.
const (
	AuditNoOffice = "office"
	AuditBusy     = "busy"
	AuditToday    = "today"
	AuditAlone    = "alone"
)

// AuditRefusal is why an admin may not ask now, or "" when they may. Only
// an admin asks (IsAdmin), with their code given just now, checked by the
// command itself.
func AuditRefusal(a AuditAsk, now time.Time) string {
	switch {
	case !a.Office:
		return AuditNoOffice
	case a.Unfinished:
		return AuditBusy
	case !a.LastAsked.IsZero() && now.Before(a.LastAsked.Add(AuditAskEvery)):
		return AuditToday
	case a.OtherAdmins == 0 && a.OtherLeaders == 0:
		return AuditAlone
	}
	return ""
}

// AuditRequest is what a request's later steps depend on.
type AuditRequest struct {
	State     string
	Lone      bool
	AskerID   int64
	PersonID  int64 // the one person it is about, 0 if none
	AskedAt   time.Time
	DecidedAt time.Time // approved, when it is
	ReadyAt   time.Time // released, when it is
}

func (r AuditRequest) lapses(now time.Time) bool {
	return (r.State == AuditOpen && !now.Before(r.AskedAt.Add(AuditLapse))) ||
		(r.State == AuditApproved && !now.Before(r.DecidedAt.Add(AuditLapse)))
}

// CanDecideAudit: another admin approves or refuses an open request made
// while the church had more than one, before it lapses. Neither the asker
// nor the person it is about decides it.
func CanDecideAudit(p *Person, r AuditRequest, now time.Time) bool {
	return IsAdmin(p) && r.State == AuditOpen && !r.Lone && p.ID != r.AskerID && p.ID != r.PersonID && !r.lapses(now)
}

// CanWithdrawAudit: the asker withdraws their request before a decision.
func CanWithdrawAudit(p *Person, r AuditRequest, now time.Time) bool {
	return IsAdmin(p) && r.State == AuditOpen && p.ID == r.AskerID && !r.lapses(now)
}

// CanDownloadAudit: only the asker downloads the release, once, within
// AuditKept of it being ready.
func CanDownloadAudit(p *Person, r AuditRequest, now time.Time) bool {
	return IsAdmin(p) && r.State == AuditReleased && p.ID == r.AskerID && !now.Before(r.ReadyAt) && now.Before(r.ReadyAt.Add(AuditKept))
}

// AuditMails is how the emails telling of a lone admin's request stand.
type AuditMails struct{ Pending, Failed int }

// What a request's job does next.
const (
	AuditWait    = "wait"
	AuditRelease = "release"
	AuditLapses  = "lapse"
	AuditExpires = "expire"
)

// AuditNext is what is due for a request, or "" for nothing. An approved
// one is released. A lone admin's is released once every email telling of
// it has gone (R17): one still trying waits, and one that failed holds it
// until it lapses. A release nobody downloaded expires.
func AuditNext(r AuditRequest, m AuditMails, now time.Time) string {
	switch {
	case r.lapses(now):
		return AuditLapses
	case r.State == AuditApproved, r.State == AuditOpen && r.Lone && m.Pending == 0 && m.Failed == 0:
		return AuditRelease
	case r.State == AuditOpen && r.Lone && m.Pending > 0:
		return AuditWait
	case r.State == AuditReleased && !now.Before(r.ReadyAt.Add(AuditKept)):
		return AuditExpires
	}
	return ""
}
