package server

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"fold/internal/testenv"
)

// R69: fold clear-bounce reaches the running server over the control
// socket and clears every stop on an address, as the system, audited with
// the person's id and "from the server" alone. It answers plainly whether
// or not there was one, and the address reaches no log.
func TestClearBounceFromTheServer(t *testing.T) {
	env := testenv.New(t)
	var buf bytes.Buffer
	c := &control{env: Env{DataDir: t.TempDir()}, exec: env.Exec, reader: env.Reader, log: slog.New(slog.NewTextHandler(&buf, nil))}
	ln, err := c.listen()
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go c.serve(ln)
	env.Writer.Exec(`INSERT INTO people (id, uid, name, email, status, is_admin, created_at, updated_at) VALUES (1, 'u1', 'Pat Admin', 'pat@cloverdale.example', 'active', 1, 0, 0)`)
	env.Writer.Exec(`INSERT INTO mail_stops (person_id, kind, address, since) VALUES (1, 'bounce', 'pat@cloverdale.example', 0), (1, 'complaint', 'pat@cloverdale.example', 0)`)
	clear := func(email string) bool {
		t.Helper()
		var out Cleared
		ok, err := Call(c.env.DataDir, "POST", "/clear-bounce", ClearBounce{Email: email}, &out)
		if !ok || err != nil {
			t.Fatalf("call: %v %v", ok, err)
		}
		return out.Cleared
	}
	if !clear("pat@cloverdale.example") || env.Count(t, `SELECT count(*) FROM mail_stops`) != 0 {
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
