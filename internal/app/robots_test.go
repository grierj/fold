package app_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestRobotsTxt(t *testing.T) {
	s := newSite(t)
	b := s.browser()

	r := b.get("/robots.txt")
	if r.status != http.StatusOK {
		t.Fatalf("GET /robots.txt: %d", r.status)
	}
	if ct := r.header.Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}
	if cc := r.header.Get("Cache-Control"); !strings.Contains(cc, "public") || strings.Contains(cc, "no-store") {
		t.Errorf("Cache-Control = %q", cc)
	}
	if sc := r.header.Values("Set-Cookie"); len(sc) != 0 {
		t.Errorf("unexpected Set-Cookie on /robots.txt: %v", sc)
	}
	want := strings.Join([]string{
		"User-agent: ClaudeBot",
		"Disallow: /",
		"",
		"User-agent: Claude-Web",
		"Disallow: /",
		"",
		"User-agent: Claude-User",
		"Disallow: /",
		"",
		"User-agent: Claude-SearchBot",
		"Disallow: /",
		"",
		"User-agent: anthropic-ai",
		"Disallow: /",
		"",
	}, "\n")
	if r.body != want {
		t.Errorf("body mismatch:\ngot:\n%s\nwant:\n%s", r.body, want)
	}

	req, err := http.NewRequest(http.MethodHead, s.srv.URL+"/robots.txt", nil)
	if err != nil {
		t.Fatal(err)
	}
	headResp, err := b.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	headBody, _ := io.ReadAll(headResp.Body)
	headResp.Body.Close()
	if headResp.StatusCode != http.StatusOK {
		t.Fatalf("HEAD /robots.txt: %d", headResp.StatusCode)
	}
	if len(headBody) != 0 {
		t.Errorf("HEAD /robots.txt returned body %q", headBody)
	}
	if sc := headResp.Header.Values("Set-Cookie"); len(sc) != 0 {
		t.Errorf("unexpected Set-Cookie on HEAD /robots.txt: %v", sc)
	}

	signin := b.get("/signin?next=/robots.txt")
	if strings.Contains(signin.body, `value="/robots.txt"`) {
		t.Error("/signin should not preserve /robots.txt as a post-sign-in redirect")
	}
}
