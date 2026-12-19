package app

import (
	"net/http"
	"strings"

	"fold/internal/accounts"
	"fold/internal/backup"
)

const backupsPath = "/admin/backups"

// Maintenance coordinates the public site and the local control socket.
// An admitted request must release its place before a restore can begin.
type Maintenance interface {
	Enter() func()
	Stopping() <-chan struct{}
	StartRestore(name string, sessionHash []byte) bool
	RestoreResult(sessionHash []byte) (restored, known bool)
}

func (a *App) duringMaintenance(next http.Handler) http.Handler {
	static := a.static()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if release := a.maintenance.Enter(); release != nil {
			defer release()
			next.ServeHTTP(w, r)
			return
		}
		// Only embedded files can be served without looking up the church or
		// session. Never fall through to the branded logo or a database-backed 404.
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			if r.URL.Path == robotsPath {
				a.robots(w, r)
				return
			}
			if r.Method == http.MethodGet {
				if name, ok := strings.CutPrefix(r.URL.Path, "/static/"); ok && a.tmpl.assets[name] != "" {
					static.ServeHTTP(w, r)
					return
				}
			}
		}
		a.showMaintenance(w, r)
	})
}

func (a *App) showMaintenance(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Retry-After", "3")
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Refresh", "true")
	}
	a.render(w, r, http.StatusServiceUnavailable, "maintenance", "", page{Data: r.Method == http.MethodPost})
}

type backupItem struct {
	Name, When, Note string
	Review           LinkButton
}
type backupView struct {
	Keep     int
	Items    []backupItem
	Selected *backupItem
	Confirm  Choice
}

func (a *App) backups(w http.ResponseWriter, r *http.Request) {
	submit := r.Method == http.MethodPost
	f, ok := a.adminPage(w, r, nil)
	if !ok {
		return
	}
	name := r.PathValue("name")
	items, err := backup.List(a.dataDir)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	v := backupView{Keep: backup.Keep}
	for _, m := range items {
		when := m.TakenAt.In(viewerZone(f)).Format("Mon, Jan 2, 2006 at 3:04:05 pm MST")
		if copyNumber := m.CopyNumber(); copyNumber != "" {
			when += " (copy " + copyNumber + ")"
		}
		item := backupItem{Name: m.Name, When: when, Note: m.Note,
			Review: LinkButton{Kind: "secondary", Label: "Review backup", Name: "Review backup from " + when, Href: backupsPath + "/" + m.Name},
		}
		v.Items = append(v.Items, item)
		if m.Name == name {
			v.Selected = &item
		}
	}
	status := http.StatusOK
	if name != "" || submit {
		if v.Selected == nil {
			a.notFound(w, r)
			return
		}
		v.Confirm = Choice{ID: "confirm", Name: "confirm", Type: "checkbox", Value: name, Label: "I understand that changes made after this backup will be lost."}
	}
	if submit {
		if !a.needFreshCode(w, r, f, backupsPath+"/"+name) {
			return
		}
		if r.PostFormValue("confirm") != name {
			v.Confirm.Error = "Check the box to confirm that you want to restore this backup."
			status = http.StatusUnprocessableEntity
		} else if a.maintenance == nil {
			a.notFound(w, r)
			return
		} else if !a.maintenance.StartRestore(name, accounts.Hash(a.sessionToken(r))) {
			a.showMaintenance(w, r)
			return
		} else {
			http.Redirect(w, r, backupsPath+"/result", http.StatusSeeOther)
			return
		}
	}
	f.Data = v
	a.render(w, r, status, "admin_backups", "", f.page)
}

func (a *App) getRestoreResult(w http.ResponseWriter, r *http.Request) {
	if a.maintenance == nil {
		a.notFound(w, r)
		return
	}
	restored, known := a.maintenance.RestoreResult(accounts.Hash(a.sessionToken(r)))
	if !known {
		a.notFound(w, r)
		return
	}
	p := problem{Title: "We couldn’t restore the backup", Text: "Your site is still using its previous data. Check your access and try again, or choose a different backup.", Next: "Back to backups", NextHref: backupsPath}
	if restored {
		p = problem{Title: "Backup restored", Text: "Everyone has been signed out. Sign in again to see the restored site.", Next: "Sign in", NextHref: "/signin"}
	}
	a.renderPlain(w, r, http.StatusOK, "problem", p)
}
