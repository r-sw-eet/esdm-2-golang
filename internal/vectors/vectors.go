// Package vectors reads the shared vectors of the family and checks a function against every case of a suite.
package vectors

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// Case is one case of a suite.
type Case struct {
	ID     string
	Input  *pure.Object
	Expect *pure.Object
}

// Suite is one vector file.
type Suite struct {
	Name  string
	Data  *pure.Object
	Cases []Case
}

// Dir is the blueprint folder of the family: FAMILY_DIR, or the blueprint of Spec.
func Dir(t testing.TB) string {
	if dir := os.Getenv("FAMILY_DIR"); dir != "" {
		return dir
	}
	return filepath.Join(Spec(t), "blueprint")
}

// Spec is the spec folder: ESDM_EXTENSIONS, else the copy pinned by scripts/spec-pin.sh beside this repository.
func Spec(t testing.TB) string {
	dir := os.Getenv("ESDM_EXTENSIONS")
	if dir == "" {
		dir = filepath.Join(filepath.Dir(Repo(t)), "esdm-extensions-pin", "v0.3.1", "esdm-extensions")
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		t.Fatalf("no spec folder at %s: run scripts/spec-pin.sh", dir)
	}
	return dir
}

// Repo is the folder of this repository's go.mod, found above the test.
func Repo(t testing.TB) string {
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod above the test")
		}
		dir = parent
	}
}

// Load reads a vector file whose every field the runner knows; anything else would go unchecked.
func Load(t testing.TB, name string, input, expect []string) Suite {
	t.Helper()
	file := filepath.Join(Dir(t), "vectors", name+".json")
	text, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	read, err := pure.ParseJSON(text)
	if err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	top, ok := read.(*pure.Object)
	if !ok || top.At("suite") != name {
		t.Fatalf("%s is not the suite %s", file, name)
	}
	known(t, name, top, []string{"suite", "function", "description", "data", "cases"}, "suite")
	list, _ := top.At("cases").([]any)
	if len(list) == 0 {
		t.Fatalf("%s has no cases", name)
	}
	suite := Suite{Name: name}
	suite.Data, _ = top.At("data").(*pure.Object)
	for _, item := range list {
		c, _ := item.(*pure.Object)
		known(t, name, c, []string{"id", "input", "expect"}, "case")
		in, _ := c.At("input").(*pure.Object)
		out, _ := c.At("expect").(*pure.Object)
		known(t, name, in, input, "input")
		known(t, name, out, append([]string{"value"}, expect...), "expect")
		id, _ := c.At("id").(string)
		suite.Cases = append(suite.Cases, Case{ID: id, Input: in, Expect: out})
	}
	return suite
}

func known(t testing.TB, suite string, value *pure.Object, names []string, at string) {
	t.Helper()
	if value == nil {
		t.Fatalf("%s: %s is no object", suite, at)
	}
	for _, key := range value.Keys() {
		found := false
		for _, name := range names {
			found = found || name == key
		}
		if !found {
			t.Fatalf("%s: the runner does not know %s.%s", suite, at, key)
		}
	}
}

// Check asks every case and tells each failure; answer has the form of expect. Only `tolerance` allows a difference.
func Check(t testing.TB, name string, cases []Case, answer func(Case) any) {
	t.Helper()
	var failures []string
	for _, c := range cases {
		got := answer(c)
		want := pure.Clone(c.Expect).(*pure.Object)
		tolerance, hasTolerance := want.At("tolerance").(json.Number)
		want.Delete("tolerance")
		if hasTolerance && near(got, want, tolerance) {
			continue
		}
		if !pure.Same(got, want) {
			failures = append(failures, fmt.Sprintf("%s/%s: got %s, want %s", name, c.ID, pure.Text(got), pure.Text(want)))
		}
	}
	if len(cases) == 0 {
		t.Fatalf("%s asked nothing", name)
	}
	t.Logf("%s: %d cases asked, %d failed", name, len(cases), len(failures))
	if len(failures) > 0 {
		shown := failures[:min(len(failures), 60)]
		t.Errorf("%d of %d of %s failed:", len(failures), len(cases), name)
		for _, line := range shown {
			t.Error(line)
		}
	}
}

func near(got any, want *pure.Object, tolerance json.Number) bool {
	g, ok := got.(*pure.Object)
	if !ok {
		return false
	}
	a, okA := number(g.At("value"))
	b, okB := number(want.At("value"))
	limit, okL := number(tolerance)
	return okA && okB && okL && math.Abs(a-b) <= limit
}

func number(value any) (float64, bool) {
	n, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	f, err := strconv.ParseFloat(string(n), 64)
	return f, err == nil
}

// Value is the answer `{"value": v}`.
func Value(v any) *pure.Object {
	return pure.NewObject("value", v)
}

// Text is a text field of an input, failing the test when it is none.
func Text(t testing.TB, input *pure.Object, field string) string {
	t.Helper()
	text, ok := input.At(field).(string)
	if !ok {
		t.Fatalf("no text %s in %s", field, pure.Text(input))
	}
	return text
}

// Int is a whole number field of an input.
func Int(t testing.TB, input *pure.Object, field string) int64 {
	t.Helper()
	n, ok := input.At(field).(json.Number)
	if !ok {
		t.Fatalf("no number %s in %s", field, pure.Text(input))
	}
	whole, err := n.Int64()
	if err != nil {
		t.Fatalf("%s of %s: %v", field, pure.Text(input), err)
	}
	return whole
}

// Float is a number field of an input.
func Float(t testing.TB, input *pure.Object, field string) float64 {
	t.Helper()
	f, ok := number(input.At(field))
	if !ok {
		t.Fatalf("no number %s in %s", field, pure.Text(input))
	}
	return f
}
