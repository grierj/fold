package app

import (
	"hash/fnv"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// medalFor words one start time as a calendar block, in the viewer's zone.
// Tonight/Today/Tomorrow are judged against now on the same clock.
func medalFor(start, now time.Time) Medal {
	now = now.In(start.Location())
	m := Medal{
		Weekday: start.Format("Mon"),
		Num:     strconv.Itoa(start.Day()),
		Month:   start.Format("Jan"),
		Day:     dayWords(start, now),
	}
	if start.Year() != now.Year() {
		m.Year = start.Format("2006")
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

// coverFor uses only the visible group name or event title. A group keeps
// its artwork as meetings change, and a public date can have a private host.
func coverFor(title string) string {
	words := strings.FieldsFunc(strings.ToLower(title), func(r rune) bool { return !unicode.IsLetter(r) })
	// The first theme wins, e.g. "Game night and chili supper".
	for _, word := range words {
		switch word {
		case "game", "games", "boardgames":
			return "covers/games.png"
		case "choir", "music", "singing", "concert", "cantata":
			return "covers/music.png"
		case "study", "book", "books", "scripture", "reading":
			return "covers/study.png"
		case "breakfast", "brunch", "lunch", "luncheon", "supper", "dinner", "meal", "meals", "potluck":
			return "covers/meal.png"
		case "pantry", "volunteer", "volunteers", "volunteering", "donation", "donations", "outreach":
			return "covers/volunteer.png"
		case "outdoors", "outdoor", "hike", "hikes", "hiking", "hiker", "hikers", "camping", "campout", "picnic", "picnics", "park", "trail", "trails":
			return "covers/outdoors.png"
		}
	}
	// Keep the design through changes in capitalization, punctuation or
	// the generic suffix "Group".
	neutral := [...]string{"covers/quilt.png", "covers/arches.png", "covers/gathering.png"}
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.TrimSuffix(strings.Join(words, " "), " group")))
	return neutral[h.Sum32()%uint32(len(neutral))]
}

func (a *App) coverURL(cover string) string {
	return a.origin + "/static/" + cover + "?v=" + a.tmpl.assets[cover]
}
