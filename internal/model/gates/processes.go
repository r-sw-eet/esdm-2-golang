package gates

import (
	"fmt"
	"slices"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/feel"
	"github.com/r-sw-eet/esdm-2-golang/internal/model"
)

var timeUnits = []string{"seconds", "minutes", "hours", "days", "weeks", "months", "years"}

// admittedAgain tells whether a command may apply twice: the state it leaves its aggregate in admits it again.
func admittedAgain(aggregate *model.Aggregate, command *model.Command) bool {
	machine := aggregate.StateMachine
	if machine == nil {
		return true
	}
	from := machine.AdmittedIn(command.Name)
	for i := len(command.Publishes) - 1; i >= 0; i-- {
		if to, ok := machine.TransitionTarget(command.Publishes[i]); ok {
			return slices.Contains(from, to)
		}
	}
	return len(from) > 0
}

// read is one expression of the manager with its place and the event in scope there.
type read struct {
	node  feel.Node
	at    string
	event *model.Event
}

type judge struct {
	pm    *model.ProcessManager
	model *model.Model
	state *feel.Names
	found model.Findings
	read  []read
}

func (j *judge) at(code, message string) string {
	return fmt.Sprintf(`0006 %s: process manager "%s": %s`, code, j.pm.Name, message)
}

func (j *judge) fail(code, message string) {
	j.found.Errors = append(j.found.Errors, j.at(code, message))
}

func (j *judge) warn(code, message string) {
	j.found.Warnings = append(j.found.Warnings, j.at(code, message))
}

func (j *judge) resolve(r model.EventRef) *model.Event {
	event := j.model.Event(r)
	if event == nil {
		j.fail("E1", fmt.Sprintf(`event "%s" does not exist`, r.Event))
		return nil
	}
	field := j.pm.CorrelationField
	switch f := event.Data.Field(field); {
	case f == nil:
		j.fail("E1", fmt.Sprintf(`"%s" is not a data property of "%s"`, field, event.Name))
	case !f.Required:
		j.fail("E1", fmt.Sprintf(`"%s" is not required in "%s"`, field, event.Name))
	}
	return event
}

func (j *judge) bind(node feel.Node, at string, event *model.Event, code string, wanted feel.Wanted) {
	if feel.HasContext(node) {
		j.fail("E5", at+": a context literal is no value inside an expression")
		return
	}
	for _, e := range feel.Check(node, Scope(j.state, event), wanted) {
		// A name that is not there has its own code; what a rule gives belongs to the rule.
		own := code
		if code == "E5" && e.Class == feel.ClassUnknownField {
			own = "E7"
		}
		j.fail(own, at+": "+e.Message)
	}
	j.read = append(j.read, read{node, at, event})
}

func wantedOf(names *feel.Names, name string) feel.Wanted {
	if ty, ok := names.Get(name); ok {
		return feel.WantField(ty)
	}
	return feel.WantValue
}

// payload is a context, null for no command, or `if` over both, at any depth (section 1).
func (j *judge) payload(value feel.Node, at string, command *model.Command, event *model.Event) {
	switch n := value.(type) {
	case *feel.Null:
	case *feel.Cond:
		j.bind(n.C, fmt.Sprintf("%s: emit %s", at, command.Name), event, "E7", feel.WantPredicate)
		j.payload(n.A, at, command, event)
		j.payload(n.B, at, command, event)
	case *feel.Context:
		types := NamesOf(&command.Data)
		for i := range command.Data.Fields {
			f := &command.Data.Fields[i]
			given := slices.ContainsFunc(n.Entries, func(e feel.Entry) bool { return e.Key == f.Name })
			if f.Required && !f.HasDefault && !given {
				j.fail("E6", fmt.Sprintf(`%s: "%s" needs "%s"`, at, command.Name, f.Name))
			}
		}
		for _, entry := range n.Entries {
			if !command.Data.Has(entry.Key) {
				j.fail("E6", fmt.Sprintf(`%s: "%s" is not a field of "%s"`, at, entry.Key, command.Name))
			}
			j.bind(entry.Value, fmt.Sprintf("%s: %s.%s", at, command.Name, entry.Key), event, "E7", wantedOf(types, entry.Key))
		}
	default:
		j.fail("E5", at+`: an emit value is a context, null, or "if c then ... else ..." of both`)
	}
}

func parseMessage(err error) string {
	if e, ok := err.(*feel.Error); ok {
		return e.Message
	}
	return err.Error()
}

func (j *judge) rule(reaction *model.Reaction, at string, event *model.Event) {
	node, err := feel.Parse(reaction.Rule)
	if err != nil {
		j.fail("E5", at+": "+parseMessage(err))
		return
	}
	context, ok := node.(*feel.Context)
	if !ok {
		j.fail("E5", at+": not a FEEL context literal")
		return
	}
	if len(reaction.Emits) > 0 && !slices.ContainsFunc(context.Entries, func(e feel.Entry) bool { return e.Key == "emit" }) {
		var names []string
		for _, c := range reaction.Emits {
			names = append(names, c.Command)
		}
		j.fail("E6", fmt.Sprintf("%s: the rule has no emit entry for %s", at, joinQuoted(names)))
	}
	for _, entry := range context.Entries {
		inner, isContext := entry.Value.(*feel.Context)
		switch {
		case entry.Key == "condition":
			j.bind(entry.Value, at+": condition", event, "E5", feel.WantPredicate)
		case entry.Key == "set" && isContext:
			for _, set := range inner.Entries {
				if _, ok := j.state.Get(set.Key); !ok {
					j.fail("E5", fmt.Sprintf(`%s: set names "%s", not a state property`, at, set.Key))
				}
				j.bind(set.Value, fmt.Sprintf("%s: set %s", at, set.Key), event, "E7", wantedOf(j.state, set.Key))
			}
		case entry.Key == "emit" && isContext:
			j.emit(inner.Entries, reaction, at, event)
		case entry.Key == "set" || entry.Key == "emit":
			j.fail("E5", fmt.Sprintf(`%s: "%s" is not a FEEL context literal`, at, entry.Key))
		default:
			j.fail("E5", fmt.Sprintf(`%s: "%s" is not condition, set or emit`, at, entry.Key))
		}
	}
}

func (j *judge) emit(emit []feel.Entry, reaction *model.Reaction, at string, event *model.Event) {
	var given, declared []string
	for _, e := range emit {
		given = append(given, e.Key)
	}
	for _, c := range reaction.Emits {
		declared = append(declared, c.Command)
	}
	slices.Sort(given)
	slices.Sort(declared)
	if !slices.Equal(given, declared) {
		j.fail("E6", at+": emit keys are not exactly the emits commands")
	}
	for _, r := range reaction.Emits {
		command := j.model.Command(r)
		if command == nil {
			j.fail("E6", fmt.Sprintf(`%s: command "%s" does not exist`, at, r.Command))
			continue
		}
		for _, e := range emit {
			if e.Key == r.Command {
				j.payload(e.Value, at, command, event)
				break
			}
		}
	}
}

// neverSet: a state field that no reaction sets and that has no default is null for ever (E10).
func (j *judge) neverSet() {
	set := func(name string) bool {
		if name == j.pm.CorrelationField {
			return true
		}
		suffix := ": set " + name
		return slices.ContainsFunc(j.read, func(r read) bool { return strings.HasSuffix(r.at, suffix) })
	}
	for i := range j.pm.State.Fields {
		f := &j.pm.State.Fields[i]
		if f.HasDefault || set(f.Name) {
			continue
		}
		others := without(j.state, f.Name)
		var places []string
		for _, r := range j.read {
			if len(feel.Check(r.node, Scope(j.state, r.event), feel.WantValue)) == 0 && len(feel.Check(r.node, Scope(others, r.event), feel.WantValue)) > 0 {
				places = append(places, r.at)
			}
		}
		for _, t := range j.pm.Timers {
			if t.HasAt && t.At == f.Name {
				places = append(places, fmt.Sprintf(`timer "%s"`, t.Name))
			}
		}
		for _, at := range unique(places) {
			j.fail("E10", fmt.Sprintf(`%s: no reaction sets "%s" and it has no default`, at, f.Name))
		}
	}
}

// Scope are the names of a rule of a process manager: the state, and the event where one triggers it.
func Scope(state *feel.Names, event *model.Event) *feel.Names {
	names := feel.NewNames()
	names.Set("state", feel.ObjectType(state.Clone()))
	if event != nil {
		names.Set("event", feel.ObjectType(NamesOf(&event.Data)))
	}
	return names
}

// processes are the gates of 0006, E1 to E10 and W1 to W5.
func processes(pm *model.ProcessManager, m *model.Model) model.Findings {
	j := &judge{pm: pm, model: m, state: NamesOf(&pm.State)}
	if !pm.Feel {
		j.warn("W5", "its rules are prose, so it is not compiled")
		return j.found
	}
	if pm.DeliveryGuarantee != "at-least-once" || pm.IdempotencyOwner != "self" {
		j.fail("E9", "only deliveryGuarantee at-least-once with idempotency.owner self is compiled")
	}
	if pm.CorrelationSource != "event-field" {
		j.fail("E9", "only correlatedBy.source event-field is known")
	}
	var starts []*model.Event
	for _, r := range pm.StartsWhen {
		if e := j.resolve(r); e != nil {
			starts = append(starts, e)
		}
	}
	for _, timer := range pm.Timers {
		if timer.HasAt {
			f := pm.State.Field(timer.At)
			if f == nil || f.JSONType != "string" || !f.HasFormat || f.Format != "date-time" {
				j.fail("E3", fmt.Sprintf(`timer "%s" reads "%s", not a date-time string`, timer.Name, timer.At))
			}
		}
		if timer.HasAfter && !slices.Contains(timeUnits, timer.AfterUnit) {
			j.fail("E3", fmt.Sprintf(`timer "%s" has the unit "%s"`, timer.Name, timer.AfterUnit))
		}
	}

	declared := func(name string) bool {
		return slices.ContainsFunc(pm.Timers, func(t model.Timer) bool { return t.Name == name })
	}
	var triggers []string
	for i := range pm.Reactions {
		reaction := &pm.Reactions[i]
		var event *model.Event
		var trigger string
		if reaction.When.IsTimer() {
			trigger = "timer:" + reaction.When.Timer
		} else {
			event = j.resolve(reaction.When.Event)
			name := reaction.When.Event.Event
			if event != nil {
				name = event.Type
			}
			trigger = "event:" + name
		}
		if slices.Contains(triggers, trigger) {
			j.fail("E4", fmt.Sprintf("trigger %s appears in more than one reaction", trigger))
		}
		var timers []string
		if reaction.When.IsTimer() {
			timers = append(timers, reaction.When.Timer)
		}
		timers = append(append(timers, reaction.SetTimers...), reaction.CancelTimers...)
		for _, t := range timers {
			if !declared(t) {
				j.fail("E2", fmt.Sprintf(`timer "%s" is not declared`, t))
			}
		}
		j.rule(reaction, "reaction on "+trigger, event)
		triggers = append(triggers, trigger)
	}
	for _, end := range pm.EndsWhen {
		node, err := feel.Parse(end.Rule)
		if err != nil {
			j.fail("E8", fmt.Sprintf("endsWhen %s: %s", end.Name, parseMessage(err)))
			continue
		}
		j.bind(node, "endsWhen "+end.Name, nil, "E8", feel.WantPredicate)
	}
	j.neverSet()

	for _, event := range starts {
		if !slices.Contains(triggers, "event:"+event.Type) {
			j.warn("W1", fmt.Sprintf("start event %s has no reaction", event.Type))
		}
	}
	for _, timer := range pm.Timers {
		armed := slices.ContainsFunc(pm.Reactions, func(r model.Reaction) bool { return slices.Contains(r.SetTimers, timer.Name) })
		if !armed || !slices.Contains(triggers, "timer:"+timer.Name) {
			j.warn("W2", fmt.Sprintf(`timer "%s" is never armed or never handled`, timer.Name))
		}
	}
	for _, reaction := range pm.Reactions {
		for _, r := range reaction.Emits {
			aggregate, command := m.Aggregate(r.BoundedContext, r.Aggregate), m.Command(r)
			// A repeated create meets its own stream, so the store refuses it.
			if aggregate == nil || command == nil || command.Lifecycle == model.Create {
				continue
			}
			if aggregate.StateMachine == nil {
				j.warn("W3", fmt.Sprintf(`"%s" may apply twice: its aggregate has no state machine`, command.Name))
			} else if admittedAgain(aggregate, command) {
				j.warn("W3", fmt.Sprintf(`"%s" may apply twice: its own target state admits it again`, command.Name))
			}
		}
	}
	if !pm.State.Has(pm.CorrelationField) {
		j.warn("W4", fmt.Sprintf(`the state does not declare "%s"`, pm.CorrelationField))
	}
	return j.found
}
