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

	"fold/internal/downloads"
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

func owned(name, owner string) bool {
	return owner != "" && !strings.ContainsAny(owner, `/\*?[-.`) &&
		strings.HasPrefix(name, owner+"-") && strings.HasSuffix(name, ".sealed")
}

func (s Store) Remove(owner string) error {
	return downloads.RemoveMatching(s.Dir, func(name string) bool { return owned(name, owner) })
}

func (s Store) Clear() error {
	return downloads.RemoveMatching(s.Dir, func(string) bool { return true })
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
	n, err := tx.ExecCount(`INSERT INTO settings (key, value, updated_at) SELECT ?1, value, ?3 FROM settings WHERE key = ?2
		ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at WHERE value <> excluded.value`,
		settings.ErasureStuck, settings.ErasureGeneration, tx.Now.Unix())
	if err != nil {
		return err
	}
	if n == 0 {
		return write.ErrNothing // told already
	}
	tx.Notify("export")
	return notices.ToAdmins(tx, notices.New{Kind: notices.ExportCleanupFailed})
}

type clearOwed struct{ s Store }

func (clearOwed) Action() string { return "export.cleared" }
func (clearOwed) Upkeep()        {}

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
	if err == nil {
		tx.Notify("export")
	}
	return err
}

// errErased is an export put together before an erasure that committed
// since: it is not kept, and the job puts it together again.
var errErased = errors.New("export: someone was erased while it was put together")

// put keeps an admin's export, sealed, in place of any older one, checking
// for erasure both before and after the rename. The sealed bytes
// are its counts as JSON, a newline, then the zip.
func (s Store) put(owner string, ready time.Time, z Zip, check func() error) error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	head, err := json.Marshal(z.Counts)
	if err != nil {
		return err
	}
	path := s.path(owner, ready)
	tmp := path + ".partial"
	sealed := s.Keys.Seal(keys.Export, append(append(head, '\n'), z.Bytes...))
	if err := os.WriteFile(tmp, sealed, 0o600); err != nil {
		return errors.Join(err, downloads.Remove(tmp))
	}
	if err := check(); err != nil {
		return errors.Join(err, downloads.Remove(tmp))
	}
	if err := s.Remove(owner); err != nil {
		return errors.Join(err, downloads.Remove(tmp))
	}
	if err := os.Rename(tmp, path); err != nil {
		return errors.Join(err, downloads.Remove(tmp))
	}
	if err := check(); err != nil {
		return errors.Join(err, downloads.Remove(path))
	}
	return nil
}

func (s Store) Ready(owner string) (time.Time, bool, error) {
	entries, err := os.ReadDir(s.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	var newest time.Time
	for _, entry := range entries {
		if !owned(entry.Name(), owner) {
			continue
		}
		if t, ok := downloads.ReadyAt(entry.Name()); ok && t.After(newest) {
			newest = t
		}
	}
	return newest, !newest.IsZero(), nil
}

// errUnopened is an export sealed under a key this server no longer has.
var errUnopened = errors.New("export: the file does not open")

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
	return downloads.Sweep(s.Dir, now, policy.ExportKept)
}
