package gates

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/feel"
	"github.com/r-sw-eet/esdm-2-golang/internal/model"
)

// Plan is what the other gates and the emitter need to know of a boundary. A prose one consults nothing.
type Plan struct {
	Findings  model.Findings
	Consulted []*model.Event
	// Invariants are checked, so their filters and date comparisons are marked.
	Invariants []Compiled
}

type keyField struct{ key, field string }

// compared are the keys of the criteria with the event fields they are compared with. Only `event.<field> = <key or
// literal>` under `and` and `or` can be looked up in a store.
func compared(node feel.Node, event *model.Event, keys []string) ([]keyField, error) {
	var l, r feel.Node
	switch n := node.(type) {
	case *feel.Or:
		return both(n.L, n.R, event, keys)
	case *feel.And:
		return both(n.L, n.R, event, keys)
	case *feel.Bin:
		if n.Op != feel.OpEq {
			return nil, errors.New(`only "=" comparisons are allowed`)
		}
		l, r = n.L, n.R
	default:
		return nil, errors.New(`only "=" comparisons are allowed`)
	}
	field := func(node feel.Node) (string, bool) {
		if p, ok := node.(*feel.Path); ok {
			if root, ok := p.Target.(*feel.Id); ok && root.Name == "event" {
				return p.Property, true
			}
		}
		return "", false
	}
	name, ok := field(l)
	other := r
	if !ok {
		if name, ok = field(r); !ok {
			return nil, errors.New("a comparison needs event.<field> on one side")
		}
		other = l
	}
	if !event.Data.Has(name) {
		return nil, fmt.Errorf(`"%s" has no data property "%s"`, event.Name, name)
	}
	switch o := other.(type) {
	case *feel.Id:
		if slices.Contains(keys, o.Name) {
			return []keyField{{o.Name, name}}, nil
		}
		return nil, fmt.Errorf(`"%s" is not a key of identifiedBy`, o.Name)
	case *feel.Str, *feel.Num, *feel.Bool:
		return nil, nil
	}
	return nil, errors.New("the other side must be a key or a literal")
}

func both(l, r feel.Node, event *model.Event, keys []string) ([]keyField, error) {
	left, err := compared(l, event, keys)
	if err != nil {
		return nil, err
	}
	right, err := compared(r, event, keys)
	if err != nil {
		return nil, err
	}
	return append(left, right...), nil
}

// IsBound tells a command bound to the boundary.
func IsBound(command *model.Command, boundary *model.Boundary) bool {
	return command.Boundary == boundary.Name && command.BoundedContext == boundary.BoundedContext
}

// givenType is the type of what gives a field of a free-standing event its value: the command, else the key of its name.
func givenType(command *model.Command, name string, keys []model.BoundaryKey) feel.Type {
	var key *model.BoundaryKey
	for i := range keys {
		if keys[i].Name == name {
			key = &keys[i]
			break
		}
	}
	field := command.Data.Field(name)
	if field == nil && key != nil && key.Source == "command-payload" && key.HasField {
		field = command.Data.Field(key.Field)
	}
	switch {
	case field != nil:
		return SchemaType(field.Schema)
	case key != nil:
		return textType()
	}
	return feel.AnyType
}

// boundCommands is the gate of the commands bound to a boundary (section 8), also for a boundary that is prose.
func boundCommands(m *model.Model) []string {
	var errors []string
	for _, p := range commands(m) {
		command := p.command
		if command.Boundary == "" {
			continue
		}
		at := func(code, message string) string {
			return fmt.Sprintf(`0007 %s: command "%s": %s`, code, command.Name, message)
		}
		var boundary *model.Boundary
		for i := range m.Boundaries {
			if IsBound(command, &m.Boundaries[i]) {
				boundary = &m.Boundaries[i]
				break
			}
		}
		if boundary == nil {
			errors = append(errors, at("E7", fmt.Sprintf(`the boundary "%s" does not exist in "%s"`, command.Boundary, command.BoundedContext)))
			continue
		}
		for _, key := range boundary.Keys {
			if key.Source != "command-payload" {
				continue
			}
			switch f := command.Data.Field(key.Field); {
			case f == nil:
				errors = append(errors, at("E6", fmt.Sprintf(`it has no "%s" for the key "%s"`, key.Field, key.Name)))
			case !f.Required && !f.HasDefault:
				errors = append(errors, at("E6", fmt.Sprintf(`"%s" fills the key "%s" and is not required`, key.Field, key.Name)))
			}
		}
		isKey := func(name string) bool {
			return slices.ContainsFunc(boundary.Keys, func(k model.BoundaryKey) bool { return k.Name == name })
		}
		for _, name := range command.Publishes {
			event := p.aggregate.Event(name)
			if event == nil {
				continue
			}
			for i := range event.Data.Fields {
				field := &event.Data.Fields[i]
				f := command.Data.Field(field.Name)
				given := f != nil && (f.Required || f.HasDefault)
				if field.Required && !field.HasDefault && !given && !isKey(field.Name) {
					errors = append(errors, at("E9", fmt.Sprintf(`nothing fills the required "%s" of "%s"`, field.Name, event.Name)))
				}
			}
			for i := range event.Data.Fields {
				field := &event.Data.Fields[i]
				if other := feel.Mismatch(givenType(command, field.Name, boundary.Keys), SchemaType(field.Schema)); other != "" {
					errors = append(errors, at("E9", fmt.Sprintf(`what fills "%s" of "%s" %s`, field.Name, event.Name, other)))
				}
			}
		}
	}
	return errors
}

// PlanBoundary reads a boundary with every check of section 5.
func PlanBoundary(boundary *model.Boundary, m *model.Model) Plan {
	var plan Plan
	at := func(code, message string) string {
		return fmt.Sprintf(`0007 %s: boundary "%s": %s`, code, boundary.Name, message)
	}
	if !boundary.Feel {
		plan.Findings.Warnings = append(plan.Findings.Warnings, at("W4", "its rules are prose, so it is not compiled and checks nothing"))
		return plan
	}
	fail := func(code, message string) { plan.Findings.Errors = append(plan.Findings.Errors, at(code, message)) }
	warn := func(code, message string) { plan.Findings.Warnings = append(plan.Findings.Warnings, at(code, message)) }
	var keys []string
	for _, k := range boundary.Keys {
		keys = append(keys, k.Name)
	}
	for _, key := range boundary.Keys {
		if slices.Contains([]string{"event", "events", "type", "data", "item"}, key.Name) || strings.Contains(key.Name, "-") {
			fail("E3", fmt.Sprintf(`key "%s" cannot be used in FEEL`, key.Name))
		}
		if key.Source == "generated" && (!key.HasGenerator || key.Generator != "uuid") {
			fail("E8", fmt.Sprintf(`key "%s" names the generator "%s", only "uuid" is known`, key.Name, key.Generator))
		}
	}
	all := commands(m)
	first := feel.NewNames()
	for _, k := range boundary.Keys {
		if k.Source != "command-payload" {
			first.Set(k.Name, textType())
		}
	}
	scopes := []*feel.Names{first}
	for _, p := range all {
		if !IsBound(p.command, boundary) {
			continue
		}
		names := feel.NewNames()
		for _, k := range boundary.Keys {
			if !k.HasField {
				continue
			}
			if f := p.command.Data.Field(k.Field); f != nil {
				names.Set(k.Name, SchemaType(f.Schema))
			}
		}
		scopes = append(scopes, names)
	}
	keyTypes := feel.UnionNames(scopes)
	// A key that no command and no criteria give a type is open.
	withKeys := func(types *feel.Names) *feel.Names {
		out := feel.NewNames()
		for _, k := range keys {
			ty, ok := types.Get(k)
			if !ok {
				ty = feel.AnyType
			}
			out.Set(k, ty)
		}
		return out
	}

	var inCriteria []string
	for i, consult := range boundary.Consults {
		name := consult.Event.Event
		if slices.ContainsFunc(boundary.Consults[:i], func(c model.Consult) bool { return c.Event.Event == name }) {
			fail("E4", fmt.Sprintf(`event "%s" is consulted twice`, name))
		}
		if consult.Event.BoundedContext != boundary.BoundedContext {
			fail("E5", fmt.Sprintf(`event "%s" lies in another bounded context`, name))
		}
		event := m.Event(consult.Event)
		if event == nil {
			fail("E1", fmt.Sprintf(`consulted event "%s" does not exist`, name))
			continue
		}
		fields := NamesOf(&event.Data)
		node, wrong := feel.Read(consult.Criteria, withKeys(keyTypes).With("event", feel.ObjectType(fields.Clone())), feel.WantPredicate)
		var pairs []keyField
		var err error
		if node != nil {
			pairs, err = compared(node, event, keys)
			if err == nil && len(wrong) > 0 {
				err = errors.New(strings.Join(messages(wrong), ", "))
			}
		} else {
			err = errors.New(strings.Join(messages(wrong), ", "))
		}
		if err != nil {
			fail("E1", fmt.Sprintf(`criteria of "%s": %s`, name, err.Error()))
			continue
		}
		for _, p := range pairs {
			// A key is what it is compared with: the next criteria and the invariants see its type.
			if _, typed := keyTypes.Get(p.key); !typed {
				if ty, ok := fields.Get(p.field); ok {
					keyTypes.Set(p.key, ty)
				}
			}
			inCriteria = append(inCriteria, p.key)
		}
		plan.Consulted = append(plan.Consulted, event)
	}

	var datas []*feel.Names
	for _, e := range plan.Consulted {
		datas = append(datas, NamesOf(&e.Data))
	}
	var kinds []string
	for _, c := range boundary.Consults {
		kinds = append(kinds, c.Event.Event)
	}
	item := feel.NewNames()
	item.Set("type", oneOf(kinds))
	item.Set("data", feel.ObjectType(feel.UnionNames(datas)))
	scope := withKeys(keyTypes).With("events", feel.ListType(feel.ObjectType(item)))
	for _, invariant := range boundary.Invariants {
		node, wrong := feel.Read(invariant.Rule, scope, feel.WantPredicate)
		for _, e := range wrong {
			fail("E2", fmt.Sprintf(`invariant "%s": %s`, invariant.Name, e.Message))
		}
		if node == nil {
			continue
		}
		plan.Invariants = append(plan.Invariants, Compiled{invariant.Name, node})
		if feel.ReadsClock(node) {
			warn("W5", fmt.Sprintf(`invariant "%s" reads the clock, so time alone can break it`, invariant.Name))
		}
	}

	if len(boundary.Invariants) == 0 {
		warn("W1", "no invariants, so it checks nothing")
	}
	for _, e := range plan.Consulted {
		if !slices.ContainsFunc(all, func(p pair) bool { return publishes(p.aggregate, p.command, e) }) {
			warn("W2", fmt.Sprintf(`no command publishes "%s"`, e.Name))
		}
	}
	ofAggregate := slices.ContainsFunc(all, func(p pair) bool {
		return p.command.Boundary != boundary.Name && slices.ContainsFunc(plan.Consulted, func(e *model.Event) bool { return publishes(p.aggregate, p.command, e) })
	})
	if ofAggregate {
		for _, k := range boundary.Keys {
			if k.Source == "command-payload" && !slices.Contains(inCriteria, k.Name) {
				warn("W3", fmt.Sprintf(`key "%s" appears in no criteria, so a command of an aggregate cannot fill it`, k.Name))
			}
		}
	}
	return plan
}
