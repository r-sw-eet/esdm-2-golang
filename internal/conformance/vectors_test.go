package conformance_test

import (
	"strings"
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/conformance"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"
)

func object(t *testing.T, value any) *pure.Object {
	t.Helper()
	o, ok := value.(*pure.Object)
	if !ok {
		t.Fatalf("no object: %s", pure.Text(value))
	}
	return o
}

func list(t *testing.T, value any) []any {
	t.Helper()
	items, ok := value.([]any)
	if !ok {
		t.Fatalf("no list: %s", pure.Text(value))
	}
	return items
}

func captured(t *testing.T, value any) *conformance.Captures {
	t.Helper()
	captures := &conformance.Captures{}
	o := object(t, value)
	for _, name := range o.Keys() {
		captures.Set(name, vectors.Text(t, o, name))
	}
	return captures
}

func run(t *testing.T, suite string, input []string, answer func(c vectors.Case, data *pure.Object) any) {
	s := vectors.Load(t, suite, input, nil)
	vectors.Check(t, suite, s.Cases, func(c vectors.Case) any { return vectors.Value(answer(c, s.Data)) })
}

// blueprint-test: V.runner-normalize
func TestVRunnerNormalize(t *testing.T) {
	run(t, "runner-normalize", []string{"endpoint", "sorted", "captures", "body"}, func(c vectors.Case, _ *pure.Object) any {
		events := vectors.Text(t, c.Input, "endpoint") == "GET _dev/events"
		return conformance.NormalizeBody(events, c.Input.At("body"), captured(t, c.Input.At("captures")), c.Input.At("sorted") == true)
	})
}

// blueprint-test: V.runner-capture
func TestVRunnerCapture(t *testing.T) {
	run(t, "runner-capture", []string{"captures", "step", "answer"}, func(c vectors.Case, _ *pure.Object) any {
		captures := captured(t, c.Input.At("captures"))
		conformance.Capture(object(t, c.Input.At("step")), c.Input.At("answer"), captures)
		return captures.Object()
	})
}

func records(t *testing.T, value any) []conformance.Record {
	t.Helper()
	var out []conformance.Record
	for _, raw := range list(t, value) {
		r := object(t, raw)
		endpoint, name, ok := strings.Cut(vectors.Text(t, r, "key"), "#")
		if !ok {
			t.Fatalf("a key without #: %s", pure.Text(r))
		}
		out = append(out, conformance.Record{Kind: conformance.Kind(vectors.Text(t, r, "kind")), Name: name, Endpoint: endpoint,
			Status: r.At("status"), Body: r.At("body")})
	}
	return out
}

// blueprint-test: V.runner-compare
func TestVRunnerCompare(t *testing.T) {
	run(t, "runner-compare", []string{"golden", "got", "target"}, func(c vectors.Case, data *pure.Object) any {
		registry := &conformance.Registry{}
		for _, raw := range list(t, data.At("registry")) {
			e := object(t, raw)
			entry := conformance.Entry{Endpoint: vectors.Text(t, e, "endpoint"), Field: vectors.Text(t, e, "field"), Reason: vectors.Text(t, e, "reason")}
			if targets, ok := e.Get("targets"); ok {
				entry.Targets = []string{}
				for _, target := range list(t, targets) {
					entry.Targets = append(entry.Targets, target.(string))
				}
			}
			registry.Entries = append(registry.Entries, entry)
		}
		result := conformance.Compare(records(t, c.Input.At("got")), records(t, c.Input.At("golden")), registry, vectors.Text(t, c.Input, "target"))
		divergences := []any{}
		for _, d := range result.Divergences {
			divergences = append(divergences, pure.NewObject("record", d.Record, "field", d.Field, "golden", d.Golden, "got", d.Got, "masked", d.Masked))
		}
		return pure.NewObject("passed", result.Passed(), "divergences", divergences)
	})
}
