package emit

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/feel"
	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/gates"
)

// reactionSnake is a model name as it stands in a subscription id or a collection (1001 section 4).
func reactionSnake(name string) string {
	return strings.NewReplacer("-", "_", ".", "_", " ", "_").Replace(name)
}

// runnable is a command the app runs for a reaction: its package and its M3 `run_<command>`.
type runnable struct {
	pkg, run  string
	aggregate *aggregatePlan
}

// runnable is the command of a reference as the app emits it, nil for one it has no route for.
func (a *app) runnable(r model.CommandRef) *runnable {
	for _, c := range a.contexts {
		if c.context.Name != r.BoundedContext {
			continue
		}
		for _, p := range c.aggregates {
			if p.aggregate.Name != r.Aggregate {
				continue
			}
			for _, cp := range p.commands {
				if cp.command.Name == r.Command {
					return &runnable{pkg: c.pkg, run: cp.run, aggregate: p}
				}
			}
		}
	}
	return nil
}

// policyPlan is one policy with the events it handles and the commands it sends for each of them.
type policyPlan struct {
	policy  *model.Policy
	handles []handledEvent
	emits   []emittedCommand
	// handler and key are the Go names of M10 `on_<policy>` and `key_<policy>`.
	handler, key string
}

type handledEvent struct {
	aggregate *model.Aggregate
	event     *model.Event
}

type emittedCommand struct {
	aggregate *model.Aggregate
	command   *model.Command
	ref       model.CommandRef
	run       *runnable
}

// group is the policy's subscription id; its reactions name themselves by it.
func (p *policyPlan) group() string {
	return "policy_" + reactionSnake(p.policy.Name) + "_1"
}

// policyPlans are the policies the app runs; one whose events or commands it does not have is a note.
func (a *app) policyPlans() []*policyPlan {
	m := a.model
	var out []*policyPlan
	taken := map[string]bool{}
	for i := range m.Policies {
		policy := &m.Policies[i]
		plan := &policyPlan{policy: policy}
		for _, r := range policy.Handles {
			if aggregate, event := m.Aggregate(r.BoundedContext, r.Aggregate), m.Event(r); aggregate != nil && event != nil {
				plan.handles = append(plan.handles, handledEvent{aggregate, event})
			}
		}
		missing := ""
		for _, r := range policy.Emits {
			command := m.Command(r)
			run := a.runnable(r)
			if command == nil || run == nil {
				missing = r.Command
				continue
			}
			plan.emits = append(plan.emits, emittedCommand{m.Aggregate(r.BoundedContext, r.Aggregate), command, r, run})
		}
		if missing != "" {
			a.note("policy %q: the app has no route for its command %q, so the policy is not emitted", policy.Name, missing)
			continue
		}
		if len(plan.handles) == 0 || len(plan.emits) == 0 {
			continue
		}
		name := exported(policy.Name)
		plan.handler = claimed(taken, "On"+name)
		plan.key = claimed(taken, "Key"+name)
		out = append(out, plan)
	}
	return out
}

func claimed(taken map[string]bool, name string) string {
	out := name
	for i := 2; taken[out]; i++ {
		out = name + strconv.Itoa(i)
	}
	taken[out] = true
	return out
}

// source is where a field of the emitted command comes from: a Go expression of its JSON value over the payload `p`,
// or the event field of the same name, as it is or absent.
type source struct {
	value  string
	copied bool
}

// payloadScope reads a FEEL name of a reaction from the payload `p` of its event.
func payloadScope(events []*model.Event) feel.Scope {
	return func(name string) (string, bool) {
		for _, e := range events {
			if e.Data.Has(name) {
				return fmt.Sprintf("feel.Val(p.At(%q))", key(name)), true
			}
		}
		return "", false
	}
}

// commandValues are the fields of a command the event gives it, by the mapping or else by the convention (0005); the
// rest is left out.
func (p *policyPlan) commandValues(h handledEvent, c emittedCommand) ([]*model.Field, []source, error) {
	var fields []*model.Field
	var sources []source
	if p.policy.Mapping != "" {
		mapping, err := feel.ParseMapping(p.policy.Mapping)
		if err != nil {
			return nil, nil, err
		}
		if wrong := feel.CheckMapping(mapping, gates.NamesOf(&h.event.Data), gates.NamesOf(&c.command.Data)); len(wrong) > 0 {
			return nil, nil, wrong[0]
		}
		scope := payloadScope([]*model.Event{h.event})
		for i := range c.command.Data.Fields {
			field := &c.command.Data.Fields[i]
			node, ok := mapping.Get(field.Name)
			if !ok {
				continue
			}
			var value string
			if id, isName := node.(*feel.Id); isName && h.event.Data.Has(id.Name) {
				value = fmt.Sprintf("esdm.Clone(p.At(%q))", key(id.Name))
			} else {
				code, err := feel.GoEmitter.Value(node, scope)
				if err != nil {
					return nil, nil, err
				}
				value = "esdm.FromFeel(" + code + ")"
			}
			fields, sources = append(fields, field), append(sources, source{value: value})
		}
		return fields, sources, nil
	}
	reference := ""
	if !h.aggregate.Free {
		reference = model.Camel(h.aggregate.Name) + "Id"
	}
	for i := range c.command.Data.Fields {
		field := &c.command.Data.Fields[i]
		switch {
		case reference != "" && field.Name == reference:
			fields, sources = append(fields, field), append(sources, source{value: fmt.Sprintf("esdm.Clone(p.At(%q))", key(h.aggregate.IdentityField))})
		case h.event.Data.Has(field.Name):
			fields, sources = append(fields, field), append(sources, source{copied: true})
		}
	}
	return fields, sources, nil
}

// optionalFields are the fields of a schema a mapped null leaves out: not required, and with a type.
func optionalFields(schema *model.Schema) []string {
	var out []string
	for _, f := range schema.Fields {
		if !f.Required && f.JSONType != "mixed" {
			out = append(out, strconv.Quote(key(f.Name)))
		}
	}
	return out
}

// commandData is the command's data as a Go expression over `p`.
func commandData(command *model.Command, fields []*model.Field, sources []source) string {
	var given, copied []string
	for i, field := range fields {
		if sources[i].copied {
			copied = append(copied, strconv.Quote(key(field.Name)))
			continue
		}
		given = append(given, strconv.Quote(key(field.Name)), sources[i].value)
	}
	data := "esdm.Copied(p, esdm.NewObject(" + strings.Join(given, ", ") + ")"
	if len(copied) > 0 {
		data += ", " + strings.Join(copied, ", ")
	}
	data += ")"
	return defaulted(&command.Data, "esdm.StatedOnly("+strings.Join(append([]string{data}, optionalFields(&command.Data)...), ", ")+")")
}

// defaulted is command data with the defaults of the fields it leaves out, as a caller's command has them.
func defaulted(schema *model.Schema, data string) string {
	var pairs []string
	for _, f := range schema.Fields {
		if f.HasDefault {
			pairs = append(pairs, strconv.Quote(key(f.Name)), literal(f.Default))
		}
	}
	if len(pairs) == 0 {
		return data
	}
	return "esdm.Defaulted(" + data + ", " + strings.Join(pairs, ", ") + ")"
}

// targetIDs are the ids the commands of one event act on, each a Go expression over `p`, once.
func targetIDs(emits []emittedCommand, fields [][]*model.Field, sources [][]source) []string {
	var out []string
	for i, c := range emits {
		if c.aggregate == nil || c.aggregate.Free {
			continue
		}
		for j, field := range fields[i] {
			if field.Name != c.aggregate.IdentityField {
				continue
			}
			id := sources[i][j].value
			if sources[i][j].copied {
				id = fmt.Sprintf("p.At(%q)", key(field.Name))
			}
			if !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
	}
	return out
}

// constraints are the FEEL constraints of a reaction over the payload `p` of its events, as esdm.Constraint values.
func constraints(at string, declared []model.NamedRule, events []*model.Event) ([]string, error) {
	var scopes []*feel.Names
	for _, e := range events {
		scopes = append(scopes, gates.NamesOf(&e.Data))
	}
	scope := payloadScope(events)
	var out []string
	for _, rule := range declared {
		if !rule.Feel {
			continue
		}
		node, wrong := feel.Read(rule.Rule, feel.CommonNames(scopes), feel.WantPredicate)
		if len(wrong) > 0 {
			return nil, fmt.Errorf("%s: %s: %s", at, rule.Name, wrong[0].Message)
		}
		test, err := feel.GoEmitter.Predicate(node, scope)
		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", at, rule.Name, err)
		}
		out = append(out, fmt.Sprintf("esdm.Constraint{Name: %q, Holds: %s}", rule.Name, test))
	}
	return out, nil
}

func names(list []string) string {
	quoted := make([]string, len(list))
	for i, name := range list {
		quoted[i] = "`" + name + "`"
	}
	return strings.Join(quoted, ", ")
}

// policySource is the policy's handler and lane function.
func (p *policyPlan) source(b *lines) error {
	name := p.policy.Name
	var events []*model.Event
	var eventNames, commandNames []string
	for _, h := range p.handles {
		events = append(events, h.event)
		eventNames = append(eventNames, h.event.Name)
	}
	for _, c := range p.emits {
		commandNames = append(commandNames, c.command.Name)
	}
	fields := make([][][]*model.Field, len(p.handles))
	sources := make([][][]source, len(p.handles))
	for i, h := range p.handles {
		for _, c := range p.emits {
			f, s, err := p.commandValues(h, c)
			if err != nil {
				return fmt.Errorf("policy %q: %w", name, err)
			}
			fields[i], sources[i] = append(fields[i], f), append(sources[i], s)
		}
	}
	b.add("// %s is the policy `%s` (M10 `on_%s`):", p.handler, name, reactionSnake(name))
	b.add("// %s sends %s.", names(eventNames), names(commandNames))
	b.add("func %s(ctx context.Context, store *esdm.Store, event esdm.StoredEvent) error {", p.handler)
	b.add("\tp := event.PayloadObject()")
	b.add("\tvar commands []*esdm.Object")
	b.add("\tswitch event.Type {")
	for i, h := range p.handles {
		b.add("\tcase %q:", h.event.Type)
		b.add("\t\tcommands = []*esdm.Object{")
		for j, c := range p.emits {
			b.add("\t\t\t%s,", commandData(c.command, fields[i][j], sources[i][j]))
		}
		b.add("\t\t}")
	}
	b.add("\tdefault:")
	b.add("\t\treturn nil")
	b.add("\t}")
	checks, err := constraints(fmt.Sprintf("policy %q", name), p.policy.Constraints, events)
	if err != nil {
		return err
	}
	if len(checks) > 0 {
		b.add("\tif !esdm.Holds(event, %s) {", strings.Join(checks, ", "))
		b.add("\t\treturn nil")
		b.add("\t}")
	}
	b.add("\t// Policy, source event and command index: a replay of this reaction names the same cause.")
	for index, c := range p.emits {
		b.add("\tif err := func() error {")
		b.add("\t\tcausation := esdm.CausationId(%q, event.ID, %d)", p.group(), index)
		b.add("\t\t_, refused := %s.%s(ctx, store, commands[%d], causation, &causation)", c.run.pkg, c.run.run, index)
		b.add("\t\treturn esdm.Settled(%q, causation, refused)", c.command.Domain+"."+c.ref.Aggregate+"."+c.command.Name)
		b.add("\t}(); err != nil {")
		b.add("\t\treturn err")
		b.add("\t}")
	}
	b.add("\treturn nil")
	b.add("}")
	b.blank()
	types := make([]string, len(events))
	for i, e := range events {
		types[i] = strconv.Quote(e.Type)
	}
	targets := make([][]string, len(p.handles))
	several, none := false, true
	for i := range p.handles {
		targets[i] = targetIDs(p.emits, fields[i], sources[i])
		several = several || len(targets[i]) > 1
		none = none && len(targets[i]) == 0
	}
	everyEvent := func(about, lane string) {
		b.add("// %s is the lane of `%s` (M10 `key_%s`):", p.key, name, reactionSnake(name))
		b.add("// %s", about)
		b.add("func %s(event esdm.StoredEvent) *string {", p.key)
		b.add("\tswitch event.Type {")
		b.add("\tcase %s:", strings.Join(types, ", "))
		b.add("\t\tlane := %s", lane)
		b.add("\t\treturn &lane")
		b.add("\t}")
		b.add("\treturn nil")
		b.add("}")
	}
	switch {
	case several:
		everyEvent("one event acts on several aggregates, so its events are handled one after the other.", strconv.Quote(name))
		return nil
	case none:
		everyEvent("its commands mint a fresh subject, so only the events of one source keep their order.", "event.Subject")
		return nil
	}
	first := p.emits[0].run.aggregate
	var cases lines
	for i, h := range p.handles {
		id := "nil"
		if len(targets[i]) > 0 {
			id = targets[i][0]
		}
		cases.add("\tcase %q:", h.event.Type)
		cases.add("\t\tid = %s", id)
	}
	b.add("// %s is the lane of `%s` (M10 `key_%s`):", p.key, name, reactionSnake(name))
	b.add("// the subject its commands act on, else the source subject.")
	b.add("func %s(event esdm.StoredEvent) *string {", p.key)
	if strings.Contains(cases.String(), "p.") {
		b.add("\tp := event.PayloadObject()")
	}
	b.add("\tvar id any")
	b.add("\tswitch event.Type {")
	b.WriteString(cases.String())
	b.add("\tdefault:")
	b.add("\t\treturn nil")
	b.add("\t}")
	b.add("\tlane := event.Subject")
	b.add("\tif text, ok := id.(string); ok {")
	b.add("\t\tlane = %s.%s(text)", first.ctx.pkg, first.subject)
	b.add("\t}")
	b.add("\treturn &lane")
	b.add("}")
	return nil
}

// policiesFile is policies/policies.go: every policy of the app in the package `pkg`.
func (a *app) policiesFile(pkg string, plans []*policyPlan) (string, error) {
	var body lines
	for i, p := range plans {
		if i > 0 {
			body.blank()
		}
		if err := p.source(&body); err != nil {
			return "", err
		}
	}
	code := body.String()
	var more []string
	if usesPackage(code, "feel") {
		more = append(more, a.module+"/feel")
	}
	var used []string
	for _, c := range a.contexts {
		if usesPackage(code, c.pkg) {
			used = append(used, a.module+"/"+c.pkg)
		}
	}
	slices.Sort(used)
	more = append(more, used...)
	return fmt.Sprintf("// Package %s holds the policies of the app (0005): an event in, its commands out, once per event.\npackage %s\n\n%s%s",
		pkg, pkg, imports(a.module, code, more...), code), nil
}

// usesPackage tells whether Go code calls into a package; a dotted name inside a string, like an event type, is none.
func usesPackage(code, pkg string) bool {
	return regexp.MustCompile(`(^|[^\w."])` + regexp.QuoteMeta(pkg) + `\.[A-Z]`).MatchString(code)
}
