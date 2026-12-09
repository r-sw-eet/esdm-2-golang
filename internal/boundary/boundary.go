// Package boundary is the store-neutral half of dynamic consistency boundaries (proposal 0007, 1001 M15): which
// instances a write touches, what each one reads, and whether its invariants hold after the new events.
package boundary

import (
	"slices"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// Filter is what a criteria asks of a consulted event's data (section 1): equality, joined by and/or. Exactly one of
// All, Any and Field is set; each store renders it in its own query language, so a value never enters query text.
type Filter struct {
	All, Any []Filter
	Field    string
	Value    any
}

// Eq is the filter `data.<field> = value`.
func Eq(field string, value any) Filter { return Filter{Field: field, Value: value} }

// Clause is one consulted event type with its criteria; the selector of an instance is these, joined by or.
type Clause struct {
	Type   string
	Filter Filter
}

// Invariant is a rule of a boundary over its keys and the consulted events of one instance, each `{type, data}`.
type Invariant struct {
	Name  string
	Holds func(keys *pure.Object, events []any) bool
}

// Boundary is a boundary as the model states it.
type Boundary struct {
	Name string
	// Touched are the keys of the instances an event belongs to.
	Touched  func(eventType string, data *pure.Object) []*pure.Object
	Selector func(keys *pure.Object) []Clause
	// Member is the model name of an event of the instance; false for an event it does not consult.
	Member     func(keys *pure.Object, eventType string, data *pure.Object) (string, bool)
	Invariants []Invariant
}

// Instance is one instance of a boundary.
type Instance struct {
	Boundary *Boundary
	Keys     *pure.Object
}

// Event is a stored or a new event as the boundaries read it.
type Event struct {
	Type string
	Data *pure.Object
}

// Bound is the instance a command is bound to (section 8).
type Bound struct {
	Boundary string
	Keys     *pure.Object
}

// Pair is a field or key with a value of the model.
type Pair struct {
	Name  string
	Value any
}

// Given is a key that an event field fills.
type Given struct{ Key, Field string }

// Found are the keys an event gives by one way of a criteria: asked are the fields that must have a value of the model,
// given the keys that fields fill, fixed the keys with a value of the model. A key without a value finds nothing.
func Found(data *pure.Object, asked []Pair, given []Given, fixed []Pair) (*pure.Object, bool) {
	for _, a := range asked {
		value, ok := data.Get(a.Name)
		if !ok || !pure.Same(value, a.Value) {
			return nil, false
		}
	}
	keys := pure.NewObject()
	for _, f := range fixed {
		keys.Set(f.Name, f.Value)
	}
	for _, g := range given {
		value := data.At(g.Field)
		if value == nil {
			return nil, false
		}
		keys.Set(g.Key, value)
	}
	return keys, true
}

// Plan is the instance the command is bound to, then those the new events touch, each once, in the order they touch them.
func Plan(boundaries []*Boundary, events []Event, bound *Bound) []Instance {
	var instances []Instance
	if bound != nil {
		if i := slices.IndexFunc(boundaries, func(b *Boundary) bool { return b.Name == bound.Boundary }); i >= 0 {
			instances = append(instances, Instance{boundaries[i], bound.Keys})
		}
	}
	for _, b := range boundaries {
		for _, e := range events {
			for _, keys := range b.Touched(e.Type, e.Data) {
				seen := slices.ContainsFunc(instances, func(i Instance) bool { return i.Boundary.Name == b.Name && pure.Same(i.Keys, keys) })
				if !seen {
					instances = append(instances, Instance{b, keys})
				}
			}
		}
	}
	return instances
}

// Check is the first invariant that does not hold after the new events, false when all hold. One the command names
// in `allowed-while-broken` counts only if it held before them (R10-2b).
func Check(instance Instance, stored, added []Event, allowed []string) (string, bool) {
	b, keys := instance.Boundary, instance.Keys
	members := func(events []Event) []any {
		out := []any{}
		for _, e := range events {
			if name, ok := b.Member(keys, e.Type, e.Data); ok {
				out = append(out, pure.NewObject("type", name, "data", e.Data))
			}
		}
		return out
	}
	before := members(stored)
	after := append(slices.Clone(before), members(added)...)
	for _, invariant := range b.Invariants {
		if !invariant.Holds(keys, after) && !(slices.Contains(allowed, invariant.Name) && !invariant.Holds(keys, before)) {
			return invariant.Name, true
		}
	}
	return "", false
}

// Selector is the clauses of every instance, joined by or: the one read of a write.
func Selector(instances []Instance) []Clause {
	var out []Clause
	for _, i := range instances {
		out = append(out, i.Boundary.Selector(i.Keys)...)
	}
	return out
}

// Refuse is the refusal of section 6; its body never carries a key's value.
func Refuse(command, boundary, invariant string) *pure.APIError {
	return pure.InvariantViolation(command, boundary, invariant)
}
