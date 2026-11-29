package accounts

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func parse(t *testing.T, s string) ImportFile {
	t.Helper()
	f, err := ParseImport([]byte(s))
	if err != nil {
		t.Fatalf("%q: %v", s, err)
	}
	return f
}

func refused(t *testing.T, s string) string {
	t.Helper()
	_, err := ParseImport([]byte(s))
	var fe ImportFileError
	if !errors.As(err, &fe) {
		t.Fatalf("%q was read: %v", s, err)
	}
	return fe.Text
}

// A byte-order mark, semicolons, quoted line breaks and Windows line ends
// all read as a spreadsheet saved them.
func TestParseImportShapes(t *testing.T) {
	for name, file := range map[string]string{
		"commas":            "name,email,groups\nAnn Lee,ann@example.org,Choir;Youth\n",
		"a byte-order mark": "\xef\xbb\xbfname,email,groups\r\nAnn Lee,ann@example.org,Choir;Youth\r\n",
		"semicolons":        "Name;Email;Groups\nAnn Lee;ann@example.org;\"Choir;Youth\"\n",
		"quoted":            "\"name\",\"email\",\"groups\"\n\"Ann Lee\",\"ann@example.org\",\"Choir; Youth\"",
		"columns in any order and case, with others": "Phone,EMAIL,Groups,Full Name\n555-1234,Ann@Example.org ,Choir;;Youth;,  Ann Lee \n",
	} {
		f := parse(t, file)
		if len(f.Rows) != 1 {
			t.Fatalf("%s: %d rows", name, len(f.Rows))
		}
		r := f.Rows[0]
		if r.Row != 2 || r.Name != "Ann Lee" || r.Email != "ann@example.org" || strings.Join(r.Groups, "|") != "Choir|Youth" || r.Problem != "" {
			t.Errorf("%s: %+v", name, r)
		}
	}
	f := parse(t, "First name;Last name;E-mail\n\"Ann\nMarie\";Lee;ann@example.org\n;;\nBo;;bo@example.org\n")
	if len(f.Rows) != 2 || f.Rows[0].Problem == "" || f.Rows[1].Name != "Bo" || f.Rows[1].Row != 4 {
		t.Fatalf("first and last names, a blank row: %+v", f.Rows)
	}
	if f := parse(t, "Phone,email,name\n1,a@example.org,A\n"); strings.Join(f.Skipped, ",") != "Phone" {
		t.Fatalf("skipped columns: %v", f.Skipped)
	}
}

// Only UTF-8 is read: a spreadsheet's other encodings are refused with what
// to do, before any cell is looked at.
func TestParseImportRefusesOtherEncodings(t *testing.T) {
	latin1 := "name,email\nJos\xe9 Ruiz,jose@example.org\n"
	utf16 := "\xff\xfen\x00a\x00m\x00e\x00"
	noMark := "n\x00a\x00m\x00e\x00,\x00e\x00m\x00a\x00i\x00l\x00\n\x00"
	workbook := "PK\x03\x04\x14\x00\x06\x00\x08\x00\x00\x00!\x00\xb5U0#\xf4"
	for name, file := range map[string]string{"latin-1": latin1, "UTF-16": utf16, "UTF-16 without its mark": noMark, "an Excel workbook": workbook} {
		if msg := refused(t, file); !strings.Contains(msg, "CSV UTF-8") {
			t.Errorf("%s: %q", name, msg)
		}
	}
}

func TestParseImportColumns(t *testing.T) {
	for name, file := range map[string]string{
		"no header":       "Ann Lee,ann@example.org\n",
		"no email column": "name,groups\nAnn,Choir\n",
		"no name column":  "email,groups\nann@example.org,Choir\n",
	} {
		if msg := refused(t, file); !strings.Contains(msg, "The first row must name the columns") {
			t.Errorf("%s: %q", name, msg)
		}
	}
	if msg := refused(t, "name,email,Email\nA,a@example.org,b@example.org\n"); !strings.Contains(msg, "two columns called “Email”") {
		t.Errorf("a repeated column: %q", msg)
	}
	if msg := refused(t, "name,email\n"); !strings.Contains(msg, "no people") {
		t.Errorf("a header alone: %q", msg)
	}
	if msg := refused(t, " \n"); msg != "That file is empty." {
		t.Errorf("empty: %q", msg)
	}
	// Short rows read as blank cells; extra cells are not read.
	f := parse(t, "name,email,groups\nAnn Lee,ann@example.org\nBo,bo@example.org,Choir,extra,cells\nCy\n")
	if f.Rows[0].Problem != "" || f.Rows[1].Problem != "" || strings.Join(f.Rows[1].Groups, "|") != "Choir" || f.Rows[2].Problem != "the email address is missing" {
		t.Fatalf("ragged rows: %+v", f.Rows)
	}
	if msg := refused(t, "name,email\n\"Ann,ann@example.org\nBo \"x\" y,bo@example.org\n"); !strings.Contains(msg, "Line 2 of the file could not be read") {
		t.Errorf("a broken quote: %q", msg)
	}
}

func TestParseImportRows(t *testing.T) {
	long := strings.Repeat("a", 101)
	f := parse(t, "name,email,groups\n"+
		",nobody@example.org,\n"+
		"\"Eve\r\nBcc: victim@example.org\",eve@example.org,\n"+
		"Tab\tName,tab@example.org,\n"+
		long+",long@example.org,\n"+
		"No Address,,\n"+
		"Bad Address,not-an-address,\n"+
		"Many Groups,many@example.org,"+strings.Repeat("G;", 21)+"\n"+
		"Twin One,twin@example.org,\n"+
		"Twin Two,TWIN@example.org,\n"+
		"Fine,fine@example.org,\n")
	want := []string{
		"the name is missing",
		"the name must be on one line, with no special characters",
		"the name must be on one line, with no special characters",
		"the name is longer than 100 characters",
		"the email address is missing",
		"the email address doesn't look right",
		"it lists more than 20 groups",
		"the address is in the file twice",
		"the address is in the file twice",
		"",
	}
	for i, w := range want {
		if f.Rows[i].Problem != w {
			t.Errorf("row %d: %q, want %q", f.Rows[i].Row, f.Rows[i].Problem, w)
		}
	}
	// What is kept of a refused row is only what the page shows: on one
	// line, and cut short.
	if eve := f.Rows[1]; strings.ContainsAny(eve.Name, "\r\n") || eve.Name != "Eve Bcc: victim@example.org" {
		t.Errorf("a refused name with a line break: %q", eve.Name)
	}
	if n := []rune(f.Rows[3].Name); len(n) != 100 || n[99] != '…' {
		t.Errorf("a long refused name is kept whole: %d", len(n))
	}
	if f.Rows[6].Groups != nil {
		t.Error("a refused row kept its groups")
	}
	f = parse(t, "name,email\nA,a@example.org\nB,a@example.org\nC,a@example.org\n")
	if f.Rows[2].Problem != "the address is in the file 3 times" {
		t.Errorf("three of one address: %q", f.Rows[2].Problem)
	}
}

// Formula-looking cells stay text: nothing in a cell is run.
func TestParseImportKeepsFormulasAsText(t *testing.T) {
	f := parse(t, "name,email,groups\n\"=HYPERLINK(\"\"http://evil.example\"\")\",formula@example.org,=1+1\n+SUM(A1),plus@example.org,@me\n")
	if f.Rows[0].Name != `=HYPERLINK("http://evil.example")` || f.Rows[0].Groups[0] != "=1+1" || f.Rows[1].Name != "+SUM(A1)" || f.Rows[1].Groups[0] != "@me" {
		t.Fatalf("cells changed: %+v", f.Rows)
	}
}

// At most MaxImportRows people: the parse stops at the row past it, before
// reading the rest of the file.
func TestParseImportStopsPastTheLimit(t *testing.T) {
	var b strings.Builder
	b.WriteString("name,email\n")
	for i := range MaxImportRows {
		fmt.Fprintf(&b, "Person %d,p%d@example.org\n", i, i)
	}
	if f := parse(t, b.String()); len(f.Rows) != MaxImportRows {
		t.Fatalf("%d rows", len(f.Rows))
	}
	// Past the limit is a broken line that would refuse the file for
	// another reason, had the parse gone on to it.
	b.WriteString("One More,more@example.org\n\"broken,\n")
	if msg := refused(t, b.String()); !strings.Contains(msg, "more than 2,000 people") {
		t.Fatalf("past the limit: %q", msg)
	}
}

func TestDelimiter(t *testing.T) {
	for in, want := range map[string]rune{
		"name,email\n":                 ',',
		"name;email\n":                 ';',
		"\"a;b;c\",email\n":            ',',
		"name;email;groups\nA,B,C,D\n": ';',
		"name":                         ',',
	} {
		if got := delimiter([]byte(in)); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}
