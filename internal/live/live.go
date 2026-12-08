// Package live is an in-process topic broker for opaque wake signals.
// Fold runs as a single process (DATA_DIR/server.lock), so subscribers wait
// on buffered zero-byte channels and pull fresh authorized HTML over htmx.
package live

import (
	"sync"
)

const (
	// DefaultMaxGlobal bounds total concurrent live streams on a small VPS.
	DefaultMaxGlobal = 256
	// DefaultMaxPerClient bounds concurrent live streams per client key.
	DefaultMaxPerClient = 6
)

// Broker fans out opaque topic wakes to active subscribers without ever
// blocking writers or background job workers.
type Broker struct {
	maxGlobal    int
	maxPerClient int

	mu       sync.Mutex
	closed   bool
	done     chan struct{}
	total    int
	byClient map[string]int
	topics   map[string]map[chan struct{}]struct{}
	ver      map[string]uint64
}

// New returns a Broker with the given global and per-client stream caps.
// Non-positive caps fall back to DefaultMaxGlobal and DefaultMaxPerClient.
func New(maxGlobal, maxPerClient int) *Broker {
	if maxGlobal <= 0 {
		maxGlobal = DefaultMaxGlobal
	}
	if maxPerClient <= 0 {
		maxPerClient = DefaultMaxPerClient
	}
	return &Broker{
		maxGlobal:    maxGlobal,
		maxPerClient: maxPerClient,
		done:         make(chan struct{}),
		byClient:     map[string]int{},
		topics:       map[string]map[chan struct{}]struct{}{},
		ver:          map[string]uint64{},
	}
}

// Version returns the current monotonic revision for topic. Reading Version
// before a database read and passing it to SubscribeSince ensures no wake
// published between page render and EventSource connect is ever missed.
func (b *Broker) Version(topic string) uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.ver[topic]
}

// Subscribe registers a stream for topic under clientKey. It returns false
// when the broker is closed or either the per-client or global cap is reached.
func (b *Broker) Subscribe(clientKey, topic string) (<-chan struct{}, func(), bool) {
	return b.subscribe(clientKey, topic, false, 0)
}

// SubscribeSince registers a stream like Subscribe, and immediately queues one
// wake if topic has already advanced past since.
func (b *Broker) SubscribeSince(clientKey, topic string, since uint64) (<-chan struct{}, func(), bool) {
	return b.subscribe(clientKey, topic, true, since)
}

func (b *Broker) subscribe(clientKey, topic string, checkSince bool, since uint64) (<-chan struct{}, func(), bool) {
	if topic == "" {
		return nil, nil, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || b.total >= b.maxGlobal || b.byClient[clientKey] >= b.maxPerClient {
		return nil, nil, false
	}
	ch := make(chan struct{}, 1)
	if checkSince && b.ver[topic] != since {
		ch <- struct{}{}
	}
	subs := b.topics[topic]
	if subs == nil {
		subs = map[chan struct{}]struct{}{}
		b.topics[topic] = subs
	}
	subs[ch] = struct{}{}
	b.total++
	b.byClient[clientKey]++

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			if subs := b.topics[topic]; subs != nil {
				delete(subs, ch)
				if len(subs) == 0 {
					delete(b.topics, topic)
				}
			}
			b.total--
			if n := b.byClient[clientKey] - 1; n <= 0 {
				delete(b.byClient, clientKey)
			} else {
				b.byClient[clientKey] = n
			}
		})
	}
	return ch, unsub, true
}

// Publish wakes every subscriber waiting on any of topics. Sends are
// non-blocking so a stalled subscriber never slows a writer or job worker.
func (b *Broker) Publish(topics ...string) {
	if len(topics) == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, topic := range topics {
		if topic == "" {
			continue
		}
		b.ver[topic]++
		for ch := range b.topics[topic] {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}
}

// Close closes Done so active SSE handlers exit immediately during shutdown.
func (b *Broker) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.closed {
		b.closed = true
		close(b.done)
	}
}

// Done is closed when Close is called.
func (b *Broker) Done() <-chan struct{} {
	return b.done
}

// Active reports the current number of active subscriptions.
func (b *Broker) Active() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.total
}
