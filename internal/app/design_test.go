package app_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"fold/web"
)

// DESIGN.md spacing and token governance checks:
//   - No arbitrary spacing or grid bracket classes in templates (use the 4px/2-64px scale or named CSS classes).
//   - No raw white/black color utility bypasses in templates (use semantic surface/foreground tokens).
//   - Never nest grouprow cards inside a divide-y list.
//   - Standalone .section breaks use consistent mt-8 (32px) or mt-10 (40px) rhythm.
func TestTemplateSpacingAndTokenDiscipline(t *testing.T) {
	classAttr := regexp.MustCompile(`class="([^"]*)"`)
	arbitrarySpaceOrGrid := regexp.MustCompile(`\b(?:[mp][xytrblse]?|gap(?:-[xy])?|space-[xy]|grid-cols|grid-rows)-\[`)
	rawBWColor := regexp.MustCompile(`\b(?:bg|text|border)-(?:white|black)\b`)
	sectionWord := regexp.MustCompile(`\bsection\b`)
	marginTop := regexp.MustCompile(`\bmt-([0-9.]+)\b`)
	cardInDividedList := regexp.MustCompile(`<ul[^>]*\bdivide-y\b[^>]*>[^<]*\{\{range[^}]*\}\}\{\{template "grouprow"`)

	err := fs.WalkDir(web.Templates, "templates", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".html") {
			return err
		}
		b, err := fs.ReadFile(web.Templates, p)
		if err != nil {
			return err
		}
		s := string(b)
		if cardInDividedList.MatchString(s) {
			t.Errorf("%s renders grouprow cards inside a divide-y list; use card-grid-2 or card-grid-3 instead", p)
		}
		for _, m := range classAttr.FindAllStringSubmatch(s, -1) {
			cls := m[1]
			if bad := arbitrarySpaceOrGrid.FindString(cls); bad != "" {
				t.Errorf("%s uses arbitrary utility %q in class=%q; use the spacing scale or a named class in web/css/app.css", p, bad, cls)
			}
			if bad := rawBWColor.FindString(cls); bad != "" {
				t.Errorf("%s uses raw color %q in class=%q; use a semantic color role", p, bad, cls)
			}
			if sectionWord.MatchString(cls) {
				if mt := marginTop.FindStringSubmatch(cls); mt != nil && mt[1] != "8" && mt[1] != "10" {
					t.Errorf("%s uses .section with mt-%s in class=%q; use mt-8 (standard) or mt-10 (major), or omit mt-* inside a parent stack", p, mt[1], cls)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Verify web/css/app.css maintains the unified 2px-64px spacing tokens, active
// usage of all layout/spacing custom properties, the 24-column grid, admin-nav
// active state, button vertical padding, and summary pointer affordance.
func TestStylesheetTokensAndGridSystem(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(repoRoot(t), "web", "css", "app.css"))
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)

	requiredTokens := []string{
		"--space-1", "--space-2", "--space-3", "--space-4", "--space-5",
		"--space-6", "--space-7", "--space-8", "--space-9", "--space-10",
		"--page-width", "--reading-width", "--form-width", "--target-min",
		"--gutter", "--grid-gutter", "--page-pad-y", "--section-gap",
	}
	for _, tok := range requiredTokens {
		if !strings.Contains(css, tok+":") {
			t.Errorf("web/css/app.css missing required token %s", tok)
		}
		if !strings.Contains(css, "var("+tok+")") {
			t.Errorf("web/css/app.css declares %s without referencing var(%s)", tok, tok)
		}
	}

	// Ensure no dead --spacing-* custom properties remain in @theme.
	decl := regexp.MustCompile(`(--spacing-[\w-]+)\s*:`)
	for _, m := range decl.FindAllStringSubmatch(css, -1) {
		if !strings.Contains(css, "var("+m[1]+")") {
			t.Errorf("web/css/app.css declares unused token %s", m[1])
		}
	}

	for _, want := range []string{
		"grid-template-columns: repeat(24, minmax(0, 1fr))",
		"gap: var(--grid-gutter)",
		`.admin-nav [aria-current="page"]`,
		"summary { cursor: pointer; }",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("web/css/app.css missing %q", want)
		}
	}

	for _, btn := range []string{".btn-primary", ".btn-secondary", ".btn-danger", ".btn-danger-outline", ".btn-ghost"} {
		line := ""
		for _, l := range strings.Split(css, "\n") {
			if strings.Contains(l, btn+" ") {
				line = l
				break
			}
		}
		if !strings.Contains(line, "py-2") || !strings.Contains(line, "min-height: var(--target-min)") {
			t.Errorf("%s must declare py-2 vertical padding and min-height: var(--target-min); got %q", btn, line)
		}
	}
}

// Verify rendered admin pages use the pill-bar adminnav with active state and
// render person group cards in a spaced grid rather than a divided list.
func TestAdminNavAndPersonGroupGridRendering(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()

	rooms := admin.get("/admin/rooms")
	nav := between(rooms.body, `<nav aria-label="Admin"`, "</nav>")
	if !strings.Contains(nav, `class="admin-nav"`) {
		t.Fatalf("admin rooms nav missing admin-nav class: %s", nav)
	}
	if !strings.Contains(nav, `href="/admin/rooms" aria-current="page"`) {
		t.Fatalf("admin rooms nav missing aria-current on Rooms: %s", nav)
	}
	if !strings.Contains(rooms.body, `class="sub-nav"`) {
		t.Fatalf("admin rooms page missing sub-nav wrapper for secondary room links")
	}

	// Create a group so admin_person renders the member's groups section.
	s.start(admin, "Men's Breakfast", "church")
	people := admin.get("/admin/people")
	re := regexp.MustCompile(`href="(/admin/people/[^"]+)"`)
	var personPath string
	for _, m := range re.FindAllStringSubmatch(people.body, -1) {
		if m[1] != "/admin/people/import" {
			personPath = m[1]
			break
		}
	}
	if personPath == "" {
		t.Fatalf("no person link on /admin/people")
	}
	person := admin.get(personPath)
	groupsSec := between(person.body, `id="groups-h"`, "</section>")
	if !strings.Contains(groupsSec, `class="card-grid-2"`) || strings.Contains(groupsSec, "divide-y") {
		t.Fatalf("admin person groups section should use card-grid-2 without divide-y: %s", groupsSec)
	}
}
