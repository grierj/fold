package auditreq

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// docs/HAZARDS.md section 9: no page, search or debug route reads the
// sealed log. Only these files name its table: the audit package, which
// appends to it and checks it (fold verify uses that); the daily check,
// which finds the last restore; erasure's inventory, which says it is
// kept; and the release builder here. Nothing but the source can hold
// this, so the test reads it.
func TestOnlyTheReleaseReadsTheLog(t *testing.T) {
	allowed := map[string]bool{"internal/audit/audit.go": false, "internal/backup/jobs.go": false,
		"internal/accounts/erase.go": false, "internal/auditreq/release.go": false}
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		switch {
		case d.IsDir() && (rel == ".git" || rel == "e2e" || rel == "bin"):
			return filepath.SkipDir
		case d.IsDir() || strings.HasSuffix(rel, "_test.go") || !(strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, ".html")):
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil || !bytes.Contains(b, []byte("audit_log")) {
			return err
		}
		if _, ok := allowed[rel]; !ok {
			t.Errorf("%s names audit_log: only the release builder reads the log (docs/HAZARDS.md section 9)", rel)
		}
		allowed[rel] = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for f, seen := range allowed {
		if !seen {
			t.Errorf("%s no longer names audit_log: the scan is looking in the wrong place", f)
		}
	}
}
