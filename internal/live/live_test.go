package live

import (
	"context"
	"testing"
	"time"
)

func TestBrokerFanOutAndNonBlocking(t *testing.T) {
	b := New(16, 4)

	ch1, unsub1, ok := b.Subscribe("c1", "date:abc")
	if !ok {
		t.Fatal("subscribe c1 failed")
	}
	defer unsub1()

	ch2, unsub2, ok := b.Subscribe("c2", "date:abc")
	if !ok {
		t.Fatal("subscribe c2 failed")
	}
	defer unsub2()

	other, unsubOther, ok := b.Subscribe("c3", "date:xyz")
	if !ok {
		t.Fatal("subscribe c3 failed")
	}
	defer unsubOther()

	// Multiple publishes while ch1/ch2 are unread must never block.
	done := make(chan struct{})
	go func() {
		for range 100 {
			b.Publish("date:abc")
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Publish blocked on stalled subscribers")
	}

	// Both subscribers of date:abc receive one coalesced wake.
	for i, ch := range []<-chan struct{}{ch1, ch2} {
		select {
		case <-ch:
		default:
			t.Fatalf("subscriber %d missed wake", i)
		}
		select {
		case <-ch:
			t.Fatalf("subscriber %d had more than 1 buffered wake", i)
		default:
		}
	}

	// Unrelated topic receives nothing.
	select {
	case <-other:
		t.Fatal("unrelated topic received wake")
	default:
	}
}

func TestBrokerUnsubscribeCleanup(t *testing.T) {
	b := New(16, 2)

	_, unsub1, ok := b.Subscribe("c1", "setup")
	if !ok {
		t.Fatal("first subscribe failed")
	}
	_, unsub2, ok := b.Subscribe("c1", "setup")
	if !ok {
		t.Fatal("second subscribe failed")
	}
	if b.Active() != 2 {
		t.Fatalf("active = %d, want 2", b.Active())
	}

	// Calling unsub twice must be idempotent and not underflow counts.
	unsub1()
	unsub1()
	if b.Active() != 1 {
		t.Fatalf("active after double unsub = %d, want 1", b.Active())
	}

	unsub2()
	if b.Active() != 0 {
		t.Fatalf("active after all unsub = %d, want 0", b.Active())
	}

	b.mu.Lock()
	topicsLen := len(b.topics)
	clientsLen := len(b.byClient)
	b.mu.Unlock()
	if topicsLen != 0 || clientsLen != 0 {
		t.Fatalf("leaked map entries: topics=%d clients=%d", topicsLen, clientsLen)
	}
}

func TestBrokerLimits(t *testing.T) {
	b := New(3, 2)

	_, u1, ok := b.Subscribe("c1", "export")
	if !ok {
		t.Fatal("c1 #1 failed")
	}
	_, u2, ok := b.Subscribe("c1", "setup")
	if !ok {
		t.Fatal("c1 #2 failed")
	}
	// Per-client cap (2) blocks a third stream from c1.
	if _, _, ok := b.Subscribe("c1", "date:1"); ok {
		t.Fatal("per-client cap was not enforced")
	}

	// A different client can take the 3rd global slot.
	_, u3, ok := b.Subscribe("c2", "export")
	if !ok {
		t.Fatal("c2 #1 failed")
	}
	// Global cap (3) blocks a 4th stream from any client.
	if _, _, ok := b.Subscribe("c3", "export"); ok {
		t.Fatal("global cap was not enforced")
	}

	// Releasing a slot allows a new subscription again.
	u1()
	_, u4, ok := b.Subscribe("c3", "export")
	if !ok {
		t.Fatal("subscribe after release failed")
	}
	u2()
	u3()
	u4()
	if b.Active() != 0 {
		t.Fatalf("active = %d, want 0", b.Active())
	}
}

func TestBrokerShutdownExit(t *testing.T) {
	b := New(16, 4)
	ch, unsub, ok := b.Subscribe("c1", "export")
	if !ok {
		t.Fatal("subscribe failed")
	}
	defer unsub()

	ctx, cancel := context.WithCancel(context.Background())
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		select {
		case <-ch:
		case <-ctx.Done():
		case <-b.Done():
		}
	}()

	// Closing the broker exits waiting listeners immediately and rejects new ones.
	b.Close()
	b.Close() // idempotent
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatal("listener did not exit on broker Close")
	}
	if _, _, ok := b.Subscribe("c2", "export"); ok {
		t.Fatal("closed broker accepted subscription")
	}

	// Context cancel also exits listeners immediately.
	b2 := New(16, 4)
	ch2, unsub2, ok := b2.Subscribe("c1", "export")
	if !ok {
		t.Fatal("subscribe b2 failed")
	}
	defer unsub2()

	exited2 := make(chan struct{})
	go func() {
		defer close(exited2)
		select {
		case <-ch2:
		case <-ctx.Done():
		case <-b2.Done():
		}
	}()
	cancel()
	select {
	case <-exited2:
	case <-time.After(time.Second):
		t.Fatal("listener did not exit on shutdown context cancel")
	}
}

func TestBrokerSubscribeSinceCatchesUpMissedPublish(t *testing.T) {
	b := New(16, 4)
	v0 := b.Version("export")

	// When nothing changed since v0, SubscribeSince does not pre-fill a wake.
	chSame, unsubSame, ok := b.SubscribeSince("c1", "export", v0)
	if !ok {
		t.Fatal("SubscribeSince (unchanged) failed")
	}
	select {
	case <-chSame:
		t.Fatal("unexpected wake when version did not advance")
	default:
	}
	unsubSame()

	// Publish before subscribing: SubscribeSince(v0) immediately delivers a catch-up wake.
	b.Publish("export")
	chLate, unsubLate, ok := b.SubscribeSince("c1", "export", v0)
	if !ok {
		t.Fatal("SubscribeSince (stale) failed")
	}
	defer unsubLate()
	select {
	case <-chLate:
	default:
		t.Fatal("missed publish between Version and SubscribeSince")
	}
}
