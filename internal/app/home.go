package app

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	"fold/internal/announce"
	"fold/internal/db"
	"fold/internal/events"
	"fold/internal/groups"
	"fold/internal/policy"
)

// home greets a signed-in person and leads with what is coming up for them:
// their next dates from the calendar's Just mine, and their groups, or a few
// groups meeting soon when they are in none. A visitor sees the church's public
// events and groups; a guest, their RSVPs. Before setup it sends the visitor to
// setup.
func (a *App) home(w http.ResponseWriter, r *http.Request) {
	now := a.clock.Now()
	var f pageFacts
	var list []groups.Listed
	var rsvps []events.Listed
	var public []events.CalDate
	var agenda homeAgenda
	var news newsBlock
	var soon []events.SoonGroup
	err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
		var err error
		if f, err = a.load(r.Context(), r, q); err != nil {
			return err
		}
		switch {
		case f.guest != nil:
			// A date since made private drops out of a guest's list.
			rsvps, err = events.Upcoming(r.Context(), q, events.Viewer{}, events.Filter{Answerer: f.guest.Person.ID}, now, 50)
			return err
		case f.session == nil:
			public, err = events.Calendar(r.Context(), q, events.Scope{}, now.Add(-events.MaxMinutes*time.Minute), now.AddDate(1, 0, 0), now, now, 4)
			if err != nil {
				return err
			}
			list, err = groups.Directory(r.Context(), q, groups.Viewer{}, groups.Find{}, now, 12)
			return err
		}
		if agenda, err = plansFor(r.Context(), q, f, now); err != nil {
			return err
		}
		if news, err = homeNews(r.Context(), q, f, now); err != nil {
			return err
		}
		if list, err = groups.Mine(r.Context(), q, groups.Viewer(listViewer(f)), now); err != nil || len(list) > 0 {
			return err
		}
		soon, err = events.JoinableSoon(r.Context(), q, listViewer(f), now, 3)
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
	status := ""
	if r.URL.Query().Get("welcome") == "1" && f.Viewer != nil {
		status = "You're signed in."
	}
	if r.URL.Query().Get("done") == "event-deleted" && f.Viewer != nil {
		status = "The event is deleted."
	}
	loc := viewerZone(f)
	var rows []calRow
	for _, c := range public {
		row := calendarRow(c, false, loc, now)
		row.When = span(c.StartsAt, c.EndsAt, loc, now) + zoneNote(c.Zone, loc)
		rows = append(rows, row)
	}
	var meeting []soonGroup
	for _, g := range soon {
		meeting = append(meeting, soonGroup{UID: g.UID, Name: g.Name, Next: meetingWords(g.Next, g.Zone, loc, now), Banner: bannerFor(g.UID)})
	}
	f.Data = struct {
		Status          string
		Greeting, Today string
		Agenda          homeAgenda
		News            newsBlock
		CanSubscribe    bool
		Groups          []groupItem
		Guest           bool
		RSVPs           []dateItem
		Coming          []calRow
		Soon            []soonGroup
	}{
		Status: status, Greeting: greeting(now.In(loc)), Today: longDay(now.In(loc)),
		Agenda: agenda, News: news, CanSubscribe: policy.CanHaveFeed(viewerFacts(f.session)),
		Groups: groupItems(list, loc, now), Guest: f.guest != nil,
		RSVPs: dateItems(rsvps, churchZone(f), now, true), Coming: rows, Soon: meeting,
	}
	a.render(w, r, http.StatusOK, "home", "", f.page)
}

type soonGroup struct {
	UID, Name, Next string
	Banner          Banner
}

func greeting(t time.Time) string {
	switch {
	case t.Hour() < 12:
		return "Good morning"
	case t.Hour() < 17:
		return "Good afternoon"
	}
	return "Good evening"
}

type homeAgenda struct {
	First       *homeDate
	Week, Later []homeDate
}

type homeDate struct {
	calRow
	Day, Change, Note string
	Cover             string // only for the first plan
}

// Lead with the first Going on the nearest day that has plans, then
// keep the rest in calendar order. Count an overnight event as happening today.
func homeDates(ctx context.Context, q db.Querier, f pageFacts, now time.Time) ([]events.CalDate, error) {
	const places = 4
	scope := events.Scope{Viewer: listViewer(f), Answerer: f.session.Person.ID, JustMine: true}
	from := now.Add(-events.MaxMinutes * time.Minute)
	list, err := events.Calendar(ctx, q, scope, from, now.AddDate(1, 0, 0), now, now, places)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	first := list[0].StartsAt
	if first.Before(now) {
		first = now
	}
	end := dayOf(first.In(viewerZone(f)), 1)
	// On a busy day the commitment may be behind four earlier invitations.
	if len(list) == places && list[0].Answer != policy.AnswerGoing && list[places-1].StartsAt.Before(end) {
		list, err = events.Calendar(ctx, q, scope, from, end, now, now, calendarRows)
		if err != nil {
			return nil, err
		}
	}
	for i, c := range list {
		if !c.StartsAt.Before(end) {
			break
		}
		if c.Answer == policy.AnswerGoing {
			copy(list[1:i+1], list[:i])
			list[0] = c
			break
		}
	}
	return list[:min(len(list), places)], nil
}

func plansFor(ctx context.Context, q db.Querier, f pageFacts, now time.Time) (homeAgenda, error) {
	var agenda homeAgenda
	list, err := homeDates(ctx, q, f, now)
	if err != nil {
		return agenda, err
	}
	loc := viewerZone(f)
	today := now.In(loc)
	weekEnd := dayOf(today, 7)
	for i, c := range list {
		d := homeDate{calRow: calendarRow(c, true, loc, now), Note: c.Note, Change: homeChange(c)}
		d.When += zoneNote(c.Zone, loc)
		start := c.StartsAt.In(loc)
		day := dayWords(start, now)
		if i == 0 {
			switch {
			case !start.After(now):
				d.When = "In progress · " + day + ", " + d.When
			case d.Medal.Note != "":
				d.When = d.Medal.Note + " · " + d.When
			default:
				d.When = day + ", " + d.When
			}
			d.Cover = eventCover(d.Title)
			agenda.First = &d
			continue
		}
		// The medallion repeats the day visually but has no year.
		if start.Year() == today.Year() {
			d.Day = day
		} else {
			d.When = day + ", " + d.When
		}
		if start.Before(weekEnd) {
			agenda.Week = append(agenda.Week, d)
		} else {
			agenda.Later = append(agenda.Later, d)
		}
	}
	return agenda, nil
}

func homeChange(c events.CalDate) string {
	switch {
	case c.CustomTime && c.HasPlaceOverride:
		return "Time and place changed"
	case c.CustomTime:
		return "Time changed"
	case c.HasPlaceOverride:
		return "Place changed"
	case c.Moved:
		return "Moved for the clocks changing"
	case c.Note != "":
		return "Note for this date"
	}
	return ""
}

func homeNews(ctx context.Context, q db.Querier, f pageFacts, now time.Time) (newsBlock, error) {
	var news newsBlock
	messages, err := announce.Received(ctx, q, f.session.Person, now.AddDate(0, 0, -30), now, 3)
	if err != nil {
		return news, err
	}
	for _, m := range messages {
		name, err := announce.Name(ctx, q, m.Audience, f.Church)
		if err != nil {
			return news, err
		}
		news.Items = append(news.Items, newsItem{UID: m.UID, Subject: m.Subject, When: name + " · " + dayWords(m.SentAt.In(viewerZone(f)), now)})
	}
	return news, nil
}
