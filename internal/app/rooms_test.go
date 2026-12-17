package app_test

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"fold/internal/accounts"
	"fold/internal/rooms"
	"fold/internal/write"
)

const roomList = "/admin/rooms"
const roomImport = roomList + "/import"

func TestRoomCatalog(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	mia := s.member("Mia Member", "mia@example.org")
	add := roomList + "/new"
	form := url.Values{
		"name": {"Fellowship Hall"}, "capacity": {"80"}, "setup": {"15"}, "teardown": {"10"},
		"feature": {"Kitchen"}, "features": {"Stage; kitchen"}, "approval": {"yes"}, "hidden": {"yes"},
	}
	for _, path := range []string{roomList, add, roomImport} {
		if mia.get(path).status != 404 || s.browser().get(path).status != 404 {
			t.Fatal("rooms visible to a non-admin")
		}
	}
	if r := mia.post("/profile", add, form); r.status != 404 {
		t.Fatal("a member added a room")
	}
	if r := admin.get(add); !strings.Contains(r.body, "Import") || !strings.Contains(r.body, `name="setup" type="text" value="0"`) {
		t.Fatal("missing first-room warning or defaults")
	}
	for _, key := range []string{"setup", "teardown", "capacity"} {
		original := form.Get(key)
		form.Set(key, "-1")
		if r := admin.post(add, add, form); r.status != 422 {
			t.Fatalf("%s accepted: %d", key, r.status)
		}
		form.Set(key, original)
	}
	if r := admin.post(add, add, form); r.status != 303 {
		t.Fatalf("create: %d", r.status)
	}
	page := admin.get(roomList)
	for _, want := range []string{"Fellowship Hall", "Kitchen", "Stage", "15 min setup", "10 min teardown", "Hidden", "Approval required"} {
		if !strings.Contains(page.body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(page.body, roomImport) || admin.get(roomImport).status != 404 {
		t.Fatal("manual add left import open")
	}
	if !strings.Contains(admin.get(add).body, "Stage") {
		t.Fatal("custom feature not reusable")
	}
	form.Set("name", "fellowship hall")
	if r := admin.post(add, add, form); r.status != 422 {
		t.Errorf("duplicate room: %d", r.status)
	}
	var id string
	if err := s.Writer.QueryRow("SELECT uid FROM rooms").Scan(&id); err != nil {
		t.Fatal(err)
	}
	edit := roomList + "/" + id + "/edit"
	if mia.get(edit).status != 404 || admin.get(roomList+"/missing/edit").status != 404 {
		t.Fatal("unexpected edit access")
	}
	form.Set("version", "1")
	form.Set("setup", "20")
	form.Set("teardown", "0")
	form.Del("hidden")
	if r := admin.post(edit, edit, form); r.status != 303 {
		t.Fatalf("edit: %d", r.status)
	}
	if r := admin.post(edit, edit, form); r.status != http.StatusConflict {
		t.Errorf("stale edit: %d", r.status)
	}
	if s.Count(t, "SELECT count(*) FROM rooms WHERE setup_minutes=20 AND teardown_minutes=0 AND hidden=0 AND approval=1") != 1 {
		t.Fatal("changes not saved")
	}
	if s.Count(t, "SELECT count(*) FROM audit_log WHERE action IN ('room.create','room.edit')") != 2 {
		t.Fatal("missing audit")
	}
	retire := roomList + "/" + id + "/retire"
	if r := admin.post(edit, retire, url.Values{"version": {"2"}}); r.status != 303 {
		t.Fatal("could not retire room")
	}
	if admin.get(edit).status != 404 || admin.get(roomImport).status != 404 || strings.Contains(admin.get(roomList).body, "fellowship hall") {
		t.Fatal("retirement exposed the room or reopened import")
	}
}

func TestOneTimeRoomImport(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	const header = "Name,Capacity,Features,Hidden,Approval,Setup minutes,Teardown minutes\n"
	if r := admin.get("/static/rooms-template.csv"); r.status != 200 || strings.TrimSpace(r.body) != strings.TrimSpace(header) {
		t.Fatal("room template does not match import")
	}
	if r := admin.uploadCSV(roomImport, strings.Repeat("x", accounts.MaxImportBytes+1)); r.status != 303 || r.header.Get("Location") != roomImport+"?too=large" {
		t.Fatal("large file did not return to import")
	}

	for _, file := range []string{header, "Name,Capacity\nOffice,2", header + "Office,3,,perhaps,no,0,0", header + "Office,4,,yes,no,0,0\noffice,6,,no,no,0,0"} {
		if r := admin.uploadCSV(roomImport, file); r.status != 422 {
			t.Fatalf("invalid CSV: %d", r.status)
		}
	}
	file := header + "Hall,,Kitchen,no,yes,15,10\nOffice,4,,yes,no,,"
	if r := admin.uploadCSV(roomImport, file); r.status != 200 || !strings.Contains(r.body, `value="Hall"`) || !strings.Contains(r.body, `value="15"`) {
		t.Fatalf("preview: %d", r.status)
	}
	form := url.Values{
		"count":  {"2"},
		"0-name": {"Hall"}, "0-capacity": {"80"}, "0-setup": {"15"}, "0-teardown": {"10"},
		"0-approval": {"yes"}, "0-features": {"Kitchen"},
		"1-name": {"Office"}, "1-hidden": {"yes"}, "1-capacity": {"0"}, "1-setup": {"0"}, "1-teardown": {"0"},
	}
	confirm := roomImport + "/confirm"
	if r := admin.post(roomImport, confirm, form); r.status != 422 || s.Count(t, "SELECT count(*) FROM rooms") != 0 {
		t.Fatal("saved part of a file")
	}
	form.Set("1-capacity", "4")
	// Adding the space after a separator must not turn a correctable
	// validation error into a missing page at save time.
	form.Set("1-features", strings.Repeat("a", 250)+";"+strings.Repeat("b", 249))
	if r := admin.post(roomImport, confirm, form); r.status != 422 || !strings.Contains(r.body, "Row 3. Keep all features") || !strings.Contains(r.body, `value="Hall"`) {
		t.Fatalf("long feature list lost the preview: %d", r.status)
	}
	form.Del("1-features")
	if r := admin.post(roomImport, confirm, form); r.status != 303 {
		t.Fatalf("confirm: %d", r.status)
	}
	if r := admin.postRaw(confirm, form, nil); r.status != 404 || s.Count(t, "SELECT count(*) FROM rooms") != 2 {
		t.Fatal("import available twice")
	}
	if s.Count(t, "SELECT count(*) FROM rooms WHERE name='Hall' AND setup_minutes=15 AND teardown_minutes=10 AND approval=1") != 1 {
		t.Fatal("missing room settings")
	}
}

func TestRoomImportRechecksInsideWrite(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	who := write.Session(accounts.Hash(admin.sessionToken()))
	cmd := rooms.Save{Import: true, Rooms: []rooms.Room{{Name: "Hall", Capacity: 60}, {Name: "HALL", Capacity: 50}}}
	if err := s.Exec.Run(t.Context(), who, cmd); !errors.Is(err, rooms.ErrDuplicate) || s.Count(t, "SELECT count(*) FROM rooms") != 0 {
		t.Fatal("partial import survived a duplicate", err)
	}
	cmd.Rooms[1].Name = "Office"
	member := s.member("Mia Member", "mia@example.org")
	if err := s.Exec.Run(t.Context(), write.Session(accounts.Hash(member.sessionToken())), cmd); !errors.Is(err, write.ErrNotAllowed) {
		t.Fatal("non-admin could import", err)
	}
	// Two confirmations race after both have previewed the same empty catalog.
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- s.Exec.Run(t.Context(), who, cmd) }()
	}
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, write.ErrNotAllowed) || s.Count(t, "SELECT count(*) FROM rooms") != 2 || s.Count(t, "SELECT count(*) FROM audit_log WHERE action='room.import'") != 1 {
		t.Fatal("expected one successful import", first, second)
	}
}
