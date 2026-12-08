package write_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"fold/internal/audit"
	"fold/internal/testenv"
	"fold/internal/write"
)

type fn struct {
	action string
	apply  func(tx *write.Tx) error
}

func (f fn) Action() string           { return f.action }
func (f fn) Apply(tx *write.Tx) error { return f.apply(tx) }

func TestEveryChangeWritesOneAuditRow(t *testing.T) {
	env := testenv.New(t)
	ctx := context.Background()
	err := env.Exec.Run(ctx, write.System(), fn{"settings.save", func(tx *write.Tx) error {
		tx.Detail("key", "church.name")
		_, err := tx.Exec(`INSERT INTO settings (key, value, updated_at) VALUES ('church.name', 'Cloverdale', ?)`, tx.Now.Unix())
		return err
	}})
	if err != nil {
		t.Fatal(err)
	}
	var action, actor, details string
	env.Writer.QueryRow(`SELECT action, actor, details FROM audit_log`).Scan(&action, &actor, &details)
	if action != "settings.save" || actor != audit.System || details != `{"key":"church.name"}` {
		t.Fatalf("audit row = %s %s %s", action, actor, details)
	}
}

func TestFailedOrEmptyCommandWritesNothing(t *testing.T) {
	env := testenv.New(t)
	ctx := context.Background()
	boom := errors.New("boom")
	err := env.Exec.Run(ctx, write.System(), fn{"settings.save", func(tx *write.Tx) error {
		tx.Exec(`INSERT INTO settings (key, value, updated_at) VALUES ('a', 'b', 0)`)
		return boom
	}})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	err = env.Exec.Run(ctx, write.System(), fn{"settings.save", func(tx *write.Tx) error {
		tx.Exec(`INSERT INTO settings (key, value, updated_at) VALUES ('a', 'b', 0)`)
		return write.ErrNothing
	}})
	if err != nil {
		t.Fatal(err)
	}
	if n := env.Count(t, `SELECT count(*) FROM settings`) + env.Count(t, `SELECT count(*) FROM audit_log`); n != 0 {
		t.Fatalf("%d rows written", n)
	}
}

func TestActorIsLoadedInsideTheWrite(t *testing.T) {
	env := testenv.New(t)
	ctx := context.Background()
	now := env.Clock.Now().Unix()
	hash := bytes.Repeat([]byte{1}, 32)
	if _, err := env.Writer.Exec(`INSERT INTO people (id, uid, name, email, status, created_at, updated_at) VALUES (1, 'u1', 'Pat', 'pat@example.org', 'active', ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := env.Writer.Exec(`INSERT INTO sessions (token_hash, person_id, created_at, renewed_at, expires_at) VALUES (?, 1, ?, ?, ?)`, hash, now, now, now+3600); err != nil {
		t.Fatal(err)
	}
	var seen string
	ok := fn{"test.act", func(tx *write.Tx) error { seen = tx.Actor.Person.UID; return nil }}
	if err := env.Exec.Run(ctx, write.Session(hash), ok); err != nil || seen != "u1" {
		t.Fatalf("Run = %v, actor %q", err, seen)
	}
	// The account is disabled after the page was drawn and before the post.
	env.Writer.Exec(`UPDATE people SET status = 'disabled' WHERE id = 1`)
	if err := env.Exec.Run(ctx, write.Session(hash), ok); !errors.Is(err, write.ErrSignedOut) {
		t.Fatalf("disabled actor: %v", err)
	}
	env.Writer.Exec(`UPDATE people SET status = 'active' WHERE id = 1`)
	env.Clock.Advance(2 * time.Hour)
	if err := env.Exec.Run(ctx, write.Session(hash), ok); !errors.Is(err, write.ErrSignedOut) {
		t.Fatalf("expired session: %v", err)
	}
}

type upkeep struct{ fn }

func (upkeep) Upkeep() {}

// Upkeep goes through the same door but writes no audit row (R19).
func TestUpkeepWritesNoAuditRow(t *testing.T) {
	env := testenv.New(t)
	err := env.Exec.Run(context.Background(), write.System(), upkeep{fn{"session.renew", func(tx *write.Tx) error {
		_, err := tx.Exec(`INSERT INTO settings (key, value, updated_at) VALUES ('a', 'b', 0)`)
		return err
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if env.Count(t, `SELECT count(*) FROM settings`) != 1 || env.Count(t, `SELECT count(*) FROM audit_log`) != 0 {
		t.Fatal("upkeep was not applied, or was audited")
	}
}

func TestTxImplementsSQLCDBTX(t *testing.T) {
	type dbtx interface {
		ExecContext(context.Context, string, ...any) (sql.Result, error)
		PrepareContext(context.Context, string) (*sql.Stmt, error)
		QueryContext(context.Context, string, ...any) (*sql.Rows, error)
		QueryRowContext(context.Context, string, ...any) *sql.Row
	}
	var _ dbtx = (*write.Tx)(nil)

	env := testenv.New(t)
	ctx := context.Background()
	err := env.Exec.Run(ctx, write.System(), fn{"settings.save", func(tx *write.Tx) error {
		if _, err := tx.ExecContext(tx.Context(), `INSERT INTO settings (key, value, updated_at) VALUES ('k1', 'v1', ?)`, tx.Now.Unix()); err != nil {
			return err
		}
		stmt, err := tx.PrepareContext(tx.Context(), `SELECT value FROM settings WHERE key = ?`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		var got string
		if err := stmt.QueryRowContext(tx.Context(), "k1").Scan(&got); err != nil {
			return err
		}
		if got != "v1" {
			t.Fatalf("prepared query got %q, want v1", got)
		}
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if env.Count(t, `SELECT count(*) FROM settings WHERE key = 'k1' AND value = 'v1'`) != 1 {
		t.Fatal("ExecContext write did not commit")
	}
}
