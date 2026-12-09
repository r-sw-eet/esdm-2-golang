package process

import (
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// Guard is how the write of a step is guarded (R6-1): an event advances the position, a timer keeps it and names its
// arming.
type Guard struct {
	Timer    string
	ArmingID string
	Position int64
}

// EventGuard guards the step of the event at position.
func EventGuard(position int64) Guard { return Guard{Position: position} }

// TimerGuard guards the firing of one arming on an instance at position.
func TimerGuard(position int64, timer, armingID string) Guard {
	return Guard{Position: position, Timer: timer, ArmingID: armingID}
}

// IsTimer tells the guard of a firing.
func (g Guard) IsTimer() bool { return g.Timer != "" }

// Op is a comparison of a store filter, with MongoDB's meaning.
type Op int

const (
	// In: the field equals one of the values; a null value matches an absent field too.
	In Op = iota
	// Less: the field is a number below the value.
	Less
	// NotEqual: the field is absent or differs from the value.
	NotEqual
)

// Condition is one clause of a store filter. Any set: one of its conditions holds, and the rest is unused.
type Condition struct {
	Field  string
	Op     Op
	Values []any
	Any    []Condition
}

// Filter is what the stored record must match for the step to be written (0006 section 5).
func (g Guard) Filter() []Condition {
	live := Condition{Field: "halted", Op: In, Values: []any{nil, false}}
	if !g.IsTimer() {
		older := []Condition{{Field: "position", Op: Less, Values: []any{g.Position}}, {Field: "position", Op: In, Values: []any{nil}}}
		return []Condition{live, {Any: older}}
	}
	positions := []any{g.Position}
	if g.Position == NoPosition {
		positions = append(positions, nil)
	}
	return []Condition{
		live,
		{Field: "position", Op: In, Values: positions},
		{Field: "timers." + g.Timer + ".armingId", Op: In, Values: []any{g.ArmingID}},
		{Field: "parked", Op: NotEqual, Values: []any{true}},
	}
}

// Upsert tells a guard that writes a record nobody stored yet: an event step may start an instance, a firing may not.
func (g Guard) Upsert() bool { return !g.IsTimer() }

// Applies tells whether the guarded update writes, given the record stored under the key (nil: none). A record that
// misses the filter of an upsert collides on its key, so nothing is written either.
func (g Guard) Applies(stored *pure.Object) bool {
	if stored == nil {
		return g.Upsert()
	}
	return Matches(stored, g.Filter())
}

// Matches is MongoDB's reading of a filter against one record, for stores and tests that hold a record in memory.
func Matches(record *pure.Object, filter []Condition) bool {
	for _, c := range filter {
		if !holds(record, c) {
			return false
		}
	}
	return true
}

func holds(record *pure.Object, c Condition) bool {
	if c.Any != nil {
		for _, alternative := range c.Any {
			if holds(record, alternative) {
				return true
			}
		}
		return false
	}
	value, found := lookup(record, c.Field)
	switch c.Op {
	case In:
		for _, want := range c.Values {
			if equal(value, found, want) {
				return true
			}
		}
		return false
	case Less:
		got, ok := value.(interface{ Float64() (float64, error) })
		if !found || !ok {
			return false
		}
		f, err := got.Float64()
		limit, isWhole := c.Values[0].(int64)
		return err == nil && isWhole && f < float64(limit)
	case NotEqual:
		return !equal(value, found, c.Values[0])
	}
	return false
}

// equal is MongoDB's equality of a field with a value: null stands for an absent field as well.
func equal(value any, found bool, want any) bool {
	if want == nil {
		return !found || value == nil
	}
	if !found {
		return false
	}
	if n, ok := want.(int64); ok {
		want = pure.Number(n)
	}
	return pure.Same(value, want)
}

func lookup(record *pure.Object, path string) (any, bool) {
	var value any = record
	for _, part := range strings.Split(path, ".") {
		object, ok := value.(*pure.Object)
		if !ok {
			return nil, false
		}
		if value, ok = object.Get(part); !ok {
			return nil, false
		}
	}
	return value, true
}
