package app

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"fold/internal/accounts"
	"fold/internal/announce"
	"fold/internal/answers"
	"fold/internal/events"
	"fold/internal/groups"
	"fold/internal/policy"
	"fold/internal/rooms"
	"fold/internal/write"
)

// Group pages. Every /groups/{uid} route loads through groupFacts, which asks
// policy and answers exactly as if the group did not exist when the viewer may
// not see it.

var visibilityLabels = map[string]string{
	policy.Public:     "Public",
	policy.Church:     "Church only",
	policy.InviteOnly: "Invite only",
}

var visibilityHints = map[string]string{
	policy.Public:     "Anyone can find it, signed in or not.",
	policy.Church:     "Anyone signed in at the church can find it and join.",
	policy.InviteOnly: "Only its members and admins can see it. People join when a leader adds them.",
}

type groupFacts struct {
	pageFacts
	group  groups.Group
	rel    policy.Rel
	filter meetingFilter
}

func (f groupFacts) viewer() *policy.Person { return viewerFacts(f.session) }

func (f groupFacts) listViewer() events.Viewer { return listViewer(f.pageFacts) }

// groupDates is how many dates a group page shows coming up.
const groupDates = 5

// loadGroup reads the group named in the path, the viewer, and their
// relation, in one read; ok is false (and the not-found page written) when
// the viewer may not see it.
func (a *App) loadGroup(w http.ResponseWriter, r *http.Request, extra func(q *sql.Tx, f *groupFacts) error) (groupFacts, bool) {
	f := groupFacts{filter: meetingFilters(r.URL.Query())}
	visible := false
	err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
		var err error
		if f.pageFacts, err = a.load(r.Context(), r, q); err != nil {
			return err
		}
		f.group, err = groups.ByUID(r.Context(), q, r.PathValue("uid"))
		if errors.Is(err, groups.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if f.session != nil {
			if f.rel, err = groups.RelOf(r.Context(), q, f.group.ID, f.session.Person.ID); err != nil {
				return err
			}
		}
		visible = policy.CanSeeGroup(f.viewer(), f.group.Policy(), f.rel)
		if !visible || extra == nil {
			return nil
		}
		return extra(q, &f)
	})
	if err != nil {
		a.serverError(w, r, err)
		return f, false
	}
	if !visible {
		a.hidden(w, r, f.pageFacts)
		return f, false
	}
	f.SignInHref = "/signin?next=/groups/" + f.group.UID + url.QueryEscape(f.filter.suffix())
	return f, true
}

// runGroup runs a group command as the signed-in viewer and answers: back
// to the group with a status line, the not-found page when the group is
// hidden, or a gentle line when the action is no longer possible.
func (a *App) runGroup(w http.ResponseWriter, r *http.Request, c write.Command, done string) {
	f, ok := a.loadGroup(w, r, nil)
	if !ok {
		return
	}
	if f.session == nil {
		http.Redirect(w, r, f.SignInHref, http.StatusSeeOther)
		return
	}
	back := func(status string) {
		query := f.filter.values()
		query.Set("done", status)
		http.Redirect(w, r, "/groups/"+f.group.UID+"?"+query.Encode(), http.StatusSeeOther)
	}
	if !a.limits.groupActions.Allow(f.session.Person.UID) {
		back("many")
		return
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), c)
	switch {
	case errors.Is(err, write.ErrNotAllowed):
		done = "refused"
	case errors.Is(err, write.ErrConflict):
		a.showGroup(w, r, "The affected dates changed. Review them again before making the group active.")
		return
	case errors.Is(err, events.ErrCancelConsent):
		a.showGroup(w, r, "Choose a replacement room or cancel each date inside the deadline.")
		return
	case roomProblem(err) != "":
		a.showGroup(w, r, roomProblem(err))
		return
	case errors.Is(err, groups.ErrAlreadyMember):
		done = "already"
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, f.SignInHref, http.StatusSeeOther)
		return
	case err != nil:
		a.serverError(w, r, err)
		return
	}
	back(done)
}

var groupStatuses = map[string]string{
	"joined":        "You joined the group.",
	"already":       "You're already in this group.",
	"many":          "That's a lot of changes in a short time, so this one could not be saved. Try again in a little while.",
	"left":          "You left the group.",
	"saved":         "Saved.",
	"archived":      "The group is archived. It no longer shows in the list.",
	"unarchived":    "The group is active again.",
	"refused":       "That could not be done. The page shows how things stand now.",
	"created":       "Your group is started.",
	"event-deleted": "The event is deleted.",
	"waiting":       "Your group is waiting for an administrator to approve it. You'll get a notice when they do.",
}

// groupItem is a group in a list, with when it next meets in the viewer's
// zone.
type groupItem struct {
	groups.Listed
	Next     string
	Schedule string
	Cover    string
}

func groupItems(list []groups.Listed, loc *time.Location, now time.Time) []groupItem {
	out := make([]groupItem, 0, len(list))
	for _, g := range list {
		it := groupItem{Listed: g, Cover: coverFor(g.Name)}
		if !g.NextAt.IsZero() {
			it.Next = meetingWords(g.NextAt, g.NextZone, loc, now)
		}
		out = append(out, it)
	}
	return out
}

// The finder's filters: a day of the week and a time of day, over the next
// eight weeks, in the viewer's zone. The times of day are the greeting's.
const findWeeks = 8

var (
	findDays  = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
	findParts = map[string][2]int{"morning": {0, 12}, "afternoon": {12, 17}, "evening": {17, 24}}
)

// findTimes is the spans a group must meet in for the day and time asked
// for, as groups.Find.Times wants them; "" when neither is asked. Each day
// is counted on the calendar, so a daylight-saving change moves nothing.
func findTimes(day, part string, today time.Time) string {
	wd := slices.Index(findDays, day)
	hours, timed := findParts[part]
	if wd < 0 && !timed {
		return ""
	}
	if !timed {
		hours = [2]int{0, 24}
	}
	var spans [][2]int64
	for i := range findWeeks * 7 {
		d := dayOf(today, i)
		if wd >= 0 && int(d.Weekday()) != wd {
			continue
		}
		from := time.Date(d.Year(), d.Month(), d.Day(), hours[0], 0, 0, 0, d.Location())
		to := time.Date(d.Year(), d.Month(), d.Day(), hours[1], 0, 0, 0, d.Location())
		spans = append(spans, [2]int64{from.Unix(), to.Unix()})
	}
	b, _ := json.Marshal(spans)
	return string(b)
}

func clearFilters(search string) string {
	if search == "" {
		return "/groups"
	}
	return "/groups?" + url.Values{"q": {search}}.Encode()
}

// Only carry valid schedule choices to the group and through sign-in.
// Free-text searches and unrelated query parameters stay in the directory.
type meetingFilter struct{ day, part string }

func meetingFilters(query url.Values) meetingFilter {
	var f meetingFilter
	if day := query.Get("day"); slices.Contains(findDays, day) {
		f.day = day
	}
	part := query.Get("time")
	if _, ok := findParts[part]; ok {
		f.part = part
	}
	return f
}

func (f meetingFilter) values() url.Values {
	v := url.Values{}
	if f.day != "" {
		v.Set("day", f.day)
	}
	if f.part != "" {
		v.Set("time", f.part)
	}
	return v
}

func (f meetingFilter) suffix() string {
	if q := f.values().Encode(); q != "" {
		return "?" + q
	}
	return ""
}

func (f meetingFilter) label() string {
	var parts []string
	if i := slices.Index(findDays, f.day); i >= 0 {
		parts = append(parts, time.Weekday(i).String()+"s")
	}
	if f.part != "" {
		parts = append(parts, map[string]string{"morning": "Morning", "afternoon": "Afternoon", "evening": "Evening"}[f.part])
	}
	return strings.Join(parts, " · ")
}

func (a *App) getGroups(w http.ResponseWriter, r *http.Request) {
	const limit = 200
	query := r.URL.Query()
	search := strings.TrimSpace(query.Get("q"))
	if text := []rune(search); len(text) > 100 {
		search = string(text[:100])
	}
	filter := meetingFilters(query)
	day, part := filter.day, filter.part
	now := a.clock.Now()
	var list []groups.Listed
	var f pageFacts
	err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
		var err error
		if f, err = a.load(r.Context(), r, q); err != nil {
			return err
		}
		find := groups.Find{Search: search, Times: findTimes(day, part, dayOf(now.In(viewerZone(f)), 0))}
		list, err = groups.Directory(r.Context(), q, groups.Viewer(listViewer(f)), find, now, limit+1)
		return err
	})
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if !f.setup.Done() {
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
		return
	}
	days := Select{ID: "day", Name: "day", Label: "Meets on", SharedHintID: "search-help", Options: []Option{{Value: "", Label: "Any day", Selected: day == ""}}}
	for i, d := range findDays {
		days.Options = append(days.Options, Option{Value: d, Label: time.Weekday(i).String() + "s", Selected: d == day})
	}
	parts := Select{ID: "time", Name: "time", Label: "Time of day", SharedHintID: "search-help", Options: []Option{{Value: "", Label: "Any time", Selected: part == ""},
		{Value: "morning", Label: "Morning", Selected: part == "morning"},
		{Value: "afternoon", Label: "Afternoon", Selected: part == "afternoon"},
		{Value: "evening", Label: "Evening", Selected: part == "evening"}}}
	items := groupItems(list[:min(len(list), limit)], viewerZone(f), now)
	schedule := filter.suffix()
	f.SignInHref = "/signin?next=/groups" + url.QueryEscape(schedule)
	for i := range items {
		items[i].Schedule = schedule
	}
	var start *LinkButton
	if policy.CanCreateGroup(viewerFacts(f.session)) {
		start = &LinkButton{Kind: "secondary", Label: "Start a group", Href: "/groups/new"}
	}
	f.Data = struct {
		Start     *LinkButton
		Groups    []groupItem
		Search    Field
		Day, Time Select
		Query     string
		Schedule  string
		Clear     string // the same search without the day and time
		More      bool
	}{
		Start: start, Groups: items,
		Search: Field{ID: "q", Name: "q", Label: "Search groups", Type: "search", Value: search, MaxLength: 100},
		Day:    days, Time: parts, Query: search, Schedule: schedule, Clear: clearFilters(search), More: len(list) > limit,
	}
	a.render(w, r, http.StatusOK, "groups", "", f.page)
}

func (a *App) groupForm(name, about, vis string, errs map[string]string) groupFormData {
	if vis == "" {
		vis = policy.Church
	}
	d := groupFormData{
		Name:  Field{ID: "name", Name: "name", Label: "Name", Value: name, MaxLength: groups.MaxName, Required: true, Error: errs["name"]},
		About: Field{ID: "about", Name: "about", Label: "About the group", Hint: "What you do, when and where you meet, and who it's for.", Value: about, MaxLength: groups.MaxAbout, Error: errs["about"]},
	}
	for _, v := range []string{policy.Public, policy.Church, policy.InviteOnly} {
		d.Visibility = append(d.Visibility, Choice{ID: "vis-" + v, Name: "visibility", Type: "radio", Value: v,
			Label: visibilityLabels[v], Hint: visibilityHints[v], Checked: vis == v})
	}
	if errs == nil {
		d.Name.Autofocus = true
	} else {
		focusFirstError(&d.Name, &d.About)
	}
	d.Errors = errorSummary(d.Name, d.About)
	if e := errs["visibility"]; e != "" {
		d.Visibility[0].Error = e
		d.Errors = append(d.Errors, FieldError{ID: d.Visibility[0].ID, Message: e})
	}
	return d
}

type groupFormData struct {
	Name, About Field
	Visibility  []Choice
	Errors      []FieldError
	Version     int64
	Action      string
	Submit      string
	Conflict    bool
	TooMany     bool
	Approves    bool // a new group waits for an administrator
}

func readGroupForm(r *http.Request) (name, about, vis string, errs map[string]string) {
	errs = map[string]string{}
	name, okName := text(r, "name", groups.MaxName)
	about = r.PostFormValue("about")
	vis = r.PostFormValue("visibility")
	switch {
	case !okName:
		errs["name"] = "That name is too long or has characters we can't use."
	case name == "":
		errs["name"] = "Give the group a name."
	}
	if !multiline(about, groups.MaxAbout) {
		errs["about"] = "Keep it under 2,000 characters."
	}
	if !policy.ValidVisibility(vis) {
		errs["visibility"] = "Choose who can see it."
		vis = policy.Church
	}
	if len(errs) == 0 {
		errs = nil
	}
	return name, trimLines(about), vis, errs
}

func (a *App) groupCreator(w http.ResponseWriter, r *http.Request) (pageFacts, bool) {
	f, ok := a.signedIn(w, r, nil)
	if ok && !policy.CanCreateGroup(f.session.Person.Policy()) {
		a.notFound(w, r)
		return f, false
	}
	return f, ok
}

func (a *App) getNewGroup(w http.ResponseWriter, r *http.Request) {
	f, ok := a.groupCreator(w, r)
	if !ok {
		return
	}
	f.Data = a.newGroupForm(f.session.Person.Policy(), "", "", "", nil)
	a.render(w, r, http.StatusOK, "group_form", "", f.page)
}

// newGroupForm is the form to start a group: a member's waits for an
// administrator, and an administrator's needs no approval.
func (a *App) newGroupForm(p *policy.Person, name, about, vis string, errs map[string]string) groupFormData {
	d := a.groupForm(name, about, vis, errs)
	d.Action, d.Submit, d.Approves = "/groups/new", "Start the group", policy.NewGroupStatus(p) == policy.GroupPending
	return d
}

func (a *App) postNewGroup(w http.ResponseWriter, r *http.Request) {
	f, ok := a.groupCreator(w, r)
	if !ok {
		return
	}
	name, about, vis, errs := readGroupForm(r)
	if errs != nil {
		f.Data = a.newGroupForm(f.session.Person.Policy(), name, about, vis, errs)
		a.render(w, r, http.StatusUnprocessableEntity, "group_form", "", f.page)
		return
	}
	if !a.limits.newGroups.Allow(f.session.Person.UID) {
		d := a.newGroupForm(f.session.Person.Policy(), name, about, vis, nil)
		d.TooMany = true
		f.Data = d
		a.render(w, r, http.StatusTooManyRequests, "group_form", "", f.page)
		return
	}
	c := &groups.Create{Name: name, About: about, Visibility: vis}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), c)
	if errors.Is(err, groups.ErrTooManyWaiting) {
		d := a.newGroupForm(f.session.Person.Policy(), name, about, vis, nil)
		d.TooMany = true
		f.Data = d
		a.render(w, r, http.StatusTooManyRequests, "group_form", "", f.page)
		return
	}
	if errors.Is(err, write.ErrSignedOut) {
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
		return
	}
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	done := "created"
	if !policy.IsAdmin(f.session.Person.Policy()) {
		done = "waiting"
	}
	http.Redirect(w, r, "/groups/"+c.UID+"?done="+done, http.StatusSeeOther)
}

func (a *App) getGroup(w http.ResponseWriter, r *http.Request) {
	a.showGroup(w, r, "")
}

type reactivationView struct {
	Problem, Token, Zone string
	Dates                []impact
}

func (view *reactivationView) load(r *http.Request, q *sql.Tx, f *groupFacts, now time.Time) error {
	v, err := rooms.ReactivationPreview(r.Context(), q, f.viewer(), f.group.ID, now)
	if err != nil {
		return err
	}
	if err := v.Alternatives(r.Context(), q, f.viewer()); err != nil {
		return err
	}
	loc := churchZone(f.pageFacts)
	view.Token, view.Zone = v.Token, loc.String()
	for _, m := range v.Missing {
		row := impact{Started: m.Started, Title: m.Title, When: span(m.Start, m.End, loc, now), Answers: m.Replies, Immediate: m.Immediate, Pending: m.Pending}
		if m.Immediate {
			key := "resolve-" + m.UID
			row.Replacement = Select{
				ID: key, Name: key, Label: "Choose a room or cancel this date",
				SharedHintID: key + "-date", Options: []Option{{Label: "Choose an action"}},
			}
			for _, room := range m.Options {
				row.Replacement.Options = append(row.Replacement.Options, Option{Value: room.UID, Label: roomLabel(room), Selected: v.Token == r.PostForm.Get("confirm") && r.PostForm.Get(key) == room.UID})
			}
			row.Replacement.Options = append(row.Replacement.Options, Option{Value: "cancel", Label: "Cancel this date and notify attendees"})
		}
		view.Dates = append(view.Dates, row)
	}
	return nil
}

func (a *App) showGroup(w http.ResponseWriter, r *http.Request, problem string) {
	var leaders []string
	recheck := reactivationView{Problem: problem}
	var leaderCount, members int
	var coming []events.Listed
	var standing, signed int
	var news newsBlock
	now := a.clock.Now()
	f, ok := a.loadGroup(w, r, func(q *sql.Tx, f *groupFacts) error {
		var err error
		if news, err = a.newsFor(r.Context(), q, f.pageFacts, announce.Audience{Kind: policy.AudienceGroup, GroupID: f.group.ID}, f.group.UID, "Write to the group"); err != nil {
			return err
		}
		if policy.DecideGroupStatus(f.viewer(), f.rel, f.group.Status, policy.GroupActive) == policy.GroupStatusUnarchive {
			if err := recheck.load(r, q, f, now); err != nil {
				return err
			}
		}
		if policy.CanDeleteGroup(f.viewer(), f.group.Policy()) {
			list, err := answers.GroupAudience(r.Context(), q, f.group.ID, now, f.session.Person.ID)
			if err != nil {
				return err
			}
			signed = len(list)
		}
		if leaders, err = groups.Leaders(r.Context(), q, f.group.ID); err != nil {
			return err
		}
		times := findTimes(f.filter.day, f.filter.part, now.In(viewerZone(f.pageFacts)))
		if coming, err = events.Upcoming(r.Context(), q, f.listViewer(), events.Filter{GroupID: f.group.ID, Times: times}, now, groupDates); err != nil {
			return err
		}
		if err = q.QueryRowContext(r.Context(), `SELECT count(*) FROM active_memberships WHERE group_id = ?`, f.group.ID).Scan(&members); err != nil {
			return err
		}
		if f.session != nil && f.rel.Member() {
			if standing, err = answers.StandingOnGroup(r.Context(), q, f.group.ID, f.session.Person.ID, now); err != nil {
				return err
			}
		}
		leaderCount, err = groups.LeaderCount(r.Context(), q, f.group.ID)
		return err
	})
	if !ok {
		return
	}
	p, g := f.viewer(), f.group.Policy()
	// Leaving says first how many dates it takes the person off.
	leaveText := "You can join again any time."
	switch {
	case standing == 1:
		leaveText = "You've answered 1 date of this group that's still to come. Leaving takes you off it. You can join again any time."
	case standing > 1:
		leaveText = "You've answered " + strconv.Itoa(standing) + " dates of this group that are still to come. Leaving takes you off them. You can join again any time."
	}
	loc := viewerZone(f.pageFacts)
	dates := dateItems(coming, loc, now, true)
	for i, c := range coming {
		dates[i].Place = c.Place
		dates[i].When += zoneNote(c.Zone, loc)
	}
	intro, more := invitationText(f.group.About)
	var hosts People
	if len(leaders) > 0 {
		hosts = peopleOf(leaders, "Led by "+strings.Join(leaders, ", "))
	}
	d := struct {
		Group                          groups.Group
		Visibility                     string
		Leaders                        People
		Intro, More, Schedule, Match   string
		Status                         string
		CanJoin, CanLeave, CanManage   bool
		Recheck                        reactivationView
		CanArchive, CanUnarchive       bool
		CanDelete, Waiting, Archived   bool
		HasAccount, Member, LastLeader bool
		CanSeeMembers                  bool
		Members                        int
		Delete, Leave, Archive         Dialog
		Reason                         string
		Coming                         []dateItem
		CanSchedule                    bool
		News                           newsBlock
		Cover                          string
	}{
		News:   news,
		Cover:  coverFor(f.group.Name),
		Coming: dates, Intro: intro, More: more, Schedule: f.filter.suffix(), Match: f.filter.label(),
		CanSchedule: policy.CanScheduleEvent(p, g, f.rel),
		Group:       f.group, Visibility: visibilityLabels[f.group.Visibility], Leaders: hosts,
		Status:     groupStatuses[r.URL.Query().Get("done")],
		CanJoin:    policy.CanJoinGroup(p, g, f.rel) && !f.rel.Member(),
		CanLeave:   policy.CanLeaveGroup(f.rel, leaderCount),
		LastLeader: f.rel.Leader() && leaderCount == 1,
		CanManage:  policy.CanManageGroup(p, g, f.rel),
		CanArchive: policy.DecideGroupStatus(p, f.rel, f.group.Status, policy.GroupArchived) == policy.GroupStatusArchive,
		Recheck:    recheck, CanUnarchive: policy.DecideGroupStatus(p, f.rel, f.group.Status, policy.GroupActive) == policy.GroupStatusUnarchive,
		CanDelete: policy.CanDeleteGroup(p, g),
		Waiting:   f.group.Status == policy.GroupPending,
		Archived:  f.group.Status == policy.GroupArchived,
		Member:    f.rel.Member(), HasAccount: f.session != nil,
		CanSeeMembers: policy.CanSeeRoster(p, g, f.rel),
		Members:       members,
		Reason:        policy.GroupReasons[f.group.DecisionReason],
		Archive:       Dialog{ID: "archive-group", OpenLabel: "Archive the group", OpenKind: "secondary", Title: "Archive " + f.group.Name + "?", Text: "This will release future room bookings and holds. If the group becomes active again, we’ll check which rooms are still available.", CancelLabel: "Keep active", ConfirmLabel: "Archive the group", ConfirmKind: "danger", Action: "/groups/" + f.group.UID + "/archive", CSRF: a.csrfToken(r), Hidden: []Hidden{{Name: "release", Value: "yes"}}},
		Leave: Dialog{ID: "leave-group", OpenLabel: "Leave the group", OpenKind: "secondary",
			Title: "Leave " + f.group.Name + "?", Text: leaveText, CancelLabel: "Stay", ConfirmLabel: "Leave", ConfirmKind: "primary",
			Action: "/groups/" + f.group.UID + "/leave", CSRF: a.csrfToken(r)},
		Delete: Dialog{ID: "delete-group", OpenLabel: "Delete the group", OpenKind: "danger-outline",
			Title: "Delete " + f.group.Name + "?", Text: "Its members will be told. " + signedTold(signed) + " This cannot be undone.",
			CancelLabel: "Keep it", ConfirmLabel: "Delete", ConfirmKind: "danger",
			Action: "/groups/" + f.group.UID + "/delete", CSRF: a.csrfToken(r)},
	}
	if policy.CanSeeGroup(nil, g, policy.NoMembership) {
		f.OG = &ogMeta{Title: f.group.Name, Description: ogSnippet(f.group.About), URL: a.origin + "/groups/" + f.group.UID, Image: a.coverURL(d.Cover)}
	}
	f.Data = d
	status := http.StatusOK
	if problem != "" {
		status = http.StatusUnprocessableEntity
	}
	a.render(w, r, status, "group", "", f.page)
}

func (a *App) getEditGroup(w http.ResponseWriter, r *http.Request) {
	f, ok := a.loadGroup(w, r, nil)
	if !ok {
		return
	}
	if !policy.CanManageGroup(f.viewer(), f.group.Policy(), f.rel) {
		a.notFound(w, r)
		return
	}
	d := a.groupForm(f.group.Name, f.group.About, f.group.Visibility, nil)
	d.Action, d.Submit, d.Version = "/groups/"+f.group.UID+"/edit", "Save", f.group.Version
	f.Data = d
	a.render(w, r, http.StatusOK, "group_form", "", f.page)
}

// postEditGroup saves the form. Making the group more private first asks for a
// confirmation that says nobody is removed.
func (a *App) postEditGroup(w http.ResponseWriter, r *http.Request) {
	f, ok := a.loadGroup(w, r, nil)
	if !ok {
		return
	}
	if !policy.CanManageGroup(f.viewer(), f.group.Policy(), f.rel) {
		a.notFound(w, r)
		return
	}
	name, about, vis, errs := readGroupForm(r)
	version, _ := strconv.ParseInt(r.PostFormValue("version"), 10, 64)
	show := func(status int, d groupFormData) {
		d.Action, d.Submit = "/groups/"+f.group.UID+"/edit", "Save"
		f.Data = d
		a.render(w, r, status, "group_form", "", f.page)
	}
	if errs != nil {
		d := a.groupForm(name, about, vis, errs)
		d.Version = version
		show(http.StatusUnprocessableEntity, d)
		return
	}
	if policy.MorePrivate(f.group.Visibility, vis) && r.PostFormValue("confirmed") != "yes" {
		f.Data = struct {
			Group                   groups.Group
			Name, About, Visibility string
			Version                 int64
			From, To, ToHint        string
		}{f.group, name, about, vis, version, visibilityLabels[f.group.Visibility], visibilityLabels[vis], visibilityHints[vis]}
		a.render(w, r, http.StatusOK, "group_private", "", f.page)
		return
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))),
		groups.Edit{UID: f.group.UID, Name: name, About: about, Visibility: vis, Version: version})
	switch {
	case errors.Is(err, write.ErrConflict):
		// Someone else saved first: show what the group says now.
		d := a.groupForm(f.group.Name, f.group.About, f.group.Visibility, nil)
		d.Version, d.Conflict = f.group.Version, true
		show(http.StatusConflict, d)
		return
	case errors.Is(err, write.ErrNotAllowed):
		a.notFound(w, r)
		return
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
		return
	case err != nil:
		a.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/groups/"+f.group.UID+"?done=saved", http.StatusSeeOther)
}

func (a *App) postJoin(w http.ResponseWriter, r *http.Request) {
	a.runGroup(w, r, groups.Join{UID: r.PathValue("uid")}, "joined")
}

func (a *App) postLeave(w http.ResponseWriter, r *http.Request) {
	a.runGroup(w, r, groups.Leave{UID: r.PathValue("uid")}, "left")
}

func (a *App) postArchive(w http.ResponseWriter, r *http.Request) {
	a.runGroup(w, r, groups.Archive{UID: r.PathValue("uid"), Release: r.PostFormValue("release") == "yes"}, "archived")
}

func (a *App) postUnarchive(w http.ResponseWriter, r *http.Request) {
	cmd := events.ReactivateGroup{UID: r.PathValue("uid"), Confirm: r.PostFormValue("confirm"), Decisions: map[string]string{}}
	for key := range r.PostForm {
		if uid, ok := strings.CutPrefix(key, "resolve-"); ok {
			cmd.Decisions[uid] = r.PostForm.Get(key)
		}
	}
	a.runGroup(w, r, cmd, "unarchived")
}

func (a *App) postDeleteGroup(w http.ResponseWriter, r *http.Request) {
	f, ok := a.loadGroup(w, r, nil)
	if !ok {
		return
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), groups.Delete{UID: f.group.UID})
	switch {
	case errors.Is(err, write.ErrNotAllowed), errors.Is(err, write.ErrSignedOut):
		a.notFound(w, r)
		return
	case err != nil:
		a.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/groups?deleted=1", http.StatusSeeOther)
}

// The admin's list of groups waiting for approval.

func (a *App) getAdminGroups(w http.ResponseWriter, r *http.Request) {
	var list []groups.Listed
	f, ok := a.adminPage(w, r, func(q *sql.Tx, f *pageFacts) error {
		var err error
		list, err = groups.Waiting(r.Context(), q)
		return err
	})
	if !ok {
		return
	}
	type row struct {
		groups.Listed
		Reasons     []Choice
		Note        Field
		ApproveNote Field
	}
	var rows []row
	for _, g := range list {
		rr := row{Listed: g, Note: Field{ID: "note-" + g.UID, Name: "note", Label: "A note to the leaders",
			Hint: "Needed for \"Another reason\", optional otherwise. Shown to the group's leaders and kept in the church's records.", MaxLength: groups.MaxNote},
			ApproveNote: Field{ID: "approve-note-" + g.UID, Name: "note", Label: "A welcome note to the leaders (optional)",
				Hint: "Shown to the group's leaders and kept in the church's records.", MaxLength: groups.MaxNote}}
		for _, k := range []string{"similar", "detail", "office", "other"} {
			label := policy.GroupReasons[k]
			if k == "other" {
				label = "Another reason (write it in the note)"
			}
			rr.Reasons = append(rr.Reasons, Choice{ID: "reason-" + k + "-" + g.UID, Name: "reason", Type: "radio", Value: k, Label: label})
		}
		rows = append(rows, rr)
	}
	f.Data = struct {
		Groups []row
		Status string
	}{rows, map[string]string{
		"approved": "Approved. Its leaders have been told.",
		"rejected": "Turned down. Its leaders have been told why.",
		"gone":     "That group was already decided, so nothing changed.",
		"reason":   "Choose a reason, or write a note for \"Another reason\".",
		"note":     "Keep the note under 500 characters.",
	}[r.URL.Query().Get("done")]}
	a.render(w, r, http.StatusOK, "admin_groups", "", f.page)
}

func (a *App) postDecideGroup(approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := a.adminPage(w, r, nil); !ok {
			return
		}
		reason := r.PostFormValue("reason")
		raw := r.PostFormValue("note")
		note := trimLines(raw)
		if !multiline(raw, groups.MaxNote) {
			http.Redirect(w, r, "/admin/groups?done=note", http.StatusSeeOther)
			return
		}
		if _, known := policy.GroupReasons[reason]; !approve && (!known || (reason == "other" && note == "")) {
			http.Redirect(w, r, "/admin/groups?done=reason", http.StatusSeeOther)
			return
		}
		if approve {
			reason = ""
		}
		err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))),
			groups.Decide{UID: r.PathValue("uid"), Approve: approve, Reason: reason, Note: note})
		done := map[bool]string{true: "approved", false: "rejected"}[approve]
		switch {
		case errors.Is(err, write.ErrNotAllowed):
			done = "gone"
		case errors.Is(err, write.ErrSignedOut):
			http.Redirect(w, r, "/signin", http.StatusSeeOther)
			return
		case err != nil:
			a.serverError(w, r, err)
			return
		}
		http.Redirect(w, r, "/admin/groups?done="+done, http.StatusSeeOther)
	}
}

// signedTold says how many people outside the group signed up to its dates a
// delete tells. The number is shown, not bound to the press.
func signedTold(n int) string {
	switch n {
	case 0:
		return "No one else will be told."
	case 1:
		return "So will 1 other person signed up to its dates."
	}
	return "So will " + strconv.Itoa(n) + " other people signed up to its dates."
}
