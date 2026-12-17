package app

import (
	"database/sql"
	"net/http"
	"strconv"

	"fold/internal/brand"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/signups"
)

type manageSignup struct {
	UID, Event, Day      string
	Status, Warning      string
	Heading, Intro, Find Field
	Slots                []managedSlot
	New                  *slotFields
	Searched             bool
	Found                []addEntryForm
	Offline              *addEntryForm
}

type managedSlot struct {
	UID, Title, Note, Needed string
	Claimed                  int
	Entries                  []signupEntry
	Up, Down                 bool
	Edit                     slotFields
	Delete                   Dialog
}

type slotFields struct{ Title, Needed, Note Field }

type addEntryForm struct {
	Person               people.Named
	Name, Note, Quantity Field
	Slot                 Select
}

func slotInputs(id, title, needed, note string) slotFields {
	return slotFields{
		Title:  Field{ID: "title-" + id, Name: "title", Label: "Title", Value: title, Required: true, MaxLength: policy.MaxSlotTitle},
		Needed: Field{ID: "needed-" + id, Name: "needed", Label: "How many needed", Value: needed, Type: "number", Inputmode: "numeric", Hint: "Leave blank for no limit."},
		Note:   Field{ID: "note-" + id, Name: "note", Label: "Note (optional)", Value: note, MaxLength: policy.MaxSlotNote},
	}
}

func entryInputs(f eventFacts, slots []Option, person people.Named) addEntryForm {
	id := person.UID
	form := addEntryForm{Person: person}
	if id == "" {
		id = "offline"
		form.Name = Field{ID: "offline-name", Name: "offline_name", Label: "Name", Required: true, MaxLength: policy.MaxOfflineName,
			Hint: "For someone without an account. Linking a church account above lets " + brand.Name + " send them a reminder."}
	}
	form.Slot = Select{ID: "slot-" + id, Name: "slot", Label: "Item", Options: slots}
	form.Note, form.Quantity = claimFields(f, id, "", 1)
	form.Note.Label = "What are they bringing?"
	return form
}

var manageSignupStatuses = map[string]string{
	"saved":   "Saved.",
	"potluck": "Your potluck list is ready.",
	"added":   "Item added.",
	"updated": "Updated.",
	"moved":   "Moved.",
	"deleted": "Item deleted.",
	"entry":   "Entry added.",
	"removed": "Removed from the sign-up list.",
	"same":    "That was already done, so nothing changed.",
}

func (a *App) getDateSignup(w http.ResponseWriter, r *http.Request) {
	find := searchTerm(r.URL.Query().Get("find"))
	done := r.URL.Query().Get("done")
	d := manageSignup{Status: manageSignupStatuses[done], Warning: signupWarnings[done],
		Find: Field{ID: "find", Name: "find", Label: "Find someone by name", Hint: "Type at least two letters of their name.", Type: "search", Value: find, MaxLength: 100}}
	now := a.clock.Now()
	var list signups.List
	var open []Option
	var found []people.Named
	allowed := false
	f, ok := a.loadEvent(w, r, true, func(q *sql.Tx, f *eventFacts) error {
		state := f.date.State(now)
		if allowed = policy.CanManageSignups(f.canManage(), state); !allowed {
			return nil
		}
		var err error
		if list, err = signups.ListForDate(r.Context(), q, f.date.ID); err != nil || f.date.NeedsRoom {
			return err
		}
		for _, s := range list.Slots {
			if policy.SlotHasRoom(s.Needed, s.Claimed, 1) {
				open = append(open, Option{Value: s.UID, Label: s.Title + " · " + slotSummary(s)})
			}
		}
		if len(open) > 0 && len([]rune(find)) >= 2 && policy.CanFindSignupPeople(f.viewer(), f.ev(), f.group.Policy(), f.rel, state) {
			if !a.limits.nameSearch.Allow(f.session.Person.UID) {
				d.Warning = "That's a lot of searches in a short time. Try again in a little while."
				return nil
			}
			d.Searched = true
			found, err = signups.FindPeople(r.Context(), q, f.event, f.group, f.date.Visibility, find, 20)
		}
		return err
	})
	if !ok {
		return
	}
	if !allowed {
		a.notFound(w, r)
		return
	}
	d.UID, d.Event, d.Day = f.date.UID, f.event.Title, longDay(f.date.StartsAt.In(viewerZone(f.pageFacts)))
	d.Heading = Field{ID: "heading", Name: "title", Label: "Heading", Hint: `Leave blank to call it "Sign-up list".`, Value: list.Title, MaxLength: policy.MaxSignupTitle}
	d.Intro = Field{ID: "intro", Name: "note", Label: "Introductory note (optional)", Value: list.Note, MaxLength: policy.MaxSignupNote, Rows: 3}
	csrf := a.csrfToken(r)
	for i, s := range list.Slots {
		needed := ""
		row := managedSlot{UID: s.UID, Title: s.Title, Note: s.Note, Needed: "No limit", Claimed: s.Claimed, Up: i > 0, Down: i+1 < len(list.Slots)}
		if s.Needed > 0 {
			needed = strconv.Itoa(s.Needed)
			row.Needed = needed + " needed"
		}
		row.Edit = slotInputs(s.UID, s.Title, needed, s.Note)
		row.Entries, _ = signupEntries(f, s, now, csrf, true)
		text := "This takes the item off the list."
		if n := len(s.Claims); n > 0 {
			text = "This also removes " + plural(n, "entry", "entries") + " from the list. RSVPs stay the same."
		}
		row.Delete = Dialog{ID: "delete-" + s.UID, OpenKind: "danger-outline", OpenLabel: "Delete", OpenName: "Delete " + s.Title,
			Title: "Delete " + s.Title + "?", Text: text, CancelLabel: "Keep it", ConfirmLabel: "Delete", ConfirmKind: "danger",
			Action: "/dates/" + d.UID + "/signup/slots/" + s.UID + "/delete", CSRF: csrf}
		d.Slots = append(d.Slots, row)
	}
	if len(d.Slots) < policy.MaxSlotsPerDate {
		add := slotInputs("new", "", "", "")
		d.New = &add
	}
	if len(open) > 0 {
		for _, person := range found {
			d.Found = append(d.Found, entryInputs(f, open, person))
		}
		offline := entryInputs(f, open, people.Named{})
		d.Offline = &offline
	}
	f.Data = d
	a.render(w, r, http.StatusOK, "date_signup", "", f.page)
}
