package app_test

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"math/rand/v2"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func postMultipartValues(t *testing.T, b *browser, from, path string, fields [][2]string, field, filename string, content []byte) resp {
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
	for _, kv := range fields {
		if err := mw.WriteField(kv[0], kv[1]); err != nil {
			t.Fatal(err)
		}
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

func postMultipartFields(t *testing.T, b *browser, from, path string, fields map[string]string, field, filename string, content []byte) resp {
	var pairs [][2]string
	for k, v := range fields {
		pairs = append(pairs, [2]string{k, v})
	}
	return postMultipartValues(t, b, from, path, pairs, field, filename, content)
}

func postMultipart(t *testing.T, b *browser, from, path, field, filename string, content []byte) resp {
	return postMultipartFields(t, b, from, path, nil, field, filename, content)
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

// Default appearance stays crisp without configuration; admins can choose one of
// the six curated WCAG-AA palettes (reflected in HTML and email) and
// upload/remove a church logo (re-encoded to PNG, safe headers, immutable
// cache).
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

func makeSmallPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{52, 75, 69, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeNoisyTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	rng := rand.New(rand.NewPCG(7, 13))
	for i := range img.Pix {
		img.Pix[i] = uint8(rng.Uint32())
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// Admins can upload a full header banner (replacing the church name text while
// preserving accessible alt text), switch cleanly between logo and banner modes
// (including with identical PNG bytes), recover cleanly from invalid uploads
// without disturbing the active header, and remove the banner to restore the
// default mark and church name.
func TestChurchBrandingBannerLifecycle(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	member := s.member("Mia", "mia@example.org")

	bannerBytes, err := os.ReadFile(filepath.Join("..", "..", "docs", "examples", "cloverdale-banner.png"))
	if err != nil {
		t.Fatalf("read cloverdale banner: %v", err)
	}

	// 1. Non-admin cannot upload a banner.
	if r := postMultipartFields(t, member, "/profile", "/admin/settings/logo", map[string]string{"style": "banner"}, "logo", "banner.png", bannerBytes); r.status != http.StatusNotFound {
		t.Fatalf("non-admin banner upload = %d, want 404", r.status)
	}

	// 2. Query string ?style=banner without a POST body style field is ignored (legacy logo mode).
	rQuery := postMultipartFields(t, admin, "/admin/settings", "/admin/settings/logo?style=banner", nil, "logo", "logo.png", makeSmallPNG(t, 128, 64))
	if rQuery.status != http.StatusSeeOther || rQuery.header.Get("Location") != "/admin/settings?done=logo-saved" {
		t.Fatalf("query-only style upload = %d %q, want 303 logo-saved", rQuery.status, rQuery.header.Get("Location"))
	}
	header := between(member.get("/").body, "<header", "</header>")
	if !strings.Contains(header, `class="site-logo"`) || strings.Contains(header, `class="site-banner"`) {
		t.Fatalf("query-only style unexpectedly activated banner: %s", header)
	}

	// 3. Upload the Cloverdale Church banner in banner mode.
	rBanner := postMultipartFields(t, admin, "/admin/settings", "/admin/settings/logo", map[string]string{"style": "banner"}, "logo", "cloverdale-banner.png", bannerBytes)
	if rBanner.status != http.StatusSeeOther || rBanner.header.Get("Location") != "/admin/settings?done=banner-saved" {
		t.Fatalf("banner upload = %d %q, want 303 banner-saved", rBanner.status, rBanner.header.Get("Location"))
	}
	home := member.get("/")
	header = between(home.body, "<header", "</header>")
	if !strings.Contains(header, `class="site-banner"`) || !strings.Contains(header, `alt="Cloverdale Church of God"`) {
		t.Fatalf("header missing banner image or church-name alt: %s", header)
	}
	if !strings.Contains(header, `<span class="site-banner-fallback">Cloverdale Church of God</span>`) {
		t.Fatalf("header missing forced-colors fallback text: %s", header)
	}
	if strings.Contains(header, `class="site-logo"`) || strings.Contains(header, "fold-icon-1.svg") {
		t.Fatalf("banner header should not show small logo or default icon: %s", header)
	}
	if !strings.Contains(home.body, "Powered by Fold") || !strings.Contains(home.body, "<title>") {
		t.Fatal("banner mode broke title or footer")
	}
	logoRe := regexp.MustCompile(`/brand/logo\?v=[0-9a-f]{12}`)
	bannerURL := logoRe.FindString(header)
	if bannerURL == "" {
		t.Fatalf("banner header missing /brand/logo?v=...: %s", header)
	}
	got := member.get(bannerURL)
	if got.status != http.StatusOK || got.header.Get("Content-Type") != "image/png" || got.header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("GET %s = %d ct=%q nosniff=%q", bannerURL, got.status, got.header.Get("Content-Type"), got.header.Get("X-Content-Type-Options"))
	}
	cfg, err := png.DecodeConfig(strings.NewReader(got.body))
	if err != nil || cfg.Width != 900 || cfg.Height != 200 {
		t.Fatalf("served banner PNG = %dx%d (err=%v), want 900x200", cfg.Width, cfg.Height, err)
	}

	// 4. Failed replacement (missing file with style=logo) returns 422, keeps
	// the saved banner preview/header intact, and preserves the attempted radio.
	rMissing := postMultipartFields(t, admin, "/admin/settings", "/admin/settings/logo", map[string]string{"style": "logo"}, "", "", nil)
	if rMissing.status != http.StatusUnprocessableEntity {
		t.Fatalf("missing file status = %d, want 422", rMissing.status)
	}
	if !strings.Contains(rMissing.body, `class="banner-preview"`) {
		t.Fatal("failed replacement lost active banner preview")
	}
	if !strings.Contains(rMissing.body, `id="logo-style-logo" name="style" type="radio" value="logo" checked`) {
		t.Fatal("failed replacement did not preserve attempted logo radio selection")
	}
	if !strings.Contains(between(member.get("/").body, "<header", "</header>"), `class="site-banner"`) {
		t.Fatal("missing-file upload disturbed active banner in header")
	}

	// 5. Empty 0-byte file returns 422 and never removes the active banner.
	rEmpty := postMultipartFields(t, admin, "/admin/settings", "/admin/settings/logo", map[string]string{"style": "logo"}, "logo", "empty.png", nil)
	if rEmpty.status != http.StatusUnprocessableEntity {
		t.Fatalf("empty file status = %d, want 422", rEmpty.status)
	}
	if !strings.Contains(between(member.get("/").body, "<header", "</header>"), `class="site-banner"`) {
		t.Fatal("empty file upload removed active banner")
	}

	// 6. Invalid explicit style (unknown, explicit empty, or duplicate) returns 422 and keeps active banner intact.
	for _, tc := range []struct {
		name   string
		fields [][2]string
	}{
		{"unknown", [][2]string{{"style", "giant"}}},
		{"explicit empty", [][2]string{{"style", ""}}},
		{"conflicting duplicates", [][2]string{{"style", "logo"}, {"style", "banner"}}},
	} {
		rBad := postMultipartValues(t, admin, "/admin/settings", "/admin/settings/logo", tc.fields, "logo", "banner.png", bannerBytes)
		if rBad.status != http.StatusUnprocessableEntity || !strings.Contains(rBad.body, "beside your church name or as a banner") {
			t.Fatalf("invalid style (%s) = %d, want 422 with style error", tc.name, rBad.status)
		}
		if !strings.Contains(between(member.get("/").body, "<header", "</header>"), `class="site-banner"`) {
			t.Fatalf("invalid style (%s) disturbed active banner", tc.name)
		}
	}

	// 7. Noisy PNG exceeding stored logo cap returns an accurate 422 message.
	rComplex := postMultipartFields(t, admin, "/admin/settings", "/admin/settings/logo", map[string]string{"style": "logo"}, "logo", "noisy.png", makeNoisyTestPNG(t, 256, 256))
	if rComplex.status != http.StatusUnprocessableEntity || !strings.Contains(rComplex.body, "too detailed") {
		t.Fatalf("complex logo upload = %d, want 422 with too-detailed message", rComplex.status)
	}

	// 8. Unrelated settings form error keeps banner preview and banner radio checked.
	rChurchErr := admin.post("/admin/settings", "/admin/settings/church", url.Values{"church_name": {""}, "zone": {"America/Boise"}})
	if rChurchErr.status != http.StatusUnprocessableEntity {
		t.Fatalf("church error = %d, want 422", rChurchErr.status)
	}
	if !strings.Contains(rChurchErr.body, `class="banner-preview"`) || !strings.Contains(rChurchErr.body, `id="logo-style-banner" name="style" type="radio" value="banner" checked`) {
		t.Fatal("unrelated settings form error lost active banner preview or radio selection")
	}

	// 9. Same-PNG mode switch: upload identical small PNG as banner, then as logo.
	samePNG := makeSmallPNG(t, 120, 40)
	if r := postMultipartFields(t, admin, "/admin/settings", "/admin/settings/logo", map[string]string{"style": "banner"}, "logo", "same.png", samePNG); r.status != http.StatusSeeOther {
		t.Fatalf("same PNG as banner = %d", r.status)
	}
	h1 := between(member.get("/").body, "<header", "</header>")
	url1 := logoRe.FindString(h1)
	if !strings.Contains(h1, `class="site-banner"`) {
		t.Fatalf("expected banner mode for samePNG: %s", h1)
	}
	if r := postMultipartFields(t, admin, "/admin/settings", "/admin/settings/logo", map[string]string{"style": "logo"}, "logo", "same.png", samePNG); r.status != http.StatusSeeOther || r.header.Get("Location") != "/admin/settings?done=logo-saved" {
		t.Fatalf("same PNG switched to logo = %d %q", r.status, r.header.Get("Location"))
	}
	h2 := between(member.get("/").body, "<header", "</header>")
	if url2 := logoRe.FindString(h2); url2 != url1 {
		t.Fatalf("expected same hash URL across mode switch: %q vs %q", url1, url2)
	}
	if !strings.Contains(h2, `class="site-logo"`) || strings.Contains(h2, `class="site-banner"`) || !strings.Contains(h2, "<span>Cloverdale Church of God</span>") {
		t.Fatalf("same-PNG mode switch back to logo failed: %s", h2)
	}

	// 10. Switch back to banner, then remove: restores default mark + text.
	if r := postMultipartFields(t, admin, "/admin/settings", "/admin/settings/logo", map[string]string{"style": "banner"}, "logo", "cloverdale-banner.png", bannerBytes); r.status != http.StatusSeeOther {
		t.Fatalf("re-upload banner = %d", r.status)
	}
	rRem := admin.post("/admin/settings", "/admin/settings/logo/remove", nil)
	if rRem.status != http.StatusSeeOther || rRem.header.Get("Location") != "/admin/settings?done=logo-removed" {
		t.Fatalf("banner remove = %d %q, want 303 logo-removed", rRem.status, rRem.header.Get("Location"))
	}
	h3 := between(member.get("/").body, "<header", "</header>")
	if strings.Contains(h3, "/brand/logo") || !strings.Contains(h3, "fold-icon-1.svg") || !strings.Contains(h3, "<span>Cloverdale Church of God</span>") {
		t.Fatalf("removing banner did not restore default mark and church name: %s", h3)
	}
	if r := member.get("/brand/logo"); r.status != http.StatusNotFound {
		t.Fatalf("removed banner /brand/logo = %d, want 404", r.status)
	}
}
