package scripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestBudgetReportsGrowthWithoutChangingTheIndex(t *testing.T) {
	dir := t.TempDir()
	run := func(cmd string, args ...string) string {
		t.Helper()
		c := exec.Command(cmd, args...)
		c.Dir = dir
		c.Env = append(os.Environ(), "BUDGET_BASE=HEAD")
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", cmd, args, err, out)
		}
		return string(out)
	}
	write := func(path, value string) {
		t.Helper()
		path = filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	script, err := os.ReadFile("budgets.sh")
	if err != nil {
		t.Fatal(err)
	}
	write("scripts/budgets.sh", string(script))
	write("migrations/schema.sql", "CREATE TABLE one (id INTEGER);\n")
	write("internal/app/routes.go", "mux.Handle\n")
	write("go.mod", "module test\n")
	write("docker-compose.yml", "services:\n  app:\n")
	write("page.html", "old\n")
	run("git", "init", "-q")
	run("git", "add", ".")
	run("git", "-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "--no-gpg-sign", "-qm", "baseline")
	write("page.html", "staged\n")
	run("git", "add", "page.html")
	write("page.html", "staged\nunstaged\n")
	write("live.js", strings.Repeat("update();\n", 100))
	before := run("git", "status", "--porcelain")
	report := run("sh", "scripts/budgets.sh")
	if !strings.Contains(report, "+102 added, -1 removed (net +101)") || !strings.Contains(report, "justify") {
		t.Fatalf("missing advisory growth report:\n%s", report)
	}
	if after := run("git", "status", "--porcelain"); after != before {
		t.Fatalf("index changed from %q to %q", before, after)
	}
}
