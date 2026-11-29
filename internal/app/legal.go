package app

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"fold/internal/accounts"
	"fold/internal/backup"
	"fold/internal/db"
	"fold/internal/mail"
	"fold/internal/settings"
	"fold/internal/write"
	"fold/web"
)

// The church's privacy and terms pages (R78): anyone may read them, every
// page and email links them, and admins edit them from a template.

type legalPage struct {
	Name, Title, Heading string
	key, template        string
}

var legalPages = map[string]legalPage{
	"privacy": {Name: "privacy", Title: "Privacy", Heading: "Edit the privacy page", key: settings.PrivacyPage, template: legalTemplate("privacy")},
	"terms":   {Name: "terms", Title: "Terms", Heading: "Edit the terms page", key: settings.TermsPage, template: legalTemplate("terms")},
}

// templatesWritten is the day the templates' words, or the backup days
// they name, last changed. templatesHash pins both, so a test fails when
// either changes without the day moving and "Last updated" standing still.
const (
	templatesWritten = "2026-11-29"
	templatesHash    = "3b4cb1f719fb4b0fd16fc57cdb403e7bf9a63b6af95ca45a6742b6cd46fadede"
)

func legalTemplate(name string) string {
	b, err := fs.ReadFile(web.Templates, "templates/legal/"+name+".txt")
	if err != nil {
		panic(err)
	}
	return string(b)
}

// text is what the page says: the church's own words, or the template
// filled in with its name, where replies go (R101; never the office, whose
// address is kept for audit-log alerts) and how long backups keep a person.
func (l legalPage) text(s settings.Settings) string {
	if t := s[l.key]; t != "" {
		return t
	}
	return strings.TrimSpace(strings.NewReplacer("{church}", s[settings.ChurchName],
		"{contact}", cmp.Or(s[settings.ReplyTo], "the church office"), "{days}", strconv.Itoa(backup.Keep)).Replace(l.template))
}

// updated is the day the page's words last changed, in loc. A template's
// change with what fills it in, or with a newer Fold's words.
func (l legalPage) updated(ctx context.Context, q db.Querier, s settings.Settings, loc *time.Location) (string, error) {
	if s[l.key] != "" {
		t, err := settings.Updated(ctx, q, l.key)
		return t.In(loc).Format("January 2, 2006"), err
	}
	t, err := settings.Updated(ctx, q, l.key, settings.ChurchName, settings.ReplyTo)
	if written, _ := time.ParseInLocation("2006-01-02", templatesWritten, loc); t.Before(written) {
		t = written
	}
	return t.In(loc).Format("January 2, 2006"), err
}

type legalView struct {
	Title, Updated string
	Body           []mail.Paragraph
}

// getLegal is the page for anyone, signed in or not.
func (a *App) getLegal(name string) http.HandlerFunc {
	l := legalPages[name]
	return func(w http.ResponseWriter, r *http.Request) {
		var f pageFacts
		var v legalView
		err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
			var err error
			if f, err = a.load(r.Context(), r, q); err != nil {
				return err
			}
			v = legalView{Title: l.Title, Body: mail.Paragraphs(l.text(f.setup))}
			v.Updated, err = l.updated(r.Context(), q, f.setup, churchZone(f))
			return err
		})
		if err != nil {
			a.serverError(w, r, err)
			return
		}
		if !f.setup.Done() {
			http.Redirect(w, r, "/setup", http.StatusSeeOther)
			return
		}
		f.Data = v
		a.render(w, r, http.StatusOK, "legal", "", f.page)
	}
}

type legalForm struct {
	legalPage
	Template bool // the page shows its template
	Text     Field
	Errors   []FieldError
	Status   string
	Reset    Dialog
}

func (a *App) legalForm(r *http.Request, f pageFacts, l legalPage, text, problem, status string) legalForm {
	v := legalForm{legalPage: l, Template: f.setup[l.key] == "", Status: status,
		Text: Field{ID: "page-text", Name: "text", Label: "The " + strings.ToLower(l.Title) + " page", Value: text, Error: problem,
			Hint: "Plain text: leave a blank line between paragraphs. Web addresses become links.", MaxLength: settings.MaxPage, Rows: 24, Required: true},
		Reset: Dialog{ID: "use-template", OpenLabel: "Use the template again", OpenKind: "secondary", Title: "Use the template again?",
			Text:        "Your words on this page are replaced by the template, filled in with your church's name. Copy anything you want to keep first.",
			CancelLabel: "Keep my words", ConfirmLabel: "Use the template", ConfirmKind: "danger", Action: "/admin/pages/" + l.Name + "/reset", CSRF: a.csrfToken(r)}}
	focusFirstError(&v.Text)
	v.Errors = errorSummary(v.Text)
	return v
}

// legalAdmin loads a page's form for an admin; anyone else, and a page
// that isn't one, get the not-found page.
func (a *App) legalAdmin(w http.ResponseWriter, r *http.Request) (pageFacts, legalPage, bool) {
	f, ok := a.adminPage(w, r, nil)
	if !ok {
		return f, legalPage{}, false
	}
	l, ok := legalPages[r.PathValue("page")]
	if !ok {
		a.notFound(w, r)
	}
	return f, l, ok
}

func (a *App) getLegalForm(w http.ResponseWriter, r *http.Request) {
	f, l, ok := a.legalAdmin(w, r)
	if !ok {
		return
	}
	done := map[string]string{"saved": "Saved.", "template": "Saved. The page shows the template again.",
		"same": "That's what the page already says, so nothing changed."}[r.URL.Query().Get("done")]
	f.Data = a.legalForm(r, f, l, l.text(f.setup), "", done)
	a.render(w, r, http.StatusOK, "admin_legal", "", f.page)
}

// postLegal saves a page's words. A browser sends a textarea's line
// breaks as CR LF; they are joined before the words are checked.
func (a *App) postLegal(w http.ResponseWriter, r *http.Request) {
	f, l, ok := a.legalAdmin(w, r)
	if !ok {
		return
	}
	raw := r.PostFormValue("text")
	text := strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
	var problem string
	switch {
	case text == "":
		problem = "Write the page, or use the template again."
	case utf8.RuneCountInString(text) > settings.MaxPage:
		problem = "Keep the page to 20,000 characters or fewer."
	case !settings.ValidPage(text):
		problem = "Some of it has characters that can't be shown. Paste it in again as plain text."
	case !a.limits.profile.Allow(f.session.Person.UID):
		problem = tooMany
	}
	if problem != "" {
		f.Data = a.legalForm(r, f, l, raw, problem, "")
		a.render(w, r, http.StatusUnprocessableEntity, "admin_legal", "", f.page)
		return
	}
	a.savePage(w, r, l, text, "saved")
}

// postLegalReset puts a page's template back.
func (a *App) postLegalReset(w http.ResponseWriter, r *http.Request) {
	f, l, ok := a.legalAdmin(w, r)
	if !ok {
		return
	}
	if !a.limits.profile.Allow(f.session.Person.UID) {
		f.Data = a.legalForm(r, f, l, l.text(f.setup), tooMany, "")
		a.render(w, r, http.StatusUnprocessableEntity, "admin_legal", "", f.page)
		return
	}
	a.savePage(w, r, l, "", "template")
}

func (a *App) savePage(w http.ResponseWriter, r *http.Request, l legalPage, text, done string) {
	c := &settings.SavePage{Key: l.key, Text: text}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), c)
	if !c.Changed {
		done = "same"
	}
	switch {
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
	case errors.Is(err, write.ErrNotAllowed):
		a.notFound(w, r)
	case err != nil:
		a.serverError(w, r, err)
	default:
		http.Redirect(w, r, "/admin/pages/"+l.Name+"?done="+done, http.StatusSeeOther)
	}
}
