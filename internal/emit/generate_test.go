package emit_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/emit"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/modeltest"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"
)

// ran is one run of `esdmgen generate`: its exit code, what it printed, and whether it wrote the app.
type ran struct {
	code    int
	lines   []string
	written bool
	dir     string
}

func generate(t *testing.T, appDir, target string, flags ...string) ran {
	t.Helper()
	var out, errs bytes.Buffer
	args := append([]string{"generate", appDir, "--target", target}, flags...)
	code := emit.Main(args, &out, &errs)
	slug := "golang-esdb"
	if target == "golang-postgres" {
		slug = target
	}
	dir := filepath.Join(appDir, "generated", slug)
	_, err := os.Stat(filepath.Join(dir, "main.go"))
	_, anything := os.Stat(filepath.Join(appDir, "generated"))
	text := strings.TrimSpace(out.String() + "\n" + errs.String())
	return ran{code: code, lines: strings.Split(text, "\n"), written: err == nil && anything == nil, dir: dir}
}

// built builds an emitted app, gently: other builds may share the machine.
func built(t *testing.T, dir string) {
	t.Helper()
	cmd := exec.Command("nice", "-n", "19", "go", "build", "-o", os.DevNull, ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOFLAGS=-p=4")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("go build of %s: %v\n%s", dir, err, out)
	}
}

// Every case of the gates runs the whole generate: a refused one exits 1 and writes nothing, every other one exits 0 and
// writes the app. The first case of each example also builds.
//
// blueprint-test: V.model-gates
func TestModelGatesGenerate(t *testing.T) {
	suite := vectors.Load(t, "model-gates", []string{"example", "edits", "strict", "options"}, []string{"error", "warning", "names"})
	var wrong []string
	generated, refused := 0, 0
	builtExamples := map[string]bool{}
	for _, c := range suite.Cases {
		edits, _ := c.Input.At("edits").([]any)
		example := vectors.Text(t, c.Input, "example")
		dir := modeltest.Copy(t, example, edits)
		if options := c.Input.At("options"); options != nil {
			config := pure.Text(pure.NewObject("options", options))
			if err := os.WriteFile(filepath.Join(dir, "esdmgen.yaml"), []byte(config), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		flags := []string{"--skip-lint"}
		if c.Input.At("strict") == true {
			flags = append(flags, "--strict")
		}
		run := generate(t, dir, "golang-eventsourcingdb", flags...)
		_, refuses := c.Expect.At("error").(string)
		if refuses {
			refused++
		} else {
			generated++
		}
		if refuses != (run.code == 1) || refuses == run.written {
			wrong = append(wrong, c.ID+": exit "+strconv.Itoa(run.code)+"\n    "+strings.Join(run.lines, "\n    "))
			continue
		}
		if !refuses && !builtExamples[example] && !testing.Short() {
			builtExamples[example] = true
			built(t, run.dir)
		}
	}
	t.Logf("model-gates through generate: %d cases write an app, %d are refused, %d wrong; built the first app of %d examples",
		generated, refused, len(wrong), len(builtExamples))
	if len(wrong) > 0 {
		t.Errorf("%d of %d cases:\n%s", len(wrong), len(suite.Cases), strings.Join(wrong, "\n"))
	}
}

// todoCopy is the todo example with one text of its model replaced.
func todoCopy(t *testing.T, from, to string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("..", "..", "examples", "todo"))); err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(filepath.Join(dir, "generated"))
	path := filepath.Join(dir, "model", "todo.esdm.yaml")
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(text), from); n != 1 {
		t.Fatalf("%q stands %d times in the model", from, n)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(text), from, to, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// blueprint-test: R7-1.unknown-lifecycle-is-refused
func TestUnknownLifecycleIsRefused(t *testing.T) {
	add := "kind: command\nname: add-task\n"
	dir := todoCopy(t, add, add+"metadata:\n  annotations:\n    esdm-extensions.io/lifecycle: explode\n")
	for _, target := range emit.Targets {
		run := generate(t, dir, target.Name, "--skip-lint")
		said := strings.Join(run.lines, "\n")
		if run.code != 1 || run.written {
			t.Errorf("%s: exit %d, written %t\n%s", target.Name, run.code, run.written, said)
		}
		if !strings.Contains(said, "explode") || !strings.Contains(said, "add-task") {
			t.Errorf("%s: the message names neither the command nor the lifecycle:\n%s", target.Name, said)
		}
	}
}

// blueprint-test: R9-14.every-finding-is-printed
func TestEveryFindingIsPrinted(t *testing.T) {
	edit := func(file, from, to string) any {
		return pure.NewObject("file", "model/"+file, "from", from, "to", to)
	}
	dir := modeltest.Copy(t, "courses", []any{
		edit("courses.esdm.yaml", "readModel: notices", "readModel: notes"),
		edit("courses.esdm.yaml", "rule: seats >= 1", "rule: places >= 1"),
		edit("courses.esdm.yaml", "rule: price > 0", "rule: price"),
		edit("course.statemachine.yaml", "minimum-changed, ", ""),
	})
	run := generate(t, dir, "golang-eventsourcingdb", "--skip-lint")
	var heads []string
	for _, line := range run.lines {
		if head, _, ok := strings.Cut(strings.TrimSpace(line), ": "); ok && (strings.HasPrefix(head, "error ") || strings.HasPrefix(head, "warning ")) {
			heads = append(heads, head)
		}
	}
	slices.Sort(heads)
	heads = slices.Compact(heads)
	if want := []string{"error 0002 E2", "error 0002 E4", "error core", "warning 0001 W1"}; !slices.Equal(heads, want) {
		t.Errorf("got %q, want %q\n%s", heads, want, strings.Join(run.lines, "\n"))
	}
	if run.code != 1 || run.written {
		t.Errorf("exit %d, written %t", run.code, run.written)
	}
}

func TestTargets(t *testing.T) {
	var out, errs bytes.Buffer
	if code := emit.Main([]string{"targets", "--json"}, &out, &errs); code != 0 {
		t.Fatalf("exit %d: %s", code, errs.String())
	}
	want := `[{"name":"golang-eventsourcingdb","description":"Go app: net/http, EventSourcingDB event store (own v2 client), MongoDB read models","slug":"golang-esdb"},` +
		`{"name":"golang-postgres","description":"Go app: net/http, PostgreSQL event store (eventstore table via pgx), MongoDB read models","slug":"golang-postgres"}]`
	if strings.TrimSpace(out.String()) != want {
		t.Errorf("got %s", out.String())
	}
	if code := emit.Main([]string{"generate", t.TempDir(), "--target", "golang-cobol"}, &out, &errs); code != 1 {
		t.Errorf("an unknown target: exit %d", code)
	}
}

// A second run removes what the first wrote and the model no longer gives; every other file stays.
func TestRerunRemovesStaleFiles(t *testing.T) {
	dir := todoCopy(t, "kind: domain\n", "kind: domain\n")
	first := generate(t, dir, "golang-eventsourcingdb")
	if first.code != 0 {
		t.Fatalf("%s", strings.Join(first.lines, "\n"))
	}
	stale := filepath.Join(first.dir, "tasks", "old.go")
	own := filepath.Join(first.dir, "notes.txt")
	list := filepath.Join(first.dir, ".generated-files")
	text, err := os.ReadFile(list)
	if err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{stale: "package tasks\n", own: "mine\n", list: string(text) + "tasks/old.go\n"} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if again := generate(t, dir, "golang-eventsourcingdb"); again.code != 0 {
		t.Fatalf("%s", strings.Join(again.lines, "\n"))
	}
	if _, err := os.Stat(stale); err == nil {
		t.Error("the stale file is still there")
	}
	if _, err := os.Stat(own); err != nil {
		t.Error("a file the generator did not write was removed")
	}
}
