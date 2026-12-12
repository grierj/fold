// Package backup takes the nightly copy of the database and restores one.
//
// A backup is a VACUUM INTO copy in DATA_DIR/backups, with a checkpoint file
// beside it naming the audit log's last row and hash at that moment. Backups
// stay on the server's volume; copying them elsewhere is the church's choice
// (docs/OPERATIONS.md).
//
// A restore is staged: the backup is copied to a staging file, checked,
// migrated, and finished there (sessions ended, links expired, calendar feeds
// turned off, pending mail dropped, the "restored" audit row written, a request
// for the audit log whose mail was dropped stopped, and everyone on the erased
// list erased again). Only then is it copied over the live database in one step,
// so a crash leaves either the old database or the finished one.
package backup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"fold/internal/accounts"
	"fold/internal/audit"
	"fold/internal/auditreq"
	"fold/internal/clock"
	"fold/internal/db"
	"fold/internal/keys"
	"fold/internal/policy"
	"fold/internal/settings"
	"fold/internal/write"
)

// Keep is how many backups are kept; older ones are deleted.
const Keep = 14

const (
	timestampLayout   = "20060102-150405"
	restoreCopyPrefix = "before-restore-"
	restoreStagingDB  = "restore-staging.db"
)

// Meta is the checkpoint file written beside each backup.
type Meta struct {
	Name       string           `json:"name"`
	TakenAt    time.Time        `json:"taken_at"`
	Schema     int              `json:"schema"`
	Note       string           `json:"note,omitempty"`
	Checkpoint audit.Checkpoint `json:"checkpoint"`
}

// CopyNumber distinguishes backups made in the same second.
func (m Meta) CopyNumber() string {
	suffix, ok := strings.CutPrefix(m.Name, m.TakenAt.UTC().Format(timestampLayout)+"-")
	if !ok {
		return ""
	}
	return suffix
}

var namePattern = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}(-[0-9]{1,3})?$`)

// ValidName refuses anything that is not a backup's name, so a name from the
// command line can never reach outside the backups folder.
func ValidName(s string) bool { return namePattern.MatchString(s) }

func Dir(dataDir string) string { return filepath.Join(dataDir, "backups") }

func paths(dir, name string) (dbPath, metaPath string) {
	return filepath.Join(dir, name+".db"), filepath.Join(dir, name+".json")
}

// Take writes a backup and its checkpoint, records it in the audit log, and
// deletes backups beyond Keep.
func Take(ctx context.Context, e *write.Executor, dataDir string) (Meta, error) {
	m, err := take(ctx, e, dataDir, "")
	if err != nil {
		return Meta{}, err
	}
	return m, prune(Dir(dataDir))
}

func take(ctx context.Context, e *write.Executor, dataDir, note string) (Meta, error) {
	m, err := snapshot(ctx, dataDir, e.Clock().Now(), db.Latest(), note, e.VacuumInto)
	if err != nil {
		return Meta{}, err
	}
	return m, e.Run(ctx, write.System(), taken{m})
}

// snapshot copies the database and writes the checkpoint file beside it.
func snapshot(ctx context.Context, dataDir string, now time.Time, schema int, note string,
	vacuum func(context.Context, string) (audit.Checkpoint, error)) (Meta, error) {
	dir := Dir(dataDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Meta{}, err
	}
	now = now.UTC()
	// Two backups in one second (the copy kept before a restore, say) get
	// distinct names; a backup is never overwritten.
	stamp := now.Format(timestampLayout)
	name := stamp
	for i := 2; exists(dir, name); i++ {
		name = fmt.Sprintf("%s-%d", stamp, i)
	}
	dbPath, metaPath := paths(dir, name)
	tmp := dbPath + ".partial"
	if err := removeDB(tmp); err != nil {
		return Meta{}, err
	}
	cp, err := vacuum(ctx, tmp)
	if err != nil {
		return Meta{}, errors.Join(err, removeDB(tmp))
	}
	m := Meta{Name: name, TakenAt: now, Schema: schema, Note: note, Checkpoint: cp}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return Meta{}, errors.Join(err, removeDB(tmp))
	}
	if err := os.WriteFile(metaPath, append(b, '\n'), 0o600); err != nil {
		return Meta{}, errors.Join(err, removeDB(tmp), removeFile(metaPath))
	}
	if err := os.Rename(tmp, dbPath); err != nil {
		return Meta{}, errors.Join(err, removeDB(tmp), removeFile(metaPath))
	}
	return m, nil
}

// BeforeMigrate keeps a copy of a database that is about to be upgraded, as an
// ordinary backup, so going back is the old release plus fold restore. It runs
// at start, before anything else writes.
func BeforeMigrate(ctx context.Context, w *sql.DB, dataDir string, now time.Time, from int) (Meta, error) {
	return snapshot(ctx, dataDir, now, from, fmt.Sprintf("before upgrading from schema %d", from),
		func(ctx context.Context, path string) (audit.Checkpoint, error) {
			cp, err := audit.CheckpointOf(ctx, w)
			if err != nil {
				return cp, err
			}
			_, err = w.ExecContext(ctx, "VACUUM INTO ?", path)
			return cp, err
		})
}

type taken struct{ m Meta }

func (taken) Action() string { return "backup.taken" }

func (c taken) Apply(tx *write.Tx) error {
	tx.Detail("name", c.m.Name)
	tx.Detail("seq", strconv.FormatInt(c.m.Checkpoint.Seq, 10))
	return nil
}

// List is every backup, newest first.
func List(dataDir string) ([]Meta, error) {
	entries, err := os.ReadDir(Dir(dataDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Meta
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !ValidName(name) {
			continue
		}
		m, err := ReadMeta(dataDir, name)
		if err != nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(Dir(dataDir), name+".db")); err == nil {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out, nil
}

func ReadMeta(dataDir, name string) (Meta, error) {
	if !ValidName(name) {
		return Meta{}, fmt.Errorf("backup: %q is not a backup name", name)
	}
	_, metaPath := paths(Dir(dataDir), name)
	b, err := os.ReadFile(metaPath)
	if err != nil {
		return Meta{}, err
	}
	var m Meta
	if err := json.Unmarshal(b, &m); err != nil {
		return Meta{}, err
	}
	if m.Name != name {
		return Meta{}, errors.New("backup: checkpoint has the wrong name")
	}
	return m, nil
}

func prune(dir string) error {
	return pruneExcept(dir, "")
}

func pruneExcept(dir, preserve string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var names []string
	for _, e := range entries {
		if n, ok := strings.CutSuffix(e.Name(), ".db"); ok && ValidName(n) && n != preserve {
			names = append(names, n)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	limit := Keep
	if preserve != "" {
		limit--
	}
	for _, n := range names[min(len(names), limit):] {
		d, m := paths(dir, n)
		if removeErr := removeFile(d); removeErr != nil {
			err = errors.Join(err, removeErr)
			continue
		}
		err = errors.Join(err, removeFile(m))
	}
	return err
}

func prepare(ctx context.Context, dataDir, name, requestedBy string, c clock.Clock, k *keys.Keys) (_ string, err error) {
	meta, err := ReadMeta(dataDir, name)
	if err != nil {
		return "", fmt.Errorf("backup: no backup named %s: %w", name, err)
	}
	src, _ := paths(Dir(dataDir), name)
	staging := filepath.Join(dataDir, restoreStagingDB)
	if err := removeDB(staging); err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, removeDB(staging))
		}
	}()
	if err := copyFile(src, staging); err != nil {
		return "", err
	}
	w, err := db.OpenWriter(staging)
	if err != nil {
		return "", err
	}
	defer w.Close()
	e := write.New(w, c, k)
	if err := e.IntegrityCheck(ctx); err != nil {
		return "", err
	}
	if v, err := db.Version(ctx, w); err != nil {
		return "", err
	} else if v > db.Latest() {
		return "", db.ErrTooNew{Have: v, Know: db.Latest()}
	}
	// Bring an older backup up to this release's schema first, so the chain
	// check reads it the way this release writes. Migrations never touch an
	// audit row's stored fields, so the chain and checkpoint still prove it.
	if err := db.Migrate(ctx, w); err != nil {
		return "", err
	}
	rep, err := e.Verify(ctx)
	if err != nil {
		return "", err
	}
	if !rep.Intact() {
		return "", fmt.Errorf("backup: the audit log in %s is broken: %s", name, rep.Problem)
	}
	if ok, err := audit.Holds(ctx, w, meta.Checkpoint); err != nil {
		return "", fmt.Errorf("backup: verify checkpoint: %w", err)
	} else if !ok {
		return "", fmt.Errorf("backup: %s does not match its checkpoint file", name)
	}
	if err := e.Run(ctx, write.System(), restored{meta, requestedBy}); err != nil {
		return "", err
	}
	// The restore cancelled the emails telling of a request for the audit
	// log, so one open or approved is stopped, never released.
	if err := e.Run(ctx, write.System(), auditreq.StopForRestore{}); err != nil {
		return "", err
	}
	// The erased list is outside every backup, so whoever it names is erased again
	// before the backup goes live.
	if err := accounts.EraseListed(ctx, e, accounts.ErasedListIn(dataDir)); err != nil {
		return "", err
	}
	if _, err := w.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		return "", err
	}
	return staging, nil
}

// restored finishes a staged database: everything a restore must undo
// happens here, before it goes live.
type restored struct {
	m           Meta
	requestedBy string
}

func (restored) Action() string { return "backup.restored" }

func (c restored) Apply(tx *write.Tx) error {
	now := tx.Now.Unix()
	// Sessions, links and browsers remembered for the authenticator app's code from
	// the backup's day must not come back to life.
	if _, err := tx.Exec(`UPDATE sessions SET ended_at = ? WHERE ended_at IS NULL`, now); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM remembered_browsers`); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE links SET cancelled_at = ? WHERE used_at IS NULL AND cancelled_at IS NULL`, now); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM links WHERE purpose = 'teen_request'`); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE people SET feed_hash = NULL WHERE feed_hash IS NOT NULL`); err != nil {
		return err
	}
	// An import from the backup's day has lost its batches below; its
	// admin imports the file again, and the people it made are skipped.
	if _, err := tx.Exec(`DELETE FROM imports`); err != nil {
		return err
	}
	// Mail waiting in the backup would carry expired links. Recurring work
	// keeps its schedule.
	if _, err := tx.Exec(`UPDATE jobs SET state = 'cancelled', secret = NULL, finished_at = ? WHERE state = 'pending' AND unique_key IS NULL`, now); err != nil {
		return err
	}
	// Mail settings sealed under a key this server no longer has would leave
	// the church unable to send a sign-in link once everyone is signed out.
	// Refuse before anything goes live; reseal any that need the old key.
	if _, err := settings.Reseal(tx); err != nil {
		return fmt.Errorf("backup: %w. Set SECRET_KEY_PREVIOUS to the key in use when %s was taken, then restore again (docs/OPERATIONS.md)", err, c.m.Name)
	}
	// So are the admins' second factors, without which no admin page opens.
	if _, err := accounts.ResealSecondFactors(tx); err != nil {
		return fmt.Errorf("backup: %w. Set SECRET_KEY_PREVIOUS to the key in use when %s was taken, then restore again (docs/OPERATIONS.md)", err, c.m.Name)
	}
	if c.requestedBy != "" {
		tx.Subject(c.requestedBy)
		tx.Detail("requested_by", c.requestedBy)
	}
	tx.Detail("from", c.m.Name)
	tx.Detail("from_seq", strconv.FormatInt(c.m.Checkpoint.Seq, 10))
	return nil
}

// Restore replaces the live database with a backup, through the running
// server's writer. A copy of the live database is kept first, as a backup
// like any other.
func Restore(ctx context.Context, e *write.Executor, dataDir, name string) (Meta, error) {
	return restore(ctx, e, dataDir, name, "")
}

// RestoreAsAdmin rechecks the session after other requests and jobs have
// finished. A role change or sign-out during the drain must take effect.
func RestoreAsAdmin(ctx context.Context, e *write.Executor, dataDir, name string, actor write.ActorRef) (Meta, error) {
	var check authorizeRestore
	if err := e.Run(ctx, actor, &check); err != nil {
		return Meta{}, err
	}
	return restore(ctx, e, dataDir, name, check.uid)
}

type authorizeRestore struct{ uid string }

func (*authorizeRestore) Action() string { return "backup.authorize" }
func (c *authorizeRestore) Apply(tx *write.Tx) error {
	if tx.Actor.Person == nil || !policy.IsAdmin(tx.Actor.Person.Policy()) {
		return write.ErrNotAllowed
	}
	if err := tx.NeedFreshCode(); err != nil {
		return err
	}
	c.uid = tx.Actor.Person.UID
	return write.ErrNothing
}

func restore(ctx context.Context, e *write.Executor, dataDir, name, requestedBy string) (Meta, error) {
	meta, err := ReadMeta(dataDir, name)
	if err != nil {
		return Meta{}, fmt.Errorf("backup: no backup named %s: %w", name, err)
	}
	src, _ := paths(Dir(dataDir), name)
	if info, err := os.Stat(src); err != nil {
		return Meta{}, fmt.Errorf("backup: restore source: %w", err)
	} else if !info.Mode().IsRegular() {
		return Meta{}, fmt.Errorf("backup: %s is not a regular file", src)
	}
	// The copy comes before the staged "restored" row, so the daily check
	// knows the restore explains it. Nothing is pruned until the end, so the
	// backup being restored cannot be deleted under it.
	if _, err := take(ctx, e, dataDir, "before restoring "+name); err != nil {
		return Meta{}, fmt.Errorf("backup: could not keep a copy of the live database first: %w", err)
	}
	staging, err := prepare(ctx, dataDir, name, requestedBy, e.Clock(), e.Keys())
	if err != nil {
		return Meta{}, errors.Join(err, pruneExcept(Dir(dataDir), name))
	}
	defer removeDB(staging)
	if err := e.ReplaceWith(ctx, staging); err != nil {
		return Meta{}, errors.Join(err, pruneExcept(Dir(dataDir), name))
	}
	return meta, prune(Dir(dataDir))
}

// RestoreOffline restores with the server stopped, for when it will not
// start. It never opens the live database, which may be damaged or from a
// newer release: the live files are moved aside to a folder in the data
// directory, and the prepared backup takes their place. The caller holds the
// server's lock.
func RestoreOffline(ctx context.Context, dataDir, livePath, name string, c clock.Clock, k *keys.Keys) (Meta, error) {
	meta, err := ReadMeta(dataDir, name)
	if err != nil {
		return Meta{}, fmt.Errorf("backup: no backup named %s: %w", name, err)
	}
	staging, err := prepare(ctx, dataDir, name, "", c, k)
	if err != nil {
		return Meta{}, err
	}
	defer removeDB(staging)
	aside := filepath.Join(dataDir, restoreCopyPrefix+c.Now().UTC().Format(timestampLayout))
	if err := os.Mkdir(aside, 0o700); err != nil {
		return Meta{}, err
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		err := os.Rename(livePath+suffix, filepath.Join(aside, filepath.Base(livePath)+suffix))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return Meta{}, err
		}
	}
	return meta, os.Rename(staging, livePath)
}

// PruneRestoreCopies expires the raw recovery copies left by offline restores.
// Their timestamps are in the directory names, even for copies from older releases.
func PruneRestoreCopies(dataDir string, now time.Time) error {
	cutoff := now.Add(-Keep * 24 * time.Hour)
	return removeRestoreCopies(dataDir, func(at time.Time) bool { return !at.After(cutoff) })
}

// DiscardRestoreCopies removes all offline recovery copies after a verified
// rollback to a release without automatic cleanup.
func DiscardRestoreCopies(dataDir string) error {
	return removeRestoreCopies(dataDir, func(time.Time) bool { return true })
}

func removeRestoreCopies(dataDir string, discard func(time.Time) bool) error {
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		stamp, ok := strings.CutPrefix(entry.Name(), restoreCopyPrefix)
		if !ok || len(stamp) != len(timestampLayout) || !entry.IsDir() {
			continue
		}
		at, parseErr := time.Parse(timestampLayout, stamp)
		if parseErr == nil && discard(at) {
			err = errors.Join(err, os.RemoveAll(filepath.Join(dataDir, entry.Name())))
		}
	}
	return err
}

// ClearRestoreStaging deletes files left by an interrupted restore. Call it
// with the server lock, before the server accepts restore commands.
func ClearRestoreStaging(dataDir string) error {
	return removeDB(filepath.Join(dataDir, restoreStagingDB))
}

func removeFile(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func removeDB(p string) (err error) {
	for _, s := range []string{"", "-wal", "-shm"} {
		err = errors.Join(err, removeFile(p+s))
	}
	return err
}

func exists(dir, name string) bool {
	d, m := paths(dir, name)
	_, errD := os.Stat(d)
	_, errM := os.Stat(m)
	return errD == nil || errM == nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
