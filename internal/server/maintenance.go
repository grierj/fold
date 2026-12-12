package server

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"sync"

	"fold/internal/accounts"
	"fold/internal/backup"
	"fold/internal/write"
)

// Admission and the transition to maintenance share one lock. Once admission
// closes, even requests still reading their body must finish before the copy.
type maintenance struct {
	ctrl   *control
	queue  *accounts.Queue
	runner *write.Runner
	ctx    context.Context
	cancel context.CancelFunc

	mu        sync.Mutex
	requests  sync.WaitGroup
	workers   sync.WaitGroup
	stop      chan struct{}
	stopQueue chan struct{}
	restoring chan struct{}
	closed    bool
	requester []byte
	restored  bool
}

func (m *maintenance) run() {
	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.resume()
}

func (m *maintenance) resume() {
	stop, stopQueue := make(chan struct{}), make(chan struct{})
	m.stop, m.stopQueue = stop, stopQueue
	m.workers.Go(func() { m.runner.Loop(m.ctx, stop) })
	m.workers.Go(func() { m.queue.Run(m.ctx, stopQueue) })
}

// Enter returns the caller's release function, or nil during maintenance.
func (m *maintenance) Enter() func() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.restoring != nil {
		return nil
	}
	m.requests.Add(1)
	return m.requests.Done
}

func (m *maintenance) Stopping() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stop
}

func (m *maintenance) drain() {
	m.requests.Wait()
	// A request admitted before the pause can still enqueue a sign-in.
	close(m.stopQueue)
	m.workers.Wait()
}

// The initiating HTTP request is one of the requests to drain. Hand off to
// the server before returning, independent of the browser's connection.
func (m *maintenance) StartRestore(name string, sessionHash []byte) bool {
	return len(sessionHash) > 0 && m.start(name, sessionHash) != nil
}

type outcome struct {
	meta backup.Meta
	err  error
}

func (m *maintenance) start(name string, sessionHash []byte) <-chan outcome {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.restoring != nil || !backup.ValidName(name) {
		return nil
	}
	m.restoring = make(chan struct{})
	close(m.stop)
	result := make(chan outcome, 1)
	go func() {
		m.drain()
		meta, err := m.restore(name, sessionHash)
		m.mu.Lock()
		m.requester = sessionHash
		m.restored = meta.Name != ""
		if !m.closed {
			m.resume()
		}
		close(m.restoring)
		m.restoring = nil
		m.mu.Unlock()
		result <- outcome{meta, err}
	}()
	return result
}

// Only the initiating browser can see the outcome, even after the old
// session has ended. This receipt grants no access to the restored database.
func (m *maintenance) RestoreResult(hash []byte) (restored, known bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.requester) == 0 || subtle.ConstantTimeCompare(m.requester, hash) != 1 {
		return false, false
	}
	m.requester = nil
	return m.restored, true
}

func (m *maintenance) restore(name string, hash []byte) (backup.Meta, error) {
	c := m.ctrl
	var meta backup.Meta
	var err error
	if hash == nil {
		meta, err = backup.Restore(m.ctx, c.exec, c.env.DataDir, name)
	} else {
		meta, err = backup.RestoreAsAdmin(m.ctx, c.exec, c.env.DataDir, name, write.Session(hash))
	}
	if meta.Name == "" {
		c.log.Error("restore failed", "backup", name, "err", err)
		return meta, err
	}
	// The replacement committed. A cleanup or logging failure must never
	// lead the operator to believe the old database is still in use.
	c.log.Warn("restored from a backup; every session ended and every link expired but unsubscribe links; email choices made since the backup are lost", "backup", meta.Name)
	if err = errors.Join(err, c.announceSetup(m.ctx), c.warnNoAdmin(m.ctx)); err != nil {
		c.log.Error("backup restored, follow-up failed", "err", err)
	}
	return meta, nil
}

func (m *maintenance) shutdown(ctx context.Context, servers ...*http.Server) error {
	m.mu.Lock()
	m.closed = true
	pending := m.restoring
	if pending == nil {
		close(m.stop)
	}
	m.mu.Unlock()

	defer m.cancel()
	stop := context.AfterFunc(ctx, m.cancel)
	defer stop()

	// Both listeners share the grace period. Shutdown leaves active sockets
	// open at the deadline, so explicitly unblock handlers reading a body.
	var listeners sync.WaitGroup
	errs := make([]error, len(servers))
	for i, srv := range servers {
		listeners.Go(func() {
			if err := srv.Shutdown(ctx); err != nil {
				errs[i] = errors.Join(err, srv.Close())
			}
		})
	}
	if pending != nil {
		<-pending
	} else {
		m.drain()
	}
	listeners.Wait()
	if err := errors.Join(errs...); err != nil {
		return err
	}
	return ctx.Err()
}
