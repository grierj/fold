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
