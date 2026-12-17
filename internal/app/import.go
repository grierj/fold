package app

import (
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"fold/internal/accounts"
	"fold/internal/httpx"
	"fold/internal/images"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/write"
)

// The people import: the form, the preview of what it will do, confirming it,
// and what it did. The file is read from the request into memory, parsed, and
// dropped; only the preview's rows are kept, sealed.

const importPath = "/admin/people/import"

// importBody caps the import's whole request, so a file over 1 MB is refused
// before any of it is read. It is far below the 32 MB net/http keeps in
// memory while parsing a form, so the file never reaches the disk.
const importBody = accounts.MaxImportBytes

const (
	tooLargeImport = "That file is larger than 1 MB. Split it into smaller files and import each one."
	tooManyImports = "That's a lot of files in a short time, so this one wasn't checked. Try again in a little while."
	importCapText  = "You can import up to 2,000 new people a day, and this would go past that. Try again tomorrow, or import a smaller file."
)

// importReadTime is how long the import's request may take to arrive: a
// file near 1 MB on a slow line takes longer than the server's usual limit.
const importReadTime = time.Minute

// limitBody caps every request body before anything reads it: the import's
// at importBody, logo uploads at logoUploadBody, for a verified admin, and
// every other at maxBody. An upload too large to read goes back to its form,
// which says why.
func (a *App) limitBody(next http.Handler) http.Handler {
	short := httpx.LimitBody(maxBody, next)
	csvUpload := httpx.LimitBody(importBody, next)
	logoUpload := httpx.LimitBody(logoUploadBody, next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && (r.URL.Path == importPath || r.URL.Path == roomImportPath || r.URL.Path == roomImportPath+"/confirm") && a.mayImport(r):
			if r.ContentLength > importBody {
				back := importPath
				if r.URL.Path != importPath {
					back = roomImportPath
				}
				http.Redirect(w, r, back+"?too=large", http.StatusSeeOther)
				return
			}
			_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(importReadTime))
			csvUpload.ServeHTTP(w, r)
		case r.Method == http.MethodPost && r.URL.Path == brandLogoUploadPath && a.isVerifiedAdmin(r):
			if r.ContentLength > logoUploadBody {
				http.Redirect(w, r, "/admin/settings?too=logo-large", http.StatusSeeOther)
				return
			}
			_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(importReadTime))
			logoUpload.ServeHTTP(w, r)
		default:
			short.ServeHTTP(w, r)
		}
	})
}

// isVerifiedAdmin checks before reading a large body that the request is from
// an admin whose second factor is verified.
func (a *App) isVerifiedAdmin(r *http.Request) bool {
	t := a.sessionToken(r)
	if t == "" {
		return false
	}
	ok := false
	err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
		s, err := people.BySession(r.Context(), q, accounts.Hash(t), a.clock.Now())
		ok = err == nil && policy.IsAdmin(s.Person.Policy())
		return nil
	})
	return err == nil && ok
}

const logoUploadBody = images.MaxUploadBytes + (64 << 10)

// mayImport reads, before any of the body is, whether the request is from
// an admin who may import, so nobody else can send a large body.
func (a *App) mayImport(r *http.Request) bool {
	t := a.sessionToken(r)
	if t == "" {
		return false
	}
	ok := false
	err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
		s, err := people.BySession(r.Context(), q, accounts.Hash(t), a.clock.Now())
		ok = err == nil && policy.CanImport(s.Person.Policy())
		return nil
	})
	return err == nil && ok
}

func (a *App) getImport(w http.ResponseWriter, r *http.Request) {
	problem := ""
	if r.URL.Query().Get("too") == "large" {
		problem = tooLargeImport
	}
	a.showImport(w, r, http.StatusOK, problem)
}

func (a *App) showImport(w http.ResponseWriter, r *http.Request, status int, problem string) {
	f, ok := a.adminPage(w, r, nil)
	if !ok {
		return
	}
	f.Data = struct{ File FileInput }{FileInput{ID: "file", Name: "file", Label: "Spreadsheet", Accept: ".csv,text/csv", Required: true, Error: problem,
		Hint: "From Excel, choose File, Save As, then “CSV UTF-8”. From Google Sheets, choose File, Download, then “Comma-separated values”. Up to 2,000 people and 1 MB."}}
	a.render(w, r, status, "admin_import", "", f.page)
}

// postImport reads the file and keeps its preview. Nothing about anyone in
// it changes.
func (a *App) postImport(w http.ResponseWriter, r *http.Request) {
	f, ok := a.adminPage(w, r, nil)
	if !ok {
		return
	}
	if !a.limits.importFiles.Allow(f.session.Person.UID) {
		a.showImport(w, r, http.StatusTooManyRequests, tooManyImports)
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		a.showImport(w, r, http.StatusUnprocessableEntity, "Choose the spreadsheet to import, saved as a CSV file.")
		return
	}
	data, err := io.ReadAll(io.LimitReader(file, accounts.MaxImportBytes+1))
	file.Close()
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if len(data) > accounts.MaxImportBytes {
		a.showImport(w, r, http.StatusRequestEntityTooLarge, tooLargeImport)
		return
	}
	parsed, err := accounts.ParseImport(data)
	if fe := (accounts.ImportFileError{}); errors.As(err, &fe) {
		a.showImport(w, r, http.StatusUnprocessableEntity, fe.Text)
		return
	}
	c := &accounts.PreviewImport{File: parsed}
	switch err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), c); {
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
	case errors.Is(err, write.ErrNotAllowed):
		a.notFound(w, r)
	case err != nil:
		a.serverError(w, r, err)
	default:
		http.Redirect(w, r, importPath+"/"+c.UID, http.StatusSeeOther)
	}
}

type importLine struct {
	Row               int
	Name, Email, Note string
}

type importPreviewView struct {
	UID                   string
	Counts                []string
	Refused, New, Already []importLine
	Skipped               string
	CanImport             bool
	Adult                 Choice
	Problem               string
	Again                 LinkButton
	Kept                  string
}

// importPreview reads the preview whose uid the path names, for the admin
// who made it.
func (a *App) importPreview(w http.ResponseWriter, r *http.Request) (pageFacts, accounts.ImportView, bool) {
	var v accounts.ImportView
	var found bool
	f, ok := a.adminPage(w, r, func(q *sql.Tx, f *pageFacts) error {
		var err error
		v, found, err = accounts.ImportPreviewFor(r.Context(), q, a.keys, r.PathValue("uid"), f.session.Person.Policy(), a.clock.Now())
		return err
	})
	if ok && !found {
		a.notFound(w, r)
	}
	return f, v, ok && found
}

func (a *App) getImportPreview(w http.ResponseWriter, r *http.Request) {
	a.showImportPreview(w, r, http.StatusOK, "", "")
}

func (a *App) showImportPreview(w http.ResponseWriter, r *http.Request, status int, adultErr, problem string) {
	f, v, ok := a.importPreview(w, r)
	if !ok {
		return
	}
	d := importPreviewView{UID: v.UID, Problem: problem,
		Adult: Choice{ID: "adult", Name: "adult", Type: "checkbox", Value: "yes", Label: "Everyone here is 18 or older",
			Hint: "Teens request their own accounts so their guardian and an administrator can give consent.", Error: adultErr},
		Again: LinkButton{Kind: "secondary", Label: "Choose another file", Href: importPath},
		Kept:  "This check is kept until " + v.ExpiresAt.In(viewerZone(f)).Format("3:04 pm") + ". After that, choose the file again."}
	for _, row := range v.Rows {
		l := importLine{Row: row.Row, Name: row.Name, Email: row.Email}
		var names []string
		for _, g := range row.Groups {
			names = append(names, g.Name)
		}
		var notes []string
		switch row.Do {
		case policy.ImportApprove:
			notes = append(notes, "Their account request will be approved.")
		case policy.ImportAdmit:
			notes = append(notes, "Becomes a member, keeping their RSVPs.")
		case policy.ImportSame:
			notes = append(notes, "Nothing to change.")
		case policy.ImportLeave:
			notes = append(notes, map[string]string{
				"teen":     "Skipped. Teen accounts need their own consent process.",
				"disabled": "Left as they are: their account is turned off.",
				"bouncing": "Left as they are: email to them bounces.",
			}[row.Why])
		}
		if len(names) > 0 {
			notes = append(notes, "Joins "+andList(names)+".")
		}
		if row.Why == "bouncing" && row.Do != policy.ImportLeave {
			notes = append(notes, "Email to them bounces, so the welcome email won't reach them.")
		}
		l.Note = strings.TrimSpace(strings.Join(notes, " "))
		switch row.Do {
		case policy.ImportRefuse:
			l.Note = "Could not be used: " + row.Why + "."
			d.Refused = append(d.Refused, l)
		case policy.ImportCreate:
			d.New = append(d.New, l)
		default:
			if l.Note == "" {
				l.Note = "Left as they are."
			}
			d.Already = append(d.Already, l)
		}
	}
	create, approve, admit, join := v.Count(policy.ImportCreate), v.Count(policy.ImportApprove), v.Count(policy.ImportAdmit), v.Count(policy.ImportJoin)
	left := v.Count(policy.ImportSame) + v.Count(policy.ImportLeave)
	d.CanImport = create+approve+admit+join > 0
	for _, c := range []struct {
		n         int
		one, many string
	}{
		{create, "new person gets an account and a welcome email", "new people get an account and a welcome email"},
		{approve, "account request is approved", "account requests are approved"},
		{admit, "guest becomes a member", "guests become members"},
		{join, "person who already has an account joins groups", "people who already have an account join groups"},
		{left, "person who already has an account is left as they are", "people who already have an account are left as they are"},
		{len(d.Refused), "row can't be used", "rows can't be used"},
	} {
		if c.n > 0 {
			d.Counts = append(d.Counts, plural(c.n, c.one, c.many))
		}
	}
	d.Skipped = strings.Join(v.Skipped, ", ")
	f.Data = d
	a.render(w, r, status, "admin_import_preview", "", f.page)
}

// postConfirmImport imports a preview, for the admin who made it, once they
// have given their code just now and said everyone in it is an adult. The
// day's allowance is spent inside the confirm, on its rechecked count.
func (a *App) postConfirmImport(w http.ResponseWriter, r *http.Request) {
	back := importPath + "/" + r.PathValue("uid")
	f, v, ok := a.importPreview(w, r)
	if !ok || !a.needFreshCode(w, r, f, back) {
		return
	}
	admin := f.session.Person.UID
	c := &accounts.ConfirmImport{UID: v.UID, Adult: r.PostFormValue("adult") == "yes",
		Spend: func(n int) bool { return a.limits.imported.AllowN(admin, n) }}
	switch err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), c); {
	case errors.Is(err, accounts.ErrNotAdult):
		a.showImportPreview(w, r, http.StatusUnprocessableEntity, "Confirm everyone here is 18 or older to import them.", "")
	case errors.Is(err, accounts.ErrImportCap):
		a.showImportPreview(w, r, http.StatusTooManyRequests, "", importCapText)
	case errors.Is(err, write.ErrStaleCode):
		a.askAgain(w, r, back)
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
	case errors.Is(err, write.ErrNotAllowed):
		a.notFound(w, r)
	case err != nil:
		a.serverError(w, r, err)
	default:
		q := url.Values{}
		for k, n := range map[string]int{"created": c.Created, "approved": c.Approved, "admitted": c.Admitted, "joined": c.Joined, "skipped": c.Skipped, "refused": c.Refused} {
			q.Set(k, strconv.Itoa(n))
		}
		http.Redirect(w, r, importPath+"/done?"+q.Encode(), http.StatusSeeOther)
	}
}

// getImportDone says what an import is doing, from the counts its confirm
// found: the batches may still be writing when it shows.
func (a *App) getImportDone(w http.ResponseWriter, r *http.Request) {
	f, ok := a.adminPage(w, r, nil)
	if !ok {
		return
	}
	count := func(k string) int {
		n, err := strconv.Atoi(r.URL.Query().Get(k))
		if err != nil || n < 0 {
			return 0
		}
		return min(n, accounts.MaxImportRows)
	}
	var lines []string
	for _, c := range []struct {
		key, one, many string
	}{
		{"created", "new person is getting an account now.", "new people are getting accounts now."},
		{"approved", "account request is being approved.", "account requests are being approved."},
		{"admitted", "guest is becoming a member.", "guests are becoming members."},
		{"joined", "person who already had an account is joining their groups.", "people who already had an account are joining their groups."},
		{"skipped", "person is left as they are.", "people are left as they are."},
		{"refused", "row could not be used.", "rows could not be used."},
	} {
		if n := count(c.key); n > 0 {
			lines = append(lines, plural(n, c.one, c.many))
		}
	}
	if count("created")+count("approved")+count("admitted") > 0 {
		lines = append(lines, "Each new member is sent a welcome email with a link to sign in.")
	}
	if lines == nil {
		lines = []string{"Nothing was imported."}
	}
	f.Data = struct {
		Lines      []string
		More, Back LinkButton
	}{lines, LinkButton{Kind: "primary", Label: "Import more", Href: importPath}, LinkButton{Kind: "secondary", Label: "Back to People", Href: "/admin/people"}}
	a.render(w, r, http.StatusOK, "admin_import_done", "", f.page)
}

func andList(s []string) string {
	if len(s) < 2 {
		return strings.Join(s, "")
	}
	return strings.Join(s[:len(s)-1], ", ") + " and " + s[len(s)-1]
}
