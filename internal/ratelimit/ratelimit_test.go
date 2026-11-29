package ratelimit

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"fold/internal/clock"
)

func TestHourlyAndDaily(t *testing.T) {
	c := clock.NewFake(time.Unix(0, 0))
	l := New(c, Rule{N: 2, Per: time.Hour}, Rule{N: 3, Per: 24 * time.Hour})
	got := []bool{l.Allow("a"), l.Allow("a"), l.Allow("a")}
	if !got[0] || !got[1] || got[2] {
		t.Fatalf("hourly limit: %v", got)
	}
	if !l.Allow("b") {
		t.Fatal("one key's limit spent another's")
	}
	c.Advance(time.Hour)
	if !l.Allow("a") || l.Allow("a") {
		t.Fatal("the daily limit should stop the fourth")
	}
	c.Advance(24 * time.Hour)
	if !l.Allow("a") {
		t.Fatal("a new day")
	}
}

// AllowN spends all its units or none: the import's daily cap takes a whole
// file's people at once.
func TestAllowN(t *testing.T) {
	c := clock.NewFake(time.Unix(0, 0))
	l := New(c, Rule{N: 10, Per: 24 * time.Hour})
	if !l.AllowN("a", 7) {
		t.Fatal("room for 7 of 10 refused")
	}
	if l.AllowN("a", 4) {
		t.Fatal("4 more fitted into the 3 left")
	}
	if !l.AllowN("a", 3) || l.Allow("a") {
		t.Fatal("a refused request spent units, or the cap was passed")
	}
	if !l.AllowN("b", 0) || !l.AllowN("b", 10) {
		t.Fatal("another key shares the cap")
	}
	c.Advance(24 * time.Hour)
	if !l.AllowN("a", 10) {
		t.Fatal("a new day")
	}
}

func TestCheckAndSpendIsAtomic(t *testing.T) {
	l := New(clock.NewFake(time.Unix(0, 0)), Rule{N: 5, Per: time.Hour})
	var ok atomic.Int32
	var wg sync.WaitGroup
	for range 100 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if l.Allow("k") {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 5 {
		t.Fatalf("%d allowed, want 5", ok.Load())
	}
}

// A full limiter still lets a newcomer in and stays at its size, so many
// strangers cannot shut out the church.
func TestFullLimiterMakesRoom(t *testing.T) {
	l := New(clock.NewFake(time.Unix(0, 0)), Rule{N: 1, Per: 24 * time.Hour})
	l.maxKeys = 10
	for i := range 10 {
		l.Allow(string(rune('a' + i)))
	}
	if !l.Allow("newcomer") {
		t.Fatal("a full limiter refused a newcomer")
	}
	if len(l.seen) != 10 {
		t.Fatalf("%d keys, want 10", len(l.seen))
	}
}

// Five wrong tries in fifteen minutes lock the key for fifteen minutes from
// the fifth; a right one is given back and never counts.
func TestLockout(t *testing.T) {
	c := clock.NewFake(time.Unix(0, 0))
	l := NewLockout(c, Rule{N: 5, Per: 15 * time.Minute})
	if ok, _ := l.Spend("pat"); !ok {
		t.Fatal("the first try")
	}
	l.Refund("pat") // right
	for i := range 5 {
		c.Advance(time.Minute)
		if ok, _ := l.Spend("pat"); !ok {
			t.Fatalf("wrong try %d refused", i+1)
		}
	}
	fifth := c.Now()
	c.Advance(time.Minute)
	ok, until := l.Spend("pat")
	if ok || !until.Equal(fifth.Add(15*time.Minute)) {
		t.Fatalf("the sixth try: %v until %v", ok, until)
	}
	if ok, _ := l.Spend("sam"); !ok {
		t.Fatal("one key's lock locked another")
	}
	c.Advance(13*time.Minute + 59*time.Second)
	if ok, _ := l.Spend("pat"); ok {
		t.Fatal("the lock lifted early")
	}
	c.Advance(time.Second)
	if ok, _ := l.Spend("pat"); !ok {
		t.Fatal("the lock did not lift after fifteen minutes")
	}
	for range 3 {
		l.Spend("pat")
	}
	if ok, _ := l.Spend("pat"); !ok {
		t.Fatal("after the lock, the count starts again")
	}
	if ok, _ := l.Spend("pat"); ok {
		t.Fatal("five more wrong tries lock it again")
	}
}

// A right fifth try is given back, so it does not lock.
func TestLockoutRightFifth(t *testing.T) {
	l := NewLockout(clock.NewFake(time.Unix(0, 0)), Rule{N: 5, Per: 15 * time.Minute})
	for range 5 {
		l.Spend("pat")
	}
	l.Refund("pat")
	if ok, _ := l.Spend("pat"); !ok {
		t.Fatal("a right fifth try locked the key")
	}
}

func TestLockoutParallel(t *testing.T) {
	l := NewLockout(clock.NewFake(time.Unix(0, 0)), Rule{N: 5, Per: 15 * time.Minute})
	var ok atomic.Int32
	var wg sync.WaitGroup
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if yes, _ := l.Spend("pat"); yes {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 5 {
		t.Fatalf("%d parallel tries went ahead", ok.Load())
	}
}

// A second, longer rule bounds steady guessing: twenty tries in a day lock
// the key for a day, however they are spaced.
func TestLockoutDaily(t *testing.T) {
	c := clock.NewFake(time.Unix(0, 0))
	l := NewLockout(c, Rule{N: 5, Per: 15 * time.Minute}, Rule{N: 20, Per: 24 * time.Hour})
	for i := range 20 {
		if ok, _ := l.Spend("pat"); !ok {
			t.Fatalf("try %d refused", i+1)
		}
		c.Advance(4 * time.Minute) // never five in fifteen minutes
	}
	ok, until := l.Spend("pat")
	if ok || !until.Equal(time.Unix(0, 0).Add(19*4*time.Minute+24*time.Hour)) {
		t.Fatalf("the twenty-first: %v until %v", ok, until)
	}
	c.Advance(24 * time.Hour)
	if ok, _ := l.Spend("pat"); !ok {
		t.Fatal("the daily lock did not lift")
	}
}

// A cleared key starts again with no tries and no lock.
func TestLockoutClear(t *testing.T) {
	l := NewLockout(clock.NewFake(time.Unix(0, 0)), Rule{N: 5, Per: 15 * time.Minute})
	for range 5 {
		l.Spend("pat")
	}
	l.Spend("sam")
	l.Clear("pat")
	if locked, _ := l.Locked("pat"); locked {
		t.Fatal("still locked")
	}
	for i := range 4 {
		if ok, _ := l.Spend("pat"); !ok {
			t.Fatalf("try %d after clearing", i+1)
		}
	}
	if ok, _ := l.Spend("pat"); !ok {
		t.Fatal("the count did not start again")
	}
	if l.seen["sam"] == nil {
		t.Fatal("clearing one key cleared another")
	}
}
