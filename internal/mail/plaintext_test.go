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
	m, err := Email{Church: "Grace", Subject: "s", Body: Paragraphs(text), Plain: text, Footer: "f", From: "Pat via Grace"}.Message("https://church.example.org", "pat@example.org")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.HTML, `<a href="https://example.org/x?a=1&amp;b=2" rel="noopener noreferrer"`) || strings.Contains(m.HTML, "<script>") ||
		strings.Contains(m.HTML, `href="javascript`) || !strings.Contains(m.HTML, "<br>") || strings.Count(m.HTML, "overflow-wrap:anywhere;word-break:break-word") < 2 {
		t.Fatalf("HTML: %s", m.HTML)
	}
	if !strings.Contains(m.Text, text) || m.FromName != "Pat via Grace" {
		t.Fatalf("text %q from %q", m.Text, m.FromName)
	}
}

// A closing bracket belongs to an address only while the address opened
// one: Wikipedia's film page keeps its ")", a sentence's own does not.
func TestBracketsInAddresses(t *testing.T) {
	for line, want := range map[string]string{
		"https://en.wikipedia.org/wiki/Test_(film)":        "https://en.wikipedia.org/wiki/Test_(film)",
		"(see https://en.wikipedia.org/wiki/Test_(film)).": "https://en.wikipedia.org/wiki/Test_(film)",
		"(see https://example.org/a).":                     "https://example.org/a",
		"[https://example.org/x[1]]":                       "https://example.org/x[1]",
		"{https://example.org/y}":                          "https://example.org/y",
		"Read https://example.org/a_(b)_c) now":            "https://example.org/a_(b)_c",
	} {
		var got string
		for _, seg := range Paragraphs(line)[0] {
			if seg.URL != "" {
				got = seg.URL
			}
		}
		if got != want {
			t.Errorf("%q linked %q, want %q", line, got, want)
		}
	}
	if p := Paragraphs("(see https://en.wikipedia.org/wiki/Test_(film))."); p[0][len(p[0])-1].Text != ")." {
		t.Errorf("the sentence's own close: %#v", p)
	}
}
