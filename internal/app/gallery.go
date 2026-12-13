package app

import (
	"net/http"
)

// The component gallery shows every partial in every state, for the browser
// gates and for checking a real phone. Admins only.

type coverExample struct{ Title, Cover string }

type galleryData struct {
	Buttons      [][]Button
	LinkButtons  []LinkButton
	Fields       []Field
	Areas        []Field
	Files        []FileInput
	Choices      []Choice
	Selects      []Select
	Chips        []Chip
	RowChips     []Chip
	Segment      Segment
	Menu         Menu
	Dialog       Dialog
	Empty        Empty
	Notices      []Notice
	NoticeItems  []NoticeItem
	Errors       []FieldError
	Toggle       Chip
	ToggleStatus string
	Pick         Pick
	CalRows      []calRow
	Share        Field
	Banners      []Banner
	Covers       []coverExample
	Medals       []Medal
	Peoples      []People
}

func (a *App) galleryFacts(w http.ResponseWriter, r *http.Request) (pageFacts, bool) {
	return a.adminPage(w, r, nil)
}

func (a *App) gallery(w http.ResponseWriter, r *http.Request) {
	f, ok := a.galleryFacts(w, r)
	if !ok {
		return
	}
	var rows [][]Button
	for _, k := range []string{"primary", "secondary", "danger", "danger-outline", "ghost"} {
		rows = append(rows, []Button{
			{Kind: k, Label: "Save", Type: "button"},
			{Kind: k, Label: "Save", Type: "button", Disabled: true},
			{Kind: k, Label: "Saving", Type: "button", Busy: true},
		})
	}
	d := galleryData{
		Buttons:     rows,
		LinkButtons: []LinkButton{{Kind: "primary", Label: "Link as primary", Href: "#links"}, {Kind: "secondary", Label: "Link as secondary", Href: "#links"}},
		Fields: []Field{
			{ID: "g-empty", Name: "g-empty", Label: "Group name"},
			{ID: "g-hint", Name: "g-hint", Label: "Where you meet", Hint: "A room or an address.", Value: "Fellowship hall"},
			{ID: "g-error", Name: "g-error", Label: "Email", Type: "email", Value: "pat@", Error: "Enter an email address like name@example.org."},
			{ID: "g-disabled", Name: "g-disabled", Label: "Church", Value: "Cloverdale", Disabled: true},
			{ID: "g-readonly", Name: "g-readonly", Label: "Time zone", Value: "America/Boise", ReadOnly: true},
			{ID: "g-password", Name: "g-password", Label: "Token", Type: "password", Hint: "One is saved. Leave this blank to keep it."},
		},
		Areas: []Field{
			{ID: "g-about", Name: "g-about", Label: "About the group", Hint: "What you do and who it's for.", Value: "We read a chapter a week and talk about it over coffee.", MaxLength: 2000},
			{ID: "g-about-err", Name: "g-about-err", Label: "A note", Error: "Write a short note, or choose a reason above.", MaxLength: 500},
		},
		Files: []FileInput{
			{ID: "g-file", Name: "g-file", Label: "Spreadsheet", Hint: "A CSV file, up to 1 MB.", Accept: ".csv,text/csv"},
			{ID: "g-file-err", Name: "g-file-err", Label: "With an error", Accept: ".csv,text/csv", Error: "That file is larger than 1 MB."},
		},
		Choices: []Choice{
			{ID: "g-c1", Name: "g-c1", Type: "checkbox", Value: "1", Label: "Email me about new groups"},
			{ID: "g-c2", Name: "g-c2", Type: "checkbox", Value: "1", Label: "Checked", Checked: true},
			{ID: "g-c3", Name: "g-c3", Type: "checkbox", Value: "1", Label: "Disabled", Disabled: true},
			{ID: "g-c4", Name: "g-c4", Type: "checkbox", Value: "1", Label: "With an error", Error: "Confirm this to go on."},
			{ID: "g-r1", Name: "g-r", Type: "radio", Value: "a", Label: "Weekly", Hint: "Every week on the same day.", Checked: true},
			{ID: "g-r2", Name: "g-r", Type: "radio", Value: "b", Label: "Once"},
		},
		Selects: []Select{
			{ID: "g-s1", Name: "g-s1", Label: "Your time zone", Hint: "Times are shown in it.", Options: []Option{{Value: "America/Boise", Label: "America/Boise", Selected: true}, {Value: "America/Chicago", Label: "America/Chicago"}}},
			{ID: "g-s2", Name: "g-s2", Label: "With an error", Options: []Option{{Value: "", Label: "Choose one"}}, Error: "Choose a time zone from the list."},
		},
		Chips:    []Chip{{Label: "Women"}, {Label: "Men", Pressed: true}, {Label: "Youth", Disabled: true}},
		RowChips: []Chip{{Label: "Mia Member", Row: true, Pressed: true}, {Label: "Gina Guest", Row: true, Tags: []string{"Guest", "On the waitlist"}}},
		Segment:  Segment{Label: "Your answer", Name: "g-seg", Options: []SegmentOption{{Label: "Going", Value: "going", Pressed: true}, {Label: "Maybe", Value: "maybe"}, {Label: "Can't go", Value: "no"}}},
		Menu:     Menu{ID: "g-menu", Label: "More", Items: []MenuItem{{Label: "Edit", Href: "#menu"}, {Label: "Share", Href: "#menu"}}},
		Dialog: Dialog{ID: "g-dialog", OpenLabel: "Delete this", OpenKind: "danger-outline", Title: "Delete this group?",
			Text: "Its 12 members will be told. This cannot be undone.", CancelLabel: "Keep it", ConfirmLabel: "Delete",
			ConfirmKind: "danger", Action: "/admin/gallery/toggle", CSRF: a.csrfToken(r)},
		Empty: Empty{Image: "illustrations/all-caught-up.svg", Title: "No groups yet", Text: "Groups you join will appear here.",
			Action: &LinkButton{Kind: "primary", Label: "Find a group", Href: "#empty"}},
		Notices: []Notice{
			{Tone: "info", Title: "For your information", Text: "This is how a neutral message looks."},
			{Tone: "success", Title: "Saved", Text: "Your changes are saved."},
			{Tone: "warning", Title: "Heads up", Text: "Three people will no longer see this group."},
			{Tone: "danger", Title: "That could not be saved", Text: "Someone else changed this group. Here is what it says now."},
		},
		Errors: []FieldError{{ID: "g-error", Message: "Enter an email address like name@example.org."}},
		NoticeItems: []NoticeItem{
			{ID: 1, Text: "Sam Member asked for an account.", When: "Thu, Nov 27, 3:04 pm", CSRF: a.csrfToken(r)},
			{ID: 2, Text: "Your group \u201cBible Study\u201d was approved.", When: "Wed, Nov 26, 9:15 am", Read: true, CSRF: a.csrfToken(r)},
		},
		Toggle: Chip{Label: "Remind me", Name: "on", Value: "1", Type: "submit"},
		Pick:   Pick{Label: "Calendar view", Options: []PickOption{{Label: "Agenda", Href: "#pick", Current: true}, {Label: "Week", Href: "#pick"}, {Label: "Month", Href: "#pick"}}},
		CalRows: []calRow{
			{UID: "going", Title: "Tuesday study", When: "7:00 to 8:30 pm", Place: "Room 4", Group: "Bible Study", Mark: "going", Label: "Going", Medal: Medal{Weekday: "Tue", Num: "8", Month: "Dec", Note: "Tonight"}},
			{UID: "maybe", Title: "Harvest supper", When: "5:30 to 7:00 pm", Place: "Fellowship hall", ChurchWide: true, Mark: "unanswered", Label: "Not answered", Medal: Medal{Weekday: "Wed", Num: "9", Month: "Dec", Note: "Tomorrow"}},
			{UID: "other", Title: "Choir practice", When: "7:00 to 8:00 pm", Place: "Sanctuary", Medal: Medal{Weekday: "Thu", Num: "10", Month: "Dec"}},
		},
		Banners: func() []Banner {
			var out []Banner
			for hue := range 6 {
				for pat := range 3 {
					out = append(out, Banner{Hue: hue, Pattern: pat, Small: true})
				}
			}
			return out
		}(),
		Medals: []Medal{
			{Weekday: "Tue", Num: "8", Month: "Dec", Note: "Tonight"},
			{Weekday: "Wed", Num: "9", Month: "Dec", Note: "Tomorrow"},
			{Weekday: "Sun", Num: "13", Month: "Dec"},
		},
		Peoples: []People{
			peopleOf(nil, "Be the first to say you're going"),
			peopleOf([]string{"Sam Member"}, "1 going"),
			peopleOf([]string{"Sam Member", "Jo Leader", "Pat Friend", "Mia Member", "Gina Guest", "Alex New"}, "6 going · 2 maybe"),
		},
		Share: Field{ID: "share-link", Name: "link", Label: "Link to this date", Value: a.origin + "/dates/example", ReadOnly: true},
	}
	for _, title := range []string{
		"Family supper", "Pantry distribution", "Trail hike",
		"Game night", "Choir rehearsal", "Book club",
		"Open house", "Couples night", "Leaders meeting",
	} {
		d.Covers = append(d.Covers, coverExample{title, eventCover(title)})
	}
	f.Data = d
	a.render(w, r, http.StatusOK, "gallery", "", f.page)
}

// galleryToggle shows a fragment update working under the strict policy: a
// one-setting toggle that answers "Saved". It stores nothing; the gallery has
// nothing to save.
func (a *App) galleryToggle(w http.ResponseWriter, r *http.Request) {
	f, ok := a.galleryFacts(w, r)
	if !ok {
		return
	}
	on := r.PostFormValue("on") == "1"
	next := "1"
	if on {
		next = "0"
	}
	f.Data = galleryData{Toggle: Chip{Label: "Remind me", Name: "on", Value: next, Type: "submit", Pressed: on}, ToggleStatus: "Saved"}
	if r.Header.Get("HX-Request") != "true" {
		http.Redirect(w, r, "/admin/gallery", http.StatusSeeOther)
		return
	}
	a.render(w, r, http.StatusOK, "gallery", "toggle", f.page)
}
