package server

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"

	"fold/internal/accounts"
	"fold/internal/keys"
	"fold/internal/testenv"
	"fold/internal/totp"
	"fold/internal/write"
)

// A deep TMPDIR or long test name can exceed the Unix socket path limit.
func shortSocketDir(t *testing.T) string {
	t.Helper()
	if d := t.TempDir(); len(socketPath(d)) < maxSocketPath {
		return d
	}
	d, err := os.MkdirTemp("/tmp", "fold-sock-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

func TestControlSocketRejectsLongPath(t *testing.T) {
	c := &control{env: Env{DataDir: "/" + strings.Repeat("a", maxSocketPath)}}
	ln, err := c.listen()
	if err == nil {
		ln.Close()
		t.Fatal("expected long socket path error")
	}
	if !strings.Contains(err.Error(), "shorter DATA_DIR") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestClearBounceFromTheServer(t *testing.T) {
	env := testenv.New(t)
	var buf bytes.Buffer
	c := &control{env: Env{DataDir: shortSocketDir(t)}, exec: env.Exec, reader: env.Reader, log: slog.New(slog.NewTextHandler(&buf, nil))}
	ln, err := c.listen()
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go c.server().Serve(ln)
	env.Writer.Exec(`INSERT INTO people (id, uid, name, email, status, is_admin, created_at, updated_at) VALUES (1, 'u1', 'Pat Admin', 'pat@cloverdale.example', 'active', 1, 0, 0)`)
	env.Writer.Exec(`INSERT INTO mail_stops (person_id, kind, stream, address, since) VALUES (1, 'bounce', 'transactional', 'pat@cloverdale.example', 0),
		(1, 'bounce', 'broadcast', 'pat@cloverdale.example', 0), (1, 'complaint', 'transactional', 'pat@cloverdale.example', 0),
		(1, 'broadcast', 'broadcast', 'pat@cloverdale.example', 0)`)
	clear := func(email string) bool {
		t.Helper()
		var out Cleared
		ok, err := Call(c.env.DataDir, "POST", "/clear-bounce", EmailAddress{Email: email}, &out)
		if !ok || err != nil {
			t.Fatalf("call: %v %v", ok, err)
		}
		return out.Cleared
	}
	if !clear("pat@cloverdale.example") || env.Count(t, `SELECT count(*) FROM mail_stops WHERE kind <> 'broadcast'`) != 0 || env.Count(t, `SELECT count(*) FROM mail_stops`) != 1 {
		t.Fatal("the stops weren't cleared")
	}
	var actor, subjects, details string
	env.Writer.QueryRow(`SELECT actor, subjects, details FROM audit_log WHERE action = 'email.clear'`).Scan(&actor, &subjects, &details)
	if actor != "system" || subjects != `["u1"]` || !strings.Contains(details, `"from":"server"`) || strings.Contains(details, "@") {
		t.Fatalf("the audit row: %s %s %s", actor, subjects, details)
	}
	if clear("pat@cloverdale.example") || clear("nobody@example.org") || env.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'email.clear'`) != 1 {
		t.Fatal("nothing to clear, but something was")
	}
	if strings.Contains(buf.String(), "@") {
		t.Fatalf("an address in the log:\n%s", buf.String())
	}
}

// Fold change-email reaches the running server over the control socket and
// starts an email change for any active account, admins included: the link goes to
// the new address alone and nothing changes until it is opened. It is audited as
// the system, from the server, with the person's id alone, tells every admin,
// answers alike for any old address, sends no confirming link to an address in
// use, and no address reaches the log.
func TestChangeEmailFromTheServer(t *testing.T) {
	env := testenv.New(t)
	var buf bytes.Buffer
	c := &control{env: Env{DataDir: shortSocketDir(t)}, exec: env.Exec, reader: env.Reader, log: slog.New(slog.NewTextHandler(&buf, nil))}
	ln, err := c.listen()
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go c.server().Serve(ln)
	env.Writer.Exec(`INSERT INTO people (id, uid, name, email, status, is_admin, created_at, updated_at) VALUES
		(1, 'u1', 'Pat Admin', 'pat@cloverdale.example', 'active', 1, 0, 0),
		(2, 'u2', 'Ann Admin', 'ann@cloverdale.example', 'active', 1, 0, 0),
		(3, 'u3', 'Gina Guest', 'gina@example.org', 'guest', 0, 0, 0)`)
	change := func(from, to string) {
		t.Helper()
		var out struct{}
		if ok, err := Call(c.env.DataDir, "POST", "/change-email", ChangeEmail{Old: from, New: to}, &out); !ok || err != nil {
			t.Fatalf("call: %v %v", ok, err)
		}
	}
	change("ann@cloverdale.example", "ann.new@example.org")
	if env.Count(t, `SELECT count(*) FROM links WHERE person_id = 2 AND purpose = 'email_new'`) != 1 ||
		env.Count(t, `SELECT count(*) FROM jobs WHERE kind = 'mail.email_new'`) != 1 ||
		env.Count(t, `SELECT count(*) FROM jobs WHERE kind = 'mail.email_current'`) != 0 {
		t.Fatal("the link isn't on its way to the new address alone")
	}
	if env.Count(t, `SELECT count(*) FROM people WHERE email = 'ann@cloverdale.example'`) != 1 {
		t.Fatal("the email changed before the link was opened")
	}
	if n := env.Count(t, `SELECT count(*) FROM notices WHERE kind = 'admin.email_change' AND subject_id = 2 AND actor_id IS NULL`); n != 2 {
		t.Fatalf("%d admins told", n)
	}
	var actor, subjects, details string
	env.Writer.QueryRow(`SELECT actor, subjects, details FROM audit_log WHERE action = 'email.change_started'`).Scan(&actor, &subjects, &details)
	if actor != "system" || subjects != `["u2"]` || !strings.Contains(details, `"from":"server"`) || strings.Contains(details, "@") {
		t.Fatalf("the audit row: %s %s %s", actor, subjects, details)
	}
	// Nobody, a guest, and an address in use answer alike; only the last
	// writes, and sends no confirming link.
	change("nobody@example.org", "x@example.org")
	change("gina@example.org", "x@example.org")
	if env.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'email.change_started'`) != 1 {
		t.Fatal("an address with no active account changed something")
	}
	change("pat@cloverdale.example", "gina@example.org")
	if env.Count(t, `SELECT count(*) FROM jobs WHERE kind = 'mail.email_new'`) != 1 || env.Count(t, `SELECT count(*) FROM jobs WHERE kind = 'mail.email_taken' AND ref = 3`) != 1 {
		t.Fatal("an address in use was sent a confirming link")
	}
	if strings.Contains(buf.String(), "@") {
		t.Fatalf("an address in the log:\n%s", buf.String())
	}
}

// Fold reset-second-factor reaches the running server over the control socket
// and resets an admin's second factor: the secret and recovery codes go, every
// session of theirs ends, and they and every admin are told. It is audited as
// the system, from the server, with the person's id alone; any other address
// changes nothing and answers alike; no address reaches the log.
func TestResetSecondFactorFromTheServer(t *testing.T) {
	env := testenv.New(t)
	var buf bytes.Buffer
	var unlocked []string
	c := &control{env: Env{DataDir: shortSocketDir(t)}, exec: env.Exec, reader: env.Reader, log: slog.New(slog.NewTextHandler(&buf, nil)),
		unlock: func(uid string) { unlocked = append(unlocked, uid) }}
	ln, err := c.listen()
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go c.server().Serve(ln)
	for _, q := range []string{
		`INSERT INTO people (id, uid, name, email, status, is_admin, created_at, updated_at) VALUES
			(1, 'u1', 'Pat Admin', 'pat@cloverdale.example', 'active', 1, 0, 0),
			(2, 'u2', 'Ann Admin', 'ann@cloverdale.example', 'active', 1, 0, 0),
			(3, 'u3', 'Mia Member', 'mia@example.org', 'active', 0, 0, 0)`,
		`INSERT INTO second_factors (person_id, sealed, session_id, live_at, recovery, created_at) VALUES (1, x'00', 0, 1, zeroblob(320), 0), (2, x'00', 0, 1, zeroblob(320), 0)`,
		`INSERT INTO sessions (token_hash, person_id, created_at, renewed_at, expires_at, code_at) VALUES (x'01', 1, 0, 0, 9999999999, 1), (x'02', 1, 0, 0, 9999999999, NULL), (x'03', 2, 0, 0, 9999999999, 1)`,
	} {
		if _, err := env.Writer.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	reset := func(email string) {
		t.Helper()
		var out struct{}
		if ok, err := Call(c.env.DataDir, "POST", "/reset-second-factor", EmailAddress{Email: email}, &out); !ok || err != nil {
			t.Fatalf("call: %v %v", ok, err)
		}
	}
	env.Writer.Exec(`INSERT INTO remembered_browsers (person_id, token_hash, created_at, expires_at) VALUES (1, x'0a', 1, 9999999999), (2, x'0b', 1, 9999999999)`)
	reset("Pat@Cloverdale.example")
	if env.Count(t, `SELECT count(*) FROM second_factors WHERE person_id = 1`) != 0 {
		t.Fatal("the secret was kept")
	}
	if env.Count(t, `SELECT count(*) FROM remembered_browsers WHERE person_id = 1`) != 0 || env.Count(t, `SELECT count(*) FROM remembered_browsers`) != 1 {
		t.Fatal("their remembered browsers, and only theirs, should be forgotten")
	}
	if env.Count(t, `SELECT count(*) FROM sessions WHERE person_id = 1 AND ended_at IS NULL`) != 0 || env.Count(t, `SELECT count(*) FROM sessions WHERE person_id = 2 AND ended_at IS NULL`) != 1 {
		t.Fatal("their sessions, and only theirs, should end")
	}
	if n := env.Count(t, `SELECT count(*) FROM notices WHERE kind = 'admin.second_factor_reset' AND subject_id = 1 AND actor_id IS NULL AND person_id IN (1, 2)`); n != 2 {
		t.Fatalf("%d told, want the person and the other admin", n)
	}
	if n := env.Count(t, `SELECT count(*) FROM jobs WHERE kind = 'mail.notice'`); n != 2 {
		t.Fatalf("%d emails queued, want 2, always sent", n)
	}
	var actor, subjects, details string
	env.Writer.QueryRow(`SELECT actor, subjects, details FROM audit_log WHERE action = 'second_factor.reset'`).Scan(&actor, &subjects, &details)
	if actor != "system" || subjects != `["u1"]` || !strings.Contains(details, `"from":"server"`) || strings.Contains(details, "@") {
		t.Fatalf("the audit row: %s %s %s", actor, subjects, details)
	}
	// Nobody, a member with none, and one already reset: nothing changes.
	reset("nobody@example.org")
	reset("mia@example.org")
	reset("pat@cloverdale.example")
	if env.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'second_factor.reset'`) != 1 || env.Count(t, `SELECT count(*) FROM second_factors`) != 1 {
		t.Fatal("an address with no second factor changed something")
	}
	// The reset lifted that account's code lock, and only that one.
	if len(unlocked) != 1 || unlocked[0] != "u1" {
		t.Fatalf("code locks lifted: %v", unlocked)
	}
	if strings.Contains(buf.String(), "@") {
		t.Fatalf("an address in the log:\n%s", buf.String())
	}
}

// A key rotation reseals second-factor secrets: after it, with the new key
// alone, the app's codes and the recovery codes still work. A secret
// neither key opens is refused, as a mail setting is.
func TestResealKeepsSecondFactors(t *testing.T) {
	env := testenv.New(t)
	ctx := context.Background()
	oldKey, newKey := strings.Repeat("ab", 32), strings.Repeat("cd", 32)
	at := func(current, previous string) *write.Executor {
		k, err := keys.Parse(current, previous)
		if err != nil {
			t.Fatal(err)
		}
		return write.New(env.Writer, env.Clock, k)
	}
	session := func(token byte) write.ActorRef {
		if _, err := env.Writer.Exec(`INSERT INTO sessions (token_hash, person_id, created_at, renewed_at, expires_at) VALUES (?, 1, 0, 0, 9999999999)`, []byte{token}); err != nil {
			t.Fatal(err)
		}
		return write.Session([]byte{token})
	}
	env.Writer.Exec(`INSERT INTO people (id, uid, name, email, status, is_admin, created_at, updated_at) VALUES (1, 'u1', 'Pat Admin', 'pat@cloverdale.example', 'active', 1, 0, 0)`)
	secret := []byte("0123456789abcdefghij")
	before := at(oldKey, "")
	first := session(1)
	if err := before.Run(ctx, first, accounts.StartSecondFactor{Secret: secret}); err != nil {
		t.Fatal(err)
	}
	step := totp.StepAt(env.Clock.Now())
	confirm := &accounts.ConfirmSecondFactor{Code: totp.Code(secret, step)}
	if err := before.Run(ctx, first, confirm); err != nil {
		t.Fatal(err)
	}

	if err := at(newKey, oldKey).Run(ctx, write.System(), Reseal{}); err != nil {
		t.Fatal(err)
	}
	after := at(newKey, "")
	if err := after.Run(ctx, session(2), &accounts.GiveCode{Code: totp.Code(secret, step+1)}); err != nil {
		t.Fatalf("the app's code after the rotation: %v", err)
	}
	if err := after.Run(ctx, session(3), &accounts.GiveCode{Code: confirm.Codes[0]}); err != nil {
		t.Fatalf("a recovery code after the rotation: %v", err)
	}
	if n := env.Count(t, `SELECT count(*) FROM audit_log WHERE action = 'keys.reseal'`); n != 1 {
		t.Fatalf("%d reseal rows", n)
	}
	if err := at(strings.Repeat("ef", 32), "").Run(ctx, write.System(), Reseal{}); err == nil || !strings.Contains(err.Error(), "authenticator app") {
		t.Fatalf("a secret no key opens: %v", err)
	}
}

// fold make-admin makes an active adult member an admin from the server,
// for a church a restore left with none: their sessions end, it is audited
// as the system from the server, every admin is told, and it answers alike
// for an address nobody active has, with no address in the log. A server
// with no admin says so in its log, naming the command.
func TestMakeAdminFromTheServer(t *testing.T) {
	env := testenv.New(t)
	var buf bytes.Buffer
	c := &control{env: Env{DataDir: shortSocketDir(t)}, exec: env.Exec, reader: env.Reader, log: slog.New(slog.NewTextHandler(&buf, nil))}
	ln, err := c.listen()
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go c.server().Serve(ln)
	env.Writer.Exec(`INSERT INTO settings (key, value, updated_at) VALUES ('setup.done', '1', 0)`)
	env.Writer.Exec(`INSERT INTO people (id, uid, name, email, status, created_at, updated_at) VALUES
		(1, 'u1', 'Mia Member', 'mia@example.org', 'active', 0, 0), (2, 'u2', 'Gina Guest', 'gina@example.org', 'guest', 0, 0)`)
	env.Writer.Exec(`INSERT INTO sessions (token_hash, person_id, created_at, renewed_at, expires_at) VALUES (x'01', 1, 0, 0, 9999999999)`)
	if err := c.warnNoAdmin(context.Background()); err != nil || !strings.Contains(buf.String(), "fold make-admin") {
		t.Fatalf("no warning: %v\n%s", err, buf.String())
	}
	make := func(email string) {
		t.Helper()
		var out struct{}
		if ok, err := Call(c.env.DataDir, "POST", "/make-admin", EmailAddress{Email: email}, &out); !ok || err != nil {
			t.Fatalf("call: %v %v", ok, err)
		}
	}
	for _, email := range []string{"nobody@example.org", "gina@example.org"} {
		make(email)
	}
	if env.Count(t, `SELECT count(*) FROM people WHERE is_admin = 1`) != 0 || env.Count(t, `SELECT count(*) FROM audit_log`) != 0 {
		t.Fatal("an unknown address or a guest was made an admin")
	}
	make("Mia@Example.org")
	if env.Count(t, `SELECT count(*) FROM people WHERE id = 1 AND is_admin = 1`) != 1 || env.Count(t, `SELECT count(*) FROM sessions WHERE ended_at IS NULL`) != 0 {
		t.Fatal("not made an admin, or still signed in")
	}
	var actor, details string
	env.Writer.QueryRow(`SELECT actor, details FROM audit_log WHERE action = 'admin.make'`).Scan(&actor, &details)
	if actor != "system" || !strings.Contains(details, `"from":"server"`) {
		t.Fatalf("the audit row: %s %s", actor, details)
	}
	if env.Count(t, `SELECT count(*) FROM notices WHERE person_id = 1 AND kind = 'admin.made_server'`) != 1 {
		t.Fatal("the admins weren't told")
	}
	if strings.Contains(buf.String(), "@") {
		t.Fatalf("an address in the log:\n%s", buf.String())
	}
}

func TestServerBoundsSlowConnections(t *testing.T) {
	srv := httpServer("localhost:0", nil, slog.Default())
	if srv.ReadHeaderTimeout <= 0 || srv.ReadTimeout <= 0 || srv.WriteTimeout <= 0 || srv.IdleTimeout <= 0 {
		t.Fatal("the HTTP server must bound header, body, write and idle time")
	}
}

func TestControlCallDistinguishesUnavailableServerFromFailedCommand(t *testing.T) {
	dir := shortSocketDir(t)
	if ok, err := Call(dir, "GET", "/setup-code", nil, nil); ok || err != nil {
		t.Fatalf("absent server: %v, %v", ok, err)
	}
	if _, err := Call(dir, "bad method", "/", nil, nil); err == nil {
		t.Fatal("invalid control request was ignored")
	}
	ln, err := net.Listen("unix", socketPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unreadable response", http.StatusServiceUnavailable)
	})}
	go srv.Serve(ln)
	defer srv.Close()
	if ok, err := Call(dir, "GET", "/setup-code", nil, nil); !ok || err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("failed command: %v, %v", ok, err)
	}
}
