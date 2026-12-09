package esdm

import (
	"sync"
	"testing"
	"time"
)

func TestTheCursorMovesOverTheGapFreePrefixOnly(t *testing.T) {
	start := int64(4)
	w := NewWindow(&start, nil)
	for _, position := range []int64{5, 6, 7} {
		w.Admit(position, "h"+string(rune('0'+position)), 10)
	}
	w.Done(6)
	if got := *w.Savable(); got != 4 {
		t.Fatalf("a done event behind an open one moved the cursor to %d", got)
	}
	w.Done(5)
	if got, last := *w.Savable(), w.Last(); got != 6 || last == nil || last.ID != "6" || last.Hash != "h6" {
		t.Fatalf("cursor %d, last %+v; want 6 with the hash of 6", got, last)
	}
	w.Done(7)
	if got := *w.Savable(); got != 7 || w.bytes != 0 {
		t.Fatalf("cursor %d with %d bytes left; want 7 and none", got, w.bytes)
	}
}

func TestOneKeyGoesInLineOtherKeysBesideIt(t *testing.T) {
	var lanes Lanes
	var mu sync.Mutex
	var order []string
	release := make(chan struct{})
	first := lanes.Queue("a", func() {
		<-release
		mu.Lock()
		order = append(order, "a1")
		mu.Unlock()
	})
	second := lanes.Queue("a", func() {
		mu.Lock()
		order = append(order, "a2")
		mu.Unlock()
	})
	other := lanes.Queue("b", func() {
		mu.Lock()
		order = append(order, "b1")
		mu.Unlock()
	})
	var wait sync.WaitGroup
	// The second step of a starts first, and still waits for the first.
	wait.Go(second)
	wait.Go(first)
	wait.Go(other)
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	if len(order) != 1 || order[0] != "b1" {
		t.Fatalf("before a1 ended: %v, want only b1", order)
	}
	mu.Unlock()
	close(release)
	wait.Wait()
	if order[1] != "a1" || order[2] != "a2" {
		t.Fatalf("order %v, want a1 before a2", order)
	}
	if len(lanes.tails) != 0 {
		t.Fatalf("%d lanes left behind", len(lanes.tails))
	}
}
