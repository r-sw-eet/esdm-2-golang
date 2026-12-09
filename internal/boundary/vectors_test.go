package boundary_test

import (
	"encoding/json"
	"slices"
	"sort"
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/boundary"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/gates"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/modeltest"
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

// models are the boundaries of every model of a suite's data.models.
func models(t testing.TB, data *pure.Object) map[string][]*boundary.Boundary {
	t.Helper()
	out := map[string][]*boundary.Boundary{}
	specs := data.At("models").(*pure.Object)
	for _, name := range specs.Keys() {
		spec := specs.At(name).(*pure.Object)
		fields(t, spec, "models."+name, "example", "edits")
		edits, _ := spec.At("edits").([]any)
		report := gates.Inspect(modeltest.Copy(t, vectors.Text(t, spec, "example"), edits), gates.Request{})
		if report.Refused {
			t.Fatalf("the model %s is refused: %v", name, report.Lines)
		}
		out[name] = boundaries(t, report.Model)
	}
	return out
}

func event(t testing.TB, value any) boundary.Event {
	t.Helper()
	e, ok := value.(*pure.Object)
	if !ok {
		t.Fatalf("no event: %s", pure.Text(value))
	}
	fields(t, e, "event", "type", "data")
	data, _ := e.At("data").(*pure.Object)
	return boundary.Event{Type: vectors.Text(t, e, "type"), Data: data}
}

// sortText is the JSON of a value with the keys of every object in order, so equal keys sort as one.
func sortText(value any) string {
	if o, ok := value.(*pure.Object); ok {
		sorted := pure.NewObject()
		for _, key := range slices.Sorted(slices.Values(o.Keys())) {
			sorted.Set(key, o.At(key))
		}
		value = sorted
	}
	text, _ := json.Marshal(value)
	return string(text)
}

// judge is every instance the event belongs to, with the invariant it would break, by boundary and then by keys.
func judge(all []*boundary.Boundary, stored []boundary.Event, next boundary.Event, bound *boundary.Bound, allowed []string) []any {
	added := []boundary.Event{next}
	instances := boundary.Plan(all, added, bound)
	sort.SliceStable(instances, func(i, j int) bool {
		a, b := instances[i], instances[j]
		if a.Boundary.Name != b.Boundary.Name {
			return a.Boundary.Name < b.Boundary.Name
		}
		return sortText(a.Keys) < sortText(b.Keys)
	})
	out := []any{}
	for _, i := range instances {
		var breaks any
		if name, broken := boundary.Check(i, stored, added, allowed); broken {
			breaks = name
		}
		out = append(out, pure.NewObject("boundary", i.Boundary.Name, "keys", i.Keys, "breaks", breaks))
	}
	return out
}

// blueprint-test: V.boundary-check
func TestVBoundaryCheck(t *testing.T) {
	suite := vectors.Load(t, "boundary-check", []string{"model", "stored", "append", "bound", "allowed"}, nil)
	all := models(t, suite.Data)
	vectors.Check(t, "boundary-check", suite.Cases, func(c vectors.Case) any {
		var stored []boundary.Event
		for _, e := range c.Input.At("stored").([]any) {
			stored = append(stored, event(t, e))
		}
		var bound *boundary.Bound
		if b, ok := c.Input.At("bound").(*pure.Object); ok {
			fields(t, b, "bound", "boundary", "keys")
			bound = &boundary.Bound{Boundary: vectors.Text(t, b, "boundary"), Keys: b.At("keys").(*pure.Object)}
		}
		var allowed []string
		if list, ok := c.Input.At("allowed").([]any); ok {
			for _, name := range list {
				allowed = append(allowed, name.(string))
			}
		}
		return vectors.Value(judge(all[vectors.Text(t, c.Input, "model")], stored, event(t, c.Input.At("append")), bound, allowed))
	})
}

func log(t *testing.T, sample bool) {
	suite := vectors.Load(t, "boundary-log", []string{"model", "appends"}, nil)
	all := models(t, suite.Data)
	events := suite.Data.At("events").(*pure.Object)
	cases := suite.Cases
	if sample {
		wanted := suite.Data.At("sample").([]any)
		cases = slices.DeleteFunc(slices.Clone(cases), func(c vectors.Case) bool { return !slices.Contains(wanted, any(c.ID)) })
		if len(cases) != len(wanted) {
			t.Fatalf("the sample names %d cases, %d found", len(wanted), len(cases))
		}
	}
	vectors.Check(t, "boundary-log", cases, func(c vectors.Case) any {
		boundaries := all[vectors.Text(t, c.Input, "model")]
		var stored []boundary.Event
		out := []any{}
		for _, name := range c.Input.At("appends").([]any) {
			next := event(t, events.At(name.(string)))
			broken := []any{}
			for _, judged := range judge(boundaries, stored, next, nil, nil) {
				j := judged.(*pure.Object)
				if j.At("breaks") != nil {
					broken = append(broken, j.At("keys").(*pure.Object).At("email"))
				}
			}
			if len(broken) == 0 {
				stored = append(stored, next)
			}
			out = append(out, broken)
		}
		return vectors.Value(out)
	})
}

// blueprint-test: V.boundary-log
func TestVBoundaryLog(t *testing.T) {
	log(t, false)
}

// blueprint-test: V.boundary-log-sample
func TestVBoundaryLogSample(t *testing.T) {
	log(t, true)
}
