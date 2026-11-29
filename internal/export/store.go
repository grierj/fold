package export

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"fold/internal/keys"
	"fold/internal/notices"
	"fold/internal/policy"
	"fold/internal/settings"
	"fold/internal/write"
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

// Clear deletes every export waiting.
func (s Store) Clear() error {
	entries, err := os.ReadDir(s.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	for _, e := range entries {
		err = errors.Join(err, os.Remove(filepath.Join(s.Dir, e.Name())))
	}
	return err
}

// ClearOwed deletes every export waiting, once more for any erasure since
// it last did, since any may hold the person. Each erasure owes it in its
// own write (settings.ErasureGeneration), so a delete that failed, or a
// crash before it, is made good at the next start or hourly sweep. When
// it fails, every admin is told once that it will keep trying.
func (s Store) ClearOwed(ctx context.Context, e *write.Executor) error {
	err := e.Run(ctx, write.System(), clearOwed{s})
	if err != nil {
		err = errors.Join(err, e.Run(ctx, write.System(), clearStuck{}))
	}
	return err
}

type clearStuck struct{}

func (clearStuck) Action() string { return "export.clear_failed" }

func (clearStuck) Apply(tx *write.Tx) error {
	res, err := tx.Exec(`INSERT INTO settings (key, value, updated_at) SELECT ?1, value, ?3 FROM settings WHERE key = ?2
		ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at WHERE value <> excluded.value`,
		settings.ErasureStuck, settings.ErasureGeneration, tx.Now.Unix())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return write.ErrNothing // told already
	}
	return notices.ToAdmins(tx, notices.New{Kind: notices.ExportCleanupFailed})
}

type clearOwed struct{ s Store }

func (clearOwed) Action() string { return "export.cleared" }
func (clearOwed) Upkeep()        {}

// owed reads the erasure count, and whether deleting the exports waiting
// is owed for it.
func owed(tx *write.Tx) (gen int64, due bool, err error) {
	var cleared int64
	err = tx.QueryRow(`SELECT coalesce(max(CASE key WHEN ?1 THEN CAST(value AS INTEGER) END), 0), coalesce(max(CASE key WHEN ?2 THEN CAST(value AS INTEGER) END), 0)
		FROM settings`, settings.ErasureGeneration, settings.ErasureCleared).Scan(&gen, &cleared)
	return gen, gen != cleared, err
}

func (c clearOwed) Apply(tx *write.Tx) error {
	gen, due, err := owed(tx)
	if err != nil || !due {
		return cmp.Or(err, write.ErrNothing)
	}
	if err := c.s.Clear(); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO settings (key, value, updated_at) VALUES (?1, ?2, ?3) ON CONFLICT (key) DO UPDATE SET value = ?2, updated_at = ?3`,
		settings.ErasureCleared, strconv.FormatInt(gen, 10), tx.Now.Unix())
	return err
}

// errErased is an export put together before an erasure that committed
// since: it is not kept, and the job puts it together again.
var errErased = errors.New("export: someone was erased while it was put together")

// put keeps an admin's export, sealed, in place of any older one, while
// current says no erasure has committed since it was read: before the
// rename, and after it, for one that committed meanwhile. The sealed bytes
// are its counts as JSON, a newline, then the zip.
func (s Store) put(owner string, ready time.Time, z Zip, current func() bool) error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	head, _ := json.Marshal(z.Counts)
	path := s.path(owner, ready)
	if err := os.WriteFile(path+".partial", s.Keys.Seal(keys.Export, append(append(head, '\n'), z.Bytes...)), 0o600); err != nil {
		return err
	}
	if !current() {
		os.Remove(path + ".partial")
		return errErased
	}
	s.Remove(owner)
	if err := os.Rename(path+".partial", path); err != nil {
		return err
	}
	if !current() {
		os.Remove(path)
		return errErased
	}
	return nil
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
