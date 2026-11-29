// Package ratelimit counts requests in memory, in the one process.
//
// The decision for this project (docs/HAZARDS.md section 9): counters live in
// memory, never in the database, so an anonymous request never queues behind
// the writer. A restart forgets them, which is acceptable at this size: the
// limits exist to stop one person flooding another's inbox and to slow
// guessing, and each limit is far below what a restart loop could add.
// Reaching a limit is logged; the person sees the form's usual answer.
package ratelimit

import (
	"maps"
	"slices"
	"sync"
	"time"

	"fold/internal/clock"
)

// Rule is at most N in each window of Per.
type Rule struct {
	N   int
	Per time.Duration
}

type window struct {
	start time.Time
	count int
}

// Limiter checks and spends in one step, under one lock, so parallel
// requests cannot slip past a check (docs/HAZARDS.md section 4).
type Limiter struct {
	mu    sync.Mutex
	clock clock.Clock
	rules []Rule
	seen  map[string][]window
	// maxKeys bounds memory (about 40 MB at the worst). When it is reached a
	// new key makes room by dropping another, so a stranger with many
	// networks can reset some counters but never shut everyone out.
	maxKeys int
	swept   time.Time
}

func New(c clock.Clock, rules ...Rule) *Limiter {
	return &Limiter{clock: c, rules: rules, seen: map[string][]window{}, maxKeys: 100_000}
}

// Keys is every key the limiter is counting.
func (l *Limiter) Keys() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Collect(maps.Keys(l.seen))
}

// Allow spends one unit for key if every rule has room, and reports whether
// it did. A refused request spends nothing.
func (l *Limiter) Allow(key string) bool { return l.AllowN(key, 1) }

// AllowN spends n units for key if every rule has room for all of them, and
// reports whether it did. A refused request spends nothing.
func (l *Limiter) AllowN(key string, n int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clock.Now()
	l.sweep(now)
	ws, ok := l.seen[key]
	if !ok {
		if len(l.seen) >= l.maxKeys {
			for k := range l.seen { // map order is unpredictable: a random key
				delete(l.seen, k)
				break
			}
		}
		ws = make([]window, len(l.rules))
	}
	for i, r := range l.rules {
		if now.Sub(ws[i].start) >= r.Per {
			ws[i] = window{start: now}
		}
		if ws[i].count+n > r.N {
			l.seen[key] = ws
			return false
		}
	}
	for i := range ws {
		ws[i].count += n
	}
	l.seen[key] = ws
	return true
}

// sweep drops keys whose every window has passed, at most once a minute.
func (l *Limiter) sweep(now time.Time) {
	if now.Sub(l.swept) < time.Minute {
		return
	}
	l.swept = now
	for k, ws := range l.seen {
		live := false
		for i, r := range l.rules {
			if now.Sub(ws[i].start) < r.Per {
				live = true
			}
		}
		if !live {
			delete(l.seen, k)
		}
	}
}

// Lockout guards a comparison an attacker would repeat, such as an admin's
// second-factor code: reaching any rule's N tries within its Per locks the
// key for that Per from the try that reached it. A try is spent before the
// comparison, in the same step as the check, and given back only when it
// was right, so parallel guesses each count (docs/HAZARDS.md section 4).
type Lockout struct {
	mu    sync.Mutex
	clock clock.Clock
	rules []Rule
	keep  time.Duration // the longest rule's Per
	seen  map[string]*tries
}

type tries struct {
	at    []time.Time // tries still counting, oldest first
	until time.Time   // locked until
}

func NewLockout(c clock.Clock, rules ...Rule) *Lockout {
	l := &Lockout{clock: c, rules: rules, seen: map[string]*tries{}}
	for _, r := range rules {
		l.keep = max(l.keep, r.Per)
	}
	return l
}

// Spend takes one try for key and reports whether it may go ahead; while
// key is locked it takes nothing and reports when the lock lifts.
func (l *Lockout) Spend(key string) (ok bool, until time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clock.Now()
	t := l.seen[key]
	if t == nil {
		t = &tries{}
		l.seen[key] = t
	}
	if now.Before(t.until) {
		return false, t.until
	}
	kept := t.at[:0]
	for _, at := range t.at {
		if now.Sub(at) < l.keep {
			kept = append(kept, at)
		}
	}
	t.at = append(kept, now)
	t.until = l.lockedUntil(t.at, now)
	return true, time.Time{}
}

// lockedUntil is when a lock the tries reach lifts, or zero for none.
func (l *Lockout) lockedUntil(at []time.Time, now time.Time) time.Time {
	var until time.Time
	for _, r := range l.rules {
		n := 0
		for _, a := range at {
			if now.Sub(a) < r.Per {
				n++
			}
		}
		if n >= r.N && now.Add(r.Per).After(until) {
			until = now.Add(r.Per)
		}
	}
	return until
}

// Refund gives back a try that turned out right. The try it gives back was
// let through, so no rule had locked the key before it.
func (l *Lockout) Refund(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	t := l.seen[key]
	if t == nil || len(t.at) == 0 {
		return
	}
	t.at = t.at[:len(t.at)-1]
	t.until = time.Time{}
	if len(t.at) == 0 {
		delete(l.seen, key)
	}
}

// Locked reports whether key is locked now, and until when.
func (l *Lockout) Locked(key string) (bool, time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if t := l.seen[key]; t != nil && l.clock.Now().Before(t.until) {
		return true, t.until
	}
	return false, time.Time{}
}

// Clear forgets key's tries and lifts its lock.
func (l *Lockout) Clear(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.seen, key)
}
