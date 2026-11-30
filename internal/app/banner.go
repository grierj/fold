package app

import (
	"hash/fnv"
	"strconv"
	"strings"
	"time"
)

// Made banners and date medallions (docs/UI-PLAN.md). A banner is derived
// only from a server-made UID, so it needs no storage, no upload and no
// moderation, and erasing a person never touches it.

func bannerFor(uid string) Banner {
	if uid == "" {
		return Banner{Hue: 0, Pattern: 1, Small: true}
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(uid))
	n := h.Sum32()
	return Banner{Hue: int(n % 6), Pattern: int(n / 6 % 3), Small: true}
}

func heroBanner(uid string) Banner {
	b := bannerFor(uid)
	b.Small = false
	return b
}

// medalFor words one start time as a calendar block, in the viewer's zone.
// Tonight/Today/Tomorrow are judged against now on the same clock.
func medalFor(start, now time.Time) Medal {
	m := Medal{
		Weekday: start.Format("Mon"),
		Num:     strconv.Itoa(start.Day()),
		Month:   start.Format("Jan"),
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	day := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, start.Location())
	switch {
	case day.Equal(today) && start.Hour() >= 17:
		m.Note = "Tonight"
	case day.Equal(today):
		m.Note = "Today"
	case day.Equal(today.AddDate(0, 0, 1)):
		m.Note = "Tomorrow"
	}
	return m
}

// initialsOf is up to two letters from a public name, for an avatar. The
// full name is always beside it in words; initials alone identify nobody.
func initialsOf(name string) string {
	parts := strings.Fields(name)
	if len(parts) == 0 {
		return "?"
	}
	out := ""
	for _, p := range parts[:min(2, len(parts))] {
		for _, r := range p {
			out += strings.ToUpper(string(r))
			break
		}
	}
	return out
}

func peopleOf(names []string, words string) People {
	p := People{Words: words}
	for i, n := range names {
		if i >= 5 {
			break
		}
		p.Initials = append(p.Initials, Avatar{Initials: initialsOf(n), Hue: i % 6, Name: n})
	}
	return p
}
