package feel

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/runtime"
)

// The emitted code is run beside the app's runtime: each case as a value over plain data (a mapping, a reaction rule)
// and as a predicate over the pointer fields of a state (a guard, an invariant).

// emittedCase is one expression of a vector with the contexts it is asked in.
type emittedCase struct {
	id       string
	node     Node
	fields   map[string]any
	contexts []map[string]any
	want     []any
}

// stateType is the Go type a state field of a declared type has in an app.
func stateType(declared any) string {
	word, _ := declared.(string)
	if schema, ok := declared.(map[string]any); ok {
		word, _ = schema["type"].(string)
	}
	switch word {
	case "string":
		return "string"
	case "boolean":
		return "bool"
	case "number", "integer":
		return "json.Number"
	}
	return "any"
}

func emittedProgram(t *testing.T, cases []emittedCase) string {
	t.Helper()
	var b strings.Builder
	b.WriteString("package feel_test\n\nimport (\n\t\"encoding/json\"\n\t\"fmt\"\n\t\"strings\"\n\t\"testing\"\n\n\t\"emitted/feel\"\n)\n\n")
	b.WriteString(`func parse(text string) map[string]any {
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	var out map[string]any
	if err := d.Decode(&out); err != nil {
		panic(err)
	}
	return out
}

// field is a value as a state holds it: a pointer of the field's type, nil when it is not set or does not fit.
func field[T any](v any) *T {
	if x, ok := v.(T); ok {
		return &x
	}
	return nil
}

func answer(v feel.Value, holds bool) string {
	text, _ := json.Marshal(map[string]any{"value": v, "holds": holds})
	return string(text)
}

`)
	b.WriteString("func TestEmitted(t *testing.T) {\n")
	for i, c := range cases {
		value, err := GoEmitter.Value(c.node, func(name string) (string, bool) {
			return "feel.Val(ctx[" + strconv.Quote(name) + "])", true
		})
		if err != nil {
			t.Fatalf("%s: %v", c.id, err)
		}
		predicate, err := GoEmitter.Predicate(c.node, func(name string) (string, bool) {
			return "feel.Val(field[" + stateType(c.fields[name]) + "](ctx[" + strconv.Quote(name) + "]))", true
		})
		if err != nil {
			t.Fatalf("%s: %v", c.id, err)
		}
		fmt.Fprintf(&b, "\tfor _, text := range []string{")
		for _, context := range c.contexts {
			raw, _ := json.Marshal(context)
			b.WriteString(strconv.Quote(string(raw)) + ", ")
		}
		fmt.Fprintf(&b, "} {\n\t\tctx := parse(text)\n\t\t_ = ctx\n\t\tfmt.Println(%d, answer(%s, %s))\n\t}\n", i, value, predicate)
	}
	b.WriteString("}\n")
	return b.String()
}

// runEmitted runs the cases in a module of their own beside the app's runtime and checks every answer.
func runEmitted(t *testing.T, cases []emittedCase) {
	t.Helper()
	if testing.Short() {
		t.Skip("builds a module")
	}
	dir := t.TempDir()
	files, err := runtime.Files("eventsourcingdb", "emitted")
	if err != nil {
		t.Fatal(err)
	}
	write := func(path, text string) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, path)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, path), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for path, text := range files {
		if strings.HasPrefix(path, "feel/") {
			write(path, text)
		}
	}
	write("go.mod", "module emitted\n\ngo 1.24\n")
	write("feel/emitted_test.go", emittedProgram(t, cases))
	cmd := exec.Command("nice", "-n", "19", "go", "test", "-count=1", "-v", "-run", "TestEmitted", "./feel")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOFLAGS=-p=4")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the emitted cases: %v\n%s", err, out)
	}
	seen := make([]int, len(cases))
	var failures []string
	for _, line := range strings.Split(string(out), "\n") {
		index, rest, ok := strings.Cut(line, " ")
		i, err := strconv.Atoi(index)
		if !ok || err != nil || i >= len(cases) {
			continue
		}
		var got struct {
			Value any
			Holds bool
		}
		if err := json.Unmarshal([]byte(rest), &got); err != nil {
			t.Fatal(err)
		}
		c := cases[i]
		want := c.want[seen[i]]
		place := seen[i]
		seen[i]++
		value := got.Value
		if value == nil && IsPredicate(c.node) {
			value = false
		}
		if !same(value, want) {
			failures = append(failures, fmt.Sprintf("%s at %d as a value: got %s, want %s", c.id, place, show(value), show(want)))
		}
		if got.Holds != (want == true) {
			failures = append(failures, fmt.Sprintf("%s at %d as a predicate: got %t, want %s", c.id, place, got.Holds, show(want)))
		}
	}
	asked := 0
	for i, c := range cases {
		asked += seen[i]
		if seen[i] != len(c.contexts) {
			failures = append(failures, fmt.Sprintf("%s: %d of %d contexts answered", c.id, seen[i], len(c.contexts)))
		}
	}
	report(t, "emitted", failures, asked)
}

// feelCases are the cases of feel.json that compile, those of ids only when ids is not nil.
func feelCases(t *testing.T, ids []string) []emittedCase {
	s := load(t, "feel", []string{"expression", "fields", "context"}, []string{"error"})
	var out []emittedCase
	for _, c := range s.Cases {
		if ids != nil && !contains(ids, c.ID) {
			continue
		}
		if _, refused := c.Expect["error"]; refused {
			continue
		}
		fields := decode[map[string]any](t, c.Input["fields"])
		node, err := Parse(decode[string](t, c.Input["expression"]))
		if err != nil {
			t.Fatalf("%s: %v", c.ID, err)
		}
		if errors := Check(node, namesOf(fields), WantValue); len(errors) > 0 {
			t.Fatalf("%s: %v", c.ID, errors[0])
		}
		out = append(out, emittedCase{id: c.ID, node: node, fields: fields,
			contexts: []map[string]any{decode[map[string]any](t, c.Input["context"])}, want: []any{c.Expect["value"]}})
	}
	return out
}

func contains(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}

// Every case of feel.json that compiles, through the emitted code.
//
// blueprint-test: V.feel
func TestEmittedFeel(t *testing.T) {
	runEmitted(t, feelCases(t, nil))
}

// blueprint-test: R7-15.open-ends-hold-in-every-path
func TestOpenEndsHoldInEveryPath(t *testing.T) {
	ids := []string{"null-plus", "count-of-null", "null-not-equals-number", "null-equals-null-field", "text-not-equal-number",
		"false-before-true", "date-time-plus-days", "date-stays-a-date", "sum-of-three-tenths"}
	cases := feelCases(t, ids)
	if len(cases) != len(ids) {
		t.Fatalf("%d of %d cases found", len(cases), len(ids))
	}
	if _, err := Parse("NOT(p)"); err == nil {
		t.Fatal("capital-not parses")
	}
	runEmitted(t, cases)
}

// Every result of feel-product.json, through the emitted code.
//
// blueprint-test: V.feel-product
// blueprint-test: V.feel-product-sample
func TestEmittedFeelProduct(t *testing.T) {
	s := load(t, "feel-product", []string{"expression", "fields", "over"}, nil)
	values := decode[map[string][]any](t, s.Data["values"])
	var cases []emittedCase
	for _, c := range s.Cases {
		overRaw := c.Input["over"]
		over := decode[map[string]string](t, overRaw)
		contexts := []map[string]any{{}}
		for _, name := range orderedKeys(t, overRaw) {
			var next []map[string]any
			for _, context := range contexts {
				for _, v := range values[over[name]] {
					grown := map[string]any{name: v}
					for k, w := range context {
						grown[k] = w
					}
					next = append(next, grown)
				}
			}
			contexts = next
		}
		fields := decode[map[string]any](t, c.Input["fields"])
		node, err := Parse(decode[string](t, c.Input["expression"]))
		if err != nil {
			t.Fatalf("%s: %v", c.ID, err)
		}
		if errors := Check(node, namesOf(fields), WantValue); len(errors) > 0 {
			t.Fatalf("%s: %v", c.ID, errors[0])
		}
		want, _ := c.Expect["value"].([]any)
		cases = append(cases, emittedCase{id: c.ID, node: node, fields: fields, contexts: contexts, want: want})
	}
	runEmitted(t, cases)
}

// blueprint-test: R7-3.clock-texts
func TestClockTexts(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a module")
	}
	dir := t.TempDir()
	files, err := runtime.Files("eventsourcingdb", "emitted")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "feel"), 0o755); err != nil {
		t.Fatal(err)
	}
	files["go.mod"] = "module emitted\n\ngo 1.24\n"
	files["feel/clock_test.go"] = `package feel

import "testing"

func TestClock(t *testing.T) {
	nowMillis = func() int64 { return 1772337906070 }
	if Today() != "2026-03-01" || Now() != "2026-03-01T04:05:06.070Z" {
		t.Fatalf("%v %v", Today(), Now())
	}
}
`
	for path, text := range files {
		if strings.HasPrefix(path, "feel/") || path == "go.mod" {
			if err := os.WriteFile(filepath.Join(dir, path), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	cmd := exec.Command("go", "test", "-count=1", "./feel")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "TZ=Pacific/Auckland")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// The runtime of the apps is the runtime Eval uses, byte for byte, so the two cannot drift apart.
func TestAppRuntimeIsThisRuntime(t *testing.T) {
	files, err := runtime.Files("eventsourcingdb", "emitted")
	if err != nil {
		t.Fatal(err)
	}
	own, err := os.ReadFile("runtime.go")
	if err != nil {
		t.Fatal(err)
	}
	if files["feel/feel.go"] != string(own) {
		t.Fatal("runtime/common/feel/feel.go.txt differs from internal/feel/runtime.go")
	}
}
