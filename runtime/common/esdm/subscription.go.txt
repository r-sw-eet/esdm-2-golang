package esdm

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"
)

const (
	// InFlight is how many keys a subscription has in work at once; one key's events go one after another.
	InFlight = 16
	// WindowSize is how many events are taken in behind the oldest open one: the handled ones wait for the cursor.
	WindowSize = 1024
	// WindowBytes is the payloads of all of them together, as text.
	WindowBytes = 67_108_864
	// SaveEvery is how often a cursor is saved at most, over the events handled without a gap.
	SaveEvery = 100 * time.Millisecond
	// StandstillAfter is how long an event may have no answer before it shows as retrying, so a feed that stands still
	// is seen.
	StandstillAfter = 30 * time.Second
	// ReleasePoll is how often a halted subscription looks whether the repair CLI released it.
	ReleasePoll = time.Second
	// StopDeadline is how long events and requests in work may finish when the process stops.
	StopDeadline = 8 * time.Second
)

// Subscription is one event subscription: the feed it reads, and how one event is handled.
type Subscription interface {
	// SameStore fails when the event store is not the one the cursor comes from.
	SameStore(ctx context.Context, after *int64, last *Last) error
	// Settles is how long an open feed has to stay open before it counts as one that works.
	Settles() time.Duration
	Feed(ctx context.Context, after *int64) (*Feed, error)
	// Key is the lane (row, instance, target) of an event; nil passes over a type no handler of this subscription takes.
	Key(event StoredEvent) (*string, error)
	Handle(event StoredEvent) error
}

// placeOf is where an event stands in the log, and what a failure names.
func placeOf(event StoredEvent) (int64, Slot) {
	position, err := Position(event.ID)
	if err != nil {
		position = -1
	}
	return position, EventSlot(event.ID, event.Type)
}

// end is how a feed came to its end: whole (it halted, or the worker stops) or lost (its document is gone).
type end int

const (
	whole end = iota
	lost
)

// RunSubscription is M8 `run`: runs one subscription until the worker stops: it follows its feed, and while halted it
// waits for the repair CLI. It returns before a stop only when its document is gone, which ends the worker.
func RunSubscription(registry *Registry, id string, lanes *Lanes, subscription Subscription) {
	stopping := registry.Stopping()
	for attempt := 1; ; attempt++ {
		registry.Register(id)
		if !registry.IsHalted(id) {
			ended, panicked := followGuarded(registry, id, lanes, subscription)
			if panicked != nil {
				// A panic of the runner itself is no event's failure: it is told, and the feed starts over at the cursor.
				slog.Error("the runner panicked", "critical", true, "subscription", id, "error", panicked.Message)
				Pause(Delay(attempt))
			} else if ended == lost {
				return
			}
		}
		for !stopping.IsEnded() && registry.IsHalted(id) {
			select {
			case <-time.After(ReleasePoll):
			case <-stopping.Done():
			}
		}
		if stopping.IsEnded() {
			return
		}
		slog.Info("the subscription goes on", "subscription", id)
	}
}

func followGuarded(registry *Registry, id string, lanes *Lanes, subscription Subscription) (ended end, failure *Failure) {
	defer func() {
		if recovered := recover(); recovered != nil {
			failure = Panicked(recovered)
		}
	}()
	return follow(registry, id, lanes, subscription), nil
}

// reader is what every read of one feed needs.
type reader struct {
	ctx          context.Context
	registry     *Registry
	id           string
	subscription Subscription
	ended        *Ended
	skipped      map[string]bool
	mu           sync.Mutex
	feed         *Feed
}

// read is the next event of the feed, opening it first; after a failure the next call opens it again at `after`. Nil: the
// feed is open and works.
func (r *reader) read(after *int64, last *Last) (*StoredEvent, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ctx.Err() != nil {
		return nil, TransientFailure("the feed was closed")
	}
	settles := time.Duration(-1)
	if r.feed == nil {
		if err := r.subscription.SameStore(r.ctx, after, last); err != nil {
			return nil, err
		}
		feed, err := r.subscription.Feed(r.ctx, after)
		if err != nil {
			return nil, err
		}
		r.feed, settles = feed, r.subscription.Settles()
	}
	var (
		event StoredEvent
		err   error
	)
	switch {
	case settles == 0:
		return nil, nil
	case settles > 0:
		var came bool
		if event, came, err = r.feed.Within(r.ctx, settles); !came {
			return nil, nil
		}
	default:
		event, err = r.feed.Next(r.ctx)
	}
	if err != nil {
		r.feed.Close()
		r.feed = nil
		return nil, err
	}
	return &event, nil
}

// nextRead is what one read of the feed gave: connected (no event), an event with its lane, or the end of the feed.
type nextRead struct {
	connected bool
	ended     bool
	lost      bool
	event     StoredEvent
	position  int64
	slot      Slot
	keyed     Tried[*string]
}

func (r *reader) next(after *int64, last *Last) nextRead {
	got := ReadOrHalt(r.registry, r.id, after, r.ended, func() (*StoredEvent, error) { return r.read(after, last) })
	if got.Outcome != Passed {
		return nextRead{ended: true, lost: got.Outcome == Lost}
	}
	r.registry.Connected(r.id)
	if got.Value == nil {
		return nextRead{connected: true}
	}
	event := *got.Value
	position, slot := placeOf(event)
	if r.skipped[slot.ID] {
		return nextRead{event: event, position: position, slot: slot, keyed: Tried[*string]{Outcome: Past}}
	}
	keyed := ValueOrHalt(r.registry, r.id, slot, r.ended, false, false, func() (*string, error) { return r.subscription.Key(event) })
	if keyed.Outcome == Passed && keyed.Value == nil {
		slog.Debug("no handler takes this event", "subscription", r.id, "event", slot.ID, "type", slot.Type)
		if keyed.Troubled {
			r.registry.Passed(r.id, slot)
		}
	}
	return nextRead{event: event, position: position, slot: slot, keyed: keyed}
}

// running is the events being handled now, with the time their step began.
type running struct {
	mu     sync.Mutex
	events map[int64]runningEvent
}

type runningEvent struct {
	slot  Slot
	at    time.Time
	since string
}

func (r *running) add(position int64, slot Slot) {
	r.mu.Lock()
	r.events[position] = runningEvent{slot, standstillClock(), Now()}
	r.mu.Unlock()
}

func (r *running) remove(position int64) {
	r.mu.Lock()
	delete(r.events, position)
	r.mu.Unlock()
}

// standstillClock is the clock of the standstill watch; a test moves it ahead.
var standstillClock = time.Now

// watch shows every event that has no answer since StandstillAfter, on a clock of its own: a save that hangs holds up
// nothing here.
func watch(registry *Registry, id string, events *running, stop <-chan struct{}) {
	tick := time.NewTicker(SaveEvery)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
		}
		var still []runningEvent
		events.mu.Lock()
		for _, e := range events.events {
			if standstillClock().Sub(e.at) >= StandstillAfter {
				still = append(still, e)
			}
		}
		events.mu.Unlock()
		for _, e := range still {
			registry.Standstill(id, e.slot, fmt.Sprintf("no progress for %d s", StandstillAfter/time.Second), e.since)
		}
	}
}

// stepDone is an event whose step ended, with how.
type stepDone struct {
	position int64
	slot     Slot
	key      string
	tried    Tried[struct{}]
	failure  *Failure
}

// cursorSave is a save of the cursor: its position, the skipped events it passes and whether the store took it.
type cursorSave struct {
	position int64
	passed   []string
	err      error
}

func samePosition(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// follow follows the feed from the cursor until an event or a read halts the subscription, or the worker stops.
func follow(registry *Registry, id string, lanes *Lanes, subscription Subscription) end {
	start := Durably(id, "the cursor", func(ctx context.Context) (Resumed, error) { return Resume(ctx, registry.DB(), id) })
	skipped := slices.Clone(start.Skipped)
	window := NewWindow(start.Position, start.Last)
	registry.SetReached(id, start.Position)
	saved, after := start.Position, start.Position
	// Ended by a halt or a stop: no event starts, no failed one is tried again, what runs may finish.
	ended := NewEnded()
	stopping := registry.Stopping()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	passesOver := map[string]bool{}
	for _, event := range start.Skipped {
		passesOver[event] = true
	}
	r := &reader{ctx: ctx, registry: registry, id: id, subscription: subscription, ended: ended, skipped: passesOver}
	reads := make(chan nextRead, 1)
	reading := func(after *int64, last *Last) {
		go func() { reads <- r.next(after, last) }()
	}
	reading(after, window.Last())
	done := make(chan stepDone, WindowSize+InFlight+2)
	saves := make(chan cursorSave, 1)
	inWork, lanesInWork := 0, map[string]int{}
	saving := false
	outcome := whole
	var deadline <-chan time.Time
	stop := stopping.Done()
	started := &running{events: map[int64]runningEvent{}}
	watched := make(chan struct{})
	defer close(watched)
	go watch(registry, id, started, watched)
	tick := time.NewTicker(SaveEvery)
	defer tick.Stop()
loop:
	for !(ended.IsEnded() && inWork == 0) {
		select {
		case <-stop:
			stop, deadline = nil, time.After(StopDeadline)
			ended.End()
			continue
		default:
		}
		room := !ended.IsEnded() && len(lanesInWork) < InFlight && !window.IsFull()
		var readable chan nextRead
		if room {
			readable = reads
		}
		var saveable chan cursorSave
		if saving {
			saveable = saves
		}
		select {
		case <-stop:
			stop, deadline = nil, time.After(StopDeadline)
			ended.End()
		case <-deadline:
			break loop
		case d := <-done:
			inWork--
			if lanesInWork[d.key]--; lanesInWork[d.key] <= 0 {
				delete(lanesInWork, d.key)
			}
			switch {
			case d.failure != nil:
				// The failure rule itself failed: the event is closed as halted, so the runner never waits for it.
				ended.End()
				registry.Halt(id, d.slot, d.failure.Message, DeterministicAttempts)
			case d.tried.Outcome == Passed || d.tried.Outcome == Past:
				window.Done(d.position)
			case d.tried.Outcome == Lost:
				outcome = lost
			}
			registry.SetReached(id, window.Savable())
		case s := <-saveable:
			saving = false
			if s.err == nil {
				position := s.position
				saved = &position
				skipped = slices.DeleteFunc(skipped, func(event string) bool { return slices.Contains(s.passed, event) })
			} else {
				slog.Debug("cursor not saved yet", "subscription", id, "error", s.err)
			}
		case item := <-readable:
			if item.ended {
				ended.End()
				if item.lost {
					outcome = lost
				}
			} else if !item.connected {
				position := item.position
				after = &position
				handled := item.keyed.Outcome == Passed && item.keyed.Value != nil
				bytes := 0
				if handled {
					bytes = item.event.PayloadBytes()
				}
				window.Admit(item.position, item.event.Hash, bytes)
				switch {
				case item.keyed.Outcome == Open:
					ended.End()
				case item.keyed.Outcome == Lost:
					ended.End()
					outcome = lost
				case item.keyed.Outcome == Past || item.keyed.Value == nil:
					window.Done(item.position)
					registry.SetReached(id, window.Savable())
				default:
					key := *item.keyed.Value
					lanesInWork[key]++
					inWork++
					event, position, slot, troubled := item.event, item.position, item.slot, item.keyed.Troubled
					step := lanes.Queue(key, func() {
						d := stepDone{position: position, slot: slot, key: key}
						defer func() {
							if recovered := recover(); recovered != nil {
								ended.End()
								d.failure = Panicked(recovered)
							}
							done <- d
						}()
						// Behind a halt or a stop nothing starts: those events stay after the cursor.
						if ended.IsEnded() {
							d.tried = Tried[struct{}]{Outcome: Open}
							return
						}
						d.tried = HandleOrHalt(registry, id, slot, ended, troubled, func() error {
							started.add(position, slot)
							defer started.remove(position)
							return subscription.Handle(event)
						})
						// An event that does not pass ends the feed before the next event of its key starts.
						if d.tried.Outcome != Passed && d.tried.Outcome != Past {
							ended.End()
						}
					})
					go step()
				}
			}
			if !ended.IsEnded() {
				reading(after, window.Last())
			}
		case <-tick.C:
			if position := window.Savable(); position != nil && !saving && !samePosition(saved, position) {
				saving = true
				at, last, passed := *position, window.Last(), passedBy(skipped, *position)
				go func() {
					ctx, cancel := Answered(context.Background())
					defer cancel()
					saves <- cursorSave{position: at, passed: passed, err: SaveCursor(ctx, registry.DB(), id, at, last, passed)}
				}()
			}
		}
	}
	cancel()
	if position := window.Savable(); position != nil && !samePosition(saved, position) {
		passed := passedBy(skipped, *position)
		DurablyStored(id, "the cursor", func(ctx context.Context) error {
			return SaveCursor(ctx, registry.DB(), id, *position, window.Last(), passed)
		})
	}
	return outcome
}

// passedBy are the skipped events a cursor at position has passed.
func passedBy(skipped []string, position int64) []string {
	var out []string
	for _, event := range skipped {
		if at, ok := Integer(event); ok && at <= position {
			out = append(out, event)
		}
	}
	return out
}

// Lanes is one step at a time per key, in the order the steps were queued; other keys go on beside it, so a slow or
// failing key never holds up another one.
type Lanes struct {
	mu      sync.Mutex
	tails   map[string]lane
	tickets uint64
}

type lane struct {
	ticket uint64
	done   chan struct{}
}

// Queue is M8 `lanes.queue`: the place in line is taken by this call, not when the returned step first runs.
func (l *Lanes) Queue(key string, task func()) func() {
	done := make(chan struct{})
	l.mu.Lock()
	if l.tails == nil {
		l.tails = map[string]lane{}
	}
	ticket := l.tickets
	l.tickets++
	before, waits := l.tails[key]
	l.tails[key] = lane{ticket, done}
	l.mu.Unlock()
	return func() {
		// A step that ends in any way wakes the next one, so a failed step never blocks its lane.
		defer close(done)
		if waits {
			<-before.done
		}
		defer func() {
			l.mu.Lock()
			if tail, ok := l.tails[key]; ok && tail.ticket == ticket {
				delete(l.tails, key)
			}
			l.mu.Unlock()
		}()
		task()
	}
}

// Window is the admitted positions in feed order; the savable cursor is the last one of the done prefix.
type Window struct {
	open    []admitted
	reached *int64
	last    *Last
	bytes   int
}

type admitted struct {
	position int64
	hash     string
	bytes    int
	done     bool
}

// NewWindow is a window that starts after a cursor.
func NewWindow(start *int64, last *Last) *Window {
	return &Window{reached: start, last: last}
}

// IsFull tells whether the next event has to wait for the oldest open one.
func (w *Window) IsFull() bool {
	return len(w.open) > WindowSize || w.bytes >= WindowBytes
}

// Admit is M8 `window.admit`: takes the next event of the feed in line.
func (w *Window) Admit(position int64, hash string, bytes int) {
	w.bytes += bytes
	w.open = append(w.open, admitted{position: position, hash: hash, bytes: bytes})
}

// Done is M8 `window.done`: an event is handled; the gap-free prefix moves on.
func (w *Window) Done(position int64) {
	if i, found := slices.BinarySearchFunc(w.open, position, func(a admitted, p int64) int {
		switch {
		case a.position < p:
			return -1
		case a.position > p:
			return 1
		}
		return 0
	}); found {
		w.open[i].done = true
	}
	for len(w.open) > 0 && w.open[0].done {
		event := w.open[0]
		w.open = w.open[1:]
		w.bytes -= event.bytes
		position := event.position
		w.reached = &position
		if event.hash != "" {
			w.last = &Last{ID: fmt.Sprint(event.position), Hash: event.hash}
		}
	}
}

// Savable is the cursor the done prefix allows.
func (w *Window) Savable() *int64 {
	return w.reached
}

// Last is the newest event of the done prefix whose hash is known.
func (w *Window) Last() *Last {
	return w.last
}
