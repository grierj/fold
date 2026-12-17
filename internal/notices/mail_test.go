package notices

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"fold/internal/policy"
	"fold/internal/testenv"
	"fold/internal/write"
)

// Each pair gives the email setting for
// someone who said Going or Maybe, and for someone waiting.
var planned = map[string][2]policy.Switch{
	Promoted:            {policy.Always, policy.Always},
	DateCancelled:       {policy.Always, policy.EventUpdates},
	DatesDropped:        {policy.Always, policy.EventUpdates},
	DatesMoved:          {policy.Always, policy.EventUpdates},
	EventDeleted:        {policy.Always, policy.EventUpdates},
	AnswerRemoved:       {policy.Always, policy.Always},
	AnswerRemovedAll:    {policy.Always, policy.Always},
	NoRoom:              {policy.EventUpdates, policy.EventUpdates},
	DatesRestored:       {policy.EventUpdates, policy.EventUpdates},
	DatesRetimed:        {policy.EventUpdates, policy.EventUpdates},
	LocationChanged:     {policy.EventUpdates, policy.EventUpdates},
	TimeAndPlaceChanged: {policy.EventUpdates, policy.EventUpdates},
	DateChanged:         {policy.EventUpdates, policy.EventUpdates},
	SignupAddedByLeader: {policy.EventUpdates, policy.EventUpdates},
	SignupClaimRemoved:  {policy.EventUpdates, policy.EventUpdates},
	SignupSlotRemoved:   {policy.EventUpdates, policy.EventUpdates},
	EventOpened:         {policy.EventUpdates, policy.EventUpdates},
	HostNamed:           {policy.EventUpdates, policy.EventUpdates},
	RoomQueue:           {policy.AdminNotices, policy.AdminNotices}, RoomApproved: {policy.EventUpdates, policy.EventUpdates}, RoomDeclined: {policy.EventUpdates, policy.EventUpdates}, RoomShared: {policy.EventUpdates, policy.EventUpdates},
	RoomNeeded:            {policy.EventUpdates, policy.EventUpdates},
	GroupApproved:         {policy.GroupUpdates, policy.GroupUpdates},
	GroupRejected:         {policy.GroupUpdates, policy.GroupUpdates},
	GroupDeleted:          {policy.Always, policy.GroupUpdates},
	MemberAdded:           {policy.GroupUpdates, policy.GroupUpdates},
	MemberImported:        {policy.Bell, policy.Bell},
	MadeLeader:            {policy.GroupUpdates, policy.GroupUpdates},
	Invited:               {policy.GroupUpdates, policy.GroupUpdates},
	GuardianConsent:       {policy.Always, policy.Always},
	AccountRequested:      {policy.AdminNotices, policy.AdminNotices},
	GroupInvitationReview: {policy.AdminNotices, policy.AdminNotices},
	GroupRequested:        {policy.AdminNotices, policy.AdminNotices},
	AnnouncementRefused:   {policy.Always, policy.Always},
	BroadcastNotOn:        {policy.Bell, policy.Bell},
	AdminMade:             {policy.AdminNotices, policy.AdminNotices}, // the person it is about: always (selfAlways)
	AdminRemoved:          {policy.AdminNotices, policy.AdminNotices},
	EmailChangeStarted:    {policy.Always, policy.Always},
	SecondFactorReset:     {policy.Always, policy.Always},
	RecoveryCodeUsed:      {policy.Always, policy.Always},
	AuthenticatorSetUp:    {policy.Always, policy.Always},
	CodeEntryLocked:       {policy.Always, policy.Always},
	ExportReady:           {policy.Bell, policy.Bell},
	ExportStopped:         {policy.Bell, policy.Bell},
	ExportDownloaded:      {policy.Always, policy.Always},
	PersonErased:          {policy.Always, policy.Always}, // every admin is told
	AdminMadeFromServer:   {policy.Always, policy.Always}, // fold make-admin
	SettingCleared:        {policy.Bell, policy.Bell},
	ExportCleanupFailed:   {policy.Bell, policy.Bell},
	// The bell here, and their own email, always sent (AuditTold).
	AuditAsked:      {policy.Bell, policy.Bell},
	AuditApproved:   {policy.Bell, policy.Bell},
	AuditRefused:    {policy.Bell, policy.Bell},
	AuditWithdrawn:  {policy.Bell, policy.Bell},
	AuditLapsed:     {policy.Bell, policy.Bell},
	AuditReady:      {policy.Bell, policy.Bell},
	AuditDownloaded: {policy.Bell, policy.Bell},
	AuditStopped:    {policy.Bell, policy.Bell},
}

// selfAlways are the kinds always sent to the person they are about.
var selfAlways = []string{AdminMade, AdminRemoved}

// declaredKinds reads the kinds declared in notices.go's "Kinds." block,
// so a kind added there and nowhere else is still seen.
func declaredKinds(t *testing.T) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "notices.go", nil, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST || g.Doc == nil || !strings.HasPrefix(g.Doc.Text(), "Kinds.") {
			continue
		}
		for _, s := range g.Specs {
			for _, v := range s.(*ast.ValueSpec).Values {
				kind, _ := strconv.Unquote(v.(*ast.BasicLit).Value)
				out = append(out, kind)
			}
		}
	}
	if len(out) < len(planned) {
		t.Fatalf("found %d declared kinds", len(out))
	}
	return out
}

func TestEveryKindHasItsSwitch(t *testing.T) {
	for _, kind := range declaredKinds(t) {
		want, ok := planned[kind]
		if !ok {
			t.Errorf("%s is not in PLAN's table", kind)
			continue
		}
		for i, answer := range []string{policy.AnswerGoing, policy.AnswerWaiting} {
			if got, err := MailSwitch(New{Kind: kind, Answer: answer}); err != nil || got != want[i] {
				t.Errorf("%s to %s: %q %v, want %q", kind, answer, got, err, want[i])
			}
		}
	}
	if len(mailing) != len(planned) {
		t.Errorf("the table has %d kinds, PLAN %d", len(mailing), len(planned))
	}
	for kind := range mailing {
		got, _ := MailSwitch(New{Kind: kind, PersonID: 7, SubjectID: 7})
		want, _ := MailSwitch(New{Kind: kind})
		if slices.Contains(selfAlways, kind) {
			want = policy.Always
		}
		if got != want {
			t.Errorf("%s to the person it is about: %q, want %q", kind, got, want)
		}
	}
	env := testenv.New(t)
	person(t, env, 1, "active", false)
	if err := env.Exec.Run(context.Background(), write.System(), add{{PersonID: 1, Kind: "made.up"}}); err == nil {
		t.Fatal("a kind with no switch was added")
	}
}

type add []New

func (add) Action() string             { return "test.notices" }
func (c add) Apply(tx *write.Tx) error { return AddMany(tx, c) }

func person(t *testing.T, env *testenv.Env, id int64, status string, admin bool) {
	t.Helper()
	if _, err := env.Writer.Exec(`INSERT INTO people (id, uid, name, email, status, is_admin, created_at, updated_at) VALUES (?, ?, 'P', ?, ?, ?, 0, 0)`,
		id, "p"+strconv.FormatInt(id, 10), "p"+strconv.FormatInt(id, 10)+"@example.org", status, admin); err != nil {
		t.Fatal(err)
	}
}

// jobs counts the email jobs queued by notice kind: [always, optional].
func jobs(t *testing.T, env *testenv.Env, personID int64) map[string][2]int {
	t.Helper()
	rows, err := env.Writer.Query(`SELECT n.kind, j.kind FROM jobs j JOIN notices n ON n.id = j.ref WHERE j.kind IN (?, ?) AND n.person_id = ?`,
		JobMail, JobOptionalMail, personID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string][2]int{}
	for rows.Next() {
		var kind, job string
		rows.Scan(&kind, &job)
		c := out[kind]
		if job == JobMail {
			c[0]++
		} else {
			c[1]++
		}
		out[kind] = c
	}
	return out
}

func everyKind(person int64) add {
	var ns add
	for kind := range planned {
		ns = append(ns, New{PersonID: person, Kind: kind, Answer: policy.AnswerWaiting})
	}
	return ns
}

// A switch that is off stops exactly its kinds' email, and nothing else;
// always-sent mail goes whatever is off, and a kind for the bell alone is never
// emailed. The bell has every notice either way.
func TestEachSwitchStopsOnlyItsKinds(t *testing.T) {
	for _, off := range []policy.Switch{"none", policy.GroupUpdates, policy.EventUpdates, policy.LeaderMessages, policy.AdminNotices, policy.AllOptional} {
		t.Run(string(off), func(t *testing.T) {
			env := testenv.New(t)
			person(t, env, 1, "active", true)
			if off != "none" {
				if _, err := env.Writer.Exec(`INSERT INTO mail_off (person_id, kind) VALUES (1, ?)`, string(off)); err != nil {
					t.Fatal(err)
				}
			}
			// A day apart, so the always-sent cap (UrgentPerDay) holds none back.
			for _, n := range everyKind(1) {
				env.Clock.Advance(25 * time.Hour)
				if err := env.Exec.Run(context.Background(), write.System(), add{n}); err != nil {
					t.Fatal(err)
				}
			}
			got := jobs(t, env, 1)
			for kind, s := range planned {
				want := [2]int{0, 1}
				switch {
				case s[1] == policy.Always:
					want = [2]int{1, 0}
				case s[1] == policy.Bell || s[1] == off || off == policy.AllOptional:
					want = [2]int{0, 0}
				}
				if got[kind] != want {
					t.Errorf("%s with %q off: %v, want %v", kind, off, got[kind], want)
				}
			}
			if n := env.Count(t, `SELECT count(*) FROM notices`); n != len(planned) {
				t.Errorf("the bell has %d", n)
			}
			// Each optional email has its own link, and none for a kind off.
			if links, sent := env.Count(t, `SELECT count(*) FROM unsubscribes WHERE person_id = 1`), env.Count(t, `SELECT count(*) FROM jobs WHERE kind = ?`, JobOptionalMail); links != sent ||
				env.Count(t, `SELECT count(*) FROM unsubscribes WHERE kind = ?`, string(off)) != 0 {
				t.Errorf("%d links for %d optional emails", links, sent)
			}
		})
	}
}

func TestAGuestGetsOnlyTheirTwoKinds(t *testing.T) {
	env := testenv.New(t)
	person(t, env, 1, "guest", false)
	if err := env.Exec.Run(context.Background(), write.System(), everyKind(1)); err != nil {
		t.Fatal(err)
	}
	for kind, c := range jobs(t, env, 1) {
		if s := planned[kind][1]; c[1] > 0 && s != policy.EventUpdates {
			t.Errorf("a guest was sent %s under %s", kind, s)
		}
	}
	if n := env.Count(t, `SELECT count(*) FROM unsubscribes WHERE person_id = 1 AND kind <> 'event'`); n != 0 {
		t.Fatalf("%d links for other kinds", n)
	}
	events := 0
	for _, s := range planned {
		if s[1] == policy.EventUpdates {
			events++
		}
	}
	if n := env.Count(t, `SELECT count(*) FROM unsubscribes WHERE person_id = 1`); n != events {
		t.Fatalf("%d links for %d event updates", n, events)
	}
}

func TestDailyCaps(t *testing.T) {
	env := testenv.New(t)
	person(t, env, 1, "active", true)
	var ns add
	for range UrgentPerDay + 2 {
		ns = append(ns, New{PersonID: 1, Kind: AnswerRemoved})
	}
	for _, kind := range []string{DatesRetimed, DatesRestored, HostNamed} {
		for range 8 {
			ns = append(ns, New{PersonID: 1, Kind: kind})
		}
	}
	if err := env.Exec.Run(context.Background(), write.System(), ns); err != nil {
		t.Fatal(err)
	}
	always, optional := env.Count(t, `SELECT count(*) FROM jobs WHERE kind = ?`, JobMail), env.Count(t, `SELECT count(*) FROM jobs WHERE kind = ?`, JobOptionalMail)
	if always != UrgentPerDay || optional != OptionalPerDay || env.Count(t, `SELECT count(*) FROM notices`) != len(ns) {
		t.Fatalf("queued %d always and %d optional of %d notices", always, optional, len(ns))
	}
	env.Clock.Advance(25 * time.Hour)
	if err := env.Exec.Run(context.Background(), write.System(), add{{PersonID: 1, Kind: AnswerRemoved}, {PersonID: 1, Kind: HostNamed}}); err != nil {
		t.Fatal(err)
	}
	if env.Count(t, `SELECT count(*) FROM jobs`) != UrgentPerDay+OptionalPerDay+2 {
		t.Fatal("the next day's email didn't go")
	}
}

// Reminders count toward OptionalPerDay with the notices: past it, an
// optional notice queues no email, and the bell still has it.
func TestRemindersCountTowardTheOptionalCap(t *testing.T) {
	env := testenv.New(t)
	person(t, env, 1, "active", false)
	for _, q := range []string{
		`INSERT INTO events (id, uid, title, visibility, zone, starts_local, minutes, repeat, created_at, updated_at) VALUES (1, 'e1', 'Supper', 'church', 'America/Boise', '2026-12-01T18:00', 60, 'weekly', 0, 0)`,
		`INSERT INTO dates (id, uid, event_id, day, starts_at, ends_at, starts_local) VALUES (1, 'd1', 1, '2026-12-01', 0, 0, '2026-12-01T18:00')`,
	} {
		if _, err := env.Writer.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for i := range OptionalPerDay {
		env.Writer.Exec(`INSERT INTO dates (id, uid, event_id, day, starts_at, ends_at, starts_local) VALUES (?, ?, 1, ?, 0, 0, '')`, i+2, "d"+strconv.Itoa(i+2), strconv.Itoa(i))
		env.Writer.Exec(`INSERT INTO reminders (id, date_id, person_id, state) VALUES (?, ?, 1, 'queued')`, i+1, i+2)
		env.Writer.Exec(`INSERT INTO jobs (kind, ref, run_at, created_at) VALUES (?, ?, 0, ?)`, JobReminder, i+1, env.Clock.Now().Unix())
	}
	if err := env.Exec.Run(context.Background(), write.System(), add{{PersonID: 1, Kind: HostNamed}}); err != nil {
		t.Fatal(err)
	}
	if env.Count(t, `SELECT count(*) FROM jobs WHERE kind = ?`, JobOptionalMail) != 0 || env.Count(t, `SELECT count(*) FROM notices`) != 1 {
		t.Fatal("an optional notice past the day's reminders emailed")
	}
}

// An unsubscribe link lasts UnsubscribeLife; the nightly cleanup deletes
// older ones, and a younger one stays.
func TestOldUnsubscribeLinksAreCleanedUp(t *testing.T) {
	env := testenv.New(t)
	person(t, env, 1, "active", false)
	now := env.Clock.Now()
	for i, age := range []time.Duration{UnsubscribeLife + time.Hour, UnsubscribeLife - 24*time.Hour} {
		if _, err := env.Writer.Exec(`INSERT INTO unsubscribes (person_id, kind, token_hash, created_at) VALUES (1, 'group', ?, ?)`,
			[]byte{byte(i)}, now.Add(-age).Unix()); err != nil {
			t.Fatal(err)
		}
	}
	if err := env.Exec.Run(context.Background(), write.System(), cleanup{}); err != nil {
		t.Fatal(err)
	}
	if n := env.Count(t, `SELECT count(*) FROM unsubscribes WHERE token_hash = x'01'`); n != 1 || env.Count(t, `SELECT count(*) FROM unsubscribes`) != 1 {
		t.Fatal("the cleanup took the wrong links")
	}
}
