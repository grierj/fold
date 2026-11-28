package mail

import (
	"reflect"
	"strings"
	"testing"
)

// R54: paragraphs and line breaks are kept, http and https addresses are
// links, and anything else, javascript: included, stays text.
func TestParagraphs(t *testing.T) {
	got := Paragraphs("Hi all,\r\nsee https://example.org/a?b=1.\n\n\nBring javascript:alert(1) and <b>this</b>, or HTTP://Example.org")
	want := []Paragraph{
		{{Text: "Hi all,"}, {Text: "see ", Break: true}, {Text: "https://example.org/a?b=1", URL: "https://example.org/a?b=1"}, {Text: "."}},
		{{Text: "Bring javascript:alert(1) and <b>this</b>, or "}, {Text: "HTTP://Example.org", URL: "HTTP://Example.org"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
	if p := Paragraphs("a\n\nhttp://\n\nftp://x.org"); len(p) != 3 || p[1][0].URL != "" || p[2][0].URL != "" {
		t.Fatalf("not links: %#v", p)
	}
}

// The HTML part escapes every segment, links open with noopener, and the
// text part keeps the raw text.
func TestBodyInTheEmail(t *testing.T) {
	text := "Read https://example.org/x?a=1&b=2 now.\n<script>alert(1)</script> javascript:alert(1)"
	m, err := Email{Church: "Grace", Subject: "s", Body: Paragraphs(text), Plain: text, Footer: "f", From: "Pat via Grace"}.Message("pat@example.org")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.HTML, `<a href="https://example.org/x?a=1&amp;b=2" rel="noopener noreferrer"`) || strings.Contains(m.HTML, "<script>") ||
		strings.Contains(m.HTML, `href="javascript`) || !strings.Contains(m.HTML, "<br>") {
		t.Fatalf("HTML: %s", m.HTML)
	}
	if !strings.Contains(m.Text, text) || m.FromName != "Pat via Grace" {
		t.Fatalf("text %q from %q", m.Text, m.FromName)
	}
}
