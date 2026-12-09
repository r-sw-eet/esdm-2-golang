// Package gates holds every gate of the proposals over a resolved model. All of them run, so the author sees every
// finding at once.
package gates

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/feel"
	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// Check gives the findings of a model and its wiring files, each text once and in the order of the checks.
func Check(m *model.Model, wiring *Wiring) model.Findings {
	all := model.Findings{Errors: slices.Clone(m.Findings.Errors), Warnings: slices.Clone(m.Findings.Warnings)}
	for _, aggregate := range m.Aggregates() {
		if aggregate.StateMachine != nil {
			all.Extend(machines(aggregate, aggregate.StateMachine))
		}
		all.Extend(guards(aggregate))
		all.Extend(events(aggregate))
		found, _ := Invariants(aggregate)
		all.Extend(found)
	}
	all.Extend(values(m))
	all.Extend(allowances(m))
	all.Extend(scenarios(m))
	for i := range m.Policies {
		all.Extend(policies(&m.Policies[i], m))
	}
	for i := range m.ProcessManagers {
		all.Extend(processes(&m.ProcessManagers[i], m))
	}
	for i := range m.Boundaries {
		all.Extend(PlanBoundary(&m.Boundaries[i], m).Findings)
	}
	all.Errors = append(all.Errors, boundCommands(m)...)
	for i := range m.BoundedContexts {
		context := &m.BoundedContexts[i]
		for j := range context.ReadModels {
			all.Extend(readModel(&context.ReadModels[j]))
			all.Errors = append(all.Errors, projections(m, &context.ReadModels[j])...)
		}
		for j := range context.Queries {
			query := &context.Queries[j]
			if rm := context.ReadModel(query.ReadModel); rm != nil {
				all.Extend(queries(query, rm))
			} else {
				all.Errors = append(all.Errors, fmt.Sprintf(`core: query "%s": the read model "%s" does not exist in "%s"`, query.Name, query.ReadModel, context.Name))
			}
		}
	}
	all.Extend(wiringFindings(m, wiring))
	return model.Findings{Errors: unique(all.Errors), Warnings: unique(all.Warnings)}
}

func unique[T comparable](items []T) []T {
	var out []T
	for _, item := range items {
		if !slices.Contains(out, item) {
			out = append(out, item)
		}
	}
	return out
}

// Plain is a value of the model in the shapes FEEL reads: objects as maps, numbers as floats.
func Plain(value any) any {
	switch v := value.(type) {
	case *pure.Object:
		out := make(map[string]any, v.Len())
		for _, key := range v.Keys() {
			out[key] = Plain(v.At(key))
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = Plain(item)
		}
		return out
	case json.Number:
		f, _ := v.Float64()
		return f
	}
	return value
}

// SchemaType is the FEEL type a JSON Schema of the model declares.
func SchemaType(schema *pure.Object) feel.Type {
	plain, _ := Plain(schema).(map[string]any)
	return feel.SchemaType(plain)
}

// NamesOf are the fields of a schema with their types.
func NamesOf(schema *model.Schema) *feel.Names {
	names := feel.NewNames()
	for i := range schema.Fields {
		names.Set(schema.Fields[i].Name, SchemaType(schema.Fields[i].Schema))
	}
	return names
}

func without(names *feel.Names, name string) *feel.Names {
	out := feel.NewNames()
	names.Each(func(n string, ty feel.Type) {
		if n != name {
			out.Set(n, ty)
		}
	})
	return out
}

func textType() feel.Type { return feel.TextType(feel.TimeNone) }

func oneOf(words []string) feel.Type {
	values := make([]feel.Value, len(words))
	for i, w := range words {
		values[i] = w
	}
	return feel.Type{Kind: feel.TText, Known: feel.Known{Values: values, HasValues: true}}
}

type pair struct {
	aggregate *model.Aggregate
	command   *model.Command
}

func commands(m *model.Model) []pair {
	var out []pair
	for _, a := range m.Aggregates() {
		for i := range a.Commands {
			out = append(out, pair{a, &a.Commands[i]})
		}
	}
	return out
}

func messages(errors []*feel.Error) []string {
	out := make([]string, len(errors))
	for i, e := range errors {
		out[i] = e.Message
	}
	return out
}

// feelCode is the code of 0002 for an error of a rule: E1 the text, E2 a name, E3 the types, E4 no boolean.
func feelCode(node feel.Node, e *feel.Error) string {
	if node == nil {
		return "0002 E1"
	}
	return "0002 " + e.Code
}

// Compiled is a rule of the model with its checked tree.
type Compiled struct {
	Name string
	Node feel.Node
}

// rules are the named rules of a document compiled one by one (0002): FEEL ones are checked, prose ones are named.
func rules(at, what string, named []model.NamedRule, scopes []*feel.Names) (model.Findings, []Compiled) {
	var found model.Findings
	var compiled []Compiled
	for _, rule := range named {
		if !rule.Feel {
			found.Warnings = append(found.Warnings, fmt.Sprintf(`0002 W1: %s: %s "%s" is prose, so it is not compiled`, at, what, rule.Name))
			continue
		}
		var errors []*feel.Error
		if len(scopes) >= 2 {
			for _, s := range scopes {
				_, wrong := feel.Read(rule.Rule, s, feel.WantPredicate)
				errors = append(errors, wrong...)
			}
		}
		node, common := feel.Read(rule.Rule, feel.CommonNames(scopes), feel.WantPredicate)
		errors = append(errors, common...)
		var seen []string
		for _, e := range errors {
			if slices.Contains(seen, e.Message) {
				continue
			}
			seen = append(seen, e.Message)
			found.Errors = append(found.Errors, fmt.Sprintf(`%s: %s: %s "%s": %s`, feelCode(node, e), at, what, rule.Name, e.Message))
		}
		if node != nil {
			compiled = append(compiled, Compiled{rule.Name, node})
		}
	}
	return found, compiled
}

// allowances: every rule that allowed-while-broken names judges the command (0002 E8).
func allowances(m *model.Model) model.Findings {
	var found model.Findings
	var naming []pair
	for _, p := range commands(m) {
		if len(p.command.AllowedWhileBroken) > 0 {
			naming = append(naming, p)
		}
	}
	if len(naming) == 0 {
		return found
	}
	plans := make([]Plan, len(m.Boundaries))
	for i := range m.Boundaries {
		plans[i] = PlanBoundary(&m.Boundaries[i], m)
	}
	for _, p := range naming {
		deletes := false
		for _, e := range p.command.Publishes {
			if ev := p.aggregate.Event(e); ev != nil && ev.Lifecycle == model.Delete {
				deletes = true
			}
		}
		var known []string
		// A create has no state before it that could be broken, and a delete ends the rules with the aggregate.
		if p.command.Lifecycle != model.Create && !deletes {
			_, compiled := Invariants(p.aggregate)
			for _, c := range compiled {
				known = append(known, c.Name)
			}
		}
		for i := range m.Boundaries {
			b := &m.Boundaries[i]
			bound := p.command.Boundary == b.Name && p.command.BoundedContext == b.BoundedContext
			consulted := false
			for _, e := range plans[i].Consulted {
				consulted = consulted || publishes(p.aggregate, p.command, e)
			}
			if bound || consulted {
				for _, c := range plans[i].Invariants {
					known = append(known, c.Name)
				}
			}
		}
		for _, name := range p.command.AllowedWhileBroken {
			if !slices.Contains(known, name) {
				found.Errors = append(found.Errors, fmt.Sprintf(`0002 E8: command "%s": allowed-while-broken names "%s", which is no invariant that judges it`, p.command.Name, name))
			}
		}
	}
	return found
}

func publishes(a *model.Aggregate, c *model.Command, e *model.Event) bool {
	return e.BoundedContext == a.BoundedContext && e.Aggregate == a.Name && slices.Contains(c.Publishes, e.Name)
}

// scenarios: a command emits exactly the events it publishes, so the events a scenario expects are among them.
func scenarios(m *model.Model) model.Findings {
	var found model.Findings
	for _, feature := range m.Features {
		aggregate := m.Aggregate(feature.BoundedContext, feature.Aggregate)
		for _, scenario := range feature.Scenarios {
			at := fmt.Sprintf(`core: feature "%s": scenario "%s"`, feature.Name, scenario.Name)
			var command *model.Command
			if aggregate != nil {
				command = aggregate.Command(scenario.CommandName)
			}
			if command == nil {
				found.Errors = append(found.Errors, fmt.Sprintf(`%s: the command "%s" does not exist`, at, scenario.CommandName))
				continue
			}
			if scenario.IsRejection {
				continue
			}
			for _, expected := range scenario.ThenEvents {
				if !slices.Contains(command.Publishes, expected.Event) {
					found.Errors = append(found.Errors, fmt.Sprintf(`%s: "%s" does not publish "%s"; a further event belongs in a policy`, at, command.Name, expected.Event))
				}
			}
		}
	}
	return found
}

// projections: a projection of an event that does not exist would leave its rows as they are, and nobody would know why.
func projections(m *model.Model, rm *model.ReadModel) []string {
	at := fmt.Sprintf(`core: read model "%s"`, rm.Name)
	key := rm.Key()
	event := func(p model.Projection) *model.Event {
		return m.Event(model.EventRef{BoundedContext: p.BoundedContext, Aggregate: p.Aggregate, Event: p.Event})
	}
	var found []*model.Event
	for _, p := range rm.Projections {
		if e := event(p); e != nil {
			found = append(found, e)
		}
	}
	var anchor *model.Event
	for _, e := range found {
		if e.Lifecycle == model.Create {
			anchor = e
			break
		}
	}
	if anchor == nil && len(found) > 0 {
		anchor = found[0]
	}
	var errors []string
	for _, e := range found {
		for _, field := range e.Data.Fields {
			column := rm.Columns.Field(field.Name)
			if column == nil {
				continue
			}
			if other := feel.Mismatch(SchemaType(field.Schema), SchemaType(column.Schema)); other != "" {
				errors = append(errors, fmt.Sprintf(`%s: "%s" of "%s" %s, as the column of this name is`, at, field.Name, e.Name, other))
			}
		}
	}
	for _, p := range rm.Projections {
		if event(p) == nil {
			errors = append(errors, fmt.Sprintf(`%s: the projected event "%s" does not exist in "%s"`, at, p.Event, p.BoundedContext))
		}
	}
	// Rows that the anchor keys by a field of its own are out of reach for an event without that field.
	keyed := anchor != nil && anchor.Data.Has(key)
	for _, e := range found {
		if e.Data.Has(key) {
			continue
		}
		a := m.Aggregate(e.BoundedContext, e.Aggregate)
		if keyed || a != nil && a.Free {
			errors = append(errors, fmt.Sprintf(`%s: "%s" has no "%s", so it finds no row`, at, e.Name, key))
		}
	}
	return errors
}

func quote(s string) string { return `"` + s + `"` }

func joinQuoted(names []string) string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = quote(n)
	}
	return strings.Join(out, ", ")
}
