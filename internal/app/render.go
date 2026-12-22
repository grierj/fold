package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"sync"

	"fold/internal/brand"
	"fold/internal/httpx"
	"fold/web"
)

// templates holds one template set per page: the layout, the partials and
// that page's file. Every value is escaped by html/template; nothing here
// marks user text as safe.
type templates struct {
	pages  map[string]*template.Template
	assets map[string]string // name -> content hash, for cache-busting URLs
}

var (
	templatesOnce sync.Once
	cachedTmpl    *templates
	cachedTmplErr error
)

func loadTemplates() (*templates, error) {
	templatesOnce.Do(func() {
		cachedTmpl, cachedTmplErr = parseTemplates()
	})
	return cachedTmpl, cachedTmplErr
}

func parseTemplates() (*templates, error) {
	t := &templates{pages: map[string]*template.Template{}, assets: map[string]string{}}
	err := fs.WalkDir(web.Static, "static", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(web.Static, p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		t.assets[strings.TrimPrefix(p, "static/")] = hex.EncodeToString(sum[:6])
		return nil
	})
	if err != nil {
		return nil, err
	}
	funcs := template.FuncMap{
		"asset": func(name string) (string, error) {
			h, ok := t.assets[name]
			if !ok {
				return "", fmt.Errorf("no static file %q", name)
			}
			return "/static/" + name + "?v=" + h, nil
		},
		"button": func(kind, label string) Button { return Button{Kind: kind, Label: label} },
		"wide":   func(b Button) Button { b.Wide = true; return b },
		"named":  func(b Button, name, value string) Button { b.Name, b.Value = name, value; return b },
		"linkbutton": func(kind, label, href string) *LinkButton {
			return &LinkButton{Kind: kind, Label: label, Href: href}
		},
		"empty": func(image, title, text string, action *LinkButton) Empty {
			return Empty{Image: "illustrations/" + image, Title: title, Text: text, Action: action}
		},
		"emptypage": func(image, title, text string, action *LinkButton) Empty {
			return Empty{Image: "illustrations/" + image, Title: title, Text: text, Action: action, Main: true}
		},
		"place": func(place, maps string) placeView {
			return placeView{Place: place, Maps: maps}
		},
		"inviteform": func(f inviteForm, csrf string) inviteFormView {
			return inviteFormView{Form: f, CSRF: csrf}
		},
		"hasPrefix": strings.HasPrefix,
		"hidden":    func(name string, value any) Hidden { return Hidden{Name: name, Value: fmt.Sprint(value)} },
		"notice":    func(tone, title, text string) Notice { return Notice{Tone: tone, Title: title, Text: text} },
		"adminnav": func(current string, v *viewerInfo) adminNav {
			var c adminCounts
			if v != nil {
				c = v.Admin
			}
			return adminNav{Current: current, Counts: c}
		},
	}
	base, err := template.New("").Funcs(funcs).ParseFS(web.Templates, "templates/base.html", "templates/partials/*.html")
	if err != nil {
		return nil, err
	}
	pages, err := fs.Glob(web.Templates, "templates/pages/*.html")
	if err != nil {
		return nil, err
	}
	for _, p := range pages {
		c, err := base.Clone()
		if err != nil {
			return nil, err
		}
		if _, err := c.ParseFS(web.Templates, p); err != nil {
			return nil, err
		}
		t.pages[strings.TrimSuffix(path.Base(p), ".html")] = c
	}
	return t, nil
}

type placeView struct {
	Place, Maps string
}

type inviteFormView struct {
	Form inviteForm
	CSRF string
}

// ogMeta holds Open Graph metadata emitted only on strictly public pages.
type ogMeta struct {
	Image       string
	Title       string
	Description string
	URL         string
}

// ogSnippet flattens whitespace and caps Open Graph descriptions to 180 runes.
func ogSnippet(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > 180 {
		return strings.TrimSpace(string(r[:177])) + "..."
	}
	return s
}

// page is what every template receives.
type page struct {
	SignInHref string // return to a visible invitation, group or calendar
	Path       string
	Section    string // the current destination in both navigation bars
	Product    string
	Church     string
	Palette    string // curated palette name for data-palette, "" for default Plum
	LogoURL    string // /brand/logo?v=<hash>, or "" when no church image is uploaded
	LogoBanner bool   // true when LogoURL is a wide banner replacing the church name text
	Viewer     *viewerInfo
	Unread     int      // the bell's count
	Asked      []Notice // admin pages: requests for the audit log in the last 30 days
	OG         *ogMeta  // public pages only
	CSRF       string
	Data       any
}

type adminCounts struct {
	Rooms    int
	Requests int
	Groups   int
	Bouncing int
	Total    int
}

type adminNav struct {
	Current string
	Counts  adminCounts
}

type viewerInfo struct {
	Name      string
	IsAdmin   bool
	ZoneUnset bool // the page asks the browser for its zone
	Guest     bool // signed in as a guest: their answers, notices and signing out only
	Admin     adminCounts
}

// Keep detail pages in their parent section. Guests reach email settings
// from Notices and have no profile tab.
func navSection(path string, viewer *viewerInfo) string {
	switch path {
	case "/":
		return "home"
	case "/events/new":
		return "admin"
	}
	root, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	switch root {
	case "dates", "events":
		return "calendar"
	case "email":
		if viewer != nil && viewer.Guest {
			return "notices"
		}
		return "profile"
	case "teen-accounts":
		return "profile"
	case "announcements":
		return "notices"
	}
	return root
}

// render writes a whole page, or one named block of it for a fragment
// request. A render error is found before anything is written.
func (a *App) render(w http.ResponseWriter, r *http.Request, status int, name, block string, p page) {
	p.Product = brand.Name
	p.Path = r.URL.Path
	if p.Section == "" && name != "problem" && name != "notfound" {
		p.Section = navSection(p.Path, p.Viewer)
	}
	if p.CSRF == "" {
		p.CSRF = a.csrfToken(r)
	}
	t, ok := a.tmpl.pages[name]
	if !ok {
		panic("no page template " + name)
	}
	if block == "" {
		block = "base"
	}
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, block, p); err != nil {
		a.log.Error("render", "page", name, "err", err)
		http.Error(w, "Something went wrong on our side. Please try again in a moment.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	w.Write(buf.Bytes())
}

func (a *App) notFound(w http.ResponseWriter, r *http.Request) {
	a.renderPlain(w, r, http.StatusNotFound, "notfound", nil)
}

type problem struct{ Title, Text, Next, NextHref string }

func (a *App) serverError(w http.ResponseWriter, r *http.Request, err error) {
	a.log.Error("request failed", "path", httpx.RedactPath(r.URL.Path), "err", err)
	a.render(w, r, http.StatusInternalServerError, "problem", "", page{Data: problem{
		Title: "Something went wrong", Text: "That could not be finished because of a problem on our side. Nothing was changed. Please try again in a moment.",
		Next: "Go to the home page", NextHref: "/"}})
}
