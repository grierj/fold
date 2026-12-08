// Package write is the one door for changes (AGENTS.md, "One door for
// writes"). It holds the only writer connection. Every change is a Command
// run by Executor.Run: begin the write, load the actor fresh, let the command
// ask policy and apply itself, append the audit row, commit.
//
// Commands marked Upkeep (session renewal) skip the audit row (R19). The
// other writes in this package are the executor's own machinery: job
// bookkeeping (a job's enqueue was audited by the command that queued it),
// and the maintenance operations Backup and Restore, which write their own
// audit rows.
package write

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"fold/internal/audit"
	"fold/internal/clock"
	"fold/internal/keys"
	"fold/internal/people"
	"fold/internal/policy"
)

var (
	// ErrNotAllowed is policy saying no. Handlers answer it exactly as they
	// answer something missing.
	ErrNotAllowed = errors.New("write: not allowed")
	// ErrSignedOut is an actor whose session ended, expired, or whose account
	// is no longer active, between the page and the write.
	ErrSignedOut = errors.New("write: the session is no longer valid")
	// ErrConflict is a save whose row changed since the form was opened
	// (P16). Nothing is saved; the form shows the current values.
	ErrConflict = errors.New("write: changed by someone else")
	// ErrNothing is a command deciding there is nothing to change. The
	// transaction is rolled back, no audit row is written, and Run returns nil.
	ErrNothing = errors.New("write: nothing to change")
	// ErrStaleCode is an admin action that needs the second factor's code
	// given just now (policy.FreshCode), from a session that gave it longer
	// ago. Nothing is changed; the page asks for the code again.
	ErrStaleCode = errors.New("write: the code is needed again")
	// ErrRefusedCommit is a refused attempt whose failure counter was updated
	// in the same transaction (such as a wrong 6-digit sign-in code). The
	// executor commits the transaction without writing an audit row and
	// returns ErrNotAllowed (or the commit error).
	ErrRefusedCommit = errors.New("write: refused after recording attempt")
)

type actorKind int

const (
	anonymous actorKind = iota
	system
	bySession
)

// ActorRef names who is acting. The actor itself is loaded inside the write.
type ActorRef struct {
	kind        actorKind
	sessionHash []byte
}

func Anonymous() ActorRef { return ActorRef{kind: anonymous} }
func System() ActorRef    { return ActorRef{kind: system} }

// Session is a signed-in person, named by their session's token hash.
func Session(tokenHash []byte) ActorRef { return ActorRef{kind: bySession, sessionHash: tokenHash} }

// Actor is who is acting, as the database says right now. Person is an
// admin only once the second factor's code is given in the session
// (people.BySession).
type Actor struct {
	kind       actorKind
	Person     *people.Person // nil for anonymous and system
	SessionID  int64
	CodeAt     time.Time // when the session last gave the code; zero if never
	SignedInAt time.Time // when the session was signed in
}

func (a Actor) IsSystem() bool    { return a.kind == system }
func (a Actor) IsAnonymous() bool { return a.kind == anonymous }

func (a Actor) auditID() string {
	switch a.kind {
	case system:
		return audit.System
	case bySession:
		return a.Person.UID
	default:
		return audit.Anonymous
	}
}

// Command is one named change. Apply asks policy with the facts it loads
// through tx, then makes the change. It must not touch the network.
type Command interface {
	// Action is the audit action, a dotted name such as "session.end".
	Action() string
	Apply(tx *Tx) error
}

// Upkeep marks a command that keeps the service's own records current (a
// session's expiry) rather than doing something a person chose to do. It goes
// through the same door, with the actor loaded fresh, but writes no audit
// row: the log is for what people do (docs/DECISIONS.md R19).
type Upkeep interface {
	Upkeep()
}

// Executor runs commands on the single writer connection.
type Executor struct {
	w     *sql.DB
	clock clock.Clock
	keys  *keys.Keys
	wake  chan struct{}

	notifyMu  sync.RWMutex
	notifiers []func(...string)
}

func New(w *sql.DB, c clock.Clock, k *keys.Keys) *Executor {
	return &Executor{w: w, clock: c, keys: k, wake: make(chan struct{}, defaultWorkers)}
}

// OnNotify registers a listener called with opaque live topics after a write
// command commits or a background job finishes.
func (e *Executor) OnNotify(fn func(topics ...string)) {
	if fn == nil {
		return
	}
	e.notifyMu.Lock()
	e.notifiers = append(e.notifiers, fn)
	e.notifyMu.Unlock()
}

// Notify fans out opaque live topics to all registered listeners.
func (e *Executor) Notify(topics ...string) {
	if len(topics) == 0 {
		return
	}
	seen := make(map[string]struct{}, len(topics))
	unique := make([]string, 0, len(topics))
	for _, topic := range topics {
		if topic == "" {
			continue
		}
		if _, dup := seen[topic]; dup {
			continue
		}
		seen[topic] = struct{}{}
		unique = append(unique, topic)
	}
	if len(unique) == 0 {
		return
	}
	e.notifyMu.RLock()
	fns := slices.Clone(e.notifiers)
	e.notifyMu.RUnlock()
	for _, fn := range fns {
		fn(unique...)
	}
}

func (e *Executor) Clock() clock.Clock { return e.clock }
func (e *Executor) Keys() *keys.Keys   { return e.keys }

// Tx is a command's view of the write: the transaction, the actor, the one
// clock reading for the whole change, and the audit row being built.
type Tx struct {
	ctx      context.Context
	tx       *sql.Tx
	Actor    Actor
	Now      time.Time
	keys     *keys.Keys
	subjects []string
	details  map[string]string
	text     string
	queued   bool
	notify   []string
}

func (t *Tx) Context() context.Context { return t.ctx }

func (t *Tx) Exec(query string, args ...any) (sql.Result, error) {
	return t.tx.ExecContext(t.ctx, query, args...)
}

func (t *Tx) QueryRow(query string, args ...any) *sql.Row {
	return t.tx.QueryRowContext(t.ctx, query, args...)
}

func (t *Tx) Query(query string, args ...any) (*sql.Rows, error) {
	return t.tx.QueryContext(t.ctx, query, args...)
}

// QueryContext and QueryRowContext make Tx a db.Querier, so read helpers work
// inside a write. ExecContext and PrepareContext complete sqlc's DBTX interface
// so write commands can pass *write.Tx directly to generated query helpers.
func (t *Tx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.tx.ExecContext(ctx, query, args...)
}

func (t *Tx) PrepareContext(ctx context.Context, query string) (*sql.Stmt, error) {
	return t.tx.PrepareContext(ctx, query)
}

func (t *Tx) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return t.tx.QueryContext(ctx, query, args...)
}

func (t *Tx) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return t.tx.QueryRowContext(ctx, query, args...)
}

// Text keeps the words one person sent another in the audit row (R30).
func (t *Tx) Text(s string) { t.text = s }

// Subject adds a person's (or thing's) random identifier to the audit row.
func (t *Tx) Subject(uid string) { t.subjects = append(t.subjects, uid) }

// Notify queues opaque live topics to publish once the transaction commits.
func (t *Tx) Notify(topics ...string) {
	for _, topic := range topics {
		if topic != "" {
			t.notify = append(t.notify, topic)
		}
	}
}

// Detail adds one short structured value to the audit row.
func (t *Tx) Detail(key, value string) {
	if t.details == nil {
		t.details = map[string]string{}
	}
	t.details[key] = value
}

// MAC is a keyed hash under a purpose key.
func (t *Tx) MAC(p keys.Purpose, msg []byte) []byte { return t.keys.MAC(p, msg) }

// CheckMAC verifies a keyed hash under the current or previous purpose key.
func (t *Tx) CheckMAC(p keys.Purpose, msg, mac []byte) bool { return t.keys.CheckMAC(p, msg, mac) }

// Seal encrypts a small secret with a purpose key.
func (t *Tx) Seal(p keys.Purpose, plain []byte) []byte { return t.keys.Seal(p, plain) }

// Open decrypts a sealed value.
func (t *Tx) Open(p keys.Purpose, sealed []byte) ([]byte, bool, error) { return t.keys.Open(p, sealed) }

// NeedFreshCode refuses an action the acting admin's code must have been
// given for within policy.FreshCodeFor.
func (t *Tx) NeedFreshCode() error {
	if !policy.FreshCode(t.Actor.CodeAt, t.Now) {
		return ErrStaleCode
	}
	return nil
}

// Run executes c as the actor ref names.
func (e *Executor) Run(ctx context.Context, as ActorRef, c Command) error {
	tx, err := e.w.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("write: begin %s: %w", c.Action(), err)
	}
	defer tx.Rollback()
	t := &Tx{ctx: ctx, tx: tx, Now: e.clock.Now(), keys: e.keys}
	if t.Actor, err = loadActor(ctx, tx, as, t.Now); err != nil {
		return err
	}
	if err := c.Apply(t); err != nil {
		if errors.Is(err, ErrNothing) {
			return nil
		}
		if errors.Is(err, ErrRefusedCommit) {
			if err := tx.Commit(); err != nil {
				return fmt.Errorf("write: commit %s: %w", c.Action(), err)
			}
			return ErrNotAllowed
		}
		return err
	}
	if _, upkeep := c.(Upkeep); !upkeep {
		if _, err := audit.Append(ctx, tx, t.Now, audit.Entry{
			Action: c.Action(), Actor: t.Actor.auditID(), Subjects: t.subjects, Details: t.details, Text: t.text,
		}); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("write: commit %s: %w", c.Action(), err)
	}
	if t.queued {
		e.Wake()
	}
	if len(t.notify) > 0 {
		e.Notify(t.notify...)
	}
	return nil
}

func loadActor(ctx context.Context, tx *sql.Tx, as ActorRef, now time.Time) (Actor, error) {
	switch as.kind {
	case anonymous, system:
		return Actor{kind: as.kind}, nil
	}
	s, err := people.BySession(ctx, tx, as.sessionHash, now)
	if errors.Is(err, people.ErrNotFound) {
		return Actor{}, ErrSignedOut
	}
	if err != nil {
		return Actor{}, err
	}
	return Actor{kind: bySession, Person: &s.Person, SessionID: s.ID, CodeAt: s.CodeAt, SignedInAt: s.SignedInAt}, nil
}

// Wake tells the job runner new work may be due.
func (e *Executor) Wake() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}
