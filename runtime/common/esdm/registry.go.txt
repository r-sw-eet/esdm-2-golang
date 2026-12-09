package esdm

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const (
	// Subscriptions is the collection that holds every subscription's cursor and status (1001 section 4).
	Subscriptions = "subscriptions"
	// Heartbeats is where the worker's beat lives, which /health of another process reads.
	Heartbeats = "heartbeats"
	// HaltedListCap is how many halted instances /health lists per process manager; `ops status` lists every one.
	HaltedListCap = 100
	// ReadAfter is the event type a failed read of the feed reports, with the cursor it read after as its id.
	ReadAfter = "read-after"
	// DegradedAfter is how long a subscription may retry before /health shows it as degraded.
	DegradedAfter = 300 * time.Second
	// WorkerBeatStale is how long a worker may give no sign before it is shown as degraded.
	WorkerBeatStale = 60 * time.Second
)

// Ended is something that ends once and stays so; whoever waits for it is told at once.
type Ended struct {
	once sync.Once
	done chan struct{}
}

// NewEnded is one that has not ended.
func NewEnded() *Ended {
	return &Ended{done: make(chan struct{})}
}

// End ends it; a second call does nothing.
func (e *Ended) End() {
	e.once.Do(func() { close(e.done) })
}

// IsEnded tells whether it has ended.
func (e *Ended) IsEnded() bool {
	select {
	case <-e.done:
		return true
	default:
		return false
	}
}

// Done is closed once it has ended.
func (e *Ended) Done() <-chan struct{} {
	return e.done
}

// Now is a time as the stored records write it: UTC with milliseconds, so their order is the order in time.
func Now() string {
	return ISO(time.Now())
}

// started is since when this process runs: where no worker ever beat, its silence counts from here.
var started = struct {
	at   time.Time
	text string
}{time.Now(), Now()}

// Slot is what a subscription tries: one event, or the read of the feed after a cursor.
type Slot struct {
	ID   string
	Type string
}

// EventSlot is the slot of one event.
func EventSlot(id, ty string) Slot {
	return Slot{ID: id, Type: ty}
}

// ReadSlot is the read after `after`; before the first event it is shown as the read after `start`.
func ReadSlot(after *int64) Slot {
	if after == nil {
		return Slot{ID: "start", Type: ReadAfter}
	}
	return Slot{ID: fmt.Sprint(*after), Type: ReadAfter}
}

// key is the field its failures are counted under: a read is counted apart from an event of the same number.
func (s Slot) key() string {
	if s.Type == ReadAfter {
		return "read:" + s.ID
	}
	return s.ID
}

// eventPosition is the place of an event in the log; a read has none.
func (s Slot) eventPosition() *int64 {
	if s.Type == ReadAfter {
		return nil
	}
	if n, ok := Integer(s.ID); ok {
		return &n
	}
	return nil
}

// position is the place in the log, for telling the older of two; the read at `start` is before all.
func (s Slot) position() int64 {
	if n, ok := Integer(s.ID); ok {
		return n
	}
	return -1
}

// SubscriptionRow is one stored subscription: the cursor (M7) and the status side by side.
type SubscriptionRow struct {
	ID        string
	State     string
	EventID   *string
	EventType *string
	Error     *string
	Attempts  int64
	Since     *string
	Failures  map[string]int64
}

func rowOf(doc bson.D) SubscriptionRow {
	row := SubscriptionRow{State: "running", Failures: map[string]int64{}}
	if id, ok := Field(doc, "_id").(string); ok {
		row.ID = id
	}
	if state, ok := Field(doc, "state").(string); ok {
		row.State = state
	}
	row.EventID, row.EventType, row.Error, row.Since = TextField(doc, "event_id"), TextField(doc, "event_type"), TextField(doc, "error"), TextField(doc, "since")
	row.Attempts, _ = Integer(Field(doc, "attempts"))
	if failures, ok := Field(doc, "failures").(bson.D); ok {
		for _, e := range failures {
			if n, ok := Integer(e.Value); ok {
				row.Failures[e.Key] = n
			}
		}
	}
	return row
}

func text(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (r SubscriptionRow) slot() Slot {
	return EventSlot(text(r.EventID), text(r.EventType))
}

func optional(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

// Entry is the 1002 section 3 entry.
func (r SubscriptionRow) Entry() *Object {
	since := Now()
	if r.Since != nil {
		since = *r.Since
	}
	if r.State == "running" {
		return NewObject("id", r.ID, "state", "running", "event", nil, "error", nil, "attempts", Number(0), "since", since)
	}
	event := r.slot()
	return NewObject("id", r.ID, "state", r.State, "event", NewObject("id", event.ID, "type", event.Type),
		"error", optional(r.Error), "attempts", Number(r.Attempts), "since", since)
}

// trouble is an event that fails, or has no answer yet.
type trouble struct {
	halted   bool
	slot     Slot
	error    string
	attempts int
	since    string
	// still is no failure: the event has no answer yet.
	still bool
}

// shown is the event, the state and the attempts a status shows; nil is a running subscription.
type shown struct {
	slot     Slot
	halted   bool
	attempts int
	still    bool
}

func shownOf(t *trouble) *shown {
	if t == nil {
		return nil
	}
	return &shown{t.slot, t.halted, t.attempts, t.still}
}

func sameShown(a, b *shown) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// memory is what this process knows of one subscription.
type memory struct {
	failures map[string]int
	troubles map[string]*trouble
	halted   *trouble
	// shown is what the store shows, as far as this process wrote it; known tells nil (running) from not known.
	shown      *shown
	shownKnown bool
	// leftRetrying is the `retrying` a worker that is gone left in the store.
	leftRetrying bool
	// reached is up to where every event is handled by this process, or was before it started.
	reached *int64
}

func newMemory() *memory {
	return &memory{failures: map[string]int{}, troubles: map[string]*trouble{}}
}

// current is the trouble the subscription is shown with: the halt, else the oldest event still failing.
func (m *memory) current() *trouble {
	if m.halted != nil {
		return m.halted
	}
	var oldest *trouble
	for _, t := range m.troubles {
		if oldest == nil || t.slot.position() < oldest.slot.position() {
			oldest = t
		}
	}
	return oldest
}

func (m *memory) remember(slot Slot, halted bool, err string, attempts int) *trouble {
	since := Now()
	if before, ok := m.troubles[slot.key()]; ok && before.halted == halted {
		since = before.since
	}
	t := &trouble{halted: halted, slot: slot, error: err, attempts: attempts, since: since}
	m.troubles[slot.key()] = t
	return t
}

func (m *memory) setShown(s *shown) {
	m.shown, m.shownKnown = s, true
}

// fields are the status fields of a subscription document; nil is a running one.
func fields(t *trouble) bson.D {
	if t == nil {
		return Running()
	}
	state := "retrying"
	if t.halted {
		state = "halted"
	}
	return bson.D{{Key: "state", Value: state}, {Key: "event_id", Value: t.slot.ID}, {Key: "event_type", Value: t.slot.Type},
		{Key: "error", Value: t.error}, {Key: "attempts", Value: int64(t.attempts)}, {Key: "since", Value: t.since}}
}

// Running is the status of a subscription nothing is wrong with.
func Running() bson.D {
	return bson.D{{Key: "state", Value: "running"}, {Key: "event_id", Value: nil}, {Key: "event_type", Value: nil},
		{Key: "error", Value: nil}, {Key: "attempts", Value: int64(0)}, {Key: "since", Value: Now()}}
}

// Pause waits for a pause of the rule; a test makes it short.
var Pause = func(wait time.Duration) { time.Sleep(wait) }

// Durably writes until the store takes it: a count or a halt that is lost would give an event fresh tries.
func Durably[T any](id, what string, write func(ctx context.Context) (T, error)) T {
	for attempt := 1; ; attempt++ {
		ctx, cancel := Answered(context.Background())
		done, err := write(ctx)
		cancel()
		if err == nil {
			return done
		}
		if failure := Classify(err); !failure.IsTransient() {
			slog.Error(what+" was not stored", "subscription", id, "error", failure.Message)
		}
		Pause(Delay(attempt))
	}
}

// Halt is what became of a halt.
type Halt int

const (
	// HaltStored is a halt that is stored, or another one was there first.
	HaltStored Halt = iota
	// HaltPast is a stored cursor past the event, by another worker or by `ops skip`: nothing is left to do with it.
	HaltPast
	// HaltLost is a subscription without a document, so nothing can hold the halt.
	HaltLost
)

// Registry is M6 `registry`: every subscription's state, kept in the read store so the api, the worker and the repair
// CLI read the same answer. A count or a halt is stored before anything else happens.
type Registry struct {
	db     *mongo.Database
	mu     sync.Mutex
	memory map[string]*memory
	// writes is one status write at a time, so what a later state writes lands after an earlier one.
	writes        sync.Mutex
	subscriptions []string
	processes     []string
	stopping      *Ended
}

// NewRegistry is a registry on the read store for these subscription ids and process managers (model names).
func NewRegistry(db *mongo.Database, subscriptions, processes []string) *Registry {
	return &Registry{db: db, memory: map[string]*memory{}, subscriptions: subscriptions, processes: processes, stopping: NewEnded()}
}

// DB is the read store, for the cursors and the process instances.
func (r *Registry) DB() *mongo.Database {
	return r.db
}

// Stopping ends once the worker stops: its feeds read no further and start nothing.
func (r *Registry) Stopping() *Ended {
	return r.stopping
}

func (r *Registry) rows() *mongo.Collection {
	return r.db.Collection(Subscriptions)
}

// Turn passes the lock every feed of this process takes, and waits while one holds it: the turn the worker's watch counts.
func (r *Registry) Turn() {
	r.mu.Lock()
	defer r.mu.Unlock()
}

func (r *Registry) with(id string, change func(m *memory)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.memory[id]
	if !ok {
		m = newMemory()
		r.memory[id] = m
	}
	change(m)
}

// Progress is how far this process has handled a feed, and whether nothing is wrong with it.
func (r *Registry) Progress(id string) (reached *int64, clean bool) {
	r.with(id, func(m *memory) { reached, clean = m.reached, m.current() == nil && !m.leftRetrying })
	return
}

// SetReached notes up to where a feed is handled.
func (r *Registry) SetReached(id string, position *int64) {
	r.with(id, func(m *memory) { m.reached = position })
}

// SilentWorker is the `degraded` entry of a worker that gives no sign of life, by the clock of the read store.
func (r *Registry) SilentWorker(ctx context.Context) (*Object, error) {
	ctx, cancel := Answered(ctx)
	defer cancel()
	late := bson.D{{Key: "$gt", Value: bson.A{bson.D{{Key: "$subtract", Value: bson.A{"$$NOW", "$at"}}}, WorkerBeatStale.Milliseconds()}}}
	asked := mongo.Pipeline{{{Key: "$match", Value: bson.D{{Key: "_id", Value: "worker"}}}}, {{Key: "$project", Value: bson.D{{Key: "at", Value: 1}, {Key: "late", Value: late}}}}}
	cursor, err := r.db.Collection(Heartbeats).Aggregate(ctx, asked)
	if err != nil {
		return nil, err
	}
	var beats []bson.D
	if err := cursor.All(ctx, &beats); err != nil {
		return nil, err
	}
	var since *string
	switch {
	case len(beats) == 0:
		if time.Since(started.at) > WorkerBeatStale {
			since = &started.text
		}
	case Field(beats[0], "late") == true:
		text := started.text
		if at, ok := Field(beats[0], "at").(bson.DateTime); ok {
			text = ISO(at.Time())
		}
		since = &text
	}
	if since == nil {
		return nil, nil
	}
	return NewObject("id", "worker", "since", *since, "error", fmt.Sprintf("no heartbeat for %d s", WorkerBeatStale/time.Second)), nil
}

// Placed tells whether every subscription has its start position.
func (r *Registry) Placed(ctx context.Context) (bool, error) {
	ctx, cancel := Answered(ctx)
	defer cancel()
	filter := bson.D{{Key: "_id", Value: bson.D{{Key: "$in", Value: r.subscriptions}}}, {Key: "position", Value: bson.D{{Key: "$exists", Value: true}}}}
	n, err := r.rows().CountDocuments(ctx, filter)
	return n == int64(len(r.subscriptions)), err
}

func (r *Registry) row(ctx context.Context, id string) (*SubscriptionRow, error) {
	var doc bson.D
	err := r.rows().FindOne(ctx, bson.D{{Key: "_id", Value: id}}).Decode(&doc)
	if NoDocument(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	row := rowOf(doc)
	return &row, nil
}

// Register is M6 `register`: loads what the store keeps of a subscription, its halt and the failures counted so far.
func (r *Registry) Register(id string) {
	row := Durably(id, "the stored status", func(ctx context.Context) (*SubscriptionRow, error) { return r.row(ctx, id) })
	m := newMemory()
	if row != nil {
		for key, count := range row.Failures {
			m.failures[key] = int(count)
		}
		m.leftRetrying = row.State == "retrying"
	}
	r.mu.Lock()
	r.memory[id] = m
	r.mu.Unlock()
}

// FailuresOf is how many failures of the slot are counted.
func (r *Registry) FailuresOf(id string, slot Slot) (n int) {
	r.with(id, func(m *memory) { n = m.failures[slot.key()] })
	return
}

// IsTroubled tells an event that shows a failure or a standstill, which Passed has to clear.
func (r *Registry) IsTroubled(id string, slot Slot) (troubled bool) {
	r.with(id, func(m *memory) { _, troubled = m.troubles[slot.key()] })
	return
}

func live(id string) bson.D {
	return bson.D{{Key: "_id", Value: id}, {Key: "state", Value: bson.D{{Key: "$ne", Value: "halted"}}}}
}

// show stores what the subscription shows now, best effort: the store may be the one that is away.
func (r *Registry) show(id string) {
	r.writes.Lock()
	defer r.writes.Unlock()
	var next bson.D
	r.with(id, func(m *memory) {
		now := shownOf(m.current())
		if m.halted == nil && !(m.shownKnown && sameShown(m.shown, now)) {
			m.setShown(now)
			next = fields(m.current())
		}
	})
	if next == nil {
		return
	}
	ctx, cancel := Answered(context.Background())
	defer cancel()
	if _, err := r.rows().UpdateOne(ctx, live(id), bson.D{{Key: "$set", Value: next}}); err != nil {
		r.with(id, func(m *memory) { m.shown, m.shownKnown = nil, false })
		slog.Debug("status not stored", "subscription", id, "error", err)
	}
}

// Standstill is an event without an answer since `since`: shown like a retry until it passes or fails, never counted.
func (r *Registry) Standstill(id string, slot Slot, err, since string) {
	known, isNew := false, false
	r.with(id, func(m *memory) {
		if t, ok := m.troubles[slot.key()]; ok && !t.still {
			return
		}
		known = true
		if _, ok := m.troubles[slot.key()]; !ok {
			isNew = true
			m.troubles[slot.key()] = &trouble{slot: slot, error: err, since: since, still: true}
		}
	})
	if !known {
		return
	}
	if isNew {
		slog.Error(err, "subscription", id, "event", slot.ID)
	}
	r.show(id)
}

// Retrying is M6 `retrying`: a transient failure, shown and not counted.
func (r *Registry) Retrying(id string, slot Slot, err string, attempts int) {
	r.with(id, func(m *memory) { m.remember(slot, false, err, attempts) })
	r.show(id)
}

// Failed is M6 `failed`: a counted failure, stored before the next attempt, so a restart does not give fresh ones.
func (r *Registry) Failed(id string, slot Slot, err string, attempts int) {
	r.writes.Lock()
	defer r.writes.Unlock()
	var set bson.D
	r.with(id, func(m *memory) {
		m.remember(slot, false, err, attempts)
		m.failures[slot.key()] = attempts
		if m.halted == nil {
			m.setShown(shownOf(m.current()))
			set = append(fields(m.current()), bson.E{Key: "failures." + slot.key(), Value: int64(attempts)})
		}
	})
	if set == nil {
		return
	}
	Durably(id, "a failure", func(ctx context.Context) (*mongo.UpdateResult, error) {
		return r.rows().UpdateOne(ctx, live(id), bson.D{{Key: "$set", Value: set}})
	})
}

// Passed is M6 `passed`: the event passed after a failure; the subscription shows the next trouble it still has, or
// running.
func (r *Registry) Passed(id string, slot Slot) {
	r.writes.Lock()
	defer r.writes.Unlock()
	var update bson.D
	r.with(id, func(m *memory) {
		_, counted := m.failures[slot.key()]
		delete(m.failures, slot.key())
		delete(m.troubles, slot.key())
		if m.halted == nil {
			m.setShown(shownOf(m.current()))
			update = bson.D{{Key: "$set", Value: fields(m.current())}}
			if counted {
				update = append(update, bson.E{Key: "$unset", Value: bson.D{{Key: "failures." + slot.key(), Value: ""}}})
			}
		}
	})
	if update == nil {
		return
	}
	Durably(id, "a passed event", func(ctx context.Context) (*mongo.UpdateResult, error) {
		return r.rows().UpdateOne(ctx, live(id), update)
	})
}

// Connected is an open feed: a `retrying` that a stopped worker left behind ends without a new event.
func (r *Registry) Connected(id string) {
	left := false
	r.with(id, func(m *memory) {
		left = m.leftRetrying && len(m.troubles) == 0
		m.leftRetrying = false
	})
	if left {
		filter := bson.D{{Key: "_id", Value: id}, {Key: "state", Value: "retrying"}}
		Durably(id, "the open feed", func(ctx context.Context) (*mongo.UpdateResult, error) {
			return r.rows().UpdateOne(ctx, filter, bson.D{{Key: "$set", Value: Running()}})
		})
	}
}

// Halt is M6 `halt`: stored before anything else happens, and kept until `ops retry` or `ops skip`. The first one stays:
// an event that fails in another lane meanwhile is behind the cursor and comes again after the repair.
func (r *Registry) Halt(id string, slot Slot, err string, attempts int) Halt {
	r.writes.Lock()
	defer r.writes.Unlock()
	var t *trouble
	r.with(id, func(m *memory) {
		if m.halted == nil {
			remembered := *m.remember(slot, true, err, attempts)
			remembered.halted = true
			t = &remembered
		}
	})
	if t == nil {
		return HaltStored
	}
	set := append(fields(t), bson.E{Key: "failures." + slot.key(), Value: int64(attempts)})
	open := live(id)
	position := slot.eventPosition()
	if position != nil {
		open = append(open, bson.E{Key: "skipped", Value: bson.D{{Key: "$ne", Value: slot.ID}}},
			bson.E{Key: "$or", Value: bson.A{bson.D{{Key: "position", Value: bson.D{{Key: "$lt", Value: *position}}}}, bson.D{{Key: "position", Value: nil}}}})
	}
	outcome := Durably(id, "a halt", func(ctx context.Context) (Halt, error) {
		for {
			stored, err := r.rows().UpdateOne(ctx, open, bson.D{{Key: "$set", Value: set}})
			if err != nil {
				return HaltStored, err
			}
			if stored.MatchedCount > 0 {
				return HaltStored, nil
			}
			var doc bson.D
			err = r.rows().FindOne(ctx, bson.D{{Key: "_id", Value: id}}).Decode(&doc)
			if NoDocument(err) {
				return HaltLost, nil
			}
			if err != nil {
				return HaltStored, err
			}
			if Field(doc, "state") == "halted" {
				return HaltStored, nil
			}
			skipped := false
			if list, ok := Field(doc, "skipped").(bson.A); ok {
				skipped = slices.Contains(list, any(slot.ID))
			}
			if position != nil {
				if at, ok := Integer(Field(doc, "position")); skipped || ok && at >= *position {
					return HaltPast, nil
				}
			}
			// Neither: the document changed between the two calls.
		}
	})
	switch outcome {
	case HaltStored:
		slog.Error(fmt.Sprintf("subscription halted; `ops retry %s` tries the event again, `ops skip %s %s` passes over it", id, id, slot.ID),
			"critical", true, "subscription", id, "event", slot.ID, "type", slot.Type, "error", err)
		// Known only once it is stored: a halt whose write broke off is written again.
		r.with(id, func(m *memory) {
			m.setShown(shownOf(t))
			m.halted = t
		})
	case HaltPast:
		slog.Warn("the event failed for good, and the stored cursor is past it", "subscription", id, "event", slot.ID, "error", err)
	case HaltLost:
		slog.Error("the subscription has no document to store its halt in", "critical", true, "subscription", id, "event", slot.ID, "error", err)
	}
	return outcome
}

// IsHalted tells whether the stored state of the subscription is halted.
func (r *Registry) IsHalted(id string) bool {
	row := Durably(id, "the stored status", func(ctx context.Context) (*SubscriptionRow, error) { return r.row(ctx, id) })
	return row != nil && row.State == "halted"
}

// Refused is why the repair CLI did not act: a 1001 M16 error code and its text.
type Refused struct {
	Code    string
	Message string
}

func (e *Refused) Error() string {
	return e.Code + ": " + e.Message
}

// StoreRefused is a store the CLI could not reach.
func StoreRefused(message string) *Refused {
	return &Refused{Code: "STORE_UNAVAILABLE", Message: message}
}

// RefusedOf is a store error: a setting the store refuses is MISCONFIGURED, anything else STORE_UNAVAILABLE.
func RefusedOf(err error) *Refused {
	if refused, ok := err.(*Refused); ok {
		return refused
	}
	failure := Classify(err)
	switch {
	case failure.Misconfigured:
		return &Refused{Code: "MISCONFIGURED", Message: failure.Message}
	case failure.IsTransient():
		return StoreRefused(failure.Message)
	}
	return StoreRefused("the store failed: " + failure.Message)
}

// Exit is the exit code of 1001 M16: 1 refused, 2 unknown id, 3 store error.
func (e *Refused) Exit() int {
	switch e.Code {
	case "NOT_HALTED", "WRONG_EVENT":
		return 1
	case "UNKNOWN_SUBSCRIPTION", "UNKNOWN_PROCESS", "UNKNOWN_INSTANCE":
		return 2
	}
	return 3
}

// Body is the JSON the CLI prints for it.
func (e *Refused) Body() *Object {
	return NewObject("error", e.Code, "message", e.Message)
}

func notHalted(id string) *Refused {
	return &Refused{Code: "NOT_HALTED", Message: fmt.Sprintf("subscription %s is not halted", id)}
}

func (r *Registry) haltedRow(ctx context.Context, id string) (*SubscriptionRow, error) {
	if !slices.Contains(r.subscriptions, id) {
		return nil, &Refused{Code: "UNKNOWN_SUBSCRIPTION", Message: "no subscription " + id}
	}
	row, err := r.row(ctx, id)
	if err != nil {
		return nil, RefusedOf(err)
	}
	if row == nil || row.State != "halted" {
		return nil, notHalted(id)
	}
	return row, nil
}

// Retry is M6 `retry`: the halted event is tried again with fresh attempts; the worker goes on without a restart.
func (r *Registry) Retry(ctx context.Context, id string) (*Object, error) {
	ctx, cancel := Answered(ctx)
	defer cancel()
	row, err := r.haltedRow(ctx, id)
	if err != nil {
		return nil, err
	}
	return r.release(ctx, id, row, bson.D{{Key: "$set", Value: Running()}, {Key: "$unset", Value: bson.D{{Key: "failures", Value: ""}}}}, "retried")
}

// Skip is M6 `skip`: the worker passes over the halted event, and the cursor stays, since older events may still be
// open behind it; a failed read has no event to pass over.
func (r *Registry) Skip(ctx context.Context, id, eventID string) (*Object, error) {
	ctx, cancel := Answered(ctx)
	defer cancel()
	row, err := r.haltedRow(ctx, id)
	if err != nil {
		return nil, err
	}
	slot := row.slot()
	if slot.ID != eventID || slot.eventPosition() == nil {
		return nil, &Refused{Code: "WRONG_EVENT", Message: fmt.Sprintf("subscription %s is halted at %s %s, not at event %s", id, slot.Type, slot.ID, eventID)}
	}
	update := bson.D{{Key: "$set", Value: Running()}, {Key: "$addToSet", Value: bson.D{{Key: "skipped", Value: eventID}}}, {Key: "$unset", Value: bson.D{{Key: "failures", Value: ""}}}}
	released, err := r.release(ctx, id, row, update, "skipped")
	if err != nil {
		return nil, err
	}
	slog.Error(fmt.Sprintf("subscription %s skips event %s by `ops skip`", id, eventID), "critical", true, "subscription", id, "event", eventID)
	return released, nil
}

func (r *Registry) release(ctx context.Context, id string, row *SubscriptionRow, update bson.D, done string) (*Object, error) {
	slot := row.slot()
	released, err := r.rows().UpdateOne(ctx, bson.D{{Key: "_id", Value: id}, {Key: "state", Value: "halted"}, {Key: "event_id", Value: slot.ID}}, update)
	if err != nil {
		return nil, RefusedOf(err)
	}
	if released.MatchedCount != 1 {
		return nil, notHalted(id)
	}
	return NewObject(done, id, "event", NewObject("id", slot.ID, "type", slot.Type)), nil
}

// All is every declared subscription as the store holds it, sorted by id.
func (r *Registry) All(ctx context.Context) ([]SubscriptionRow, error) {
	ctx, cancel := Answered(ctx)
	defer cancel()
	cursor, err := r.rows().Find(ctx, bson.D{{Key: "_id", Value: bson.D{{Key: "$in", Value: r.subscriptions}}}})
	if err != nil {
		return nil, err
	}
	var stored []bson.D
	if err := cursor.All(ctx, &stored); err != nil {
		return nil, err
	}
	rows := map[string]SubscriptionRow{}
	for _, id := range r.subscriptions {
		rows[id] = SubscriptionRow{ID: id, State: "running"}
	}
	for _, doc := range stored {
		row := rowOf(doc)
		rows[row.ID] = row
	}
	ids := make([]string, 0, len(rows))
	for id := range rows {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]SubscriptionRow, len(ids))
	for i, id := range ids {
		out[i] = rows[id]
	}
	return out, nil
}

// Process is the model name of the process manager `pm_<name>_1`.
func (r *Registry) Process(id string) (string, error) {
	for _, name := range r.processes {
		if ProcessID(name) == id {
			return name, nil
		}
	}
	return "", &Refused{Code: "UNKNOWN_PROCESS", Message: "no process manager " + id}
}

// HaltedProcesses is M6 `halted_processes`: the halted instances in instance-id order, at most limit per manager (0 for
// all). The app has no process manager, so there are none.
func (r *Registry) HaltedProcesses(context.Context, int) ([]any, error) {
	return []any{}, nil
}

// Statuses is M6 `statuses`: every subscription in the 1002 section 3 shape.
func Statuses(rows []SubscriptionRow) []any {
	out := make([]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Entry())
	}
	return out
}

// Halted is M6 `halted`: the halted entries.
func Halted(rows []SubscriptionRow) []any {
	out := []any{}
	for _, row := range rows {
		if row.State == "halted" {
			out = append(out, row.Entry())
		}
	}
	return out
}

// Degraded is M6 `degraded`: every subscription retrying for longer than DegradedAfter, `{ id, since, error }`.
func Degraded(rows []SubscriptionRow, now time.Time) []any {
	limit := now.Add(-DegradedAfter)
	out := []any{}
	for _, row := range rows {
		if row.State != "retrying" || row.Since == nil {
			continue
		}
		if since, err := time.Parse(time.RFC3339Nano, *row.Since); err == nil && since.Before(limit) {
			out = append(out, NewObject("id", row.ID, "since", *row.Since, "error", optional(row.Error)))
		}
	}
	return out
}

// ProcessID is a process manager's subscription id (1001 section 4).
func ProcessID(name string) string {
	return "pm_" + Snake(name) + "_1"
}

// Snake is a model name as operators see it in ids and collections (1001 section 4).
func Snake(name string) string {
	return strings.NewReplacer("-", "_", ".", "_", " ", "_").Replace(name)
}

// DurablyStored is Durably for a write whose answer nobody reads.
func DurablyStored(id, what string, write func(ctx context.Context) error) {
	Durably(id, what, func(ctx context.Context) (struct{}, error) { return struct{}{}, write(ctx) })
}

// InstanceLive is `halted` of a live instance: null, absent, or a legacy false.
func InstanceLive() bson.D {
	return bson.D{{Key: "$in", Value: bson.A{nil, false}}}
}

// ProcessDurably repeats a write while the read store is away, so a count that is lost never gives a fourth attempt;
// a duplicate key is another worker that made the record in between, and the next try finds it.
func ProcessDurably[T any](write func(ctx context.Context) (T, error)) (T, error) {
	for attempt := 1; ; attempt++ {
		ctx, cancel := Answered(context.Background())
		done, err := write(ctx)
		cancel()
		if err == nil {
			return done, nil
		}
		if !DuplicateKey(err) {
			failure := Classify(err)
			if !failure.IsTransient() {
				return done, failure
			}
			slog.Warn("the read store is away, the write is repeated", "error", failure.Message)
		}
		Pause(Delay(attempt))
	}
}

// HaltProcess is M6 `halt_process`: stores the halt of one instance; of two halts the first stays.
func HaltProcess(ctx context.Context, instances *mongo.Collection, id, key, message string, halt bson.D) error {
	slog.Error(fmt.Sprintf("instance %s halted; `ops retry-instance %s %s` tries it again", key, id, key),
		"critical", true, "process", id, "instance", key, "error", message)
	_, err := ProcessDurably(func(ctx context.Context) (struct{}, error) {
		_, err := instances.UpdateOne(ctx, bson.D{{Key: "_id", Value: key}, {Key: "halted", Value: InstanceLive()}}, halt,
			options.UpdateOne().SetUpsert(true))
		if DuplicateKey(err) {
			return struct{}{}, nil
		}
		return struct{}{}, err
	})
	return err
}
