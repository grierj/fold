package db

import (
	"context"
	"fmt"
	"strings"
)

const schemaHeader = "-- Code generated from migrations/ via internal/db. DO NOT EDIT.\n" +
	"-- Run `make sqlc` after adding a migration.\n\n"

// SchemaSnapshot runs all migrations on a fresh in-memory SQLite database and
// returns the canonical DDL snapshot written to internal/db/schema.sql.
func SchemaSnapshot(ctx context.Context) (string, error) {
	w, err := OpenWriter(":memory:")
	if err != nil {
		return "", err
	}
	defer w.Close()
	if err := Migrate(ctx, w); err != nil {
		return "", err
	}
	return DumpSchema(ctx, w)
}

// DumpSchema reads canonical DDL definitions for tables, views, and indexes
// from sqlite_schema, sorted deterministically.
func DumpSchema(ctx context.Context, q Querier) (string, error) {
	rows, err := q.QueryContext(ctx, `SELECT sql FROM sqlite_schema
		WHERE sql IS NOT NULL AND lower(name) NOT GLOB 'sqlite_*'
		  AND type IN ('table', 'view', 'index')
		ORDER BY CASE type
			WHEN 'table' THEN 1
			WHEN 'view' THEN 2
			WHEN 'index' THEN 3
			ELSE 4
		END, name`)
	if err != nil {
		return "", fmt.Errorf("db: dump schema: %w", err)
	}
	defer rows.Close()
	var b strings.Builder
	b.WriteString(schemaHeader)
	first := true
	for rows.Next() {
		var ddl string
		if err := rows.Scan(&ddl); err != nil {
			return "", fmt.Errorf("db: dump schema: %w", err)
		}
		ddl = strings.TrimRight(strings.TrimSpace(ddl), ";")
		if !first {
			b.WriteString("\n\n")
		}
		first = false
		b.WriteString(ddl)
		b.WriteString(";")
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("db: dump schema: %w", err)
	}
	b.WriteByte('\n')
	return b.String(), nil
}
