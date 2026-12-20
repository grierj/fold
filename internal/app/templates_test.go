package app_test

import (
	"image/png"
	"io/fs"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"fold/web"
)

// Every control is a partial. A raw button, input, select or textarea written
// anywhere but web/templates/partials is refused. This is a source scan because
// nothing in html/template can hold the rule.
func TestNoRawControlsOutsidePartials(t *testing.T) {
	raw := regexp.MustCompile(`<(button|input|select|textarea)\b`)
	err := fs.WalkDir(web.Templates, "templates", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(p, "templates/partials/") {
			return err
		}
		b, _ := fs.ReadFile(web.Templates, p)
		if m := raw.FindString(string(b)); m != "" {
			t.Errorf("%s writes a raw %s>; use a partial from templates/partials", p, m)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestUserTextIsEscaped(t *testing.T) {
	s := newSite(t)
	b := s.browser()
	b.unlock()
	form := setupForm("pat@cloverdale.example")
	form.Set("church_name", `<script>alert(1)</script>`)
	form.Set("name", `"><img src=x onerror=alert(1)>`)
	form.Set("email", "not-an-address")
	r := b.post("/setup", "/setup", form)
	if strings.Contains(r.body, "<script>alert") || strings.Contains(r.body, "<img src=x") {
		t.Fatal("setup form echoed markup unescaped")
	}
	if !strings.Contains(r.body, "&lt;script&gt;") {
		t.Fatal("the typed name was not kept")
	}
	_ = url.Values{}
}

func TestGalleryShowsEveryPartial(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	r := admin.get("/admin/gallery")
	for _, want := range []string{"btn-primary", "btn-danger-outline", "btn-busy", "aria-invalid", "choice-row", `class="chip"`, `class="chip chip-row"`,
		"segment-bar", "popover", "<dialog", "<select", `class="empty"`, "notice-danger", "status-line", "error-summary", "hx-post", `type="file"`} {
		if !strings.Contains(r.body, want) {
			t.Errorf("gallery lacks %s", want)
		}
	}
}

func TestGalleryShowsBusyAndEmptySchedules(t *testing.T) {
	s := newSite(t)
	body := s.finishSetup().get("/admin/gallery").body
	for _, want := range []string{"Ana María Rodríguez de la Cruz", "Choir meets in the sanctuary tonight", "No public events on these dates"} {
		if !strings.Contains(body, want) {
			t.Errorf("gallery lacks %q", want)
		}
	}
	agenda := between(body, `id="g-cal-h"`, "</section>")
	for _, want := range []string{"Tue, Dec 8", "Going", "Maybe", "On the waitlist", "Not answered", "Can&#39;t go", "All 12 seats are taken.", "number 2."} {
		if !strings.Contains(agenda, want) {
			t.Errorf("sample evening lacks %q", want)
		}
	}
	if strings.Contains(agenda, "/dates/") {
		t.Fatal("the gallery should not link to fictional dates")
	}
}

// A setup code pasted with a trailing newline or spaces still matches.
func TestSetupCodeIgnoresWhitespace(t *testing.T) {
	s := newSite(t)
	b := s.browser()
	r := b.post("/setup", "/setup/code", url.Values{"code": {"  " + strings.ToLower(s.app.SetupCode()) + "\r\n"}})
	if r.status != 303 {
		t.Fatalf("a code with whitespace was refused: %d", r.status)
	}
}

func TestFooterSaysPoweredByFold(t *testing.T) {
	s := newSite(t)
	r := s.browser().get("/setup")
	if !strings.Contains(r.body, "Powered by Fold") || strings.Contains(r.body, "Fellowship Facilitator") {
		t.Fatal("the footer does not say Powered by Fold")
	}
}

const footerLinks = `<a class="text-link" href="/privacy">Privacy</a> · <a class="text-link" href="/terms">Terms</a>`

func TestEveryPageLinksTheLegalPages(t *testing.T) {
	s := newSite(t)
	if r := s.browser().get("/setup"); !strings.Contains(r.body, "Powered by Fold · "+footerLinks) {
		t.Fatal("setup's foot")
	}
	admin := s.finishSetup()
	for _, path := range []string{"/", "/groups", "/calendar", "/signin", "/privacy", "/nothing-here"} {
		if r := s.browser().get(path); !strings.Contains(r.body, footerLinks) {
			t.Errorf("%s signed out lacks the links", path)
		}
	}
	for _, path := range []string{"/", "/profile", "/email", "/admin/settings", "/admin/pages/terms"} {
		if r := admin.get(path); !strings.Contains(r.body, footerLinks) {
			t.Errorf("%s lacks the links", path)
		}
	}
}

func TestGalleryShowsEveryInvitationCover(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	section := between(admin.get("/admin/gallery").body, `id="g-covers"`, "</section>")
	files, err := fs.Glob(web.Static, "static/covers/*.png")
	if err != nil || len(files) == 0 {
		t.Fatalf("embedded invitations: %v, %v", files, err)
	}
	for _, file := range files {
		if strings.Count(section, `src="/`+file+`?v=`) != 1 {
			t.Errorf("expected one example of %s in the gallery", file)
		}
		image, err := web.Static.Open(file)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := png.DecodeConfig(image)
		image.Close()
		if err != nil || cfg.Width != 1200 || cfg.Height != 630 {
			t.Errorf("%s doesn't match the declared preview size: %dx%d, %v", file, cfg.Width, cfg.Height, err)
		}
	}
}
