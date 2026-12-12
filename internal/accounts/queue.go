package accounts

import (
	"context"
	"log/slog"

	"fold/internal/write"
)

// Queue decouples the public response from account lookups. Even a full
// queue must return the same answer without waiting for the writer.
type Queue struct {
	exec *write.Executor
	log  *slog.Logger
	ch   chan write.Command
}

func NewQueue(e *write.Executor, log *slog.Logger) *Queue {
	return &Queue{exec: e, log: log, ch: make(chan write.Command, 256)}
}

// Add queues a command to run as the system. It never blocks.
func (q *Queue) Add(c write.Command) {
	select {
	case q.ch <- c:
	default:
		q.log.Warn("queue full, request dropped", "action", c.Action())
	}
}

// Close stop after HTTP intake ends. Cancellation is reserved for a hard
// deadline so an in-flight command can commit before the worker drains.
func (q *Queue) Run(ctx context.Context, stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			q.Drain(ctx)
			return
		case <-ctx.Done():
			return
		case c := <-q.ch:
			q.handle(ctx, c)
		}
	}
}

func (q *Queue) handle(ctx context.Context, c write.Command) {
	if err := q.exec.Run(ctx, write.System(), c); err != nil {
		q.log.Error("queued request", "action", c.Action(), "err", err)
	}
}

// Drain handles everything queued, then returns. Tests use it in place of
// Run, so nothing happens behind their back.
func (q *Queue) Drain(ctx context.Context) {
	for ctx.Err() == nil {
		select {
		case c := <-q.ch:
			q.handle(ctx, c)
		default:
			return
		}
	}
}
