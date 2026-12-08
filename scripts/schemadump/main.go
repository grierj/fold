// Command schemadump writes Fold's canonical post-migration SQLite schema
// snapshot for sqlc code generation.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"fold/internal/db"
)

func main() {
	out := flag.String("out", "internal/db/schema.sql", "output path for the canonical schema snapshot")
	flag.Parse()

	schema, err := db.SchemaSnapshot(context.Background())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.WriteFile(*out, []byte(schema), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
