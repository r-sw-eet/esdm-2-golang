package boundary_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/boundary"
	"github.com/r-sw-eet/esdm-2-golang/internal/feel"
	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/gates"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// wanted is what an event field must equal in one way of a criteria: a key, or a value of the model.
type wanted struct {
	field, key string
	value      any
}

func literal(node feel.Node) (any, error) {
	switch n := node.(type) {
	case *feel.Str:
		return n.Value, nil
	case *feel.Num:
		return pure.Number(n.Value), nil
	case *feel.Bool:
		return n.Value, nil
	}
	return nil, fmt.Errorf("compare with a key or a literal, not %T", node)
}

func eventField(node feel.Node) (string, bool) {
	if p, ok := node.(*feel.Path); ok {
		if root, ok := p.Target.(*feel.Id); ok && root.Name == "event" {
			return p.Property, true
		}
	}
	return "", false
}

// sides is the event field of a comparison and what it is compared with.
func sides(n *feel.Bin) (string, feel.Node, error) {
	if n.Op != feel.OpEq {
		return "", nil, fmt.Errorf("only = is a selector")
	}
	if field, ok := eventField(n.L); ok {
		return field, n.R, nil
	}
	if field, ok := eventField(n.R); ok {
		return field, n.L, nil
	}
	return "", nil, fmt.Errorf("a comparison needs one event.<field>")
}

// alternatives is the criteria in disjunctive form: `event.a = k or event.b = k` gives two instances.
func alternatives(node feel.Node, keys []string) ([][]wanted, error) {
	switch n := node.(type) {
	case *feel.Or:
		l, err := alternatives(n.L, keys)
		if err != nil {
			return nil, err
		}
		r, err := alternatives(n.R, keys)
		return append(l, r...), err
	case *feel.And:
		l, err := alternatives(n.L, keys)
		if err != nil {
			return nil, err
		}
		r, err := alternatives(n.R, keys)
		var out [][]wanted
		for _, a := range l {
			for _, b := range r {
				out = append(out, append(slices.Clone(a), b...))
			}
		}
		return out, err
	case *feel.Bin:
		field, other, err := sides(n)
		if err != nil {
			return nil, err
		}
		if id, ok := other.(*feel.Id); ok {
			if !slices.Contains(keys, id.Name) {
				return nil, fmt.Errorf("%s is no key of identifiedBy", id.Name)
			}
			return [][]wanted{{{field: field, key: id.Name}}}, nil
		}
		value, err := literal(other)
		return [][]wanted{{{field: field, value: value}}}, err
	}
	return nil, fmt.Errorf("%T is not a selector of section 1", node)
}

// filter is the criteria as a store-neutral filter over the keys of one instance.
func filter(node feel.Node, keys *pure.Object) boundary.Filter {
	switch n := node.(type) {
	case *feel.Or:
		return boundary.Filter{Any: []boundary.Filter{filter(n.L, keys), filter(n.R, keys)}}
	case *feel.And:
		return boundary.Filter{All: []boundary.Filter{filter(n.L, keys), filter(n.R, keys)}}
	}
	field, other, _ := sides(node.(*feel.Bin))
	if id, ok := other.(*feel.Id); ok {
		return boundary.Eq(field, keys.At(id.Name))
	}
	value, _ := literal(other)
	return boundary.Eq(field, value)
}

// finder finds the instance of one way, nil when the way leaves a key open. A static key has its value whoever writes.
func finder(b *model.Boundary, way []wanted) func(*pure.Object) (*pure.Object, bool) {
	static := func(name string) (any, bool) {
		i := slices.IndexFunc(b.Keys, func(k model.BoundaryKey) bool { return k.Name == name })
		if i < 0 || b.Keys[i].Source != "static" {
			return nil, false
		}
		return b.Keys[i].Value, true
	}
	var asked, fixed []boundary.Pair
	var given []boundary.Given
	for _, w := range way {
		switch value, isStatic := static(w.key); {
		case w.key == "":
			asked = append(asked, boundary.Pair{Name: w.field, Value: w.value})
		case isStatic:
			asked = append(asked, boundary.Pair{Name: w.field, Value: value})
		default:
			given = append(given, boundary.Given{Key: w.key, Field: w.field})
		}
	}
	for _, k := range b.Keys {
		if k.Source == "static" {
			fixed = append(fixed, boundary.Pair{Name: k.Name, Value: k.Value})
			continue
		}
		if !slices.ContainsFunc(way, func(w wanted) bool { return w.key == k.Name }) {
			return nil
		}
	}
	return func(data *pure.Object) (*pure.Object, bool) { return boundary.Found(data, asked, given, fixed) }
}

type consulted struct {
	eventType, name string
	criteria        feel.Node
	finders         []func(*pure.Object) (*pure.Object, bool)
}

// boundaries are those of a model whose rules are FEEL, read straight from it, standing in for the generated code.
func boundaries(t testing.TB, m *model.Model) []*boundary.Boundary {
	t.Helper()
	var out []*boundary.Boundary
	for i := range m.Boundaries {
		b := &m.Boundaries[i]
		if !b.Feel {
			continue
		}
		plan := gates.PlanBoundary(b, m)
		if len(plan.Findings.Errors) > 0 {
			t.Fatalf("boundary %s: %v", b.Name, plan.Findings.Errors)
		}
		var keys []string
		names := feel.NewNames()
		for _, k := range b.Keys {
			keys = append(keys, k.Name)
			names.Set(k.Name, feel.AnyType)
		}
		var consults []consulted
		for _, c := range b.Consults {
			event := m.Event(c.Event)
			node, wrong := feel.Read(c.Criteria, names.Clone().With("event", feel.ObjectType(gates.NamesOf(&event.Data))), feel.WantPredicate)
			if len(wrong) > 0 {
				t.Fatalf("boundary %s, criteria of %s: %s", b.Name, event.Name, wrong[0].Message)
			}
			ways, err := alternatives(node, keys)
			if err != nil {
				t.Fatalf("boundary %s, criteria of %s: %v", b.Name, event.Name, err)
			}
			one := consulted{eventType: event.Type, name: event.Name, criteria: node}
			for _, way := range ways {
				if find := finder(b, way); find != nil {
					one.finders = append(one.finders, find)
				}
			}
			consults = append(consults, one)
		}
		of := func(eventType string) *consulted {
			i := slices.IndexFunc(consults, func(c consulted) bool { return c.eventType == eventType })
			if i < 0 {
				return nil
			}
			return &consults[i]
		}
		built := &boundary.Boundary{Name: b.Name}
		built.Touched = func(eventType string, data *pure.Object) []*pure.Object {
			var found []*pure.Object
			if c := of(eventType); c != nil {
				for _, find := range c.finders {
					if keys, ok := find(data); ok {
						found = append(found, keys)
					}
				}
			}
			return found
		}
		built.Selector = func(keys *pure.Object) []boundary.Clause {
			var clauses []boundary.Clause
			for _, c := range consults {
				clauses = append(clauses, boundary.Clause{Type: c.eventType, Filter: filter(c.criteria, keys)})
			}
			return clauses
		}
		built.Member = func(keys *pure.Object, eventType string, data *pure.Object) (string, bool) {
			c := of(eventType)
			if c == nil {
				return "", false
			}
			return c.name, holds(t, c.criteria, keys, "event", data)
		}
		for _, invariant := range plan.Invariants {
			built.Invariants = append(built.Invariants, boundary.Invariant{Name: invariant.Name, Holds: func(keys *pure.Object, events []any) bool {
				return holds(t, invariant.Node, keys, "events", events)
			}})
		}
		out = append(out, built)
	}
	return out
}

// holds runs a checked predicate over the keys of an instance and one more name.
func holds(t testing.TB, node feel.Node, keys *pure.Object, name string, value any) bool {
	t.Helper()
	ok, err := feel.Holds(node, func(id string) (feel.Value, bool) {
		if id == name {
			return gates.Plain(value), true
		}
		return gates.Plain(keys.At(id)), true
	})
	if err != nil {
		t.Fatal(err)
	}
	return ok
}
