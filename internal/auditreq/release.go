package auditreq

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"fold/internal/audit"
	"fold/internal/brand"
	"fold/internal/db"
	"fold/internal/keys"
	"fold/internal/policy"
	"fold/internal/settings"
	"fold/internal/write"
)

// FileName is the release's name as downloaded: JSON lines, the report
// first, then one line per row of the log.
var FileName = strings.ToLower(brand.Name) + "-audit-log.jsonl"

// Store keeps a release sealed in DATA_DIR/audit-releases until its one
// download or policy.AuditKept: beside backups/, never in it, since a
// backup copies the database alone. It is not exports/, which an erasure
// clears: a release is a copy of rows of the sealed log, which R30 keeps
// whatever is erased, so erasure leaves it. A file is named for its
// request and when it was ready, so its age never rests on the disk's
// clock.
type Store struct {
	Dir  string
	Keys *keys.Keys
}

func NewStore(dataDir string, k *keys.Keys) Store {
	return Store{Dir: filepath.Join(dataDir, "audit-releases"), Keys: k}
}

func (s Store) path(uid string, ready time.Time) string {
	return filepath.Join(s.Dir, uid+"-"+strconv.FormatInt(ready.Unix(), 10)+".sealed")
}

// Remove deletes whatever waits for the request, a write left half done
// included.
func (s Store) Remove(uid string) {
	if uid == "" || strings.Trim(uid, "abcdefghijklmnopqrstuvwxyz0123456789") != "" {
		return
	}
	paths, _ := filepath.Glob(filepath.Join(s.Dir, uid+"-*"))
	for _, p := range paths {
		os.Remove(p)
	}
}

func (s Store) put(uid string, ready time.Time, b []byte) error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	s.Remove(uid)
	path := s.path(uid, ready)
	if err := os.WriteFile(path+".partial", s.Keys.Seal(keys.AuditRelease, b), 0o600); err != nil {
		return err
	}
	return os.Rename(path+".partial", path)
}

// take gives what the release holds, and deletes it once it has opened.
func (s Store) take(uid string, ready time.Time) ([]byte, error) {
	path := s.path(uid, ready)
	sealed, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	plain, _, err := s.Keys.Open(keys.AuditRelease, sealed)
	if err != nil {
		return nil, ErrUnopened
	}
	return plain, os.Remove(path)
}

// Sweep deletes every release whose day is up, and anything else in the
// folder.
func (s Store) Sweep(now time.Time) error {
	entries, err := os.ReadDir(s.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	for _, e := range entries {
		base, sealed := strings.CutSuffix(e.Name(), ".sealed")
		i := strings.LastIndexByte(base, '-')
		n, perr := strconv.ParseInt(base[i+1:], 10, 64)
		if !sealed || i < 0 || perr != nil || !now.Before(time.Unix(n, 0).Add(policy.AuditKept)) {
			os.Remove(filepath.Join(s.Dir, e.Name()))
		}
	}
	return err
}

// Jobs advances requests in the background.
type Jobs struct {
	Exec   *write.Executor
	Reader *db.Reader
	Store  Store
}

func (j Jobs) Register(r *write.Runner) {
	r.Handle(JobAdvance, func(ctx context.Context, job write.Job) error { return j.advance(ctx, job.Ref) })
}

// Hourly advances every unfinished request and deletes any release whose
// day is up.
func (j Jobs) Hourly(ctx context.Context) error {
	var ids []int64
	err := j.Reader.Read(ctx, func(q *sql.Tx) error {
		rows, err := q.QueryContext(ctx, `SELECT id FROM audit_requests WHERE state IN (?, ?, ?)`, policy.AuditOpen, policy.AuditApproved, policy.AuditReleased)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			rows.Scan(&id)
			ids = append(ids, id)
		}
		return rows.Err()
	})
	for _, id := range ids {
		err = errors.Join(err, j.advance(ctx, id))
	}
	return errors.Join(err, j.Store.Sweep(j.Exec.Clock().Now()))
}

func (j Jobs) advance(ctx context.Context, id int64) error {
	now := j.Exec.Clock().Now()
	var r Request
	var m policy.AuditMails
	err := j.Reader.Read(ctx, func(q *sql.Tx) error {
		var err error
		r, m, err = facts(ctx, q, id)
		return err
	})
	if errors.Is(err, ErrGone) {
		return nil
	}
	if err != nil {
		return err
	}
	switch next := policy.AuditNext(r.AuditRequest, m, now); next {
	case policy.AuditWait:
		return j.Exec.Run(ctx, write.System(), wait{id})
	case policy.AuditRelease:
		return j.release(ctx, r, now)
	case policy.AuditExpires:
		if err := j.Store.Sweep(now); err != nil {
			return err
		}
		fallthrough
	case policy.AuditLapses:
		return j.Exec.Run(ctx, write.System(), &step{id: id, next: next})
	}
	return nil
}

// release writes the request's one file, sealed, then marks it released;
// if by then it may not be, the file goes again.
func (j Jobs) release(ctx context.Context, r Request, now time.Time) error {
	var b []byte
	var rep audit.Report
	var cp audit.Checkpoint
	var n int
	err := j.Reader.Read(ctx, func(q *sql.Tx) error {
		var err error
		b, rep, cp, n, err = build(ctx, q, r, now)
		return err
	})
	if err != nil {
		return err
	}
	if err := j.Store.put(r.UID, now, b); err != nil {
		return err
	}
	s := &step{id: r.ID, next: policy.AuditRelease, ready: now, details: map[string]string{
		"rows": strconv.Itoa(n), "intact": strconv.FormatBool(rep.Intact()), "checkpoint_seq": strconv.FormatInt(cp.Seq, 10), "checkpoint": cp.Hash}}
	if err = j.Exec.Run(ctx, write.System(), s); err != nil || !s.done {
		j.Store.Remove(r.UID)
	}
	return err
}

// hashing says how to check a row, in the file itself, for whoever it is
// given to.
const hashing = `Each row's hash is SHA-256 over these fields in order, each written as its length in bytes (an unsigned LEB128 varint) and then its bytes: "audit-format-" and the format number; seq and at in decimal; action; actor; subjects and details exactly as given; text (format 2 only); and prev_hash, the hash of the row before it (32 zero bytes before the first). The checkpoint is the last row of the whole log when this file was made: compare it with the checkpoints in the church's backups and monthly emails.`

type line struct {
	Seq      int64  `json:"seq"`
	At       int64  `json:"at"`
	Time     string `json:"time"`
	Action   string `json:"action"`
	Actor    string `json:"actor"`
	Subjects string `json:"subjects"`
	Details  string `json:"details"`
	Format   int    `json:"format"`
	Text     string `json:"text"`
	Prev     string `json:"prev_hash"`
	Hash     string `json:"hash"`
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// build is the release: the rows the request covers, in the chain's own
// fields so each can be checked, after a report of whether the whole chain
// is intact now. The one read of the log outside the audit package, the
// daily check and fold verify. A broken chain is reported, never refused.
func build(ctx context.Context, q *sql.Tx, r Request, now time.Time) ([]byte, audit.Report, audit.Checkpoint, int, error) {
	rep, err := audit.Verify(ctx, q)
	if err != nil {
		return nil, rep, audit.Checkpoint{}, 0, err
	}
	cp, err := audit.CheckpointOf(ctx, q)
	if err != nil {
		return nil, rep, cp, 0, err
	}
	var church string
	q.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, settings.ChurchName).Scan(&church)
	where, args := "", []any{}
	switch r.Scope {
	case policy.AuditPerson:
		where, args = ` WHERE actor = ?1 OR EXISTS (SELECT 1 FROM json_each(subjects) WHERE value = ?1)`, []any{r.PersonUID}
	case policy.AuditDates:
		where, args = ` WHERE at >= ? AND at < ?`, []any{r.From.Unix(), r.To.Unix()}
	}
	rows, err := q.QueryContext(ctx, `SELECT seq, at, action, actor, subjects, details, format, text, prev_hash, hash FROM audit_log`+where+` ORDER BY seq`, args...)
	if err != nil {
		return nil, rep, cp, 0, err
	}
	defer rows.Close()
	var body bytes.Buffer
	enc := json.NewEncoder(&body)
	enc.SetEscapeHTML(false)
	n := 0
	for rows.Next() {
		var x audit.Row
		if err := rows.Scan(&x.Seq, &x.At, &x.Action, &x.Actor, &x.Subjects, &x.Details, &x.Format, &x.Text, &x.Prev, &x.Hash); err != nil {
			return nil, rep, cp, 0, err
		}
		enc.Encode(line{Seq: x.Seq, At: x.At, Time: stamp(time.Unix(x.At, 0)), Action: x.Action, Actor: x.Actor, Subjects: x.Subjects,
			Details: x.Details, Format: x.Format, Text: x.Text, Prev: hex.EncodeToString(x.Prev), Hash: hex.EncodeToString(x.Hash)})
		n++
	}
	if err := rows.Err(); err != nil {
		return nil, rep, cp, 0, err
	}
	chain := map[string]any{"intact": rep.Intact(), "rows_checked": rep.Rows, "checkpoint": cp}
	if !rep.Intact() {
		chain["broken_at"], chain["problem"] = rep.BrokenAt, rep.Problem
	}
	head := map[string]any{"church": church, "request": r.UID, "purpose": r.Purpose, "scope": r.Scope, "person": r.PersonUID, "zone": r.Zone,
		"from": stamp(r.From), "to": stamp(r.To), "asked_by": r.AskerUID, "asked_at": stamp(r.AskedAt), "approved_by": r.DeciderUID,
		"released_at": stamp(now), "rows": n, "chain": chain, "hashing": hashing}
	var out bytes.Buffer
	enc = json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.Encode(map[string]any{"report": head})
	out.Write(body.Bytes())
	return out.Bytes(), rep, cp, n, nil
}
