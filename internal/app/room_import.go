package app

import (
	"encoding/csv"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"fold/internal/accounts"
	"fold/internal/rooms"
	"fold/internal/write"
)

const roomImportPath = roomPath + "/import"
const maxRoomRows = 200

type roomImportView struct {
	File   FileInput
	Rows   []roomFields
	Errors []FieldError
}

func (a *App) importRooms(w http.ResponseWriter, r *http.Request) {
	f, c, ok := a.roomPage(w, r)
	if !ok {
		return
	}
	if !c.CanImport {
		a.notFound(w, r)
		return
	}
	v := roomImportView{File: FileInput{ID: "file", Name: "file", Label: "Room spreadsheet", Required: true, Accept: ".csv,text/csv", Hint: "Choose a CSV file with up to 200 rooms and 1 MB."}}
	status := http.StatusOK
	if r.URL.Query().Get("too") == "large" {
		v.File.Error = "That file is too large. Keep the spreadsheet under 1 MB."
	}
	if r.Method == http.MethodPost {
		if !a.limits.importFiles.Allow(f.session.Person.UID) {
			v.File.Error = tooManyImports
			status = http.StatusTooManyRequests
		} else if file, _, err := r.FormFile("file"); err != nil {
			v.File.Error = "Choose the spreadsheet to import, saved as a CSV file."
			status = http.StatusUnprocessableEntity
		} else {
			defer file.Close()
			rows, problem := roomCSV(file)
			if problem != "" {
				v.File.Error = problem
				status = http.StatusUnprocessableEntity
			} else {
				v.Rows = rows
			}
		}
	}
	f.Data = v
	a.render(w, r, status, "room_import", "", f.page)
}

func roomCSV(file io.Reader) ([]roomFields, string) {
	reader := csv.NewReader(file)
	columns, err := reader.Read()
	if err != nil || !strings.EqualFold(strings.TrimPrefix(strings.Join(columns, ","), "\ufeff"), "Name,Capacity,Features,Hidden,Approval,Setup minutes,Teardown minutes") || len(columns) != 7 {
		return nil, "Use the column headings in the room template, in the same order."
	}
	var rows []roomFields
	seen := map[string]bool{}
	for {
		row, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Sprintf("Check row %d for missing columns or extra commas.", len(rows)+2)
		}
		if len(rows) >= maxRoomRows {
			return nil, "Include up to 200 rooms in the spreadsheet."
		}
		for j := range row {
			row[j] = strings.TrimSpace(row[j])
		}
		key := strings.ToLower(row[0])
		if seen[key] && key != "" {
			return nil, fmt.Sprintf("Row %d repeats a room name. Give each room a different name.", len(rows)+2)
		}
		seen[key] = true
		v := newRoomFields(strconv.Itoa(len(rows))+"-", rooms.Room{}, nil)
		v.Name.Value = row[0]
		v.Capacity.Value = row[1]
		v.Features.Value = row[2]
		for j, ch := range []*Choice{&v.Hidden, &v.Approval} {
			switch strings.ToLower(row[3+j]) {
			case "yes":
				ch.Checked = true
			case "no", "":
			default:
				return nil, fmt.Sprintf("On row %d, enter yes or no for %s.", len(rows)+2, columns[3+j])
			}
		}
		if row[5] != "" {
			v.Setup.Value = row[5]
		}
		if row[6] != "" {
			v.Teardown.Value = row[6]
		}
		rows = append(rows, v)
	}
	if len(rows) == 0 {
		return nil, "Add at least one room below the heading row."
	}
	return rows, ""
}

func (a *App) confirmRooms(w http.ResponseWriter, r *http.Request) {
	f, c, ok := a.roomPage(w, r)
	if !ok {
		return
	}
	n, _ := strconv.Atoi(r.PostFormValue("count"))
	if !c.CanImport || n < 1 || n > maxRoomRows {
		a.notFound(w, r)
		return
	}
	v := roomImportView{}
	cmd := rooms.Save{Import: true}
	seen := map[string]bool{}
	for i := 0; i < n; i++ {
		row := newRoomFields(strconv.Itoa(i)+"-", rooms.Room{}, nil)
		row.read(r)
		room, errs := row.check()
		key := strings.ToLower(room.Name)
		if seen[key] && row.Name.Error == "" {
			row.Name.Error = "Give each room a different name."
			errs = append(errs, errorSummary(row.Name)...)
		}
		seen[key] = true
		for _, e := range errs {
			v.Errors = append(v.Errors, FieldError{ID: e.ID, Message: fmt.Sprintf("Row %d. %s", i+2, e.Message)})
		}
		v.Rows = append(v.Rows, row)
		cmd.Rooms = append(cmd.Rooms, room)
	}
	if len(v.Errors) > 0 {
		f.Data = v
		a.render(w, r, http.StatusUnprocessableEntity, "room_import", "", f.page)
		return
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), cmd)
	a.roomDone(w, r, err, "imported")
}
