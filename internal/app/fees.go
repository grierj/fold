package app

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"

	"fold/internal/accounts"
	"fold/internal/events"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/write"
)

// The invitation carries only the public description and the viewer's status.
type feeView struct {
	Amount, Note, Status string
	Series               bool
	Track                *LinkButton
}

func feeDescription(e events.Event, status string, showSeries bool) feeView {
	if !e.HasFee() {
		return feeView{}
	}
	label := feeLabels[status]
	if status == policy.FeePaid {
		label = "Marked paid"
	}
	return feeView{Amount: events.FormatFee(e.FeeCents), Note: e.FeeNote, Status: label, Series: showSeries && e.Repeat != events.Once}
}

func (f eventFacts) tracksFees(ctx context.Context, q *sql.Tx) (bool, error) {
	if !policy.CanManageFees(f.viewer(), f.ev(), f.group.Policy(), f.rel) {
		return false, nil
	}
	if f.event.HasFee() {
		return true, nil
	}
	return events.HasFeeRecords(ctx, q, f.event.ID)
}

func (f eventFacts) feeView(ctx context.Context, q *sql.Tx) (feeView, error) {
	var status string
	if who := f.someone(); who != nil && f.event.HasFee() {
		var err error
		if status, _, err = events.MyFee(ctx, q, f.event.ID, who.Person.ID); err != nil {
			return feeView{}, err
		}
	}
	v := feeDescription(f.event, status, f.seesEvent())
	track, err := f.tracksFees(ctx, q)
	if track {
		v.Track = &LinkButton{Kind: "secondary", Label: "Track fees", Href: "/events/" + f.event.UID + "/fees"}
	}
	return v, err
}

var feeLabels = map[string]string{policy.FeeUnpaid: "Unpaid", policy.FeePaid: "Paid", policy.FeeWaived: "Waived"}

type feeRow struct {
	events.FeeEntry
	Action, CSRF, When, Label string
	Existing                  bool
	Choice                    Select
	EntryNote                 Field
}

type feeSection struct {
	Heading        string
	Rows           []feeRow
	Unpaid, Former bool
}

type feesData struct {
	Event                            events.Event
	Fee                              feeView
	Sections                         []feeSection
	Collected, Expected, FormerTotal string
	FormerPaid                       int
	Find                             Field
	Found                            []feeRow
	Searched, Saved                  bool
	Warning                          string
}

var feeWarnings = map[string]string{
	"note":    "Keep the note to 200 characters on one line.",
	"many":    tooMany,
	"refused": "That change couldn't be saved. Check the list and try again.",
}

func (a *App) loadFees(w http.ResponseWriter, r *http.Request, read func(*sql.Tx, *eventFacts) error) (eventFacts, bool) {
	var allowed bool
	f, ok := a.loadEvent(w, r, false, func(q *sql.Tx, f *eventFacts) error {
		var err error
		allowed, err = f.tracksFees(r.Context(), q)
		if err != nil || !allowed || read == nil {
			return err
		}
		return read(q, f)
	})
	if ok && !allowed {
		a.hidden(w, r, f.pageFacts)
	}
	return f, ok && allowed
}

func (a *App) getFees(w http.ResponseWriter, r *http.Request) {
	find := searchTerm(r.URL.Query().Get("find"))
	done := r.URL.Query().Get("done")
	d := feesData{Saved: done == "saved", Warning: feeWarnings[done],
		Find: Field{ID: "find", Name: "find", Label: "Find someone by name", Type: "search", Value: find, MaxLength: 100, Hint: "Type at least two letters of their name."}}
	var list events.FeeSummary
	var found []people.Named
	f, ok := a.loadFees(w, r, func(q *sql.Tx, f *eventFacts) error {
		var err error
		if list, err = events.FeeRoster(r.Context(), q, f.event.ID); err != nil {
			return err
		}
		switch {
		case !f.event.HasFee() || find == "":
		case len([]rune(find)) < 2:
			d.Find.Error = "Enter at least two letters to search."
		case !a.limits.nameSearch.Allow(f.session.Person.UID):
			d.Find.Error = "That's a lot of searches in a short time. Try again in a little while."
		default:
			d.Searched = true
			found, err = events.FindFeePeople(r.Context(), q, f.event.ID, find, 20)
		}
		return err
	})
	if !ok {
		return
	}
	d.Event, d.Fee = f.event, feeDescription(f.event, "", true)
	d.Collected, d.Expected = events.FormatFee(list.Collected), events.FormatFee(list.Expected)
	d.FormerPaid, d.FormerTotal = list.FormerPaid, events.FormatFee(list.FormerPaid*f.event.FeeCents)
	csrf, loc := a.csrfToken(r), viewerZone(f.pageFacts)
	row := func(p events.FeeEntry) feeRow {
		v := feeRow{FeeEntry: p, Action: "/events/" + f.event.UID + "/fees", CSRF: csrf, Label: feeLabels[p.Status],
			Choice:    Select{ID: "status-" + p.UID, Name: "status", Label: "Status"},
			EntryNote: Field{ID: "note-" + p.UID, Name: "note", Label: "Leader note (optional)", Value: p.Note, MaxLength: policy.MaxFeeEntryNote}}
		if !p.MarkedAt.IsZero() {
			v.When = stamp(p.MarkedAt, loc)
			v.MarkedBy = cmp.Or(p.MarkedBy, "Former member")
		}
		for _, status := range []string{policy.FeeUnpaid, policy.FeePaid, policy.FeeWaived} {
			v.Choice.Options = append(v.Choice.Options, Option{Value: status, Label: feeLabels[status], Selected: status == p.Status})
		}
		return v
	}
	add := func(section feeSection, entries []events.FeeEntry) {
		for _, p := range entries {
			section.Rows = append(section.Rows, row(p))
		}
		d.Sections = append(d.Sections, section)
	}
	add(feeSection{Heading: "Still unpaid", Unpaid: true}, list.Unpaid)
	add(feeSection{Heading: "Paid"}, list.Paid)
	add(feeSection{Heading: "Waived"}, list.Waived)
	if len(list.NoLongerGoing) > 0 {
		add(feeSection{Heading: "No longer going", Former: true}, list.NoLongerGoing)
	}
	for _, p := range found {
		v := row(events.FeeEntry{UID: p.UID, Name: p.Name, Teen: p.Teen, Status: policy.FeePaid})
		v.Existing = slices.ContainsFunc(list.NoLongerGoing, func(entry events.FeeEntry) bool { return entry.UID == p.UID })
		d.Found = append(d.Found, v)
	}
	f.Data = d
	a.render(w, r, http.StatusOK, "fees", "", f.page)
}

func (a *App) postFees(w http.ResponseWriter, r *http.Request) {
	f, ok := a.loadFees(w, r, nil)
	if !ok {
		return
	}
	back := func(done string) {
		http.Redirect(w, r, "/events/"+f.event.UID+"/fees?done="+done, http.StatusSeeOther)
	}
	if !a.limits.attendance.Allow(f.session.Person.UID) {
		back("many")
		return
	}
	note, ok := text(r, "note", policy.MaxFeeEntryNote)
	if !ok {
		back("note")
		return
	}
	c := events.SetFeeStatus{EventUID: f.event.UID, PersonUID: r.PostFormValue("person"), Status: r.PostFormValue("status"), Note: note, KeepNote: r.PostFormValue("keep_note") == "1"}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), c)
	switch {
	case errors.Is(err, write.ErrSignedOut), errors.Is(err, write.ErrNotAllowed):
		back("refused")
	case err != nil:
		a.serverError(w, r, err)
	default:
		back("saved")
	}
}
