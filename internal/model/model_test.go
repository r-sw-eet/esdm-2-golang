package model_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/gates"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/modeltest"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"
)

// blueprint-test: V.lifecycle
func TestVLifecycle(t *testing.T) {
	suite := vectors.Load(t, "lifecycle", []string{"name", "annotation"}, []string{"error"})
	vectors.Check(t, "lifecycle", suite.Cases, func(c vectors.Case) any {
		var annotation *string
		if text, ok := c.Input.At("annotation").(string); ok {
			annotation = &text
		}
		lifecycle, err := model.LifecycleFromName(vectors.Text(t, c.Input, "name"), annotation)
		if err != nil {
			return pure.NewObject("error", "LIFECYCLE")
		}
		return vectors.Value(lifecycle.String())
	})
}

func TestExamplesLoadWithoutErrors(t *testing.T) {
	examples := modeltest.Examples(t)
	folders := map[string]gates.Request{"2001-bpmn-to-esdm": {Model: "emitted"}}
	entries, err := os.ReadDir(examples)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if _, err := os.Stat(filepath.Join(examples, e.Name(), "model")); err == nil {
			folders[e.Name()] = gates.Request{}
		}
	}
	apps, err := filepath.Glob(filepath.Join(vectors.Dir(t), "..", "..", "esdm-2-rust", "examples", "*", "model"))
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	check := func(dir string, request gates.Request) {
		count++
		report := gates.Inspect(dir, request)
		if report.Refused || report.Model == nil {
			t.Errorf("%s: %v", dir, report.Lines)
		}
	}
	for name, request := range folders {
		check(filepath.Join(examples, name), request)
	}
	for _, dir := range apps {
		check(filepath.Dir(dir), gates.Request{})
	}
	if len(apps) == 0 || len(folders) < 8 {
		t.Fatalf("found %d spec examples and %d rust examples", len(folders), len(apps))
	}
	t.Logf("%d example models load with no error finding", count)
}

func lifecycles(t *testing.T, annotated bool) (map[string]model.Lifecycle, model.Lifecycle) {
	t.Helper()
	renamed := "kind: event\nname: task-renamed\nscope: { domain: d, boundedContext: c, aggregate: task }\ndata: { type: object, properties: { id: { type: string }, title: { type: string } } }\n"
	if annotated {
		renamed += "metadata: { annotations: { esdm-extensions.io/lifecycle: delete } }\n"
	}
	documents := []string{
		"kind: domain\nname: d\n",
		"kind: bounded-context\nname: c\nscope: { domain: d }\n",
		"kind: aggregate\nname: task\nscope: { domain: d, boundedContext: c }\nstate: { type: object, properties: { id: { type: string }, title: { type: string } } }\n",
		"kind: event\nname: task-added\nscope: { domain: d, boundedContext: c, aggregate: task }\ndata: { type: object, properties: { id: { type: string }, title: { type: string } } }\n",
		renamed,
		"kind: event\nname: task-deleted\nscope: { domain: d, boundedContext: c, aggregate: task }\ndata: { type: object, properties: { id: { type: string } } }\n",
		"kind: command\nname: add-task\nscope: { domain: d, boundedContext: c, aggregate: task }\ndata: { type: object, properties: { title: { type: string } } }\npublishes: [task-added]\n",
		"kind: command\nname: rename-task\nscope: { domain: d, boundedContext: c, aggregate: task }\ndata: { type: object, properties: { id: { type: string }, title: { type: string } } }\npublishes: [task-renamed]\n",
		"kind: command\nname: delete-task\nscope: { domain: d, boundedContext: c, aggregate: task }\ndata: { type: object, properties: { id: { type: string } } }\npublishes: [task-deleted]\n",
		// An event of the same name in another aggregate has the lifecycle of its own command.
		"kind: aggregate\nname: note\nscope: { domain: d, boundedContext: c }\nstate: { type: object, properties: { id: { type: string } } }\n",
		"kind: event\nname: task-added\nscope: { domain: d, boundedContext: c, aggregate: note }\ndata: { type: object, properties: { id: { type: string } } }\nmetadata: { annotations: { cloudevents.type: d.note.added } }\n",
		"kind: command\nname: attach-note\nscope: { domain: d, boundedContext: c, aggregate: note }\ndata: { type: object, properties: { id: { type: string } } }\npublishes: [task-added]\n",
	}
	var source string
	for _, d := range documents {
		source += "---\n" + d
	}
	parsed, err := model.ParseMappings(source, "model.yaml")
	if err != nil {
		t.Fatal(err)
	}
	m, err := model.CreateModel(parsed, model.Options{})
	if err != nil {
		t.Fatal(err)
	}
	of := map[string]model.Lifecycle{}
	task := m.Aggregate("c", "task")
	for _, c := range task.Commands {
		of[c.Name] = c.Lifecycle
	}
	for _, e := range task.Events {
		of[e.Name] = e.Lifecycle
	}
	return of, m.Aggregate("c", "note").Event("task-added").Lifecycle
}

// blueprint-test: R7-1.event-has-the-lifecycle-of-its-command
func TestEventHasTheLifecycleOfItsCommand(t *testing.T) {
	wanted := map[string]model.Lifecycle{
		"add-task": model.Create, "rename-task": model.Mutate, "delete-task": model.Delete,
		"task-added": model.Create, "task-renamed": model.Mutate, "task-deleted": model.Delete,
	}
	for _, annotated := range []bool{false, true} {
		if annotated {
			wanted["task-renamed"] = model.Delete
		}
		got, note := lifecycles(t, annotated)
		if note != model.Mutate || len(got) != len(wanted) {
			t.Fatalf("annotated %v: %v, note %v", annotated, got, note)
		}
		for name, lifecycle := range wanted {
			if got[name] != lifecycle {
				t.Errorf("annotated %v: %s is %s, not %s", annotated, name, got[name], lifecycle)
			}
		}
	}
}

func TestYAMLKeepsTheCoreSchema(t *testing.T) {
	documents, err := model.ParseDocuments("transitions:\n  - { on: task-added, to: open }\na: yes\nb: off\nc: true\nd: ~\nz: 1\ne: 2.5\nf: 2026-01-01\n---\n")
	if err != nil {
		t.Fatal(err)
	}
	got := pure.Text(documents[0])
	want := `{"transitions":[{"on":"task-added","to":"open"}],"a":"yes","b":"off","c":true,"d":null,"z":1,"e":2.5,"f":"2026-01-01"}`
	if got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if _, err := model.ParseMappings("a: &x { b: 1 }\nc:\n  <<: *x\n", "m.yaml"); err == nil {
		t.Error("a merge key was read")
	}
	if _, err := model.ParseMappings("- kind: event\n", "m.yaml"); err == nil {
		t.Error("a list was read as a document")
	}
}

func TestNames(t *testing.T) {
	for _, c := range []struct{ in, studly, camel, snake string }{
		{"order-item", "OrderItem", "orderItem", "order_item"},
		{"orderItem", "OrderItem", "orderItem", "order_item"},
		{"a_b c--d", "ABCD", "aBCD", "a_b c__d"},
		{"v2-field", "V2Field", "v2Field", "v2_field"},
	} {
		if got := [3]string{model.Studly(c.in), model.Camel(c.in), model.Snake(c.in)}; got != [3]string{c.studly, c.camel, c.snake} {
			t.Errorf("%s: %v", c.in, got)
		}
	}
}
