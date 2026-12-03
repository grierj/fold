package mail

import (
	"bytes"
	"cmp"
	_ "embed"
	"html/template"
	"strings"
)

// The email layout: one 600px column of tables with inline styles, because
// mail clients ignore stylesheets. Every value passes through html/template,
// so a church or person name cannot add markup.

//go:embed layout.html
var layoutHTML string

var layout = template.Must(template.New("email").Parse(layoutHTML))

// Email is one message's words, written when it is sent.
type Email struct {
	Church  string
	From    string // the sender's display name, when it is not the church's
	Subject string
	// Body is a person's own words (R54), drawn first: Paragraphs of Plain,
	// which the text part keeps as typed.
	Body    []Paragraph
	Plain   string
	Before  []string // paragraphs above the button
	Button  *Button
	After   []string // quieter paragraphs below it
	Footer  string
	ReplyTo string
	// Broadcast sends it on the mail service's broadcast stream (R67).
	Broadcast bool
	// Optional is set on optional email only: it adds the foot that says
	// why it came and how to stop it, and the unsubscribe headers.
	Optional *Optional
	// Accent is the church's hex primary color (#rrggbb); defaults to Fold Plum.
	Accent string
}

// Optional is the foot of an optional email (DEC-114, DEC-116).
type Optional struct {
	Kind        string // the switch it comes under, which is also its tag
	Why         string // "You're getting this because group updates are on in your email settings."
	Off         string // the unsubscribe link's words: "Turn off group updates"
	Unsubscribe string // the link that turns this kind off
	Settings    string // the email settings page
	Address     string // the church's mailing address, or ""
}

type Button struct {
	Label string
	URL   string
}

// Render makes the text and HTML parts. site is the site's address, for
// the privacy and terms links at every email's foot (R78).
func (e Email) Render(site string) (text, html string, err error) {
	var t strings.Builder
	t.WriteString(e.Church + "\n\n")
	if e.Plain != "" {
		t.WriteString(e.Plain + "\n\n")
	}
	for _, p := range e.Before {
		t.WriteString(p + "\n\n")
	}
	if e.Button != nil {
		t.WriteString(e.Button.Label + ":\n" + e.Button.URL + "\n\n")
	}
	for _, p := range e.After {
		t.WriteString(p + "\n\n")
	}
	t.WriteString("--\n" + e.Footer + "\nPrivacy: " + site + "/privacy\nTerms: " + site + "/terms\n")
	if o := e.Optional; o != nil {
		t.WriteString(o.Why + "\n" + o.Off + ": " + o.Unsubscribe + "\nEmail settings: " + o.Settings + "\n")
		if o.Address != "" {
			t.WriteString(o.Address + "\n")
		}
	}
	accent := e.Accent
	if !validHexColor(accent) {
		accent = "#8a3d6b"
	}
	var h bytes.Buffer
	if err := layout.Execute(&h, struct {
		Email
		Site   string
		Accent string
	}{e, site, accent}); err != nil {
		return "", "", err
	}
	return t.String(), h.String(), nil
}

func validHexColor(s string) bool {
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	for i := 1; i < 7; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// Message is the email ready to send to one address, from the site at
// site, such as https://church.example.org.
func (e Email) Message(site, to string) (Message, error) {
	text, html, err := e.Render(site)
	if err != nil {
		return Message{}, err
	}
	m := Message{To: to, Subject: e.Subject, Text: text, HTML: html, FromName: cmp.Or(e.From, e.Church), ReplyTo: e.ReplyTo, Broadcast: e.Broadcast}
	if e.Optional != nil {
		m.Unsubscribe, m.Tag = e.Optional.Unsubscribe, e.Optional.Kind
	}
	return m, nil
}
