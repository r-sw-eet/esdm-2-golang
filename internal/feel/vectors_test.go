package feel

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

type vectorCase struct {
	ID     string
	Input  map[string]json.RawMessage
	Expect map[string]any
}

type suite struct {
	Data  map[string]json.RawMessage
	Cases []vectorCase
}

func vectorsDir() string {
	if dir := os.Getenv("ESDM_EXTENSIONS"); dir != "" {
		return filepath.Join(dir, "blueprint", "vectors")
	}
	return filepath.Join("..", "..", "..", "esdm-extensions", "blueprint", "vectors")
}

// load reads a shared vector file; a field the runner does not know fails the test.
func load(t *testing.T, name string, inputs, errors []string) suite {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(vectorsDir(), name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var file map[string]json.RawMessage
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	known := func(keys []string, allowed []string, at string) {
		for _, k := range keys {
			if !slices.Contains(allowed, k) {
				t.Fatalf("%s: the runner does not know %s.%s", name, at, k)
			}
		}
	}
	known(keysOf(file), []string{"suite", "function", "description", "data", "cases"}, "suite")
	var cases []struct {
		ID     string                     `json:"id"`
		Input  map[string]json.RawMessage `json:"input"`
		Expect map[string]any             `json:"expect"`
	}
	if err := json.Unmarshal(file["cases"], &cases); err != nil {
		t.Fatal(err)
	}
	var caseKeys []map[string]json.RawMessage
	if err := json.Unmarshal(file["cases"], &caseKeys); err != nil {
		t.Fatal(err)
	}
	s := suite{}
	if data, ok := file["data"]; ok {
		if err := json.Unmarshal(data, &s.Data); err != nil {
			t.Fatal(err)
		}
	}
	for i, c := range cases {
		known(keysOf(caseKeys[i]), []string{"id", "input", "expect"}, "case")
		known(keysOf(c.Input), inputs, "input")
		known(keysOf(c.Expect), append([]string{"value"}, errors...), "expect")
		s.Cases = append(s.Cases, vectorCase{ID: c.ID, Input: c.Input, Expect: c.Expect})
	}
	if len(s.Cases) == 0 {
		t.Fatalf("%s has no cases", name)
	}
	return s
}

func keysOf[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

// orderedKeys reads the keys of a JSON object in their written order.
func orderedKeys(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		t.Fatalf("not an object: %s", raw)
	}
	var keys []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, tok.(string))
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			t.Fatal(err)
		}
	}
	return keys
}

func decode[T any](t *testing.T, raw json.RawMessage) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// same is JSON equality: the order of the fields does not count.
func same(a, b any) bool {
	switch x := a.(type) {
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !same(x[i], y[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, v := range x {
			w, has := y[k]
			if !has || !same(v, w) {
				return false
			}
		}
		return true
	}
	return a == b
}

func show(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// namesOf gives each field its declared type: a word of JSON Schema, `any` for none, or the schema itself.
func namesOf(fields map[string]any) *Names {
	names := NewNames()
	for _, name := range sortedKeys(fields) {
		switch declared := fields[name].(type) {
		case map[string]any:
			names.Set(name, SchemaType(declared))
		case string:
			if declared == "any" {
				names.Set(name, AnyType)
			} else {
				names.Set(name, SchemaType(map[string]any{"type": declared}))
			}
		}
	}
	return names
}

func lookupIn(context map[string]any) Lookup {
	return func(name string) (Value, bool) { return context[name], true }
}

// answerer gives the answer of one expression for a context, or the error class of the expression.
type answerer func(context map[string]any) map[string]any

func compiled(t *testing.T, expression string, fields map[string]any) answerer {
	node, err := Parse(expression)
	if err != nil {
		return func(map[string]any) map[string]any { return map[string]any{"error": string(err.(*Error).Class)} }
	}
	if errors := Check(node, namesOf(fields), WantValue); len(errors) > 0 {
		return func(map[string]any) map[string]any { return map[string]any{"error": string(errors[0].Class)} }
	}
	return func(context map[string]any) map[string]any {
		value, err := Eval(node, lookupIn(context))
		if err != nil {
			t.Fatalf("%s: %v", expression, err)
		}
		holds, _ := Holds(node, lookupIn(context))
		if holds != (value == true) {
			t.Fatalf("%s: a predicate site disagrees", expression)
		}
		if value == nil && IsPredicate(node) {
			value = false
		}
		return map[string]any{"value": value}
	}
}

// blueprint-test: V.feel
func TestVectorsFeel(t *testing.T) {
	s := load(t, "feel", []string{"expression", "fields", "context"}, []string{"error"})
	var failures []string
	for _, c := range s.Cases {
		answer := compiled(t, decode[string](t, c.Input["expression"]), decode[map[string]any](t, c.Input["fields"]))
		got := answer(decode[map[string]any](t, c.Input["context"]))
		if !same(got, c.Expect) {
			failures = append(failures, fmt.Sprintf("feel/%s: got %s, want %s", c.ID, show(got), show(c.Expect)))
		}
	}
	report(t, "feel", failures, len(s.Cases))
}

func report(t *testing.T, name string, failures []string, asked int) {
	t.Helper()
	if asked == 0 {
		t.Fatalf("%s asked nothing", name)
	}
	t.Logf("%s: %d cases asked", name, asked)
	if len(failures) > 0 {
		t.Errorf("%d of %d of %s failed:\n%s", len(failures), asked, name, joinLines(failures[:min(len(failures), 60)]))
	}
}

func joinLines(lines []string) string {
	var b bytes.Buffer
	for _, l := range lines {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	return b.String()
}

// product asks the places of each case that places gives; nil asks all of them.
func product(t *testing.T, places func(id string) []int) {
	s := load(t, "feel-product", []string{"expression", "fields", "over"}, nil)
	values := decode[map[string][]any](t, s.Data["values"])
	var failures []string
	asked := 0
	for _, c := range s.Cases {
		overRaw := c.Input["over"]
		over := decode[map[string]string](t, overRaw)
		contexts := []map[string]any{{}}
		for _, name := range orderedKeys(t, overRaw) {
			list, ok := values[over[name]]
			if !ok {
				t.Fatalf("%s: no values %q", c.ID, over[name])
			}
			var next []map[string]any
			for _, context := range contexts {
				for _, v := range list {
					grown := map[string]any{name: v}
					for k, w := range context {
						grown[k] = w
					}
					next = append(next, grown)
				}
			}
			contexts = next
		}
		want, ok := c.Expect["value"].([]any)
		if !ok || len(want) != len(contexts) {
			t.Fatalf("%s: %d results for %d contexts", c.ID, len(want), len(contexts))
		}
		answer := compiled(t, decode[string](t, c.Input["expression"]), decode[map[string]any](t, c.Input["fields"]))
		chosen := places(c.ID)
		if chosen == nil {
			for i := range contexts {
				chosen = append(chosen, i)
			}
		}
		for _, place := range chosen {
			asked++
			got := answer(contexts[place])
			value, has := got["value"]
			if !has || !same(value, want[place]) {
				failures = append(failures, fmt.Sprintf("feel-product/%s at %d: got %s, want %s", c.ID, place, show(got), show(want[place])))
			}
		}
	}
	report(t, "feel-product", failures, asked)
}

// blueprint-test: V.feel-product-sample
func TestVectorsFeelProductSample(t *testing.T) {
	s := load(t, "feel-product", []string{"expression", "fields", "over"}, nil)
	sample := decode[[]struct {
		Case  string `json:"case"`
		Place int    `json:"place"`
	}](t, s.Data["sample"])
	product(t, func(id string) []int {
		places := []int{}
		for _, p := range sample {
			if p.Case == id {
				places = append(places, p.Place)
			}
		}
		return places
	})
}

// blueprint-test: V.feel-product
func TestVectorsFeelProduct(t *testing.T) {
	product(t, func(string) []int { return nil })
}

// blueprint-test: V.mapping
func TestVectorsMapping(t *testing.T) {
	s := load(t, "mapping", []string{"mapping", "event"}, []string{"error"})
	fields := namesOf(decode[map[string]any](t, s.Data["fields"]))
	var failures []string
	for _, c := range s.Cases {
		event := decode[map[string]any](t, c.Input["event"])
		got := func() map[string]any {
			m, err := ParseMapping(decode[string](t, c.Input["mapping"]))
			if err != nil {
				return map[string]any{"error": string(err.(*Error).Class)}
			}
			if errors := CheckMapping(m, fields, NewNames()); len(errors) > 0 {
				return map[string]any{"error": string(errors[0].Class)}
			}
			values, err := EvalMapping(m, lookupIn(event))
			if err != nil {
				t.Fatalf("%s: %v", c.ID, err)
			}
			pairs := []any{}
			for i, e := range m.Entries {
				pairs = append(pairs, []any{e.Key, values[i]})
			}
			return map[string]any{"value": pairs}
		}()
		if !same(got, c.Expect) {
			failures = append(failures, fmt.Sprintf("mapping/%s: got %s, want %s", c.ID, show(got), show(c.Expect)))
		}
	}
	report(t, "mapping", failures, len(s.Cases))
}
