package app

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"fold/internal/accounts"
	"fold/internal/export"
	"fold/internal/policy"
	"fold/internal/write"
)

// Exports: a person's own data, from the profile or a guest's email settings,
// and the church's, from its admin page. Each answers with the zip itself, so
// the page stays as it was; a press it can no longer answer shows the page
// again, saying why.

const exportPath = "/admin/export"

const (
	exportTooSoon = "The church's data was asked for less than an hour ago, so it could not be asked for again yet. Try again in a little while."
	exportGone    = "It's no longer here: it was downloaded, or its 24 hours were up. Ask for it again whenever you need it."
	myDataLimit   = "You can download your data 3 times a day, and you have today. Try again tomorrow."
)

type exportView struct {
	Ready   string // how long it waits, for the admin who asked
	Pending bool
	Problem string
	LiveVer uint64
}

func (a *App) getExport(w http.ResponseWriter, r *http.Request) {
	a.showExport(w, r, http.StatusOK, "")
}

func (a *App) showExport(w http.ResponseWriter, r *http.Request, status int, problem string) {
	liveVer := a.live.Version("export")
	var pending bool
	f, ok := a.adminPage(w, r, func(q *sql.Tx, f *pageFacts) error {
		var err error
		pending, err = export.Pending(r.Context(), q, f.session.Person.ID)
		return err
	})
	if !ok {
		return
	}
	v := exportView{Problem: problem, Pending: pending, LiveVer: liveVer}
	if at, ok, err := a.exportReady(f); err != nil {
		a.serverError(w, r, err)
		return
	} else if ok {
		v.Ready, v.Pending = "It's kept until "+stamp(at.Add(policy.ExportKept), viewerZone(f))+", or until you download it. Only you can download it.", false
	}
	f.Data = v
	block := ""
	if r.Header.Get("HX-Request") == "true" {
		block = "exportstate" // live fragment refresh when export status changes
	}
	a.render(w, r, status, "admin_export", block, f.page)
}

// exportReady is when the church's data waiting for this admin was ready,
// if they may download it.
func (a *App) exportReady(f pageFacts) (time.Time, bool, error) {
	at, mine, err := a.exports.Ready(f.session.Person.UID)
	return at, policy.CanDownloadExport(f.session.Person.Policy(), mine, at, a.clock.Now()), err
}

// postAskExport asks for the church's data. A second press, while the
// first waits for its job or once it is ready, shows the page.
func (a *App) postAskExport(w http.ResponseWriter, r *http.Request) {
	var pending bool
	f, ok := a.adminPage(w, r, func(q *sql.Tx, f *pageFacts) error {
		var err error
		pending, err = export.Pending(r.Context(), q, f.session.Person.ID)
		return err
	})
	if !ok {
		return
	}
	if _, ready, err := a.exportReady(f); err != nil {
		a.serverError(w, r, err)
		return
	} else if pending || ready {
		http.Redirect(w, r, exportPath, http.StatusSeeOther)
		return
	}
	c := export.AskChurch{Spend: func() bool { return a.limits.churchExport.Allow("church") }}
	a.runExport(w, r, f, c, func() { http.Redirect(w, r, exportPath, http.StatusSeeOther) })
}

func (a *App) postDownloadExport(w http.ResponseWriter, r *http.Request) {
	if f, ok := a.adminPage(w, r, nil); ok {
		c := &export.Download{Store: a.exports}
		a.runExport(w, r, f, c, func() { sendZip(w, export.ChurchName, c.Zip.Bytes) })
	}
}

// runExport runs an admin's ask or download, once they have given their
// code just now, and answers with done when it worked.
func (a *App) runExport(w http.ResponseWriter, r *http.Request, f pageFacts, c write.Command, done func()) {
	if !a.needFreshCode(w, r, f, exportPath) {
		return
	}
	switch err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), c); {
	case errors.Is(err, export.ErrTooSoon):
		a.showExport(w, r, http.StatusTooManyRequests, exportTooSoon)
	case errors.Is(err, write.ErrNotAllowed):
		a.showExport(w, r, http.StatusGone, exportGone)
	case errors.Is(err, write.ErrStaleCode):
		a.askAgain(w, r, exportPath)
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
	case err != nil:
		a.serverError(w, r, err)
	default:
		done()
	}
}

// postMyData builds a person's own data in the request, from the page's one
// read, once the day's allowance has room.
func (a *App) postMyData(w http.ResponseWriter, r *http.Request) {
	var z export.Zip
	var limited, allowed bool
	f, ok := a.anyone(w, r, func(q *sql.Tx, f *pageFacts) error {
		p := f.someone().Person
		if allowed = policy.CanExportOwn(p.Policy(), p.Guest()); !allowed {
			return nil
		}
		if limited = !a.limits.ownExports.Allow(p.UID); limited {
			return nil
		}
		var err error
		z, err = export.Mine(r.Context(), q, p, a.clock.Now())
		return err
	})
	switch {
	case !ok:
	case !allowed:
		a.notFound(w, r)
	case limited && f.guest != nil:
		http.Redirect(w, r, "/email?data=limit#data", http.StatusSeeOther)
	case limited:
		http.Redirect(w, r, "/profile?data=limit#data", http.StatusSeeOther)
	default:
		sendZip(w, export.MineName, z.Bytes)
	}
}

// myDataProblem is the download section's words after a press past the
// day's allowance.
func myDataProblem(r *http.Request) string {
	if r.URL.Query().Get("data") == "limit" {
		return myDataLimit
	}
	return ""
}

func sendZip(w http.ResponseWriter, name string, b []byte) {
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.Write(b)
}
