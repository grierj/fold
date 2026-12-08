package auditreq

import (
	"context"
	"errors"
	"testing"

	"fold/internal/auditreq/internal/sqlc"
	"fold/internal/db"
	"fold/internal/policy"
	"fold/internal/testenv"
)

func TestCreateRequestRefusesReadDBTX(t *testing.T) {
	env := testenv.New(t)
	ctx := context.Background()
	if _, err := env.Writer.Exec(`INSERT INTO people (id, uid, name, email, status, is_admin, created_at, updated_at) VALUES (1, 'p1', 'Pat', 'pat@example.org', 'active', 1, 0, 0)`); err != nil {
		t.Fatal(err)
	}
	// Wrap the writable *sql.DB in db.ReadDBTX: CreateRequest must go through
	// ExecContext and be refused with db.ErrReadOnly rather than inserting.
	_, err := sqlc.New(db.ReadDBTX(env.Writer)).CreateRequest(ctx, sqlc.CreateRequestParams{
		Uid:       "r1",
		AskerID:   1,
		Purpose:   "security",
		Scope:     policy.AuditAll,
		Zone:      "UTC",
		Lone:      0,
		CreatedAt: env.Clock.Now().Unix(),
	})
	if !errors.Is(err, db.ErrReadOnly) {
		t.Fatalf("CreateRequest through ReadDBTX err = %v, want db.ErrReadOnly", err)
	}
	if n := env.Count(t, `SELECT count(*) FROM audit_requests`); n != 0 {
		t.Fatalf("audit_requests count = %d, want 0", n)
	}
}
