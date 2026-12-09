package process_test

import (
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/process"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"
)

func fields(t testing.TB, value *pure.Object, at string, names ...string) {
	t.Helper()
	for _, key := range value.Keys() {
		if !slices.Contains(names, key) {
			t.Fatalf("the test does not know %s.%s", at, key)
		}
	}
}

// firing is a timer that fires with one arming.
type firing struct{ timer, arming string }

// advance is one trigger against the record before it; the commands go to the end of the outbox that is there.
func advance(t testing.TB, m process.Manager, before *process.Instance, event *process.FeedEvent, fire firing) *process.Instance {
	t.Helper()
	var step *process.Step
	var err error
	switch {
	case event != nil:
		step, err = process.OnEvent(m, before, *event)
	case before == nil:
		return nil
	default:
		step, err = process.OnTimer(m, before, fire.timer, fire.arming)
	}
	if err != nil {
		t.Fatal(err)
	}
	if step == nil {
		return nil
	}
	var owed []process.Outgoing
	if before != nil {
		owed = before.Outbox
	}
	step.Instance.Outbox = append(slices.Clone(owed), step.Commands...)
	return step.Instance
}

// record is an instance as the store would hold it after steps alone.
func record(i *process.Instance) *pure.Object {
	r := process.Record(i)
	r.Set("outbox", process.Commands(i.Outbox))
	r.Set("halted", nil)
	return r
}

func feedEvent(t testing.TB, value *pure.Object) *process.FeedEvent {
	t.Helper()
	fields(t, value, "trigger.event", "id", "type", "position", "time", "data")
	data, _ := value.At("data").(*pure.Object)
	return &process.FeedEvent{ID: vectors.Text(t, value, "id"), Type: vectors.Text(t, value, "type"), Position: vectors.Int(t, value, "position"),
		Time: vectors.Text(t, value, "time"), Data: data}
}

// blueprint-test: V.pm-step
func TestVPmStep(t *testing.T) {
	suite := vectors.Load(t, "pm-step", []string{"manager", "record", "trigger"}, nil)
	all := managers(t)
	vectors.Check(t, "pm-step", suite.Cases, func(c vectors.Case) any {
		m := all[vectors.Text(t, c.Input, "manager")]
		var before *process.Instance
		if stored, ok := c.Input.At("record").(*pure.Object); ok {
			var err error
			if before, err = process.Stored(m, stored); err != nil {
				t.Fatal(err)
			}
		}
		trigger := c.Input.At("trigger").(*pure.Object)
		var after *process.Instance
		if event, ok := trigger.At("event").(*pure.Object); ok {
			fields(t, trigger, "trigger", "event")
			after = advance(t, m, before, feedEvent(t, event), firing{})
		} else {
			fields(t, trigger, "trigger", "timer", "armingId")
			after = advance(t, m, before, nil, firing{vectors.Text(t, trigger, "timer"), vectors.Text(t, trigger, "armingId")})
		}
		if after == nil {
			return vectors.Value(nil)
		}
		return vectors.Value(record(after))
	})
}

// sequenceEvent is the event at position n of vectors/README.md, "The product suites".
func sequenceEvent(t testing.TB, events *pure.Object, name, instance string, at int64) *process.FeedEvent {
	t.Helper()
	spec, ok := events.At(name).(*pure.Object)
	if !ok {
		t.Fatalf("no event %s", name)
	}
	fields(t, spec, "events."+name, "type", "data")
	data := pure.Clone(spec.At("data")).(*pure.Object)
	data.Set("id", instance)
	return &process.FeedEvent{ID: fmt.Sprint(at), Position: at, Type: vectors.Text(t, spec, "type"), Time: fmt.Sprintf("2026-01-01T00:00:%02d.000Z", at), Data: data}
}

func records(byKey map[string]*process.Instance) []any {
	var out []any
	for _, key := range slices.Sorted(maps.Keys(byKey)) {
		out = append(out, record(byKey[key]))
	}
	return out
}

func sequence(t *testing.T, sample bool) {
	suite := vectors.Load(t, "pm-sequence", []string{"manager", "triggers"}, nil)
	all := managers(t)
	events := suite.Data.At("events").(*pure.Object)
	cases := suite.Cases
	if sample {
		wanted := suite.Data.At("sample").([]any)
		cases = slices.DeleteFunc(slices.Clone(cases), func(c vectors.Case) bool { return !slices.Contains(wanted, any(c.ID)) })
		if len(cases) != len(wanted) {
			t.Fatalf("the sample names %d cases, %d found", len(wanted), len(cases))
		}
	}
	vectors.Check(t, "pm-sequence", cases, func(c vectors.Case) any {
		name := vectors.Text(t, c.Input, "manager")
		m := all[name]
		byKey := map[string]*process.Instance{}
		applied := []any{}
		for _, item := range c.Input.At("triggers").([]any) {
			trigger := item.(*pure.Object)
			instance := vectors.Text(t, trigger, "instance")
			var after *process.Instance
			if event, ok := trigger.At("event").(string); ok {
				fields(t, trigger, "triggers", "event", "instance", "at")
				after = advance(t, m, byKey[instance], sequenceEvent(t, events.At(name).(*pure.Object), event, instance, vectors.Int(t, trigger, "at")), firing{})
			} else {
				fields(t, trigger, "triggers", "timer", "instance", "armingId")
				after = advance(t, m, byKey[instance], nil, firing{vectors.Text(t, trigger, "timer"), vectors.Text(t, trigger, "armingId")})
			}
			applied = append(applied, after != nil)
			if after != nil {
				byKey[instance] = after
			}
		}
		return vectors.Value(pure.NewObject("applied", applied, "records", orEmpty(records(byKey))))
	})
}

func orEmpty(list []any) []any {
	if list == nil {
		return []any{}
	}
	return list
}

// blueprint-test: V.pm-sequence
func TestVPmSequence(t *testing.T) {
	sequence(t, false)
}

// blueprint-test: V.pm-sequence-sample
func TestVPmSequenceSample(t *testing.T) {
	sequence(t, true)
}

// blueprint-test: V.pm-commit-guard
func TestVPmCommitGuard(t *testing.T) {
	suite := vectors.Load(t, "pm-commit-guard", []string{"stored", "guard"}, nil)
	vectors.Check(t, "pm-commit-guard", suite.Cases, func(c vectors.Case) any {
		g := c.Input.At("guard").(*pure.Object)
		var guard process.Guard
		switch kind := vectors.Text(t, g, "kind"); kind {
		case "event":
			fields(t, g, "guard", "kind", "position")
			guard = process.EventGuard(vectors.Int(t, g, "position"))
		case "timer":
			fields(t, g, "guard", "kind", "position", "timer", "armingId")
			guard = process.TimerGuard(vectors.Int(t, g, "position"), vectors.Text(t, g, "timer"), vectors.Text(t, g, "armingId"))
		default:
			t.Fatalf("the test does not know the guard kind %s", kind)
		}
		stored, _ := c.Input.At("stored").(*pure.Object)
		return vectors.Value(guard.Applies(stored))
	})
}
