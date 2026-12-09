package vectors_test

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"
)

var (
	foldFunc    = regexp.MustCompile(`(?m)^func (Fold\w*)\(id string, events \[\](\w+)\) (\w+) \{`)
	decodeFunc  = regexp.MustCompile(`(?m)^func (Decode\w*)\(ty string, data any\) \(`)
	executeFunc = regexp.MustCompile(`(?ms)^func execute\w+\(ctx context\.Context, store \*esdm\.Store, data \*esdm\.Object, .*?\n}\n`)
	commandLine = regexp.MustCompile(`(?m)^\tcommand := (\w+)\{.*\}$`)
	commandName = regexp.MustCompile(`(?m)^// (\w+) is the command (\S+)\.$`)
)

// stateMachineGlue is the in-package test of one aggregate: each case folds its history with the emitted fold, builds
// the command as the emitted handler builds it from data, and asks the emitted decide.
func stateMachineGlue(t *testing.T, module, pkg, file string) string {
	t.Helper()
	text, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	source := string(text)
	fold, decode := foldFunc.FindStringSubmatch(source), decodeFunc.FindStringSubmatch(source)
	if fold == nil || decode == nil {
		t.Fatalf("no fold or decode in %s", file)
	}
	state := regexp.MustCompile(`(?ms)^type ` + fold[3] + ` struct \{.*?\n}`).FindString(source)
	status := "func() any { _ = after; return nil }()"
	if regexp.MustCompile(`(?m)^\tStatus\s+string$`).MatchString(state) {
		status = "after.Status"
	}
	names := map[string]string{}
	for _, m := range commandName.FindAllStringSubmatch(source, -1) {
		names[m[1]] = m[2]
	}
	var cases strings.Builder
	for _, body := range executeFunc.FindAllString(source, -1) {
		line := commandLine.FindStringSubmatch(body)
		if line == nil || strings.Contains(body, "Create(") || strings.Contains(body, "CreateChecked(") {
			continue
		}
		// The lines before the command build its fields from data, as the handler does.
		header := strings.Index(body, "\n") + 1
		build := strings.ReplaceAll(body[header:strings.Index(body, line[0])+len(line[0])], "\n\t", "\n\t\t")
		fmt.Fprintf(&cases, "\tcase %q:\n\t\t{\n\t%s\n\t\tgot, err = Decide%s(%s(id, history), command)\n\t\t}\n", names[line[1]], build, line[1], fold[1])
	}
	var b strings.Builder
	fmt.Fprintf(&b, `package %s

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"testing"

	"%s/esdm"
	vectors "%s/vectorkit"
)

var _ json.Number

func vRefusal(err error) any {
	var domain *esdm.DomainError
	if errors.As(err, &domain) {
		err = domain.API()
	}
	var refused *esdm.APIError
	if !errors.As(err, &refused) {
		return esdm.NewObject("error", err.Error())
	}
	return esdm.NewObject("error", refused.Details.At("errorCode"), "message", refused.Message)
}

func TestVStateMachine(t *testing.T) {
	suite := vectors.Load(t, "state-machine", []string{"model", "aggregate", "history", "command"}, []string{"error", "message"})
	model, aggregate := os.Getenv("VECTOR_MODEL"), os.Getenv("VECTOR_AGGREGATE")
	of := func(part string) *esdm.Object {
		byModel := suite.Data.At(part).(*esdm.Object)
		if own, ok := byModel.At(model).(*esdm.Object); ok {
			return own
		}
		return byModel.At("library").(*esdm.Object)
	}
	events, commands := of("events"), of("commands")
	cases := slices.DeleteFunc(slices.Clone(suite.Cases), func(c vectors.Case) bool {
		return c.Input.At("model") != model || c.Input.At("aggregate") != aggregate
	})
	if len(cases) == 0 {
		t.Fatalf("no case of %%s %%s", model, aggregate)
	}
	vectors.Check(t, "state-machine", cases, func(c vectors.Case) any {
		var history []%s
		for _, name := range c.Input.At("history").([]any) {
			stored := events.At(name.(string)).(*esdm.Object)
			event, ok := %s(stored.At("type").(string), stored.At("data"))
			if !ok {
				t.Fatalf("%%s: the app does not read the event %%v", c.ID, name)
			}
			history = append(history, event)
		}
		name := c.Input.At("command").(string)
		data := commands.At(name).(*esdm.Object).At("data").(*esdm.Object)
		if len(history) == 0 {
			return vRefusal(esdm.IllegalTransitionOf(name, ""))
		}
		id := esdm.SubjectId(data.At("id"))
		var got []%s
		var err error
		switch name {
%s		default:
			t.Fatalf("%%s: the app has no handler of %%s", c.ID, name)
		}
		if err != nil {
			return vRefusal(err)
		}
		after := %s(id, append(history, got...))
		var event any
		if len(got) > 0 {
			event = got[0].Wire().Type
		}
		return vectors.Value(esdm.NewObject("event", event, "state", %s))
	})
}
`, pkg, module, module, fold[2], decode[1], fold[2], cases.String(), fold[1], status)
	return b.String()
}

// stateMachine runs the cases of one model of the vector through the emitted aggregates of its app.
func stateMachine(t *testing.T, a app, model string) {
	t.Helper()
	text, err := os.ReadFile(filepath.Join(vectors.Dir(t), "vectors", "state-machine.json"))
	if err != nil {
		t.Fatal(err)
	}
	read, err := pure.ParseJSON(text)
	if err != nil {
		t.Fatal(err)
	}
	var aggregates []string
	for _, c := range read.(*pure.Object).At("cases").([]any) {
		in := c.(*pure.Object).At("input").(*pure.Object)
		if name := in.At("aggregate").(string); in.At("model") == model && !slices.Contains(aggregates, name) {
			aggregates = append(aggregates, name)
		}
	}
	if len(aggregates) == 0 {
		t.Fatalf("no case of the model %s", model)
	}
	gen := func() string {
		built.Lock()
		defer built.Unlock()
		return generated(t, a)
	}()
	for _, aggregate := range aggregates {
		t.Run(aggregate, func(t *testing.T) {
			files, _ := filepath.Glob(filepath.Join(gen, "*", aggregate+".go"))
			if len(files) != 1 {
				t.Fatalf("the app %s has %d files of the aggregate %s", a.key, len(files), aggregate)
			}
			pkg := filepath.Base(filepath.Dir(files[0]))
			test := filepath.Join(gen, pkg, "zz_vstate_test.go")
			write(t, test, stateMachineGlue(t, "v"+a.key, pkg, files[0]))
			defer func() { _ = os.Remove(test) }()
			family, err := filepath.Abs(vectors.Dir(t))
			if err != nil {
				t.Fatal(err)
			}
			run := exec.Command("nice", "-n", "19", "go", "test", "-count=1", "-v", "-run", "^TestVStateMachine$", "./"+pkg)
			run.Dir = gen
			run.Env = append(os.Environ(), "FAMILY_DIR="+family, "VECTOR_MODEL="+model, "VECTOR_AGGREGATE="+aggregate)
			out, err := run.CombinedOutput()
			if err != nil || !strings.Contains(string(out), "--- PASS: TestVStateMachine") {
				t.Fatalf("%s %s in the app %s: %v\n%s", model, aggregate, a.key, err, out)
			}
			t.Log(lastLines(string(out), 4))
		})
	}
}

// blueprint-test: V.state-machine
func TestVStateMachine(t *testing.T) {
	models := map[string]app{
		"library":      library,
		"library-open": {key: "libraryopen", example: "library", target: esdb, edits: [2]string{"state-machine", "library-open"}},
		"orders":       {key: "orders", example: "2001-bpmn-to-esdm", folder: "emitted", target: esdb},
		"feel":         {key: "feel", example: "0002-feel", target: esdb},
		"trials":       trials,
		"users":        users,
		"directory":    directory,
	}
	for _, model := range slices.Sorted(maps.Keys(models)) {
		t.Run(model, func(t *testing.T) { stateMachine(t, models[model], model) })
	}
}
