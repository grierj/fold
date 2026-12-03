package app

import (
	"time"

	"fold/internal/accounts"
	"fold/internal/clock"
	"fold/internal/policy"
	"fold/internal/ratelimit"
)

// limits holds every in-memory rate limiter and lockout used by HTTP handlers
// in one auditable place.
type limits struct {
	signinPair       *ratelimit.Limiter // one address from one client
	signinAddress    *ratelimit.Limiter // one address from anywhere: the inbox flood cap
	signinClient     *ratelimit.Limiter // anything from one client
	signinCodeEmail  *ratelimit.Lockout // 6-digit sign-in code guesses per inbox (R111)
	signinCodeClient *ratelimit.Limiter // 6-digit sign-in code guesses per client (R111)
	setupCode        *ratelimit.Limiter // setup code guesses from one client
	setupMail        *ratelimit.Limiter // test messages sent during setup
	requests         *ratelimit.Limiter // account requests from the whole site
	newGroups        *ratelimit.Limiter // groups one person starts
	groupActions     *ratelimit.Limiter // other changes one person makes to groups
	newEvents        *ratelimit.Limiter // events one person schedules
	eventChanges     *ratelimit.Limiter // edits one person makes to events
	nameSearch       *ratelimit.Limiter // name searches one person makes for hosts or attendance
	attendance       *ratelimit.Limiter // attendance changes one person makes
	answers          *ratelimit.Limiter // answers one person gives
	profile          *ratelimit.Limiter // changes one person makes to their own profile
	invites          *ratelimit.Limiter // invitations sent by one person
	invitesSite      *ratelimit.Limiter // invitations sent from the whole site
	guests           *ratelimit.Limiter // guest RSVPs asked for from the whole site
	manage           *ratelimit.Limiter // manage-link cancels from one client
	feedToken        *ratelimit.Limiter // reads of one calendar feed link
	feedClient       *ratelimit.Limiter // calendar feed reads from one client, a church's wifi included
	unsubClient      *ratelimit.Limiter // unsubscribe opens or one-clicks from one client, a mail provider included
	unsubToken       *ratelimit.Limiter // uses of one unsubscribe link
	announce         *ratelimit.Limiter // previews, tests and sends one person makes in the composer
	hookClient       *ratelimit.Limiter // webhook records from one client, Postmark's senders included
	webhook          *ratelimit.Limiter // webhook secrets one admin makes
	clearStop        *ratelimit.Limiter // bounces and complaints one admin clears
	admins           *ratelimit.Limiter // admins one admin makes or removes
	emailPerson      *ratelimit.Limiter // email changes one person asks for
	emailAddress     *ratelimit.Limiter // email changes to one new inbox, from anyone
	emailStart       *ratelimit.Limiter // email changes one admin starts for others (R85)
	codeTries        *ratelimit.Lockout // second-factor codes one admin gives (docs/HAZARDS.md section 9)
	codeSetup        *ratelimit.Limiter // second-factor setups one admin starts and confirms
	importFiles      *ratelimit.Limiter // spreadsheets one admin sends to import
	imported         *ratelimit.Limiter // people one admin creates by import (R74)
	churchExport     *ratelimit.Limiter // asks for the church's data, by every admin together
	ownExports       *ratelimit.Limiter // downloads of one person's own data
}

func newLimits(c clock.Clock) limits {
	rule := func(n int, per time.Duration) ratelimit.Rule { return ratelimit.Rule{N: n, Per: per} }
	lim := func(rules ...ratelimit.Rule) *ratelimit.Limiter { return ratelimit.New(c, rules...) }
	return limits{
		signinPair:       lim(rule(3, time.Hour), rule(10, 24*time.Hour)),
		signinAddress:    lim(rule(6, time.Hour), rule(20, 24*time.Hour)),
		signinClient:     lim(rule(20, time.Hour), rule(100, 24*time.Hour)),
		signinCodeEmail:  ratelimit.NewLockout(c, rule(accounts.MaxSignInCodeTries, accounts.SignInCodeLife)),
		signinCodeClient: lim(rule(20, accounts.SignInCodeLife)),
		setupCode:        lim(rule(10, time.Hour)),
		setupMail:        lim(rule(10, time.Hour), rule(30, 24*time.Hour)),
		requests:         lim(rule(20, time.Hour), rule(60, 24*time.Hour)),
		newGroups:        lim(rule(5, 24*time.Hour)),
		groupActions:     lim(rule(120, time.Hour)),
		newEvents:        lim(rule(20, 24*time.Hour)),
		eventChanges:     lim(rule(120, time.Hour)),
		nameSearch:       lim(rule(60, time.Hour)),
		attendance:       lim(rule(600, time.Hour)),
		answers:          lim(rule(120, time.Hour)),
		profile:          lim(rule(30, time.Hour)),
		invites:          lim(rule(20, 24*time.Hour)),
		invitesSite:      lim(rule(100, 24*time.Hour)),
		guests:           lim(rule(100, time.Hour), rule(500, 24*time.Hour)),
		manage:           lim(rule(20, time.Hour)),
		feedToken:        lim(rule(60, time.Hour)),
		feedClient:       lim(rule(1200, time.Hour)),
		unsubClient:      lim(rule(300, time.Hour)),
		unsubToken:       lim(rule(20, time.Hour)),
		announce:         lim(rule(60, time.Hour)),
		// A bounce or complaint is one request; an announcement to the
		// whole church that bounces for a tenth of it is about 50.
		hookClient: lim(rule(600, time.Hour)),
		webhook:    lim(rule(10, time.Hour)),
		clearStop:  lim(rule(60, time.Hour)),
		admins:     lim(rule(10, time.Hour)),
		// Each change's second step emails its new address once.
		emailPerson:  lim(rule(3, time.Hour), rule(10, 24*time.Hour)),
		emailAddress: lim(rule(3, time.Hour), rule(5, 24*time.Hour)),
		emailStart:   lim(rule(5, time.Hour), rule(20, 24*time.Hour)),
		codeTries:    ratelimit.NewLockout(c, codeTries...),
		codeSetup:    lim(rule(30, time.Hour)),
		importFiles:  lim(rule(20, time.Hour)),
		imported:     lim(rule(policy.ImportsPerDay, 24*time.Hour)),
		churchExport: lim(rule(1, policy.ChurchExportEvery)),
		ownExports:   lim(rule(policy.OwnExportsPerDay, 24*time.Hour)),
	}
}
