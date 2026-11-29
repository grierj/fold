package accounts

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"fold/internal/mail"
	"fold/internal/people"
)

// Reading the people import's spreadsheet (R74, R91). The file arrives as
// bytes in memory and is never stored; only what ParseImport returns is
// kept, sealed, by PreviewImport. Every cell is text: nothing in one is
// run, evaluated or fetched.

// Limits on the file.
const (
	MaxImportBytes = 1 << 20
	MaxImportRows  = 2000
	// MaxImportGroups is how many groups one row may list.
	MaxImportGroups = 20
	maxImportName   = 100
	maxImportEmail  = 254
	// maxSkipped is how many unread columns' headers are kept to show.
	maxSkipped = 10
)

// ImportFileError is a file that cannot be read at all. Its text is for
// the page.
type ImportFileError struct{ Text string }

func (e ImportFileError) Error() string { return e.Text }

var errNotUTF8 = ImportFileError{"That file isn't a CSV file saved as UTF-8. In Excel, choose File, Save As, then “CSV UTF-8”. In Google Sheets, choose File, Download, then “Comma-separated values”."}

// ImportRow is one row as read. A row with a Problem cannot be used, and
// keeps its name and address only as far as the page shows them.
type ImportRow struct {
	Row     int // the spreadsheet's row number, the header being row 1
	Name    string
	Email   string
	Groups  []string // group names as typed
	Problem string
}

// ImportFile is a spreadsheet as read.
type ImportFile struct {
	Rows []ImportRow
	// Skipped are the headers of columns that are not read.
	Skipped []string
}

// ParseImport reads a spreadsheet saved as CSV: UTF-8 with or without a
// byte-order mark, commas or semicolons, a header row naming its columns.
// It stops at the row past MaxImportRows.
func ParseImport(data []byte) (ImportFile, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	// UTF-16 without its mark is valid UTF-8 full of NULs.
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return ImportFile{}, errNotUTF8
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return ImportFile{}, ImportFileError{"That file is empty."}
	}
	r := csv.NewReader(bytes.NewReader(data))
	r.Comma = delimiter(data)
	r.FieldsPerRecord = -1
	header, err := r.Read()
	if err != nil {
		return ImportFile{}, readError(err)
	}
	cols, skipped, err := readHeader(header)
	if err != nil {
		return ImportFile{}, err
	}
	f := ImportFile{Skipped: skipped}
	for n := 2; ; n++ {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return ImportFile{}, readError(err)
		}
		if blank(rec) {
			continue
		}
		if len(f.Rows) == MaxImportRows {
			return ImportFile{}, ImportFileError{"That file has more than 2,000 people. Split it into smaller files and import each one."}
		}
		f.Rows = append(f.Rows, cols.row(n, rec))
	}
	if len(f.Rows) == 0 {
		return ImportFile{}, ImportFileError{"That file has no people in it, only its first row."}
	}
	markRepeats(f.Rows)
	return f, nil
}

// delimiter is a semicolon when the header line has more of them than
// commas, as a spreadsheet saves CSV where the comma is the decimal mark.
func delimiter(data []byte) rune {
	commas, semicolons, quoted := 0, 0, false
	for _, b := range data {
		switch {
		case b == '"':
			quoted = !quoted
		case quoted:
		case b == '\n':
			if semicolons > commas {
				return ';'
			}
			return ','
		case b == ',':
			commas++
		case b == ';':
			semicolons++
		}
	}
	if semicolons > commas {
		return ';'
	}
	return ','
}

func readError(err error) error {
	var pe *csv.ParseError
	if errors.As(err, &pe) {
		return ImportFileError{fmt.Sprintf("Line %d of the file could not be read. Check the quote marks on it, or save the spreadsheet as CSV again.", pe.StartLine)}
	}
	return ImportFileError{"That file could not be read. Save the spreadsheet as CSV again and try once more."}
}

func blank(rec []string) bool {
	for _, c := range rec {
		if strings.TrimSpace(c) != "" {
			return false
		}
	}
	return true
}

// importColumns is where each column is, or -1.
type importColumns struct{ name, first, last, email, groups int }

// readHeader finds the columns by their headers, in any case: name (or
// first name and last name, joined), email and groups.
func readHeader(header []string) (importColumns, []string, error) {
	c := importColumns{-1, -1, -1, -1, -1}
	var skipped []string
	skip := func(cell string) {
		if s := shown(cell, 40); s != "" && len(skipped) < maxSkipped {
			skipped = append(skipped, s)
		}
	}
	for i, cell := range header {
		var at *int
		switch strings.Map(headerRune, cell) {
		case "name", "fullname":
			at = &c.name
		case "firstname":
			at = &c.first
		case "lastname":
			at = &c.last
		case "email", "emailaddress":
			at = &c.email
		case "groups", "group":
			at = &c.groups
		}
		if at == nil {
			skip(cell)
			continue
		}
		if *at >= 0 {
			return c, nil, ImportFileError{fmt.Sprintf("The first row has two columns called “%s”. Keep one and try again.", shown(cell, 40))}
		}
		*at = i
	}
	if c.email < 0 || (c.name < 0 && c.first < 0 && c.last < 0) {
		return c, nil, ImportFileError{"The first row must name the columns: name and email, and groups if you like. Add a row like that at the top and try again."}
	}
	if c.name >= 0 {
		for _, i := range []int{c.first, c.last} {
			if i >= 0 {
				skip(header[i])
			}
		}
		c.first, c.last = -1, -1
	}
	return c, skipped, nil
}

// headerRune ignores case, spaces, dashes and underscores in a header.
func headerRune(r rune) rune {
	switch r {
	case ' ', '-', '_', '\t':
		return -1
	}
	return unicode.ToLower(r)
}

func (c importColumns) row(n int, rec []string) ImportRow {
	cell := func(i int) string {
		if i < 0 || i >= len(rec) {
			return ""
		}
		return strings.TrimSpace(rec[i])
	}
	name := cell(c.name)
	if c.name < 0 {
		name = strings.TrimSpace(cell(c.first) + " " + cell(c.last))
	}
	r := ImportRow{Row: n, Name: name, Email: people.NormalizeEmail(cell(c.email))}
	for g := range strings.SplitSeq(cell(c.groups), ";") {
		if g = strings.TrimSpace(g); g != "" {
			r.Groups = append(r.Groups, g)
		}
	}
	switch {
	case r.Name == "":
		r.Problem = "the name is missing"
	case strings.ContainsFunc(r.Name, unicode.IsControl):
		r.Problem = "the name must be on one line, with no special characters"
	case utf8.RuneCountInString(r.Name) > maxImportName:
		r.Problem = fmt.Sprintf("the name is longer than %d characters", maxImportName)
	case r.Email == "":
		r.Problem = "the email address is missing"
	case !mail.ValidAddress(r.Email):
		r.Problem = "the email address doesn't look right"
	case len(r.Groups) > MaxImportGroups:
		r.Problem = fmt.Sprintf("it lists more than %d groups", MaxImportGroups)
	}
	if r.Problem != "" {
		r.Name, r.Email, r.Groups = shown(r.Name, maxImportName), shown(r.Email, maxImportEmail), nil
	}
	return r
}

// markRepeats refuses every row whose address another row has too: which
// of them is right is for the admin to say.
func markRepeats(rows []ImportRow) {
	seen := map[string]int{}
	for _, r := range rows {
		if mail.ValidAddress(r.Email) {
			seen[r.Email]++
		}
	}
	for i, r := range rows {
		switch n := seen[r.Email]; {
		case r.Problem != "" || n < 2:
		case n == 2:
			rows[i].Problem = "the address is in the file twice"
		default:
			rows[i].Problem = fmt.Sprintf("the address is in the file %d times", n)
		}
	}
}

// shown is text from a cell as a page may show it: on one line, and cut
// short.
func shown(s string, max int) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s))
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max-1]) + "…"
}
