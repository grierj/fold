package rooms_test

import (
	"testing"
	"time"

	"fold/internal/rooms"
)

func TestReservationMinimumsAndConflicts(t *testing.T) {
	noon := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	hall := rooms.Room{UID: "hall", Setup: 15, Teardown: 10}
	lunch, err := hall.Reserve(noon, noon.Add(time.Hour), 15, 5)
	if err != nil {
		t.Fatal(err)
	}
	if lunch.StartsAt != noon || lunch.EndsAt != noon.Add(time.Hour) || lunch.BusyFrom() != noon.Add(-30*time.Minute) || lunch.BusyUntil() != noon.Add(75*time.Minute) {
		t.Fatal(lunch)
	}
	for _, bad := range [][2]int{{-1, 0}, {0, -1}, {rooms.MaxMinutes, 0}, {0, rooms.MaxMinutes}} {
		if _, err := hall.Reserve(noon, noon.Add(time.Hour), bad[0], bad[1]); err == nil {
			t.Errorf("invalid extras allowed: %v", bad)
		}
	}
	next, err := hall.Reserve(noon.Add(90*time.Minute), noon.Add(2*time.Hour), 0, 0)
	if err != nil || lunch.Overlaps(next) {
		t.Fatal("touching windows should fit")
	}
	earlier, err := hall.Reserve(next.StartsAt, next.EndsAt, 1, 0)
	if err != nil || !lunch.Overlaps(earlier) || !earlier.Overlaps(lunch) {
		t.Fatal("setup overlaps cleanup by one minute")
	}
	earlier.RoomUID = "other"
	if lunch.Overlaps(earlier) || lunch.Covers(earlier) {
		t.Fatal("another room affected")
	}
}

func TestChangingRoomMinimumsKeepsHeldTimes(t *testing.T) {
	r := rooms.Room{UID: "sanctuary", Setup: 15, Teardown: 5}
	at := time.Date(2026, 12, 19, 0, 5, 0, 0, time.UTC)
	hold, err := r.Reserve(at, at.Add(time.Hour), 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	r.Setup = 30
	r.Teardown = 15
	if hold.BusyFrom() != at.Add(-15*time.Minute) || hold.BusyUntil() != at.Add(65*time.Minute) {
		t.Fatal("room edit changed held times")
	}
	shorter, err := r.Reserve(at.Add(15*time.Minute), at.Add(50*time.Minute), 0, 0)
	if err != nil || !hold.Covers(shorter) {
		t.Fatal("the shorter event still fits inside its original approval")
	}
	moved, err := r.Reserve(at.Add(14*time.Minute), at.Add(50*time.Minute), 0, 0)
	if err != nil || moved.Setup != 30 || moved.Teardown != 15 || hold.Covers(moved) {
		t.Fatal("changed booking needs another minute of setup outside the approval")
	}
}
