package export

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"fold/internal/keys"
	"fold/internal/policy"
)

// Store keeps the church's data sealed in DATA_DIR/exports until its
// download or policy.ExportKept. That is outside DATA_DIR/backups, and a
// backup copies the database alone, so no backup holds it. A file is named
// for the admin who asked, by their random id, and when it was ready, so
// its age never rests on the disk's clock.
type Store struct {
	Dir  string
	Keys *keys.Keys
}

func NewStore(dataDir string, k *keys.Keys) Store {
	return Store{Dir: filepath.Join(dataDir, "exports"), Keys: k}
}

func (s Store) path(owner string, ready time.Time) string {
	return filepath.Join(s.Dir, owner+"-"+strconv.FormatInt(ready.Unix(), 10)+".sealed")
}

// readyOf reads when a file was ready from its name.
func readyOf(name string) (time.Time, bool) {
	base, ok := strings.CutSuffix(name, ".sealed")
	i := strings.LastIndexByte(base, '-')
	n, err := strconv.ParseInt(base[i+1:], 10, 64)
	return time.Unix(n, 0), ok && i > 0 && err == nil
}

func (s Store) owned(owner string) []string {
	if owner == "" || strings.ContainsAny(owner, `/\*?[-.`) {
		return nil
	}
	paths, _ := filepath.Glob(filepath.Join(s.Dir, owner+"-*.sealed"))
	return paths
}

// Remove deletes whatever waits for the admin.
func (s Store) Remove(owner string) {
	for _, p := range s.owned(owner) {
		os.Remove(p)
	}
}

// Clear deletes every export waiting: erasing a person, since any may hold
// them.
func (s Store) Clear() {
	entries, _ := os.ReadDir(s.Dir)
	for _, e := range entries {
		os.Remove(filepath.Join(s.Dir, e.Name()))
	}
}

// put keeps an admin's export, sealed, in place of any older one. The
// sealed bytes are its counts as JSON, a newline, then the zip.
func (s Store) put(owner string, ready time.Time, z Zip) error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	head, _ := json.Marshal(z.Counts)
	path := s.path(owner, ready)
	if err := os.WriteFile(path+".partial", s.Keys.Seal(keys.Export, append(append(head, '\n'), z.Bytes...)), 0o600); err != nil {
		return err
	}
	s.Remove(owner)
	return os.Rename(path+".partial", path)
}

// Ready is when the admin's export was ready, if one waits.
func (s Store) Ready(owner string) (time.Time, bool) {
	var newest time.Time
	for _, p := range s.owned(owner) {
		if t, ok := readyOf(filepath.Base(p)); ok && t.After(newest) {
			newest = t
		}
	}
	return newest, !newest.IsZero()
}

// errUnopened is an export sealed under a key this server no longer has.
var errUnopened = errors.New("export: the file does not open")

// take deletes the admin's export and gives what it held.
func (s Store) take(owner string, ready time.Time) (Zip, error) {
	path := s.path(owner, ready)
	sealed, err := os.ReadFile(path)
	if err != nil {
		return Zip{}, err
	}
	if err := os.Remove(path); err != nil {
		return Zip{}, err
	}
	plain, _, err := s.Keys.Open(keys.Export, sealed)
	if err != nil {
		return Zip{}, errUnopened
	}
	head, body, _ := bytes.Cut(plain, []byte("\n"))
	z := Zip{Bytes: body}
	return z, json.Unmarshal(head, &z.Counts)
}

// Sweep deletes every export whose day is up, and any write left half
// done.
func (s Store) Sweep(now time.Time) error {
	entries, err := os.ReadDir(s.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	for _, e := range entries {
		if t, ok := readyOf(e.Name()); !ok || !now.Before(t.Add(policy.ExportKept)) {
			os.Remove(filepath.Join(s.Dir, e.Name()))
		}
	}
	return err
}
