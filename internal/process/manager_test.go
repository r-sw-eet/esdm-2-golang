package process_test

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/r-sw-eet/esdm-2-golang/internal/feel"
	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/gates"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/modeltest"
	"github.com/r-sw-eet/esdm-2-golang/internal/process"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// emitted is one command of a reaction as the emitter would write it.
type emitted struct {
	command, ty, identity string
	optional              []string
	payload               feel.Node
}

type reaction struct {
	eventType, timer string
	condition        feel.Node
	set              []feel.Entry
	emit             []emitted
	cancel           []string
	arm              []*model.Timer
}

// manager is a process manager read straight from the model, standing in for the generated code.
type manager struct {
	t         testing.TB
	pm        *model.ProcessManager
	starts    map[string]bool
	handles   map[string]bool
	reactions []reaction
	ends      []feel.Node
}

// managers are those of the examples the vectors name.
func managers(t testing.TB) map[string]*manager {
	t.Helper()
	out := map[string]*manager{}
	for _, example := range []string{"library", "0006-process-manager"} {
		report := gates.Inspect(modeltest.Copy(t, example, nil), gates.Request{})
		if report.Refused {
			t.Fatalf("the model %s is refused: %v", example, report.Lines)
		}
		for i := range report.Model.ProcessManagers {
			pm := &report.Model.ProcessManagers[i]
			out[pm.Name] = compile(t, report.Model, pm)
		}
	}
	return out
}

func check(t testing.TB, node feel.Node, names *feel.Names, wanted feel.Wanted, at string) {
	t.Helper()
	for _, e := range feel.Check(node, names, wanted) {
		t.Fatalf("%s: %s", at, e.Message)
	}
}

func compile(t testing.TB, m *model.Model, pm *model.ProcessManager) *manager {
	t.Helper()
	w := &manager{t: t, pm: pm, starts: map[string]bool{}, handles: map[string]bool{}}
	state := gates.NamesOf(&pm.State)
	for _, r := range pm.StartsWhen {
		w.starts[m.Event(r).Type] = true
		w.handles[m.Event(r).Type] = true
	}
	for i := range pm.Reactions {
		r := &pm.Reactions[i]
		var event *model.Event
		compiled := reaction{timer: r.When.Timer, cancel: r.CancelTimers}
		if !r.When.IsTimer() {
			event = m.Event(r.When.Event)
			compiled.eventType = event.Type
			w.handles[event.Type] = true
		}
		scope := gates.Scope(state, event)
		node, err := feel.Parse(r.Rule)
		if err != nil {
			t.Fatalf("%s: %v", pm.Name, err)
		}
		for _, entry := range node.(*feel.Context).Entries {
			switch entry.Key {
			case "set":
				compiled.set = entry.Value.(*feel.Context).Entries
				for _, set := range compiled.set {
					check(t, set.Value, scope, feel.WantValue, pm.Name+" set "+set.Key)
				}
			case "emit":
				for _, e := range entry.Value.(*feel.Context).Entries {
					compiled.emit = append(compiled.emit, emission(t, m, r, e, scope))
				}
			default:
				check(t, entry.Value, scope, feel.WantPredicate, pm.Name+" condition")
				compiled.condition = entry.Value
			}
		}
		for _, name := range r.SetTimers {
			i := slices.IndexFunc(pm.Timers, func(timer model.Timer) bool { return timer.Name == name })
			compiled.arm = append(compiled.arm, &pm.Timers[i])
		}
		w.reactions = append(w.reactions, compiled)
	}
	for _, end := range pm.EndsWhen {
		node, wrong := feel.Read(end.Rule, gates.Scope(state, nil), feel.WantPredicate)
		if len(wrong) > 0 {
			t.Fatalf("%s ends %s: %s", pm.Name, end.Name, wrong[0].Message)
		}
		w.ends = append(w.ends, node)
	}
	return w
}

func emission(t testing.TB, m *model.Model, r *model.Reaction, e feel.Entry, scope *feel.Names) emitted {
	t.Helper()
	i := slices.IndexFunc(r.Emits, func(c model.CommandRef) bool { return c.Command == e.Key })
	ref := r.Emits[i]
	command := m.Command(ref)
	aggregate := m.Aggregate(ref.BoundedContext, ref.Aggregate)
	out := emitted{command: e.Key, ty: command.Domain + "." + ref.Aggregate + "." + ref.Command, payload: e.Value}
	if command.Data.Has(aggregate.IdentityField) {
		out.identity = aggregate.IdentityField
	}
	for _, f := range command.Data.Fields {
		if !f.Required && f.JSONType != "mixed" {
			out.optional = append(out.optional, f.Name)
		}
	}
	var payload func(feel.Node)
	payload = func(node feel.Node) {
		switch n := node.(type) {
		case *feel.Cond:
			check(t, n.C, scope, feel.WantPredicate, "emit "+e.Key)
			payload(n.A)
			payload(n.B)
		case *feel.Context:
			for _, field := range n.Entries {
				check(t, field.Value, scope, feel.WantValue, "emit "+e.Key+"."+field.Key)
			}
		}
	}
	payload(e.Value)
	return out
}

func (w *manager) Name() string                  { return w.pm.Name }
func (w *manager) Handles(eventType string) bool { return w.handles[eventType] }
func (w *manager) Starts(eventType string) bool  { return w.starts[eventType] }
func (w *manager) Key(data *pure.Object) (string, bool) {
	return process.KeyText(data.At(w.pm.CorrelationField))
}

func (w *manager) Initial(key string) *pure.Object {
	state := pure.NewObject()
	for _, f := range w.pm.State.Fields {
		switch {
		case f.Name == w.pm.CorrelationField:
			state.Set(f.Name, key)
		case f.HasDefault:
			state.Set(f.Name, pure.Clone(f.Default))
		default:
			state.Set(f.Name, nil)
		}
	}
	return state
}

func lookup(state, event *pure.Object) feel.Lookup {
	return func(name string) (feel.Value, bool) {
		switch {
		case name == "state":
			return gates.Plain(state), true
		case name == "event" && event != nil:
			return gates.Plain(event), true
		}
		return nil, false
	}
}

func (w *manager) React(trigger process.Trigger, state *pure.Object, at time.Time) (process.Reacted, *process.Outcome, error) {
	i := slices.IndexFunc(w.reactions, func(r reaction) bool {
		if trigger.IsTimer() {
			return r.timer == trigger.Timer
		}
		return r.timer == "" && r.eventType == trigger.EventType
	})
	if i < 0 {
		return process.NoReaction, nil, nil
	}
	r := w.reactions[i]
	before := lookup(state, trigger.Data)
	if r.condition != nil {
		holds, err := feel.Holds(r.condition, before)
		if err != nil || !holds {
			return process.Unmet, nil, err
		}
	}
	next := pure.Clone(state).(*pure.Object)
	values := make([]any, len(r.set))
	for n, set := range r.set {
		value, err := feel.Eval(set.Value, before)
		if err != nil {
			return 0, nil, err
		}
		values[n] = jsonOf(value)
	}
	for n, set := range r.set {
		next.Set(set.Key, values[n])
	}
	outcome := &process.Outcome{State: next, Cancel: r.cancel}
	for _, timer := range r.arm {
		arming := process.Arming{Timer: timer.Name}
		if timer.HasAfter {
			arming.Due, arming.Armed = pure.After(at, timer.After, timer.AfterUnit), true
		} else {
			arming.Due, arming.Armed = pure.At(next.At(timer.At))
		}
		outcome.Arm = append(outcome.Arm, arming)
	}
	after := lookup(next, trigger.Data)
	for _, e := range r.emit {
		value, err := feel.Eval(e.payload, after)
		if err != nil {
			return 0, nil, err
		}
		data, _ := jsonOf(value).(*pure.Object)
		outcome.Emit = append(outcome.Emit, process.Emit{Command: e.command, Type: e.ty, Identity: e.identity, Data: process.Stated(data, e.optional)})
	}
	return process.Done, outcome, nil
}

func (w *manager) Ends(state *pure.Object) (bool, error) {
	for _, end := range w.ends {
		holds, err := feel.Holds(end, lookup(state, nil))
		if err != nil || holds {
			return holds, err
		}
	}
	return false, nil
}

// jsonOf is a FEEL value as the JSON values of the runtime.
func jsonOf(value any) any {
	switch v := value.(type) {
	case float64:
		return pure.Number(v)
	case map[string]any:
		out := pure.NewObject()
		for _, key := range slices.Sorted(maps.Keys(v)) {
			out.Set(key, jsonOf(v[key]))
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = jsonOf(item)
		}
		return out
	case json.Number:
		return v
	}
	return value
}
