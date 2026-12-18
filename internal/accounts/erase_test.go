package accounts

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"fold/internal/keys"
	"fold/internal/notices"
	"fold/internal/testenv"
	"fold/internal/write"
	"fold/migrations"
)

// schema is every table's columns on a migrated database, and the columns
// that point at people.
func schema(t *testing.T, w *sql.DB) (tables map[string][]string, toPeople map[string]bool) {
	t.Helper()
	tables, toPeople = map[string][]string{}, map[string]bool{}
	rows, err := w.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for rows.Next() {
		var n string
		rows.Scan(&n)
		names = append(names, n)
	}
	rows.Close()
	for _, n := range names {
		cols, err := w.Query(`SELECT name FROM pragma_table_info(?)`, n)
		if err != nil {
			t.Fatal(err)
		}
		for cols.Next() {
			var c string
			cols.Scan(&c)
			tables[n] = append(tables[n], c)
		}
		cols.Close()
		fks, err := w.Query(`SELECT "from" FROM pragma_foreign_key_list(?) WHERE "table" = 'people'`, n)
		if err != nil {
			t.Fatal(err)
		}
		for fks.Next() {
			var c string
			fks.Scan(&c)
			toPeople[n+"."+c] = true
		}
		fks.Close()
	}
	return tables, toPeople
}

// marked is every column a migration marks "personal" or "text". The
// marks on an ALTER TABLE sit after its semicolon, so they are read from
// the files, never from sqlite_master; a rebuilt table's columns belong to
// the table it becomes.
func marked(t *testing.T) map[string]bool {
	t.Helper()
	create := regexp.MustCompile(`^CREATE TABLE (\w+?)(_new)? \(`)
	column := regexp.MustCompile(`^\s+(\w+)\s+(TEXT|INTEGER|BLOB)\b.*--\s*(personal|text)\b`)
	alter := regexp.MustCompile(`^ALTER TABLE (\w+) ADD COLUMN (\w+) .*--\s*(personal|text)\b`)
	out := map[string]bool{}
	err := fs.WalkDir(migrations.FS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, _ := fs.ReadFile(migrations.FS, p)
		table := ""
		for sc := bufio.NewScanner(bytes.NewReader(b)); sc.Scan(); {
			line := sc.Text()
			if m := create.FindStringSubmatch(line); m != nil {
				table = m[1]
			} else if strings.HasPrefix(line, ")") {
				table = ""
			} else if m := column.FindStringSubmatch(line); m != nil && table != "" {
				out[table+"."+m[1]] = true
			} else if m := alter.FindStringSubmatch(line); m != nil {
				out[m[1]+"."+m[2]] = true
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func personal(col string) bool {
	switch col {
	case "person_id", "actor_id", "subject_id", "author_id", "inviter_id", "actor", "subjects", "details", "name", "text", "sealed", "secret":
		return true
	}
	return strings.HasSuffix(col, "_by") || strings.Contains(col, "email") || strings.Contains(col, "address")
}

// listed is where the inventory puts each column, or a whole table.
func listed(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	add := func(cols, where string) {
		for _, c := range strings.Fields(cols) {
			if prev, ok := out[c]; ok {
				t.Errorf("%s is listed twice: %s, and %s", c, prev, where)
			}
			out[c] = where
		}
	}
	for _, s := range inventory {
		add(s.cols, "cleared")
	}
	add(tombstone, "tombstoned")
	for cols, why := range kept {
		add(cols, "kept: "+why)
	}
	return out
}

// Every column that points at a person, or that a migration marks personal or
// text, or whose name says it could hold someone, is cleared, tombstoned or kept
// by a decision, and every table has its erasure decision. A table or column
// added later fails here until it has one.
func TestInventoryIsComplete(t *testing.T) {
	env := testenv.New(t)
	tables, toPeople := schema(t, env.Writer)
	marks := marked(t)
	if len(marks) < 18 || !marks["people.name"] || !marks["groups.decision_note"] || !marks["links.sealed"] {
		t.Fatalf("read only %d marked columns; the migrations' marks were not found", len(marks))
	}
	inv := listed(t)
	for table, cols := range tables {
		decided := inv[table] != ""
		for _, c := range cols {
			key := table + "." + c
			decided = decided || inv[key] != ""
			if inv[key] == "" && inv[table] == "" && (table == "people" || toPeople[key] || marks[key] || personal(c)) {
				t.Errorf("%s may hold a person: say in the erasure inventory whether it is cleared, tombstoned or kept, and by which decision", key)
			}
		}
		if !decided {
			t.Errorf("table %s has no erasure decision in the inventory", table)
		}
	}
	for key := range inv {
		table, col, _ := strings.Cut(key, ".")
		if cols, ok := tables[table]; !ok || (col != "" && !strings.Contains(" "+strings.Join(cols, " ")+" ", " "+col+" ")) {
			t.Errorf("the inventory lists %s, which the database does not have", key)
		}
	}
	for key := range marks {
		table, col, _ := strings.Cut(key, ".")
		if !strings.Contains(" "+strings.Join(tables[table], " ")+" ", " "+col+" ") {
			t.Errorf("the migrations mark %s, which the database does not have: the parse is wrong", key)
		}
	}
}

// loaded is a church where Sam, once an admin and now a group's co-leader,
// has a row of every kind, ready for Pat to erase him.
type loaded struct {
	env                     *testenv.Env
	pat, sam, wendy         int64
	samUID, patToken, email string
	jobs                    []int64 // pending, about Sam
	date, scheduled, sent   int64
}

const samName, samEmail = "Sam Member", "sam@example.org"

func load(t *testing.T) loaded {
	t.Helper()
	env := testenv.New(t)
	now := env.Clock.Now().Unix()
	l := loaded{env: env, samUID: "s" + strings.Repeat("a", 25), patToken: strings.Repeat("p", 43), email: samEmail}
	exec := func(q string, args ...any) int64 {
		t.Helper()
		res, err := env.Writer.Exec(q, args...)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	person := func(uid, name, email string, admin int) int64 {
		return exec(`INSERT INTO people (uid, name, email, status, is_admin, zone, contact_hidden, feed_hash, created_at, updated_at)
			VALUES (?, ?, ?, 'active', ?, 'America/Boise', 1, ?, ?, ?)`, uid, name, email, admin, []byte(uid), now, now)
	}
	l.pat = person("p"+strings.Repeat("a", 25), "Pat Admin", "pat@example.org", 1)
	l.sam = person(l.samUID, samName, samEmail, 0)
	l.wendy = person("w"+strings.Repeat("a", 25), "Wendy Waiting", "wendy@example.org", 0)
	exec(`INSERT INTO sessions (token_hash, person_id, created_at, renewed_at, expires_at, code_at) VALUES (?, ?, ?, ?, ?, ?)`,
		Hash(l.patToken), l.pat, now, now, now+3600, now)
	recovery := bytes.Repeat([]byte{1}, 320)
	for _, id := range []int64{l.pat, l.sam} {
		exec(`INSERT INTO second_factors (person_id, sealed, session_id, live_at, recovery, created_at) VALUES (?, x'00', 1, ?, ?, ?)`, id, now-60, recovery, now-60)
	}
	exec(`INSERT INTO sessions (token_hash, person_id, created_at, renewed_at, expires_at) VALUES (x'01', ?1, ?2, ?2, ?3), (x'02', ?1, ?2, ?2, ?3)`, l.sam, now, now+3600)
	exec(`INSERT INTO remembered_browsers (person_id, token_hash, created_at, expires_at) VALUES (?, x'03', ?, ?)`, l.sam, now, now+3600)
	g1 := exec(`INSERT INTO groups (uid, name, about, visibility, status, created_at, updated_at) VALUES ('g1', 'Tuesday Study', 'We read.', 'church', 'active', ?1, ?1)`, now)
	g2 := exec(`INSERT INTO groups (uid, name, about, visibility, status, created_at, updated_at) VALUES ('g2', 'Choir', '', 'public', 'active', ?1, ?1)`, now)
	exec(`INSERT INTO memberships (group_id, person_id, role, state, created_at, updated_at) VALUES (?1, ?2, 'leader', 'active', ?4, ?4), (?1, ?3, 'leader', 'active', ?4, ?4),
		(?5, ?3, 'member', 'active', ?4, ?4), (?5, ?6, 'member', 'active', ?4, ?4)`, g1, l.pat, l.sam, now, g2, l.wendy)
	event := exec(`INSERT INTO events (uid, group_id, title, visibility, zone, starts_local, minutes, repeat, seats, created_by, created_at, updated_at)
		VALUES ('e1', ?, 'Study night', 'church', 'America/Boise', '2026-12-01T19:00', 60, 'once', 1, ?, ?, ?)`, g1, l.sam, now, now)
	l.date = exec(`INSERT INTO dates (uid, event_id, day, starts_at, ends_at, starts_local) VALUES ('d1', ?, '2026-12-01', ?, ?, '2026-12-01T19:00')`, event, now+86400*6, now+86400*6+3600)
	past := exec(`INSERT INTO dates (uid, event_id, day, starts_at, ends_at, starts_local) VALUES ('d0', ?, '2026-11-24', ?, ?, '2026-11-24T19:00')`, event, now-86400, now-86400+3600)
	slot := exec(`INSERT INTO signup_slots (uid, date_id, title, position, created_at, updated_at)
		VALUES ('s1', ?1, 'Drinks', 1, ?2, ?2)`, l.date, now)
	exec(`INSERT INTO signup_claims (uid, slot_id, date_id, person_id, note, added_by, created_at, updated_at) VALUES
		('c1', ?1, ?2, ?3, ?4, NULL, ?6, ?6), ('c2', ?1, ?2, ?5, 'Tea', ?3, ?6, ?6)`, slot, l.date, l.sam, samName, l.wendy, now)
	exec(`INSERT INTO event_hosts (event_id, person_id, created_at) VALUES (?, ?, ?)`, event, l.sam, now)
	exec(`INSERT INTO answers (date_id, person_id, status, created_at, updated_at) VALUES (?1, ?2, 'going', ?3, ?3)`, l.date, l.sam, now)
	exec(`INSERT INTO answers (date_id, person_id, status, waiting_since, created_at, updated_at) VALUES (?1, ?2, 'waiting', ?3, ?3, ?3)`, l.date, l.wendy, now)
	exec(`INSERT INTO event_fees (event_id, person_id, status, note, marked_by, marked_at) VALUES
		(?1, ?2, 'waived', ?3, ?4, ?5), (?1, ?4, 'paid', 'Cash', ?2, ?5)`, event, l.sam, samName, l.wendy, now)
	exec(`INSERT INTO attendance (date_id, person_id) VALUES (?, ?)`, past, l.sam)
	exec(`INSERT INTO reminders (date_id, person_id, state) VALUES (?, ?, 'queued')`, l.date, l.sam)
	signin := exec(`INSERT INTO links (purpose, person_id, token_hash, created_at, expires_at) VALUES ('signin', ?, x'10', ?, ?)`, l.sam, now, now+3600)
	exec(`INSERT INTO links (purpose, person_id, date_id, token_hash, created_at, expires_at) VALUES ('manage', ?, ?, x'11', ?, ?)`, l.sam, l.date, now, now+3600)
	exec(`INSERT INTO links (purpose, person_id, sealed, token_hash, created_at, expires_at) VALUES ('email_new', ?, x'aa', x'12', ?, ?)`, l.sam, now, now+3600)
	guest := exec(`INSERT INTO links (purpose, date_id, sealed, address_mac, token_hash, created_at, expires_at) VALUES ('guest', ?, x'bb', ?, x'13', ?, ?)`,
		l.date, env.Keys.MAC(keys.GuestAddress, []byte(samEmail)), now, now+3600)
	teenRequest := exec(`INSERT INTO links (purpose, sealed, address_mac, token_hash, created_at, expires_at) VALUES ('teen_request', x'cc', ?, x'14', ?, ?)`,
		env.Keys.MAC(keys.GuestAddress, []byte(samEmail)), now, now+3600)
	notice := exec(`INSERT INTO notices (person_id, kind, actor_id, group_id, created_at) VALUES (?, 'member.leader', ?, ?, ?)`, l.sam, l.pat, g1, now)
	exec(`INSERT INTO notices (person_id, kind, actor_id, subject_id, created_at) VALUES (?1, 'admin.made', ?1, ?2, ?3)`, l.pat, l.sam, now)
	exec(`INSERT INTO notices (person_id, kind, actor_id, group_id, created_at) VALUES (?, 'member.added', ?, ?, ?)`, l.wendy, l.sam, g2, now)
	exec(`INSERT INTO mail_off (person_id, kind) VALUES (?, 'group')`, l.sam)
	exec(`INSERT INTO unsubscribes (person_id, kind, token_hash, created_at) VALUES (?, 'group', x'20', ?)`, l.sam, now)
	exec(`INSERT INTO mail_stops (person_id, kind, stream, address, since) VALUES (?, 'bounce', 'transactional', ?, ?)`, l.sam, samEmail, now)
	exec(`INSERT INTO invitations (uid, inviter_id, group_id, person_id, created_at, expires_at) VALUES ('i1', ?, ?, ?, ?, ?)`, l.pat, g2, l.sam, now, now+3600)
	byEmail := exec(`INSERT INTO invitations (uid, inviter_id, name, email, token_hash, created_at, expires_at) VALUES ('i2', ?, ?, ?, x'30', ?, ?)`, l.pat, samName, samEmail, now, now+3600)
	exec(`INSERT INTO invitations (uid, inviter_id, name, email, token_hash, created_at, expires_at) VALUES ('i3', ?, 'Xavier', 'x@example.org', x'31', ?, ?)`, l.sam, now, now+3600)
	exec(`INSERT INTO imports (uid, person_id, sealed, rows, created_at, expires_at) VALUES ('m1', ?, x'cc', 1, ?, ?)`, l.pat, now, now+3600)
	// Pat's announcement names Sam, and stays; Sam's own sent one stays from a
	// former member, and his scheduled one is cancelled.
	pats := exec(`INSERT INTO messages (uid, author_id, audience, group_id, subject, body, state, send_at, sent_at, created_at, updated_at)
		VALUES ('a1', ?, 'group', ?, 'Welcome', 'Say hello to Sam Member.', 'sent', ?, ?, ?, ?)`, l.pat, g1, now, now, now, now)
	l.sent = exec(`INSERT INTO messages (uid, author_id, audience, group_id, subject, body, state, send_at, sent_at, created_at, updated_at)
		VALUES ('a2', ?, 'group', ?, 'Snacks', 'Bring cookies.', 'sent', ?, ?, ?, ?)`, l.sam, g1, now, now, now, now)
	l.scheduled = exec(`INSERT INTO messages (uid, author_id, audience, group_id, subject, body, state, send_at, created_at, updated_at)
		VALUES ('a3', ?, 'group', ?, 'Later', 'Next week.', 'scheduled', ?, ?, ?)`, l.sam, g1, now+3600, now, now)
	recipient := exec(`INSERT INTO recipients (message_id, person_id, state) VALUES (?, ?, 'queued')`, pats, l.sam)
	var reminder int64
	env.Writer.QueryRow(`SELECT id FROM reminders WHERE person_id = ?`, l.sam).Scan(&reminder)
	for kind, ref := range map[string]int64{JobLinkMail: signin, JobGuestConfirm: guest, JobTeenRequest: teenRequest, notices.JobMail: notice, JobAccountExists: l.sam,
		JobInvitationMail: byEmail, "mail.announcement": recipient, notices.JobReminder: reminder, "announce.send": l.scheduled} {
		l.jobs = append(l.jobs, exec(`INSERT INTO jobs (kind, ref, secret, run_at, created_at) VALUES (?, ?, x'dd', ?, ?)`, kind, ref, now+60, now))
	}
	return l
}

func (l loaded) erase(t *testing.T) {
	t.Helper()
	err := l.env.Exec.Run(context.Background(), write.Session(Hash(l.patToken)), Erase{PersonUID: l.samUID, List: ErasedListIn(l.env.Dir)})
	if err != nil {
		t.Fatal(err)
	}
}

// A person with a row of every kind is erased. Nothing of theirs is left but the
// tombstone; their name and address remain only in the sealed log's own rows and
// in announcements others wrote; seats they held go to the next person waiting;
// and the chain still holds.
func TestEraseLeavesNothingOfThem(t *testing.T) {
	l := load(t)
	env := l.env
	ctx := context.Background()
	if err := env.Exec.Run(ctx, write.System(), said{samName + " " + samEmail}); err != nil {
		t.Fatal(err)
	}
	l.erase(t)

	if env.Count(t, `SELECT count(*) FROM event_fees WHERE person_id = ?`, l.sam) != 0 ||
		env.Count(t, `SELECT count(*) FROM event_fees WHERE person_id = ? AND marked_by IS NULL AND status = 'paid' AND note = 'Cash'`, l.wendy) != 1 {
		t.Error("erasure should delete Sam's fee and keep Wendy's without the marker")
	}
	if env.Count(t, `SELECT count(*) FROM signup_claims WHERE uid = 'c1'`) != 0 ||
		env.Count(t, `SELECT count(*) FROM signup_claims WHERE person_id = ? AND added_by IS NULL AND note = 'Tea'`, l.wendy) != 1 {
		t.Error("erasure should remove Sam's claim and leave Wendy's without the organizer")
	}
	tables, toPeople := schema(t, env.Writer)
	inv := listed(t)
	for key := range toPeople {
		if inv[key] != "cleared" {
			continue
		}
		table, col, _ := strings.Cut(key, ".")
		if n := env.Count(t, `SELECT count(*) FROM `+table+` WHERE `+col+` = ?`, l.sam); n != 0 {
			t.Errorf("%s still has %d of Sam's rows", key, n)
		}
	}
	for _, q := range []string{
		`SELECT count(*) FROM links WHERE address_mac IS NOT NULL`,
		`SELECT count(*) FROM imports`,
		`SELECT count(*) FROM invitations WHERE email = '` + samEmail + `'`,
		`SELECT count(*) FROM invitations WHERE uid = 'i3' AND state <> 'cancelled'`,
		`SELECT count(*) FROM messages WHERE uid = 'a3' AND state <> 'cancelled'`,
		`SELECT count(*) FROM people WHERE id = ` + itoa(l.sam) + ` AND NOT (status = 'erased' AND name = '' AND email = 'erased-` + l.samUID + `@erased.invalid' AND is_admin = 0 AND zone = '' AND feed_hash IS NULL)`,
		`SELECT count(*) FROM answers WHERE person_id = ` + itoa(l.wendy) + ` AND status <> 'going'`,
	} {
		if n := env.Count(t, q); n != 0 {
			t.Errorf("%s: %d", q, n)
		}
	}
	if n := env.Count(t, `SELECT count(*) FROM jobs WHERE state = 'cancelled' AND secret IS NULL AND id IN (`+strings.Trim(strings.Join(strings.Fields(fmt.Sprint(l.jobs)), ","), "[]")+`)`); n != len(l.jobs) {
		t.Errorf("%d of the %d jobs about Sam were cancelled", n, len(l.jobs))
	}
	// Their name and address, in any column of any table, in any case.
	for table, cols := range tables {
		for _, c := range cols {
			text := `lower(CAST(` + c + ` AS TEXT))`
			rows, err := env.Writer.Query(`SELECT `+text+` FROM `+table+` WHERE instr(`+text+`, ?1) OR instr(`+text+`, ?2)`, strings.ToLower(samName), samEmail)
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
				var v string
				rows.Scan(&v)
				if table == "audit_log" || (table == "messages" && c == "body" && v == "say hello to sam member.") {
					continue
				}
				t.Errorf("%s.%s still holds Sam: %q", table, c, v)
			}
			rows.Close()
		}
	}
	rep, err := env.Exec.Verify(ctx)
	if err != nil || !rep.Intact() {
		t.Fatalf("the chain: %v %+v", err, rep)
	}
	var subjects, details, actor string
	env.Writer.QueryRow(`SELECT actor, subjects, details FROM audit_log WHERE action = 'person.erase'`).Scan(&actor, &subjects, &details)
	if !strings.Contains(subjects, l.samUID) || !strings.Contains(details, `"answers":"1"`) || strings.Contains(details+subjects, "Sam") || strings.Contains(details, "@") {
		t.Errorf("the audit row: %s %s %s", actor, subjects, details)
	}
	if n := env.Count(t, `SELECT count(*) FROM settings WHERE key = 'erasure.generation' AND value = '1'`); n != 1 {
		t.Error("the erasure did not count itself, so the church's data being put together cannot tell")
	}
	b, _ := os.ReadFile(string(ErasedListIn(env.Dir)))
	if string(b) != l.samUID+"\n" {
		t.Errorf("the erased list: %q", b)
	}
	// The bell: Wendy's notice from Sam now names a former member; Pat
	// hears of the deletion.
	for _, c := range []struct {
		who   int64
		admin bool
		want  string
	}{{l.wendy, false, "A former member added you to"}, {l.pat, true, "You deleted a person's account"}, {l.pat, true, "made a former member an administrator"}} {
		list, err := notices.List(ctx, env.Writer, notices.Reader{ID: c.who, Admin: c.admin, Now: env.Clock.Now()}, 20)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, n := range list {
			found = found || strings.Contains(n.Text, c.want)
		}
		if !found {
			t.Errorf("no notice saying %q in %+v", c.want, list)
		}
	}
}

// said is any command whose audit row keeps words one person sent.
type said struct{ words string }

func (said) Action() string { return "test.said" }
func (c said) Apply(tx *write.Tx) error {
	tx.Text(c.words)
	return nil
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// failAfter erases, then fails, so the write never commits.
type failAfter struct{ Erase }

var errAfter = errors.New("the commit failed")

func (c failAfter) Apply(tx *write.Tx) error {
	if err := c.Erase.Apply(tx); err != nil {
		return err
	}
	return errAfter
}

// The erased list has their uid before the write commits, so an erasure whose
// commit fails is done at the next start; one done already, or a uid nobody has,
// is passed over without a row.
func TestTheErasedListComesFirst(t *testing.T) {
	l := load(t)
	env, ctx := l.env, context.Background()
	list := ErasedListIn(env.Dir)
	err := env.Exec.Run(ctx, write.Session(Hash(l.patToken)), failAfter{Erase{PersonUID: l.samUID, List: list}})
	if !errors.Is(err, errAfter) {
		t.Fatal(err)
	}
	if n := env.Count(t, `SELECT count(*) FROM people WHERE status = 'erased'`); n != 0 {
		t.Fatal("erased though the write failed")
	}
	if b, _ := os.ReadFile(string(list)); string(b) != l.samUID+"\n" {
		t.Fatalf("the list before the commit: %q", b)
	}
	list.Add("nobody" + strings.Repeat("x", 20))
	for range 2 {
		if err := EraseListed(ctx, env.Exec, list); err != nil {
			t.Fatal(err)
		}
	}
	if n := env.Count(t, `SELECT count(*) FROM people WHERE id = ? AND status = 'erased'`, l.sam); n != 1 {
		t.Fatal("not erased from the list")
	}
	if n := env.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'person.erase_again' AND actor = 'system'`); n != 1 {
		t.Fatalf("%d erase_again rows", n)
	}
	// A line a crash cut short is ended before the next one.
	os.WriteFile(string(list), []byte(l.samUID[:10]), 0o600)
	list.Add(l.samUID)
	if b, _ := os.ReadFile(string(list)); string(b) != l.samUID[:10]+"\n"+l.samUID+"\n" {
		t.Fatalf("after a torn line: %q", b)
	}
	os.Chmod(string(list), 0)
	if os.Geteuid() != 0 && EraseListed(ctx, env.Exec, list) == nil {
		t.Fatal("a list that cannot be read must stop the start")
	}
}

func TestATombstoneStays(t *testing.T) {
	l := load(t)
	l.erase(t)
	if _, err := l.env.Writer.Exec(`UPDATE people SET status = 'active', name = 'Sam' WHERE id = ?`, l.sam); err == nil {
		t.Fatal("a tombstone was changed")
	}
	if _, err := l.env.Writer.Exec(`INSERT INTO sessions (token_hash, person_id, created_at, renewed_at, expires_at) VALUES (x'99', ?, 0, 0, 9999999999)`, l.sam); err != nil {
		t.Fatal(err)
	}
	err := l.env.Exec.Run(context.Background(), write.Session([]byte{0x99}), EditName{Name: "Sam", Version: 1})
	if !errors.Is(err, write.ErrSignedOut) {
		t.Fatalf("a tombstone's session acted: %v", err)
	}
}
