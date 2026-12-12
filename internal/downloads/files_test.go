package downloads_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fold/internal/auditreq"
	"fold/internal/export"
)

func TestCleanupReportsFailuresAndContinues(t *testing.T) {
	for _, name := range []string{"exports", "audit-releases"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, name)
			blocked := filepath.Join(dir, "a-1.sealed")
			if err := os.MkdirAll(blocked, 0700); err != nil {
				t.Fatal(err)
			}
			old := filepath.Join(dir, "b-1.sealed")
			for _, path := range []string{filepath.Join(blocked, "keep"), old} {
				if err := os.WriteFile(path, nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			sweep := export.NewStore(root, nil).Sweep
			if name == "audit-releases" {
				sweep = auditreq.NewStore(root, nil).Sweep
			}
			err := sweep(time.Unix(200000, 0))
			if err == nil || !strings.Contains(err.Error(), blocked) {
				t.Fatalf("missing removal error: %v", err)
			}
			if _, err := os.Stat(old); !os.IsNotExist(err) {
				t.Fatalf("later expired file still present: %v", err)
			}
		})
	}
}
