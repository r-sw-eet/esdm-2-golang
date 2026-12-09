package emit

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/feel"
	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/gates"
)

// processPlan is one process manager the app runs (0006): its Go type and the commands its reactions send.
type processPlan struct {
	pm       *model.ProcessManager
	name     string
	commands map[string]*runnable
}

// processPlans are the process managers the app compiles; prose ones and those that send a command the app has no
// route for are notes.
func (a *app) processPlans() []*processPlan {
	var out []*processPlan
	taken := map[string]bool{}
	for i := range a.model.ProcessManagers {
		pm := &a.model.ProcessManagers[i]
		if !pm.Feel {
			a.note("process manager %q: its rules are prose, so it is not compiled", pm.Name)
			continue
		}
		plan := &processPlan{pm: pm, name: claimed(taken, exported(pm.Name)), commands: map[string]*runnable{}}
		missing := ""
		for _, reaction := range pm.Reactions {
			for _, r := range reaction.Emits {
				if run := a.runnable(r); run != nil {
					plan.commands[r.Command] = run
				} else {
					missing = r.Command
				}
			}
		}
		if missing != "" {
			a.note("process manager %q: the app has no route for its command %q, so it is not emitted", pm.Name, missing)
			continue
		}
		out = append(out, plan)
	}
	return out
}

func (p *processPlan) types(refs []model.EventRef, m *model.Model) []string {
	var out []string
	for _, r := range refs {
		if e := m.Event(r); e != nil && !slices.Contains(out, strconv.Quote(e.Type)) {
			out = append(out, strconv.Quote(e.Type))
		}
	}
	slices.Sort(out)
	return out
}

// checked is a FEEL node of a rule after the checker marked it; the gates have refused every rule that does not pass.
func checked(node feel.Node, names *feel.Names, wanted feel.Wanted, at string) error {
	if wrong := feel.Check(node, names, wanted); len(wrong) > 0 {
		return fmt.Errorf("%s: %s", at, wrong[0].Message)
	}
	return nil
}

// payloadChecked checks an emitted payload: a context of values, or a choice between payloads.
func payloadChecked(node feel.Node, names *feel.Names, at string) error {
	switch n := node.(type) {
	case *feel.Cond:
		if err := checked(n.C, names, feel.WantPredicate, at); err != nil {
			return err
		}
		if err := payloadChecked(n.A, names, at); err != nil {
			return err
		}
		return payloadChecked(n.B, names, at)
	case *feel.Context:
		for _, field := range n.Entries {
			if err := checked(field.Value, names, feel.WantValue, at+"."+field.Key); err != nil {
				return err
			}
		}
	}
	return nil
}

// reactionCase is one reaction of a manager as a case of its React.
func (p *processPlan) reactionCase(b *lines, m *model.Model, reaction *model.Reaction, state *feel.Names) error {
	pm := p.pm
	var event *model.Event
	if reaction.When.IsTimer() {
		b.add("\tcase trigger.Timer == %q:", reaction.When.Timer)
	} else {
		event = m.Event(reaction.When.Event)
		b.add("\tcase !trigger.IsTimer() && trigger.EventType == %q:", event.Type)
	}
	at := fmt.Sprintf("process manager %q", pm.Name)
	names := gates.Scope(state, event)
	node, err := feel.Parse(reaction.Rule)
	if err != nil {
		return fmt.Errorf("%s: %w", at, err)
	}
	rule, ok := node.(*feel.Context)
	if !ok {
		return fmt.Errorf("%s: a rule is a FEEL context literal", at)
	}
	scope := func(stateName string) feel.Scope {
		return func(name string) (string, bool) {
			switch {
			case name == "state":
				return stateName, true
			case name == "event" && event != nil:
				return "eventData", true
			}
			return "", false
		}
	}
	var body lines
	var set, emit []feel.Entry
	for _, entry := range rule.Entries {
		inner, _ := entry.Value.(*feel.Context)
		switch {
		case entry.Key == "set" && inner != nil:
			set = inner.Entries
		case entry.Key == "emit" && inner != nil:
			emit = inner.Entries
		default:
			if err := checked(entry.Value, names, feel.WantPredicate, at+": condition"); err != nil {
				return err
			}
			test, err := feel.GoEmitter.Predicate(entry.Value, scope("oldState"))
			if err != nil {
				return err
			}
			body.add("\t\tif !%s {", test)
			body.add("\t\t\treturn process.Unmet, nil, nil")
			body.add("\t\t}")
		}
	}
	body.add("\t\tnext := esdm.Clone(state).(*esdm.Object)")
	if len(set) > 0 {
		var values []string
		for _, entry := range set {
			if err := checked(entry.Value, names, feel.WantValue, at+": set "+entry.Key); err != nil {
				return err
			}
			code, err := feel.GoEmitter.Value(entry.Value, scope("oldState"))
			if err != nil {
				return err
			}
			values = append(values, "esdm.FromFeel("+code+")")
		}
		body.add("\t\t// Every value reads the old state; then all apply together (section 2, step 2).")
		body.add("\t\tvalues := []any{%s}", strings.Join(values, ", "))
		for i, entry := range set {
			body.add("\t\tnext.Set(%q, values[%d])", entry.Key, i)
		}
	}
	var arms []string
	for _, name := range reaction.SetTimers {
		i := slices.IndexFunc(pm.Timers, func(t model.Timer) bool { return t.Name == name })
		if i < 0 {
			return fmt.Errorf("%s: timer %q is not declared", at, name)
		}
		timer := pm.Timers[i]
		switch {
		case timer.HasAfter:
			arms = append(arms, fmt.Sprintf("process.After(%q, at, %d, %q)", name, timer.After, timer.AfterUnit))
		case timer.HasAt:
			arms = append(arms, fmt.Sprintf("process.At(%q, next.At(%q))", name, key(timer.At)))
		}
	}
	var emits []string
	for _, entry := range emit {
		i := slices.IndexFunc(reaction.Emits, func(c model.CommandRef) bool { return c.Command == entry.Key })
		if i < 0 {
			return fmt.Errorf("%s: emit %q is not among the commands of the reaction", at, entry.Key)
		}
		ref := reaction.Emits[i]
		command, aggregate := m.Command(ref), m.Aggregate(ref.BoundedContext, ref.Aggregate)
		if err := payloadChecked(entry.Value, names, at+": emit "+entry.Key); err != nil {
			return err
		}
		code, err := feel.GoEmitter.Value(entry.Value, scope("newState"))
		if err != nil {
			return err
		}
		identity := ""
		if aggregate != nil && command.Data.Has(aggregate.IdentityField) {
			identity = key(aggregate.IdentityField)
		}
		data := strings.Join(append([]string{"esdm.FeelObject(" + code + ")"}, optionalFields(&command.Data)...), ", ")
		emits = append(emits, fmt.Sprintf("{Command: %q, Type: %q, Identity: %q, Data: %s}", entry.Key,
			command.Domain+"."+ref.Aggregate+"."+ref.Command, identity, "esdm.StatedOnly("+data+")"))
	}
	if len(emits) > 0 {
		body.add("\t\t// `emit` reads the new state (section 2, step 5).")
		body.add("\t\tnewState := feel.Val(next)")
	}
	outcome := []string{"State: next"}
	if len(reaction.CancelTimers) > 0 {
		quoted := make([]string, len(reaction.CancelTimers))
		for i, name := range reaction.CancelTimers {
			quoted[i] = strconv.Quote(name)
		}
		outcome = append(outcome, "Cancel: []string{"+strings.Join(quoted, ", ")+"}")
	}
	if len(arms) > 0 {
		outcome = append(outcome, "Arm: []process.Arming{"+strings.Join(arms, ", ")+"}")
	}
	if len(emits) > 0 {
		outcome = append(outcome, "Emit: []process.Emit{"+strings.Join(emits, ", ")+"}")
	}
	body.add("\t\treturn process.Done, &process.Outcome{%s}, nil", strings.Join(outcome, ", "))
	text := body.String()
	if strings.Contains(text, "oldState") {
		b.add("\t\toldState := feel.Val(state)")
	}
	if strings.Contains(text, "eventData") {
		b.add("\t\teventData := feel.Val(trigger.Data)")
	}
	b.WriteString(text)
	return nil
}

// source is the Go type of one manager: process.Process over its FEEL rules, and the commands it sends.
func (p *processPlan) source(b *lines, m *model.Model) error {
	pm, ty := p.pm, p.name
	starts := p.types(pm.StartsWhen, m)
	handled := slices.Clone(starts)
	for _, reaction := range pm.Reactions {
		if !reaction.When.IsTimer() {
			handled = append(handled, p.types([]model.EventRef{reaction.When.Event}, m)...)
		}
	}
	slices.Sort(handled)
	handled = slices.Compact(handled)
	b.add("// %s is the process manager `%s`.", ty, pm.Name)
	b.add("type %s struct {", ty)
	b.add("\tStore *esdm.Store")
	b.add("}")
	b.blank()
	b.add("// Name is the model name of the manager.")
	b.add("func (%s) Name() string {", ty)
	b.add("\treturn %q", pm.Name)
	b.add("}")
	b.blank()
	for _, f := range []struct{ name, doc string }{{"Handles", "the event types the manager takes"}, {"Starts", "the event types that start an instance"}} {
		list := handled
		if f.name == "Starts" {
			list = starts
		}
		b.add("// %s tells %s.", f.name, f.doc)
		b.add("func (%s) %s(eventType string) bool {", ty, f.name)
		if len(list) == 0 {
			b.add("\treturn false")
		} else {
			b.add("\tswitch eventType {")
			b.add("\tcase %s:", strings.Join(list, ", "))
			b.add("\t\treturn true")
			b.add("\t}")
			b.add("\treturn false")
		}
		b.add("}")
		b.blank()
	}
	b.add("// Key is the instance an event names in `%s`.", pm.CorrelationField)
	b.add("func (%s) Key(data *esdm.Object) (string, bool) {", ty)
	b.add("\treturn process.KeyText(data.At(%q))", key(pm.CorrelationField))
	b.add("}")
	b.blank()
	var initial []string
	for i := range pm.State.Fields {
		f := &pm.State.Fields[i]
		value := "nil"
		switch {
		case f.Name == pm.CorrelationField:
			value = "key"
		case f.HasDefault:
			value = literal(f.Default)
		}
		initial = append(initial, strconv.Quote(key(f.Name)), value)
	}
	b.add("// Initial is the state of a new instance.")
	b.add("func (%s) Initial(key string) *esdm.Object {", ty)
	if !slices.Contains(initial, "key") {
		b.add("\t_ = key")
	}
	b.add("\treturn esdm.NewObject(%s)", strings.Join(initial, ", "))
	b.add("}")
	b.blank()
	state := gates.NamesOf(&pm.State)
	b.add("// React is what the rules say to a trigger at its time: the event's recorded time or the timer's due time.")
	b.add("func (%s) React(trigger process.Trigger, state *esdm.Object, at time.Time) (process.Reacted, *process.Outcome, error) {", ty)
	b.add("\tswitch {")
	for i := range pm.Reactions {
		if err := p.reactionCase(b, m, &pm.Reactions[i], state); err != nil {
			return err
		}
	}
	b.add("\t}")
	b.add("\treturn process.NoReaction, nil, nil")
	b.add("}")
	b.blank()
	var ends []string
	for _, end := range pm.EndsWhen {
		node, wrong := feel.Read(end.Rule, gates.Scope(state, nil), feel.WantPredicate)
		if len(wrong) > 0 {
			return fmt.Errorf("process manager %q: ends %s: %s", pm.Name, end.Name, wrong[0].Message)
		}
		test, err := feel.GoEmitter.Predicate(node, func(name string) (string, bool) { return "endState", name == "state" })
		if err != nil {
			return err
		}
		ends = append(ends, test)
	}
	b.add("// Ends tells a state that retires the instance.")
	if len(ends) == 0 {
		b.add("func (%s) Ends(*esdm.Object) (bool, error) {", ty)
		b.add("\treturn false, nil")
	} else {
		b.add("func (%s) Ends(state *esdm.Object) (bool, error) {", ty)
		b.add("\tendState := feel.Val(state)")
		b.add("\treturn %s, nil", strings.Join(ends, " ||\n\t\t"))
	}
	b.add("}")
	b.blank()
	var commands []string
	refs := map[string]model.CommandRef{}
	for _, reaction := range pm.Reactions {
		for _, r := range reaction.Emits {
			if !slices.Contains(commands, r.Command) {
				commands = append(commands, r.Command)
				refs[r.Command] = r
			}
		}
	}
	b.add("// Dispatch sends one command; id is its deterministic id, which the write side records as the cause.")
	if len(commands) == 0 {
		b.add("func (%s) Dispatch(_ context.Context, command, _ string, _ *esdm.Object) error {", ty)
		b.add("\treturn esdm.FatalFailure(command + \" is not emitted here\")")
		b.add("}")
		return nil
	}
	b.add("func (m %s) Dispatch(ctx context.Context, command, id string, data *esdm.Object) error {", ty)
	b.add("\tvar refused *esdm.APIError")
	b.add("\tswitch command {")
	for _, name := range commands {
		run := p.commands[name]
		b.add("\tcase %q:", name)
		// The outbox keeps the command as the rule gave it; the defaults of its schema apply when it is sent.
		if filled := defaulted(&m.Command(refs[name]).Data, "data"); filled != "data" {
			b.add("\t\tdata = %s", filled)
		}
		b.add("\t\t_, refused = %s.%s(ctx, m.Store, data, id, &id)", run.pkg, run.run)
	}
	b.add("\tdefault:")
	b.add("\t\treturn esdm.FatalFailure(command + \" is not emitted here\")")
	b.add("\t}")
	b.add("\tif refused != nil {")
	b.add("\t\treturn refused")
	b.add("\t}")
	b.add("\treturn nil")
	b.add("}")
	return nil
}

// processesFile is managers/managers.go: every process manager of the app in the package `pkg`.
func (a *app) processesFile(pkg string, plans []*processPlan) (string, error) {
	var body lines
	for i, p := range plans {
		if i > 0 {
			body.blank()
		}
		if err := p.source(&body, a.model); err != nil {
			return "", err
		}
	}
	code := body.String()
	std := []string{`"context"`, `"time"`}
	internal := []string{strconv.Quote(a.module + "/esdm"), strconv.Quote(a.module + "/process")}
	if usesPackage(code, "feel") {
		internal = append(internal, strconv.Quote(a.module+"/feel"))
	}
	for _, c := range a.contexts {
		if usesPackage(code, c.pkg) {
			internal = append(internal, strconv.Quote(a.module+"/"+c.pkg))
		}
	}
	slices.Sort(internal)
	return fmt.Sprintf("// Package %s holds the process managers of the app (0006): their rules over FEEL and the commands they send;\n"+
		"// the engine in the package process loads, commits and sends.\npackage %s\n\nimport (\n\t%s\n\n\t%s\n)\n\n%s",
		pkg, pkg, strings.Join(std, "\n\t"), strings.Join(internal, "\n\t"), code), nil
}
