package app_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"fold/internal/httpx"
	"fold/migrations"
	"fold/web"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	return filepath.Join("..", "..")
}

// walkGoFiles parses every non-test Go source file under relDir (relative to repo root).
func walkGoFiles(t *testing.T, relDir string, fn func(rel string, fset *token.FileSet, f *ast.File, src []byte)) {
	t.Helper()
	root := repoRoot(t)
	start := filepath.Join(root, relDir)
	fset := token.NewFileSet()
	err := filepath.WalkDir(start, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "e2e" || d.Name() == "bin" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		f, err := parser.ParseFile(fset, path, src, 0)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		fn(filepath.ToSlash(rel), fset, f, src)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func importPaths(f *ast.File) []string {
	var out []string
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err == nil {
			out = append(out, p)
		}
	}
	return out
}

// internal/policy must remain pure functions with zero database, network, I/O, or internal package dependencies.
func TestPolicyPackageIsPure(t *testing.T) {
	allowed := map[string]bool{
		"cmp":          true,
		"errors":       true,
		"fmt":          true,
		"math":         true,
		"slices":       true,
		"sort":         true,
		"strings":      true,
		"time":         true,
		"unicode":      true,
		"unicode/utf8": true,
	}
	walkGoFiles(t, "internal/policy", func(rel string, _ *token.FileSet, f *ast.File, _ []byte) {
		for _, p := range importPaths(f) {
			if !allowed[p] {
				t.Errorf("%s imports %q; internal/policy must stay pure (stdlib data/time packages only)", rel, p)
			}
		}
	})
}

// Single writer & no network inside write commands:
// 1. Only db, server, backup, and testenv may open a writer or call sql.Open.
// 2. internal/app never touches *sql.DB (only *db.Reader and *write.Executor).
// 3. Domain/command packages never import net, net/http, or net/smtp.
func TestSingleWriterAndNoNetworkInCommands(t *testing.T) {
	writerAllowed := map[string]bool{
		"internal/db/db.go":         true,
		"internal/server/server.go": true,
		"internal/backup/backup.go": true,
		"internal/testenv/testenv.go": true,
	}
	walkGoFiles(t, "internal", func(rel string, _ *token.FileSet, f *ast.File, _ []byte) {
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			id, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			if (id.Name == "db" && sel.Sel.Name == "OpenWriter") || (id.Name == "sql" && sel.Sel.Name == "Open") {
				if !writerAllowed[rel] {
					t.Errorf("%s calls %s.%s; only server/backup/db may open a SQLite writer", rel, id.Name, sel.Sel.Name)
				}
			}
			if strings.HasPrefix(rel, "internal/app/") && id.Name == "sql" && sel.Sel.Name == "DB" {
				t.Errorf("%s references sql.DB; handlers must use *db.Reader and *write.Executor", rel)
			}
			return true
		})
	})

	domainDirs := []string{
		"internal/accounts", "internal/announce", "internal/answers",
		"internal/audit", "internal/auditreq", "internal/events",
		"internal/export", "internal/groups", "internal/notices",
		"internal/people", "internal/policy", "internal/remind",
		"internal/settings", "internal/totp", "internal/write",
	}
	for _, dir := range domainDirs {
		walkGoFiles(t, dir, func(rel string, _ *token.FileSet, f *ast.File, _ []byte) {
			for _, p := range importPaths(f) {
				if p == "net" || p == "net/http" || p == "net/smtp" {
					t.Errorf("%s imports %q; domain/command packages must not make network calls", rel, p)
				}
			}
		})
	}
}

// Escape everything: forbid html/template unsafe bypass types (except the single
// allowlisted webcal:// template.URL in internal/app/feed.go) and forbid text/template in app.
func TestNoUnsafeTemplateTypes(t *testing.T) {
	forbidden := map[string]bool{
		"HTML":     true,
		"HTMLAttr": true,
		"JS":       true,
		"JSStr":    true,
		"CSS":      true,
		"Srcset":   true,
	}
	for _, dir := range []string{"internal", "cmd"} {
		walkGoFiles(t, dir, func(rel string, _ *token.FileSet, f *ast.File, _ []byte) {
			if strings.HasPrefix(rel, "internal/app/") {
				for _, p := range importPaths(f) {
					if p == "text/template" {
						t.Errorf("%s imports text/template; use html/template", rel)
					}
				}
			}
			ast.Inspect(f, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				id, ok := sel.X.(*ast.Ident)
				if !ok || id.Name != "template" {
					return true
				}
				if forbidden[sel.Sel.Name] {
					t.Errorf("%s uses template.%s; user/app output must be escaped by html/template", rel, sel.Sel.Name)
				}
				if sel.Sel.Name == "URL" && rel != "internal/app/feed.go" {
					t.Errorf("%s uses template.URL; only internal/app/feed.go (webcal://) is allowlisted", rel)
				}
				return true
			})
		})
	}
}

// Strict CSP enforcement on all templates and headers: no inline scripts/styles,
// no inline event handlers, no external asset origins, htmx eval/scripts off.
func TestTemplatesStrictCSP(t *testing.T) {
	if strings.Contains(httpx.ContentSecurityPolicy, "unsafe-inline") ||
		strings.Contains(httpx.ContentSecurityPolicy, "unsafe-eval") ||
		strings.Contains(httpx.ContentSecurityPolicy, "*") ||
		strings.Contains(httpx.ContentSecurityPolicy, "http:") ||
		strings.Contains(httpx.ContentSecurityPolicy, "https:") {
		t.Errorf("ContentSecurityPolicy weakened: %s", httpx.ContentSecurityPolicy)
	}

	styleTag := regexp.MustCompile(`(?i)<style\b`)
	inlineStyle := regexp.MustCompile(`(?i)\bstyle\s*=`)
	inlineEvent := regexp.MustCompile(`(?i)\bon[a-z]+\s*=`)
	scriptTag := regexp.MustCompile(`(?is)<script\b([^>]*)>(.*?)</script>`)
	externalAsset := regexp.MustCompile(`(?i)<(script|link|img|iframe|object|embed|source)\b[^>]*\b(src|href)\s*=\s*["']https?://`)

	err := fs.WalkDir(web.Templates, "templates", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".html") {
			return err
		}
		b, err := fs.ReadFile(web.Templates, p)
		if err != nil {
			return err
		}
		s := string(b)
		if styleTag.MatchString(s) {
			t.Errorf("%s contains a <style> tag (forbidden by strict CSP)", p)
		}
		if inlineStyle.MatchString(s) {
			t.Errorf("%s contains an inline style= attribute (forbidden by strict CSP)", p)
		}
		if inlineEvent.MatchString(s) {
			t.Errorf("%s contains an inline event handler attribute (forbidden by strict CSP)", p)
		}
		if m := externalAsset.FindString(s); m != "" {
			t.Errorf("%s loads an external resource: %s", p, m)
		}
		for _, m := range scriptTag.FindAllStringSubmatch(s, -1) {
			attrs, body := m[1], strings.TrimSpace(m[2])
			if body != "" {
				t.Errorf("%s has inline <script> body", p)
			}
			if !strings.Contains(attrs, `src="{{asset "`) {
				t.Errorf("%s <script%s> must load via src=\"{{asset ...}}\"", p, attrs)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	base, err := fs.ReadFile(web.Templates, "templates/base.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"allowEval":false`, `"allowScriptTags":false`, `"selfRequestsOnly":true`} {
		if !strings.Contains(string(base), want) {
			t.Errorf("base.html htmx-config missing %s", want)
		}
	}
}

// Progressive-enhancement vanilla JS files stay <50 lines, zero-build, strict-CSP safe.
func TestProgressiveJSBudgetAndSafety(t *testing.T) {
	badJS := regexp.MustCompile(`\b(eval|Function)\s*\(|\.(innerHTML|outerHTML)\s*=|document\.write\s*\(|https?://`)
	err := fs.WalkDir(web.Static, "static", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".js") {
			return err
		}
		if strings.HasPrefix(d.Name(), "htmx-") && strings.HasSuffix(d.Name(), ".min.js") {
			return nil
		}
		b, err := fs.ReadFile(web.Static, p)
		if err != nil {
			return err
		}
		lines := strings.Count(string(b), "\n")
		if lines >= 50 {
			t.Errorf("%s has %d lines (limit: <50 lines for progressive-enhancement JS)", p, lines)
		}
		if m := badJS.FindString(string(b)); m != "" {
			t.Errorf("%s contains forbidden JS construct %q", p, m)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Domain packages must inject clock.Clock / tx.Now and never call time.Now() directly.
func TestDomainPackagesInjectClock(t *testing.T) {
	domainDirs := []string{
		"internal/accounts", "internal/announce", "internal/answers",
		"internal/audit", "internal/auditreq", "internal/events",
		"internal/export", "internal/groups", "internal/notices",
		"internal/people", "internal/policy", "internal/remind",
		"internal/settings", "internal/totp", "internal/write",
	}
	for _, dir := range domainDirs {
		walkGoFiles(t, dir, func(rel string, _ *token.FileSet, f *ast.File, _ []byte) {
			ast.Inspect(f, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == "time" && sel.Sel.Name == "Now" {
					t.Errorf("%s calls time.Now(); inject clock.Clock or use tx.Now", rel)
				}
				return true
			})
		})
	}
}

// Never fetch user-supplied URLs: outbound HTTP clients are restricted to Postmark mail,
// the local Unix control socket, and the localhost healthcheck.
func TestOutboundHTTPAllowlist(t *testing.T) {
	allowed := map[string]bool{
		"internal/mail/postmark.go": true,
		"internal/server/control.go": true,
		"cmd/fold/main.go":           true,
	}
	clientSymbols := map[string]bool{
		"Get":                   true,
		"Post":                  true,
		"PostForm":              true,
		"Head":                  true,
		"DefaultClient":         true,
		"Client":                true,
		"NewRequest":            true,
		"NewRequestWithContext": true,
	}
	for _, dir := range []string{"internal", "cmd"} {
		walkGoFiles(t, dir, func(rel string, _ *token.FileSet, f *ast.File, _ []byte) {
			if allowed[rel] {
				return
			}
			ast.Inspect(f, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == "http" && clientSymbols[sel.Sel.Name] {
					t.Errorf("%s uses http.%s; outbound HTTP is only allowed in mail/postmark, server/control, and cmd/fold healthcheck", rel, sel.Sel.Name)
				}
				return true
			})
		})
	}
}

// extractRoutes parses internal/app/routes.go (resolving package string constants) and returns all route patterns.
func extractRoutes(t *testing.T) []string {
	t.Helper()
	consts := map[string]string{}
	walkGoFiles(t, "internal/app", func(_ string, _ *token.FileSet, f *ast.File, _ []byte) {
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, name := range vs.Names {
					if i < len(vs.Values) {
						if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
							if v, err := strconv.Unquote(lit.Value); err == nil {
								consts[name.Name] = v
							}
						}
					}
				}
			}
		}
	})

	var evalStr func(e ast.Expr) (string, bool)
	evalStr = func(e ast.Expr) (string, bool) {
		switch x := e.(type) {
		case *ast.BasicLit:
			if x.Kind == token.STRING {
				v, err := strconv.Unquote(x.Value)
				return v, err == nil
			}
		case *ast.Ident:
			v, ok := consts[x.Name]
			return v, ok
		case *ast.BinaryExpr:
			if x.Op == token.ADD {
				l, lok := evalStr(x.X)
				r, rok := evalStr(x.Y)
				return l + r, lok && rok
			}
		}
		return "", false
	}

	var patterns []string
	walkGoFiles(t, "internal/app", func(rel string, _ *token.FileSet, f *ast.File, _ []byte) {
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "Handle" && sel.Sel.Name != "HandleFunc") {
				return true
			}
			if rel != "internal/app/routes.go" {
				t.Errorf("%s calls %s; every route must be registered in internal/app/routes.go", rel, sel.Sel.Name)
				return true
			}
			if len(call.Args) > 0 {
				pat, ok := evalStr(call.Args[0])
				if !ok {
					t.Errorf("routes.go registers non-constant route pattern")
					return true
				}
				patterns = append(patterns, pat)
			}
			return true
		})
	})
	return patterns
}

// Every route lives in routes.go, uses GET or POST (never PUT/PATCH/DELETE),
// and every route carrying {token} is redacted by httpx.RedactPath.
func TestRouteMethodDisciplineAndSecretRedaction(t *testing.T) {
	patterns := extractRoutes(t)
	if len(patterns) < 100 {
		t.Fatalf("expected >=100 routes, got %d", len(patterns))
	}
	for _, pat := range patterns {
		if pat == "/" {
			continue
		}
		if !strings.HasPrefix(pat, "GET ") && !strings.HasPrefix(pat, "POST ") {
			t.Errorf("route %q must use GET or POST", pat)
		}
		_, path, _ := strings.Cut(pat, " ")
		if strings.Contains(path, "{token}") {
			sample := strings.ReplaceAll(path, "{token}", "secret123")
			if red := httpx.RedactPath(sample); strings.Contains(red, "secret123") {
				t.Errorf("token route %q is not redacted by httpx.RedactPath (got %q)", pat, red)
			}
		}
	}
}

// Brand name lives in internal/brand.Name alone; retired working names never appear.
func TestBrandNameSingleConstant(t *testing.T) {
	brandWord := regexp.MustCompile(`\bFold\b`)
	retired := regexp.MustCompile(`(?i)Fellowship Facilitator|\bFelFac\b`)
	for _, dir := range []string{"internal", "cmd"} {
		walkGoFiles(t, dir, func(rel string, _ *token.FileSet, f *ast.File, _ []byte) {
			if rel == "internal/brand/brand.go" || strings.HasPrefix(rel, "cmd/demo/") {
				return
			}
			ast.Inspect(f, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				v, err := strconv.Unquote(lit.Value)
				if err != nil {
					return true
				}
				if retired.MatchString(v) {
					t.Errorf("%s contains retired brand name in string literal %q", rel, v)
				}
				if brandWord.MatchString(v) {
					t.Errorf("%s hardcodes %q in string literal %q; use brand.Name", rel, "Fold", v)
				}
				return true
			})
		})
	}
	err := fs.WalkDir(web.Templates, "templates", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".html") {
			return err
		}
		b, err := fs.ReadFile(web.Templates, p)
		if err != nil {
			return err
		}
		s := string(b)
		if retired.MatchString(s) || brandWord.MatchString(s) {
			t.Errorf("%s hardcodes brand name; use template data from brand.Name", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Server timeouts, container isolation (<=2 services, app publishes no ports, no Python),
// and forward-only append-only audit_log migration integrity.
func TestServerAndContainerHardening(t *testing.T) {
	root := repoRoot(t)

	srvSrc, err := os.ReadFile(filepath.Join(root, "internal/server/server.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"ReadHeaderTimeout:", "ReadTimeout:", "WriteTimeout:", "IdleTimeout:"} {
		if !strings.Contains(string(srvSrc), field) {
			t.Errorf("internal/server/server.go missing HTTP server timeout %s", field)
		}
	}

	composeBytes, err := os.ReadFile(filepath.Join(root, "docker-compose.yml"))
	if err != nil {
		t.Fatal(err)
	}
	compose := string(composeBytes)
	// Verify app service has no published host ports.
	var curSvc string
	svcCount := 0
	inServices := false
	for _, line := range strings.Split(compose, "\n") {
		if strings.HasPrefix(line, "services:") {
			inServices = true
			continue
		}
		if inServices && len(line) > 0 && line[0] != ' ' && line[0] != '#' {
			inServices = false
			curSvc = ""
		}
		if !inServices {
			continue
		}
		if strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "    ") && strings.HasSuffix(strings.TrimSpace(line), ":") {
			curSvc = strings.TrimSuffix(strings.TrimSpace(line), ":")
			svcCount++
		}
		if curSvc == "app" && strings.TrimSpace(line) == "ports:" {
			t.Errorf("docker-compose.yml publishes host ports on app service; only caddy may publish ports")
		}
	}
	if svcCount > 2 {
		t.Errorf("docker-compose.yml defines %d services (budget: <=2, app + caddy)", svcCount)
	}

	for _, rel := range []string{"Dockerfile", "docker-compose.yml"} {
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.ToLower(string(b)), "python") {
			t.Errorf("%s mentions python; no Python in anything a church runs", rel)
		}
	}

	// Migrations: sequential 0001..NNNN, and after 0001/0003 no migration drops/rebuilds audit_log.
	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		t.Fatal(err)
	}
	dropOrRebuildAudit := regexp.MustCompile(`(?i)(DROP\s+TABLE\s+.*audit_log|ALTER\s+TABLE\s+audit_log\s+RENAME|DELETE\s+FROM\s+audit_log|UPDATE\s+audit_log)`)
	seq := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		seq++
		wantPrefix := strconv.Itoa(seq)
		for len(wantPrefix) < 4 {
			wantPrefix = "0" + wantPrefix
		}
		if !strings.HasPrefix(e.Name(), wantPrefix+"_") {
			t.Errorf("migration %s out of sequence (expected prefix %s_)", e.Name(), wantPrefix)
		}
		b, err := fs.ReadFile(migrations.FS, e.Name())
		if err != nil {
			t.Fatal(err)
		}
		if dropOrRebuildAudit.Match(b) {
			t.Errorf("migration %s mutates or rebuilds audit_log (forbidden; chain hashes must stay intact)", e.Name())
		}
	}
}

// Every generated *.sql.go file must carry sqlc's generated-file header, match
// an active sqlc.yaml entry (no orphaned generated packages), stay out of
// internal/policy and internal/app, obey domain import/call rules, and never
// execute mutating SQL via :one/:many (which would bypass db.ReadDBTX).
func TestGeneratedSQLCFiles(t *testing.T) {
	const header = "// Code generated by sqlc. DO NOT EDIT."
	cfgBytes, err := os.ReadFile(filepath.Join(repoRoot(t), "sqlc.yaml"))
	if err != nil {
		t.Fatalf("read sqlc.yaml: %v", err)
	}
	expected := map[string]bool{}
	var curQueries string
	for _, line := range strings.Split(string(cfgBytes), "\n") {
		trim := strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(trim, "queries:"); ok {
			curQueries = strings.Trim(strings.TrimSpace(v), `"'`)
		} else if v, ok := strings.CutPrefix(trim, "out:"); ok {
			outDir := filepath.ToSlash(strings.Trim(strings.TrimSpace(v), `"'`))
			expected[outDir+"/db.sql.go"] = false
			expected[outDir+"/models.sql.go"] = false
			if curQueries != "" {
				expected[outDir+"/"+filepath.Base(curQueries)+".go"] = false
			}
			curQueries = ""
		}
	}
	if len(expected) == 0 {
		t.Fatal("sqlc.yaml defines no output directories")
	}

	sqlStringLit := regexp.MustCompile(`'([^']|'')*'`)
	sqlLineComment := regexp.MustCompile(`--[^\n]*`)
	mutatingSQL := regexp.MustCompile(`(?i)(^\s*(INSERT|UPDATE|DELETE|REPLACE)\b|\bRETURNING\b)`)
	found := 0
	walkGoFiles(t, ".", func(rel string, _ *token.FileSet, f *ast.File, src []byte) {
		if !strings.HasSuffix(rel, ".sql.go") {
			return
		}
		found++
		if _, ok := expected[rel]; !ok {
			t.Errorf("%s is an orphaned generated sqlc file not declared in sqlc.yaml", rel)
		} else {
			expected[rel] = true
		}
		firstLine, _, _ := strings.Cut(string(src), "\n")
		if strings.TrimRight(firstLine, "\r") != header {
			t.Errorf("%s first line = %q; generated sqlc files must begin with %q", rel, firstLine, header)
		}
		if strings.HasPrefix(rel, "internal/policy/") || strings.HasPrefix(rel, "internal/app/") {
			t.Errorf("%s lives in %s; generated sqlc code belongs in domain packages only", rel, filepath.Dir(rel))
		}
		for _, p := range importPaths(f) {
			if p == "net" || p == "net/http" || p == "net/smtp" {
				t.Errorf("%s imports %q; generated sqlc files must not import network packages", rel, p)
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if v, err := strconv.Unquote(lit.Value); err == nil {
					head, body, ok := strings.Cut(v, "\n")
					if ok && strings.HasPrefix(head, "-- name:") &&
						(strings.HasSuffix(strings.TrimSpace(head), ":one") || strings.HasSuffix(strings.TrimSpace(head), ":many")) {
						cleaned := sqlLineComment.ReplaceAllString(sqlStringLit.ReplaceAllString(body, "''"), "")
						if mutatingSQL.MatchString(cleaned) {
							t.Errorf("%s has mutating query annotated :one/:many (%s); use :exec/:execrows/:execlastid so db.ReadDBTX refuses writes", rel, strings.TrimSpace(head))
						}
					}
				}
			}
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			id, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			if id.Name == "time" && sel.Sel.Name == "Now" {
				t.Errorf("%s calls time.Now(); generated sqlc files must not read wall clock", rel)
			}
			if (id.Name == "sql" && sel.Sel.Name == "Open") || (id.Name == "db" && sel.Sel.Name == "OpenWriter") {
				t.Errorf("%s calls %s.%s; generated sqlc files must not open databases", rel, id.Name, sel.Sel.Name)
			}
			return true
		})
	})
	if found == 0 {
		t.Fatal("expected at least one generated *.sql.go file")
	}
	for rel, seen := range expected {
		if !seen {
			t.Errorf("sqlc.yaml expects %s, which is missing (run make sqlc)", rel)
		}
	}
}
