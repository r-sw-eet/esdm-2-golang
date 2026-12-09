// Package process is the pure core of a process manager (proposal 0006, 1001 M11): what one event or one timer does
// to an instance, with no store and no clock of its own. The engine loads, commits and sends.
package process

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// NoPosition is the position of an instance that applied no event: below every store position.
const NoPosition int64 = -1

// Trigger is what fired a reaction: an event of the feed, or a timer when Timer is set.
type Trigger struct {
	EventType string
	Data      *pure.Object
	Timer     string
}

// IsTimer tells a timer firing.
func (t Trigger) IsTimer() bool { return t.Timer != "" }

// Arming is one timer a reaction arms; Armed false is an `at` timer whose property holds no time.
type Arming struct {
	Timer string
	Due   time.Time
	Armed bool
}

// Emit is one command a reaction may send; a nil Data sends nothing.
type Emit struct {
	Command, Type string
	// Identity is the id field of a create, minted when the rule gives none; "" for none.
	Identity string
	Data     *pure.Object
}

// Outcome is what one reaction decided (section 2, steps 1 to 5).
type Outcome struct {
	State  *pure.Object
	Cancel []string
	Arm    []Arming
	Emit   []Emit
}

// Reacted is what the rules of a manager say to a trigger.
type Reacted int

const (
	// NoReaction: none is declared for the trigger; a start event still starts and may end an instance.
	NoReaction Reacted = iota
	// Unmet: the condition does not hold, so only the position and a fired timer change.
	Unmet
	// Done: the reaction ran and its Outcome holds.
	Done
)

// Manager is the generated part of one process manager.
type Manager interface {
	Name() string
	Handles(eventType string) bool
	Starts(eventType string) bool
	// Key is the value of the correlation field as text; false when the data has none.
	Key(data *pure.Object) (string, bool)
	Initial(key string) *pure.Object
	// React gets the trigger's time: the event's recorded time or the timer's due time.
	React(trigger Trigger, state *pure.Object, at time.Time) (Reacted, *Outcome, error)
	Ends(state *pure.Object) (bool, error)
}

// Timer is one armed timer of an instance.
type Timer struct {
	ArmingID string
	Due      string
}

// Outgoing is one command of the outbox.
type Outgoing struct {
	ID, Command, Type string
	Data              *pure.Object
}

// Instance is the record of one instance that a step reads; the fields of other lanes stay with them.
type Instance struct {
	Key      string
	State    *pure.Object
	Position int64
	// Older is a record of an older release without a position: it is live, although its position says it applied nothing.
	Older     bool
	Retired   bool
	RetiredAt *int64
	Timers    map[string]Timer
	NextDue   *string
	Outbox    []Outgoing
	Halted    bool
	Failures  int64
	// FailingStep is the step the failures count for, "" for none.
	FailingStep string
}

// Clone is a copy that a step may change without touching the original.
func (i *Instance) Clone() *Instance {
	c := *i
	c.State, _ = pure.Clone(i.State).(*pure.Object)
	c.Timers = maps.Clone(i.Timers)
	if c.Timers == nil {
		c.Timers = map[string]Timer{}
	}
	c.Outbox = slices.Clone(i.Outbox)
	return &c
}

// NextDueOf is the earliest due time of the timers; the texts are UTC with milliseconds, so their order is the order in time.
func NextDueOf(timers map[string]Timer) *string {
	var first *string
	for _, t := range timers {
		if first == nil || t.Due < *first {
			due := t.Due
			first = &due
		}
	}
	return first
}

// Fresh is a new instance before its first step.
func Fresh(m Manager, key string) *Instance {
	return &Instance{Key: key, State: m.Initial(key), Position: NoPosition, Timers: map[string]Timer{}}
}

// Stored reads a record as any release may have stored it; a missing field reads as a fresh instance's.
func Stored(m Manager, record *pure.Object) (*Instance, error) {
	key, ok := record.At("_id").(string)
	if !ok {
		return nil, fmt.Errorf("the stored instance has no key: %s", pure.Text(record.At("_id")))
	}
	instance := Fresh(m, key)
	if state, ok := record.At("state").(*pure.Object); ok {
		for _, name := range state.Keys() {
			instance.State.Set(name, pure.Clone(state.At(name)))
		}
	} else if record.At("state") != nil {
		return nil, fmt.Errorf("the state of instance %s cannot be read", key)
	}
	var err error
	position, hasPosition, err := whole(record.At("position"))
	if err != nil {
		return nil, fmt.Errorf("instance %s: position: %w", key, err)
	}
	if hasPosition {
		instance.Position = position
	}
	instance.Older = !hasPosition
	instance.Retired, _ = record.At("retired").(bool)
	if at, has, err := whole(record.At("retiredAt")); err != nil {
		return nil, fmt.Errorf("instance %s: retiredAt: %w", key, err)
	} else if has {
		instance.RetiredAt = &at
	}
	if instance.Timers, err = timersOf(record.At("timers")); err != nil {
		return nil, fmt.Errorf("instance %s: %w", key, err)
	}
	if due, ok := record.At("nextDue").(string); ok {
		instance.NextDue = &due
	} else {
		instance.NextDue = NextDueOf(instance.Timers)
	}
	if instance.Outbox, err = outboxOf(record.At("outbox")); err != nil {
		return nil, fmt.Errorf("instance %s: %w", key, err)
	}
	// `false` says "not halted" as plainly as null does; an older release stored `true` or the error text.
	halted := record.At("halted")
	instance.Halted = halted != nil && halted != false
	if instance.Failures, _, err = whole(record.At("failures")); err != nil {
		return nil, fmt.Errorf("instance %s: failures: %w", key, err)
	}
	instance.FailingStep, _ = record.At("failingStep").(string)
	return instance, nil
}

func whole(value any) (int64, bool, error) {
	switch v := value.(type) {
	case nil:
		return 0, false, nil
	case json.Number:
		n, err := strconv.ParseInt(string(v), 10, 64)
		if err != nil {
			f, ferr := v.Float64()
			if ferr != nil || f != float64(int64(f)) {
				return 0, false, fmt.Errorf("%s is no whole number", v)
			}
			n = int64(f)
		}
		return n, true, nil
	case int64:
		return v, true, nil
	case int:
		return int64(v), true, nil
	}
	return 0, false, fmt.Errorf("%s is no number", pure.Text(value))
}

func timersOf(value any) (map[string]Timer, error) {
	timers := map[string]Timer{}
	if value == nil {
		return timers, nil
	}
	object, ok := value.(*pure.Object)
	if !ok {
		return nil, fmt.Errorf("the timers cannot be read: %s", pure.Text(value))
	}
	for _, name := range object.Keys() {
		t, _ := object.At(name).(*pure.Object)
		arming, okA := t.At("armingId").(string)
		due, okD := t.At("due").(string)
		if t == nil || !okA || !okD {
			return nil, fmt.Errorf("timer %s cannot be read: %s", name, pure.Text(object.At(name)))
		}
		timers[name] = Timer{ArmingID: arming, Due: due}
	}
	return timers, nil
}

func outboxOf(value any) ([]Outgoing, error) {
	if value == nil {
		return nil, nil
	}
	list, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("the outbox cannot be read: %s", pure.Text(value))
	}
	out := make([]Outgoing, 0, len(list))
	for _, item := range list {
		o, _ := item.(*pure.Object)
		id, okI := o.At("id").(string)
		command, okC := o.At("command").(string)
		ty, okT := o.At("type").(string)
		data, okD := o.At("data").(*pure.Object)
		if o == nil || !okI || !okC || !okT || !okD {
			return nil, fmt.Errorf("an outbox command cannot be read: %s", pure.Text(item))
		}
		out = append(out, Outgoing{ID: id, Command: command, Type: ty, Data: data})
	}
	return out, nil
}

// Record is the document a step sets: every field it owns, without the outbox, which only grows, and the halt.
func Record(i *Instance) *pure.Object {
	timers := pure.NewObject()
	for _, name := range slices.Sorted(maps.Keys(i.Timers)) {
		t := i.Timers[name]
		timers.Set(name, pure.NewObject("armingId", t.ArmingID, "due", t.Due))
	}
	var retiredAt, nextDue any
	if i.RetiredAt != nil {
		retiredAt = pure.Number(*i.RetiredAt)
	}
	if i.NextDue != nil {
		nextDue = *i.NextDue
	}
	return pure.NewObject("_id", i.Key, "state", pure.Clone(i.State), "position", pure.Number(i.Position), "retired", i.Retired,
		"retiredAt", retiredAt, "timers", timers, "nextDue", nextDue)
}

// Commands are outbox commands as stored.
func Commands(outbox []Outgoing) []any {
	out := make([]any, len(outbox))
	for n, o := range outbox {
		out[n] = pure.NewObject("id", o.ID, "command", o.Command, "type", o.Type, "data", pure.Clone(o.Data))
	}
	return out
}

// FeedEvent is one event of the feed as the core needs it.
type FeedEvent struct {
	ID       string
	Position int64
	Type     string
	Time     string
	Data     *pure.Object
}

// Step is the instance after one trigger and the commands it adds to the outbox.
type Step struct {
	Instance *Instance
	Commands []Outgoing
	Warnings []string
}

// Key is the instance an event belongs to; false for a type the manager does not take, and for an event of an older
// model that names no instance.
func Key(m Manager, eventType string, data *pure.Object) (string, bool) {
	if !m.Handles(eventType) {
		return "", false
	}
	key, ok := m.Key(data)
	return key, ok && key != ""
}

// KeyText is a correlation value as text: a text is itself, anything else its JSON, null none.
func KeyText(value any) (string, bool) {
	switch v := value.(type) {
	case nil:
		return "", false
	case string:
		return v, true
	}
	return pure.Text(value), true
}

// EventStep is the step a count belongs to (`failingStep`) when an event is applied.
func EventStep(eventID string) string { return "event:" + eventID }

// TimerStep is the step a count belongs to (`failingStep`) when a timer arming fires.
func TimerStep(name, arming string) string { return "timer:" + name + ":" + arming }

// OnEvent is one feed event against the instance as stored (sections 3 and 4); nil when it is ignored.
func OnEvent(m Manager, stored *Instance, event FeedEvent) (*Step, error) {
	key, ok := Key(m, event.Type, event.Data)
	if !ok {
		return nil, nil
	}
	var current *Instance
	switch {
	case stored != nil && stored.Halted:
		return nil, nil
	case stored != nil && !stored.Retired && event.Position <= stored.Position:
		return nil, nil
	case stored != nil && !stored.Retired && (stored.Older || stored.Position != NoPosition):
		current = stored.Clone()
	case stored != nil && stored.RetiredAt != nil && event.Position <= *stored.RetiredAt:
		return nil, nil
	// A retired or missing instance, or one that applied no event yet: only a start event begins one.
	case m.Starts(event.Type):
		current = Fresh(m, key)
	default:
		return nil, nil
	}
	at, err := time.Parse(time.RFC3339Nano, event.Time)
	if err != nil {
		return nil, fmt.Errorf("event %s has no time: %s", event.ID, event.Time)
	}
	trigger := Trigger{EventType: event.Type, Data: event.Data}
	step, err := apply(m, current, trigger, at, strconv.FormatInt(event.Position, 10), event.Position)
	if err != nil {
		return nil, err
	}
	step.Instance.Position = event.Position
	step.Instance.Older = false
	return step, nil
}

// OnTimer is one firing (section 7); nil when it is stale: cancelled, armed again, retired or halted.
func OnTimer(m Manager, instance *Instance, name, armed string) (*Step, error) {
	timer, ok := instance.Timers[name]
	if !ok || timer.ArmingID != armed || instance.Retired || instance.Halted {
		return nil, nil
	}
	due, err := time.Parse(time.RFC3339Nano, timer.Due)
	if err != nil {
		return nil, fmt.Errorf("timer %s has no due time: %s", name, timer.Due)
	}
	current := instance.Clone()
	// Removed in the same write as its reaction, so a firing applies once.
	delete(current.Timers, name)
	return apply(m, current, Trigger{Timer: name}, due, armed, current.Position)
}

// apply is section 2, steps 1 to 6, for one trigger.
func apply(m Manager, instance *Instance, trigger Trigger, at time.Time, triggerID string, position int64) (*Step, error) {
	step := &Step{Instance: instance}
	reacted, outcome, err := m.React(trigger, instance.State, at)
	if err != nil {
		return nil, err
	}
	switch reacted {
	case Unmet:
		instance.NextDue = NextDueOf(instance.Timers)
		return step, nil
	case Done:
		instance.State = outcome.State
		for _, name := range outcome.Cancel {
			delete(instance.Timers, name)
		}
		for _, arm := range outcome.Arm {
			if !arm.Armed {
				delete(instance.Timers, arm.Timer)
				step.Warnings = append(step.Warnings, fmt.Sprintf("timer %s not armed: its date-time is null", arm.Timer))
				continue
			}
			instance.Timers[arm.Timer] = Timer{ArmingID: pure.ArmingID(m.Name(), instance.Key, arm.Timer, triggerID), Due: pure.ISO(arm.Due)}
		}
		for index, emit := range outcome.Emit {
			if emit.Data == nil {
				continue
			}
			id := pure.OutboxID(m.Name(), instance.Key, triggerID, index)
			data := emit.Data
			if emit.Identity != "" && data.At(emit.Identity) == nil {
				data = pure.Clone(data).(*pure.Object)
				data.Set(emit.Identity, pure.MintedID(&id))
			}
			step.Commands = append(step.Commands, Outgoing{ID: id, Command: emit.Command, Type: emit.Type, Data: data})
		}
	}
	ends, err := m.Ends(instance.State)
	if err != nil {
		return nil, err
	}
	if ends {
		instance.Retired = true
		instance.RetiredAt = &position
		clear(instance.Timers)
	}
	instance.NextDue = NextDueOf(instance.Timers)
	return step, nil
}

// Stated drops the optional fields a payload leaves null, as a command from outside would not send them.
func Stated(data *pure.Object, optional []string) *pure.Object {
	if data == nil {
		return nil
	}
	for _, name := range optional {
		if value, ok := data.Get(name); ok && value == nil {
			data.Delete(name)
		}
	}
	return data
}
