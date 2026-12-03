package app_test

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func postMultipart(t *testing.T, b *browser, from, path, field, filename string, content []byte) resp {
	t.Helper()
	m := csrfPattern.FindStringSubmatch(b.get(from).body)
	if m == nil {
		t.Fatalf("no CSRF token on %s", from)
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField("csrf", m[1]); err != nil {
		t.Fatal(err)
	}
	if filename != "" {
		fw, err := mw.CreateFormFile(field, filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, b.s.srv.URL+path, &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Origin", b.s.srv.URL)
	r, err := b.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	out, _ := io.ReadAll(r.Body)
	return resp{r.StatusCode, string(out), r.Header}
}

func makeTestJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{46, 94, 68, 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// R113: default appearance stays crisp without configuration; admins can choose
// one of the six curated WCAG-AA palettes (reflected in HTML and email) and
// upload/remove a church logo (re-encoded to PNG, safe headers, immutable cache).
func TestChurchBrandingPaletteAndLogo(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	member := s.member("Mia", "mia@example.org")

	// 1. Default appearance: no data-palette attribute, default Fold icon, /brand/logo is 404.
	home := member.get("/")
	if strings.Contains(home.body, "data-palette=") {
		t.Fatalf("default page should not emit data-palette: %s", home.body[:200])
	}
	if !strings.Contains(home.body, "fold-icon-1.svg") || !strings.Contains(home.body, "Powered by Fold") {
		t.Fatal("default page missing Fold icon or footer attribution")
	}
	if r := member.get("/brand/logo"); r.status != http.StatusNotFound {
		t.Fatalf("unset /brand/logo status = %d, want 404", r.status)
	}

	// 2. Non-admin cannot change palette or logo.
	if r := member.post("/profile", "/admin/settings/brand", url.Values{"palette": {"forest"}}); r.status != http.StatusNotFound {
		t.Fatalf("non-admin palette post = %d, want 404", r.status)
	}
	if r := postMultipart(t, member, "/profile", "/admin/settings/logo", "logo", "logo.jpg", makeTestJPEG(t, 64, 64)); r.status != http.StatusNotFound {
		t.Fatalf("non-admin logo post = %d, want 404", r.status)
	}

	// 3. Invalid palette is rejected.
	if r := admin.post("/admin/settings", "/admin/settings/brand", url.Values{"palette": {"neon-pink"}}); r.status != http.StatusUnprocessableEntity {
		t.Fatalf("invalid palette status = %d, want 422", r.status)
	}

	// 4. Switching to Forest green sets data-palette="forest" on pages and #2e5e44 in emails.
	r := admin.post("/admin/settings", "/admin/settings/brand", url.Values{"palette": {"forest"}})
	if r.status != http.StatusSeeOther || r.header.Get("Location") != "/admin/settings?done=brand-saved" {
		t.Fatalf("palette save = %d %q", r.status, r.header.Get("Location"))
	}
	if page := member.get("/"); !strings.Contains(page.body, `<html lang="en" data-palette="forest">`) {
		t.Fatalf("page missing forest palette: %s", page.body[:200])
	}
	// Trigger a sign-in email to verify the HTML email carries the Forest accent hex.
	s.browser().post("/signin", "/signin", url.Values{"email": {"mia@example.org"}})
	s.work()
	m, ok := s.outbox.LatestTo("mia@example.org")
	if !ok || !strings.Contains(m.HTML, "background-color:#2e5e44") {
		t.Fatalf("email did not use forest palette accent (#2e5e44): %v", ok)
	}

	// 5. Reject SVG / non-image logo upload cleanly.
	rSVG := postMultipart(t, admin, "/admin/settings", "/admin/settings/logo", "logo", "evil.svg",
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
	if rSVG.status != http.StatusUnprocessableEntity || !strings.Contains(rSVG.body, "Choose a PNG, JPEG, or GIF image") {
		t.Fatalf("svg upload = %d, want 422", rSVG.status)
	}

	// 6. Upload a 500x250 JPEG logo: re-encoded to 256x128 PNG, served with safe headers, shown in header.
	rLogo := postMultipart(t, admin, "/admin/settings", "/admin/settings/logo", "logo", "church.jpg", makeTestJPEG(t, 500, 250))
	if rLogo.status != http.StatusSeeOther || rLogo.header.Get("Location") != "/admin/settings?done=logo-saved" {
		t.Fatalf("logo upload = %d %q", rLogo.status, rLogo.header.Get("Location"))
	}
	home = member.get("/")
	logoRe := regexp.MustCompile(`/brand/logo\?v=[0-9a-f]{12}`)
	logoURL := logoRe.FindString(home.body)
	if logoURL == "" {
		t.Fatalf("header missing /brand/logo?v=... after upload: %s", between(home.body, "<header", "</header>"))
	}
	if !strings.Contains(home.body, "Powered by Fold") {
		t.Fatal("footer lost Powered by Fold after logo upload")
	}
	// Fetch the served logo and verify Content-Type, nosniff, immutable cache, and PNG dimensions.
	got := member.get(logoURL)
	if got.status != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", logoURL, got.status)
	}
	if ct := got.header.Get("Content-Type"); ct != "image/png" {
		t.Fatalf("Content-Type = %q, want image/png", ct)
	}
	if cc := got.header.Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("Cache-Control = %q, want immutable", cc)
	}
	if nosniff := got.header.Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", nosniff)
	}
	cfg, err := png.DecodeConfig(strings.NewReader(got.body))
	if err != nil || cfg.Width != 256 || cfg.Height != 128 {
		t.Fatalf("served logo PNG = %dx%d (err=%v), want 256x128", cfg.Width, cfg.Height, err)
	}

	// 7. Removing the logo restores the default Fold icon and /brand/logo returns 404 again.
	rRem := admin.post("/admin/settings", "/admin/settings/logo/remove", nil)
	if rRem.status != http.StatusSeeOther || rRem.header.Get("Location") != "/admin/settings?done=logo-removed" {
		t.Fatalf("logo remove = %d %q", rRem.status, rRem.header.Get("Location"))
	}
	if home = member.get("/"); strings.Contains(home.body, "/brand/logo") || !strings.Contains(home.body, "fold-icon-1.svg") {
		t.Fatal("removing logo did not restore default Fold icon")
	}
	if r := member.get("/brand/logo"); r.status != http.StatusNotFound {
		t.Fatalf("removed /brand/logo status = %d, want 404", r.status)
	}
}
