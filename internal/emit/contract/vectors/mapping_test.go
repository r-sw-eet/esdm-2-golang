package vectors_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/feel"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"
)

// mappedValue is a mapped field as the policy emitter writes it: an event field by name is its value as it is, anything
// else goes through the emitted FEEL over the payload `p`.
func mappedValue(t *testing.T, node feel.Node, fields *pure.Object) string {
	t.Helper()
	if id, isName := node.(*feel.Id); isName && fields.Has(id.Name) {
		return fmt.Sprintf("esdm.Clone(p.At(%q))", id.Name)
	}
	code, err := feel.GoEmitter.Value(node, func(name string) (string, bool) {
		if fields.Has(name) {
			return fmt.Sprintf("feel.Val(p.At(%q))", name), true
		}
		return "", false
	})
	if err != nil {
		t.Fatal(err)
	}
	return "esdm.FromFeel(" + code + ")"
}

// A refused mapping is the generator's answer; every other case runs as emitted code on the runtime of the library app.
//
// blueprint-test: V.mapping
func TestVMapping(t *testing.T) {
	suite := vectors.Load(t, "mapping", []string{"mapping", "event"}, []string{"error"})
	fields := suite.Data.At("fields").(*pure.Object)
	names := feel.NewNames()
	for _, name := range fields.Keys() {
		names.Set(name, feel.SchemaType(map[string]any{"type": fields.At(name)}))
	}
	answers := map[string]any{}
	var program strings.Builder
	program.WriteString("package vmapping_test\n\nimport (\n\t\"fmt\"\n\t\"testing\"\n\n\t\"vlibrary/esdm\"\n\t\"vlibrary/feel\"\n)\n\n")
	program.WriteString("var _ = feel.Val\n\nfunc event(text string) *esdm.Object {\n\tparsed, err := esdm.ParseJSON([]byte(text))\n\tif err != nil {\n\t\tpanic(err)\n\t}\n\treturn parsed.(*esdm.Object)\n}\n\n")
	program.WriteString("func TestVMapping(t *testing.T) {\n")
	asked := 0
	for _, c := range suite.Cases {
		m, err := feel.ParseMapping(vectors.Text(t, c.Input, "mapping"))
		if err == nil {
			if wrong := feel.CheckMapping(m, names, feel.NewNames()); len(wrong) > 0 {
				err = wrong[0]
			}
		}
		if err != nil {
			answers[c.ID] = pure.NewObject("error", string(err.(*feel.Error).Class))
			continue
		}
		var pairs []string
		for _, e := range m.Entries {
			pairs = append(pairs, fmt.Sprintf("[]any{%q, %s}", e.Key, mappedValue(t, e.Value, fields)))
		}
		fmt.Fprintf(&program, "\t{\n\t\tp := event(%s)\n\t\tfmt.Printf(\"%%s %%s\\n\", %q, esdm.Text([]any{%s}))\n\t}\n",
			strconv.Quote(pure.Text(c.Input.At("event"))), c.ID, strings.Join(pairs, ", "))
		asked++
	}
	program.WriteString("}\n")
	gen := func() string {
		built.Lock()
		defer built.Unlock()
		return generated(t, library)
	}()
	write(t, filepath.Join(gen, "vmapping", "doc.go"), "// Package vmapping holds the emitted mappings of the vector mapping.\npackage vmapping\n")
	write(t, filepath.Join(gen, "vmapping", "mapping_test.go"), program.String())
	run := exec.Command("nice", "-n", "19", "go", "test", "-count=1", "-v", "-run", "^TestVMapping$", "./vmapping")
	run.Dir = gen
	out, err := run.CombinedOutput()
	if err != nil {
		t.Fatalf("the emitted mappings: %v\n%s", err, out)
	}
	for _, line := range strings.Split(string(out), "\n") {
		id, text, ok := strings.Cut(line, " ")
		if !ok || !slices.ContainsFunc(suite.Cases, func(c vectors.Case) bool { return c.ID == id }) {
			continue
		}
		value, err := pure.ParseJSON([]byte(text))
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		answers[id] = vectors.Value(value)
	}
	if len(answers) != len(suite.Cases) {
		t.Fatalf("%d of %d cases answered\n%s", len(answers), len(suite.Cases), out)
	}
	vectors.Check(t, "mapping", suite.Cases, func(c vectors.Case) any { return answers[c.ID] })
	t.Logf("%d mappings ran as emitted code", asked)
	_ = os.Remove(filepath.Join(gen, "vmapping", "mapping_test.go"))
}
