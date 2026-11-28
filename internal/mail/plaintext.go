package mail

import (
	"net/url"
	"regexp"
	"strings"
)

// Plain text with links (R54): an announcement keeps its paragraphs and
// line breaks, and its http and https addresses become links. The words are
// segments a template escapes; nothing here is marked safe, and no address
// is ever fetched.

// Segment is a run of text, or a link whose text is its address.
type Segment struct {
	Text  string
	URL   string // set for a link
	Break bool   // a line break before this segment
}

// Paragraph is one block of text between blank lines.
type Paragraph []Segment

var webAddress = regexp.MustCompile(`(?i)\bhttps?://[^\s<>"]+`)

// Paragraphs splits text into paragraphs of segments.
func Paragraphs(text string) []Paragraph {
	var out []Paragraph
	for _, block := range regexp.MustCompile(`\n\s*\n`).Split(strings.ReplaceAll(strings.TrimSpace(text), "\r\n", "\n"), -1) {
		var p Paragraph
		for i, line := range strings.Split(strings.TrimSpace(block), "\n") {
			start := len(p)
			p = append(p, linked(line)...)
			if i > 0 {
				if len(p) == start {
					p = append(p, Segment{})
				}
				p[start].Break = true
			}
		}
		if len(p) > 0 {
			out = append(out, p)
		}
	}
	return out
}

// linked splits one line at its web addresses. Trailing punctuation stays
// text, so "see https://example.org." links without the full stop, and a
// closing bracket stays only while the address opened one:
// "(https://example.org/Test_(film))." links the film.
func linked(line string) []Segment {
	var out []Segment
	at := 0
	for _, m := range webAddress.FindAllStringIndex(line, -1) {
		addr := trimEnd(line[m[0]:m[1]])
		end := m[0] + len(addr)
		u, err := url.Parse(addr)
		if err != nil || u.Host == "" {
			continue
		}
		if m[0] > at {
			out = append(out, Segment{Text: line[at:m[0]]})
		}
		out = append(out, Segment{Text: addr, URL: addr})
		at = end
	}
	if at < len(line) {
		out = append(out, Segment{Text: line[at:]})
	}
	return out
}

// trimEnd drops trailing punctuation from an address, and a trailing
// closer that has no opener in it.
func trimEnd(addr string) string {
	for addr != "" {
		last := addr[len(addr)-1]
		open := map[byte]string{')': "(", ']': "[", '}': "{"}[last]
		switch {
		case strings.IndexByte(".,;:!?'", last) >= 0:
		case open != "" && strings.Count(addr, open) < strings.Count(addr, string(last)):
		default:
			return addr
		}
		addr = addr[:len(addr)-1]
	}
	return addr
}
