package db_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"fold/internal/db"
)

func TestSchemaSnapshotMatchesMigrations(t *testing.T) {
	ctx := context.Background()
	want, err := db.SchemaSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	gotBytes, err := os.ReadFile("schema.sql")
	if err != nil {
		t.Fatalf("read internal/db/schema.sql: %v (run make sqlc)", err)
	}
	got := string(gotBytes)
	if got != want {
		t.Fatalf("internal/db/schema.sql is stale: run make sqlc")
	}

	// Verify drift detection catches schema changes (new table or column).
	w, err := db.OpenWriter(filepath.Join(t.TempDir(), "drift.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := db.Migrate(ctx, w); err != nil {
		t.Fatal(err)
	}
	// Verify drift detection catches schema changes, including names starting
	// with "sqlite" without an underscore (not internal sqlite_* objects).
	if _, err := w.Exec(`CREATE TABLE sqlitecache (id INTEGER PRIMARY KEY) STRICT`); err != nil {
		t.Fatal(err)
	}
	drifted, err := db.DumpSchema(ctx, w)
	if err != nil {
		t.Fatal(err)
	}
	if drifted == got {
		t.Fatal("DumpSchema did not detect added sqlitecache table")
	}

	// Also verify column additions on an existing table trigger drift.
	w2, err := db.OpenWriter(filepath.Join(t.TempDir(), "drift-col.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer w2.Close()
	if err := db.Migrate(ctx, w2); err != nil {
		t.Fatal(err)
	}
	if _, err := w2.Exec(`ALTER TABLE settings ADD COLUMN temp_col TEXT NOT NULL DEFAULT ''`); err != nil {
		t.Fatal(err)
	}
	driftedCol, err := db.DumpSchema(ctx, w2)
	if err != nil {
		t.Fatal(err)
	}
	if driftedCol == got {
		t.Fatal("DumpSchema did not detect added column")
	}
}

func TestSchemaViewsConstraintsAndTriggers(t *testing.T) {
	ctx := context.Background()
	w, err := db.OpenWriter(filepath.Join(t.TempDir(), "schema.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := db.Migrate(ctx, w); err != nil {
		t.Fatal(err)
	}
	// Re-running Migrate is a no-op and keeps foreign keys enabled.
	if err := db.Migrate(ctx, w); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}
	if v, err := db.Version(ctx, w); err != nil || v != db.Latest() {
		t.Fatalf("Version = %d, %v; want %d", v, err, db.Latest())
	}

	mustExec := func(q string) {
		t.Helper()
		if _, err := w.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	count := func(q string) int {
		t.Helper()
		var n int
		if err := w.QueryRow(q).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return n
	}

	// active_memberships and counted_answers views.
	for _, q := range []string{
		`INSERT INTO people (id, uid, name, email, status, created_at, updated_at) VALUES
			(1, 'a', 'A', 'a@x.org', 'active', 0, 0),
			(2, 'b', 'B', 'b@x.org', 'disabled', 0, 0),
			(3, 'c', 'C', 'c@x.org', 'guest', 0, 0)`,
		`INSERT INTO groups (id, uid, name, visibility, status, created_at, updated_at) VALUES
			(1, 'g1', 'G1', 'public', 'active', 0, 0),
			(2, 'g2', 'G2', 'public', 'deleted', 0, 0),
			(3, 'g3', 'G3', 'public', 'pending', 0, 0)`,
		`INSERT INTO memberships (group_id, person_id, role, state, created_at, updated_at) VALUES
			(1, 1, 'leader', 'active', 0, 0),
			(1, 2, 'member', 'active', 0, 0),
			(1, 3, 'member', 'active', 0, 0),
			(2, 1, 'leader', 'active', 0, 0),
			(3, 1, 'leader', 'active', 0, 0)`,
		`INSERT INTO events (id, uid, group_id, title, visibility, zone, starts_local, minutes, repeat, created_at, updated_at)
			VALUES (1, 'e1', 1, 'E', 'public', 'UTC', '2026-12-01T19:00', 60, 'once', 0, 0)`,
		`INSERT INTO dates (id, uid, event_id, day, starts_at, ends_at, starts_local)
			VALUES (1, 'd1', 1, '2026-12-01', 1, 2, '2026-12-01T19:00')`,
		`INSERT INTO answers (date_id, person_id, status, created_at, updated_at) VALUES
			(1, 1, 'going', 0, 0),
			(1, 2, 'going', 0, 0),
			(1, 3, 'waiting', 0, 0)`,
	} {
		mustExec(q)
	}
	if n := count(`SELECT count(*) FROM active_memberships`); n != 2 {
		t.Fatalf("active_memberships = %d, want 2 (excludes disabled, guest, deleted group)", n)
	}
	if n := count(`SELECT count(*) FROM counted_answers`); n != 2 {
		t.Fatalf("counted_answers = %d, want 2 (includes active and guest, excludes disabled)", n)
	}

	// Foreign keys remain enforced after Migrate.
	if _, err := w.Exec(`INSERT INTO sessions (token_hash, person_id, created_at, renewed_at, expires_at) VALUES (x'04', 99, 0, 0, 0)`); err == nil {
		t.Fatal("foreign keys are not enforced")
	}

	// links CHECK constraints.
	if _, err := w.Exec(`INSERT INTO links (purpose, token_hash, created_at, expires_at) VALUES ('guest', x'03', 0, 9)`); err == nil {
		t.Fatal("guest link without sealed payload, address_mac, and date_id was accepted")
	}

	// people erasure CHECK constraint and people_erased_stay trigger.
	if _, err := w.Exec(`UPDATE people SET status = 'erased' WHERE id = 3`); err == nil {
		t.Fatal("non-blank person row was marked erased")
	}
	mustExec(`UPDATE people SET status = 'erased', name = '', email = 'erased-c@erased.invalid', zone = '', requested_at = NULL WHERE id = 3`)
	// Update a column not restricted by the erasure CHECK so only the trigger can reject it.
	if _, err := w.Exec(`UPDATE people SET updated_at = updated_at + 1 WHERE id = 3`); err == nil {
		t.Fatal("erased tombstone was modified")
	}

	// mail_stops stream CHECK constraints and live_mail_stops view.
	mustExec(`INSERT INTO mail_stops (person_id, kind, stream, address, since) VALUES
		(1, 'bounce', 'transactional', 'a@x.org', 5),
		(1, 'bounce', 'broadcast', 'a@x.org', 6),
		(1, 'blocked', 'broadcast', 'a@x.org', 7),
		(1, 'complaint', 'transactional', 'old@x.org', 8)`)
	if _, err := w.Exec(`INSERT INTO mail_stops (person_id, kind, stream, address, since) VALUES (1, 'broadcast', 'transactional', 'a@x.org', 9)`); err == nil {
		t.Fatal("broadcast stop accepted on transactional stream")
	}
	if _, err := w.Exec(`INSERT INTO mail_stops (person_id, kind, stream, address, since) VALUES (1, 'blocked', 'transactional', 'a@x.org', 9)`); err == nil {
		t.Fatal("blocked stop accepted on transactional stream")
	}
	if n := count(`SELECT count(*) FROM live_mail_stops WHERE person_id = 1 AND stream = 'broadcast'`); n != 2 {
		t.Fatalf("live_mail_stops broadcast count = %d, want 2", n)
	}
	if n := count(`SELECT count(*) FROM live_mail_stops WHERE person_id = 1 AND stream = 'transactional'`); n != 1 {
		t.Fatalf("live_mail_stops transactional count = %d, want 1 (excludes old address)", n)
	}
}
