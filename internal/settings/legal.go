package settings

import (
	"context"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"fold/internal/db"
	"fold/internal/policy"
	"fold/internal/write"
)

// The church's privacy and terms pages (R78): plain text with links (R54),
// edited by admins. A page never saved, or put back to its template, holds
// "" and shows the template, filled in when it is read.
const (
	PrivacyPage = "page.privacy"
	TermsPage   = "page.terms"
	// MaxPage is the longest page, in characters.
	MaxPage = 20000
)

// ValidPage: at most MaxPage characters, with no control character but a
// newline or a tab. A carriage return is one too: the form joins a
// browser's line breaks before asking.
func ValidPage(s string) bool {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > MaxPage {
		return false
	}
	for _, c := range s {
		if unicode.IsControl(c) && c != '\n' && c != '\t' || c == ' ' || c == ' ' {
			return false
		}
	}
	return true
}

// SavePage is an admin saving a page's text; Text "" puts its template
// back. The audit row says which page changed, never its words. Changed
// is set when the stored text differed, for the page to say so.
type SavePage struct {
	Key, Text string
	Changed   bool
}

func (*SavePage) Action() string { return "settings.page" }

func (c *SavePage) Apply(tx *write.Tx) error {
	if p := tx.Actor.Person; p == nil || !policy.IsAdmin(p.Policy()) {
		return write.ErrNotAllowed
	}
	if c.Key != PrivacyPage && c.Key != TermsPage || !ValidPage(c.Text) {
		return write.ErrNotAllowed
	}
	if c.Text == "" {
		tx.Detail("template", "yes")
	}
	err := saveChanged(tx, [][2]string{{c.Key, c.Text}})
	c.Changed = err == nil
	return err
}

// Updated is when the newest of keys was last saved; zero when none was.
func Updated(ctx context.Context, q db.Querier, keys ...string) (time.Time, error) {
	args := make([]any, len(keys))
	for i, k := range keys {
		args[i] = k
	}
	var at int64
	err := q.QueryRowContext(ctx, `SELECT coalesce(max(updated_at), 0) FROM settings WHERE key IN (?`+strings.Repeat(", ?", len(keys)-1)+`)`, args...).Scan(&at)
	if at == 0 {
		return time.Time{}, err
	}
	return time.Unix(at, 0), err
}
