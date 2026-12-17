// Package rooms manages the church's physical spaces.
package rooms

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"fold/internal/db"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/write"
)

type Room struct {
	UID, Name, Features       string
	Capacity, Setup, Teardown int
	Hidden, Approval, Retired bool
	Version                   int64
}

type Catalog struct {
	Rooms     []Room
	Features  []string
	CanImport bool
}

func (c Catalog) Find(uid string) (Room, bool) {
	for _, r := range c.Rooms {
		if r.UID == uid {
			return r, true
		}
	}
	return Room{}, false
}

// Feature labels are shared by name. Keep a single spelling when a custom
// feature is entered again, including within one CSV file.
func mergeFeatures(known map[string]string, raw string) string {
	var names []string
	for _, part := range strings.Split(raw, ";") {
		name := strings.TrimSpace(part)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if first, ok := known[key]; ok {
			name = first
		} else {
			known[key] = name
		}
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return strings.Join(names, "; ")
}

func featureNames(labels []string) map[string]string {
	names := make(map[string]string, len(labels))
	for _, s := range labels {
		names[strings.ToLower(s)] = s
	}
	return names
}

func Load(ctx context.Context, q db.Querier, p *policy.Person) (Catalog, error) {
	if !policy.CanManageRooms(p) {
		return Catalog{}, write.ErrNotAllowed
	}
	var c Catalog
	features := featureNames([]string{"Built-in AV", "Kitchen", "Piano", "Projector", "Whiteboard"})
	if err := q.QueryRowContext(ctx, "SELECT NOT EXISTS (SELECT 1 FROM rooms)").Scan(&c.CanImport); err != nil {
		return Catalog{}, err
	}
	rows, err := q.QueryContext(ctx, `SELECT uid, name, capacity, features, hidden, approval, setup_minutes, teardown_minutes, version
		FROM rooms WHERE retired = 0 ORDER BY name COLLATE NOCASE`)
	if err != nil {
		return Catalog{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var r Room
		if err := rows.Scan(&r.UID, &r.Name, &r.Capacity, &r.Features, &r.Hidden, &r.Approval, &r.Setup, &r.Teardown, &r.Version); err != nil {
			return Catalog{}, err
		}
		mergeFeatures(features, r.Features)
		c.Rooms = append(c.Rooms, r)
	}
	c.Features = slices.Sorted(maps.Values(features))
	return c, rows.Err()
}

const (
	MaxName     = 100
	MaxFeatures = 500
)

func Line(s string, limit int) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= limit && !strings.ContainsFunc(s, func(c rune) bool { return unicode.IsControl(c) || c == '\u2028' || c == '\u2029' })
}

// ValidFeatures checks both the submitted text and the spacing used for storage.
func ValidFeatures(raw string) bool {
	return Line(raw, MaxFeatures) && Line(mergeFeatures(map[string]string{}, raw), MaxFeatures)
}

var ErrDuplicate = errors.New("room name already in use")

type Save struct {
	Rooms  []Room
	Import bool
}

func (s Save) Action() string {
	if s.Import {
		return "room.import"
	}
	if len(s.Rooms) == 1 && s.Rooms[0].UID != "" {
		return "room.edit"
	}
	return "room.create"
}

func (s Save) Apply(tx *write.Tx) error {
	if tx.Actor.Person == nil || len(s.Rooms) == 0 || (!s.Import && len(s.Rooms) != 1) {
		return write.ErrNotAllowed
	}
	c, err := Load(tx.Context(), tx, tx.Actor.Person.Policy())
	if err != nil {
		return err
	}
	if s.Import && !c.CanImport {
		return write.ErrNotAllowed
	}
	features := featureNames(c.Features)
	names := map[string]string{}
	for _, r := range c.Rooms {
		names[strings.ToLower(r.Name)] = r.UID
	}
	for _, r := range s.Rooms {
		r.Name = strings.TrimSpace(r.Name)
		if r.Name == "" || !Line(r.Name, MaxName) || r.Capacity < 1 || !policy.ValidSeats(r.Capacity) ||
			!validMinutes(r.Setup) || !validMinutes(r.Teardown) || !Line(r.Features, MaxFeatures) {
			return write.ErrNotAllowed
		}
		key := strings.ToLower(r.Name)
		if id, exists := names[key]; exists && (r.UID == "" || id != r.UID) {
			return ErrDuplicate
		}
		r.Features = mergeFeatures(features, r.Features)
		if !Line(r.Features, MaxFeatures) {
			return write.ErrNotAllowed
		}
		if r.UID == "" {
			r.UID = people.NewUID()
			_, err = tx.Exec(`INSERT INTO rooms(uid, name, capacity, features, hidden, approval, setup_minutes, teardown_minutes)
				VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
				r.UID, r.Name, r.Capacity, r.Features, r.Hidden, r.Approval, r.Setup, r.Teardown)
		} else {
			old, found := c.Find(r.UID)
			if s.Import || !found {
				return write.ErrNotAllowed
			}
			if old.Version != r.Version {
				return write.ErrConflict
			}
			if old == r {
				return write.ErrNothing
			}
			if old.Name != r.Name {
				if err := rename(tx, old, r); err != nil {
					return err
				}
			}
			if old.Capacity != r.Capacity {
				if err := resize(tx, r, old.Capacity); err != nil {
					return err
				}
			}
			_, err = tx.Exec(`UPDATE rooms SET name=?, capacity=?, features=?, hidden=?, approval=?,
				setup_minutes=?, teardown_minutes=?, version=version+1 WHERE uid=?`,
				r.Name, r.Capacity, r.Features, r.Hidden, r.Approval, r.Setup, r.Teardown, r.UID)
		}
		if err != nil {
			return err
		}
		names[key] = r.UID
		tx.Subject(r.UID)
	}
	tx.Detail("rooms", strconv.Itoa(len(s.Rooms)))
	return nil
}

type Retire struct {
	UID     string
	Version int64
}

func (Retire) Action() string { return "room.retire" }
func (r Retire) Apply(tx *write.Tx) error {
	if p := tx.Actor.Person; p == nil || !policy.CanManageRooms(p.Policy()) {
		return write.ErrNotAllowed
	}
	var busy bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM room_slots WHERE room_uid=? AND busy_until>? AND kind<>'closed')", r.UID, tx.Now.Unix()).Scan(&busy); err != nil {
		return err
	}
	if busy {
		return ErrOccupied
	}
	n, err := tx.ExecCount("UPDATE rooms SET retired=1,version=version+1 WHERE uid=? AND version=? AND retired=0", r.UID, r.Version)
	if err != nil {
		return err
	}
	if n == 0 {
		return write.ErrConflict
	}
	tx.Subject(r.UID)
	return nil
}

// Rename updates invitations and feeds atomically. A past occurrence keeps
// the name people saw at the time, even if it used the series default.
func rename(tx *write.Tx, old, next Room) error {
	if _, err := tx.Exec(`UPDATE dates SET place_override=? WHERE starts_at<=? AND place_override IS NULL AND event_id IN (SELECT id FROM events WHERE room_uid=?)`, old.Name, tx.Now.Unix(), old.UID); err != nil {
		return err
	}
	if _, err := tx.Exec("UPDATE events SET place=?,version=version+1,updated_at=? WHERE room_uid=?", next.Name, tx.Now.Unix(), old.UID); err != nil {
		return err
	}
	uids, err := db.Column[string](tx.Query(`UPDATE dates SET place_override=CASE WHEN place_override IS NOT NULL THEN ? END, sequence=sequence+1,updated_at=? WHERE starts_at>? AND room_uid=? RETURNING uid`, next.Name, tx.Now.Unix(), tx.Now.Unix(), old.UID))
	if err != nil {
		return err
	}
	for _, uid := range uids {
		tx.Notify("date:" + uid)
	}
	return nil
}
