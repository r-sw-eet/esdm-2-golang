package ops_test

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/emit"
)

// The tests that need an app from inside: testdata/kit_test.go.txt and the files a variant names go into package main
// of the generated app, testdata/hooks_esdm.go.txt into its package esdm, and the test binary runs one test at a time.

func itPrefix() string {
	if prefix := os.Getenv("ESDM_IT_PREFIX"); prefix != "" {
		return prefix
	}
	return "esdm-golang-it"
}

func stores(t *testing.T) {
	t.Helper()
	for _, name := range []string{"ESDM_IT_ESDB_URL", "ESDM_IT_POSTGRES_URL", "ESDM_IT_MONGO_URL"} {
		if os.Getenv(name) == "" || testing.Short() {
			t.Skip("needs the stores: eval \"$(scripts/stores.sh up)\"")
		}
	}
}

// targets are the two event stores by their name in the tests, with the target of the generator and its folder.
var targets = map[string][2]string{
	"eventsourcingdb": {"golang-eventsourcingdb", "golang-esdb"},
	"postgres":        {"golang-postgres", "golang-postgres"},
}

// variant is an app of the tests: an example, the replacements in its model and the test files it carries.
type variant struct {
	example string
	changes [][2]string
	tests   []string
}

var variants = map[string]variant{
	"library": {example: "library", tests: []string{"runner_test.go.txt", "library_test.go.txt", "moments_test.go.txt",
		"library_esdb_test.go.txt", "boot_test.go.txt", "library_pg_test.go.txt"}},
	"external-systems": {example: "external-systems", tests: []string{"bodies_test.go.txt", "bodies_esdb_test.go.txt", "stops_test.go.txt"}},
	"search":           {example: "search", tests: []string{"search_test.go.txt"}},
	"directory":        {example: "directory", tests: []string{"directory_test.go.txt"}},
	"orders":           {example: "orders", tests: []string{"orders_test.go.txt"}},
	"lab-invoices":     {example: "testdata/lab-invoices.esdm.yaml", tests: []string{"lab_invoices_test.go.txt"}},
	"lab-policy":       {example: "testdata/lab-policy.esdm.yaml", tests: []string{"lab_policy_test.go.txt"}},
	"todo":             {example: "todo", tests: []string{"todo_pg_test.go.txt"}},
	"courses":          {example: "courses", tests: []string{"courses_test.go.txt", "courses_esdb_test.go.txt"}},
}

// generated is the app of a variant on a target, generated into a folder of its own.
func generated(t *testing.T, name, store string) string {
	t.Helper()
	v := variants[name]
	dir := filepath.Join(t.TempDir(), name)
	if own, ok := strings.CutPrefix(v.example, "testdata/"); ok {
		model, err := os.ReadFile(filepath.Join("testdata", own))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "model"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "model", "lab.esdm.yaml"), model, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "esdmgen.yaml"), []byte("model: model\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	} else if err := os.CopyFS(dir, os.DirFS(filepath.Join("..", "..", "..", "..", "examples", v.example))); err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(filepath.Join(dir, "generated"))
	if len(v.changes) > 0 {
		path := filepath.Join(dir, "model", v.example+".esdm.yaml")
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		model := string(text)
		for _, c := range v.changes {
			if strings.Count(model, c[0]) != 1 {
				t.Fatalf("variant %s: the model does not have %q once", name, c[0])
			}
			model = strings.Replace(model, c[0], c[1], 1)
		}
		if err := os.WriteFile(path, []byte(model), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if code := emit.Main([]string{"generate", dir, "--target", targets[store][0], "--skip-lint"}, &out, &out); code != 0 {
		t.Fatalf("generate %s: %s", name, out.String())
	}
	return filepath.Join(dir, "generated", targets[store][1])
}

var moduleLine = regexp.MustCompile(`(?m)^module (\S+)$`)

// binaries is the folder of the binaries of one run.
var binaries string

func TestMain(m *testing.M) {
	// This binary as a generator process of its own: the folder and the target.
	if dir, target, ok := strings.Cut(os.Getenv("ESDM_OPS_GENERATE"), "|"); ok {
		os.Exit(emit.Main([]string{"generate", dir, "--target", target, "--skip-lint"}, os.Stderr, os.Stderr))
	}
	dir, err := os.MkdirTemp("", "esdm-golang-ops-")
	if err != nil {
		panic(err)
	}
	binaries = dir
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

var builds struct {
	sync.Mutex
	binaries map[string]string
}

func goCommand(dir string, args ...string) *exec.Cmd {
	command := exec.Command("nice", append([]string{"-n", "19", "go"}, args...)...)
	command.Dir = dir
	command.Env = append(os.Environ(), "GOFLAGS=-p=2")
	return command
}

// testBinary is the test binary of package main in the app of a variant on a target, built once; it is also the app
// when ESDM_KIT_AS_APP is set.
func testBinary(t *testing.T, name, store string) string {
	t.Helper()
	builds.Lock()
	defer builds.Unlock()
	if binary, ok := builds.binaries[name+"/"+store]; ok {
		return binary
	}
	dir := generated(t, name, store)
	goMod, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	module := moduleLine.FindSubmatch(goMod)[1]
	files := map[string]string{"hooks_esdm.go.txt": "esdm/zz_hooks.go", "kit_test.go.txt": "zz_kit_test.go",
		"store_" + store + "_test.go.txt": "zz_store_test.go", "proxy_test.go.txt": "zz_proxy_test.go"}
	for _, test := range variants[name].tests {
		if strings.Contains(test, "_esdb_") && store != "eventsourcingdb" || strings.Contains(test, "_pg_") && store != "postgres" {
			continue
		}
		files[test] = "zz_" + strings.TrimSuffix(test, ".txt")
	}
	for from, to := range files {
		text, err := os.ReadFile(filepath.Join("testdata", from))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, to), bytes.ReplaceAll(text, []byte("__MODULE__"), module), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	binary := filepath.Join(binaries, name+"-"+store+".test")
	if text, err := goCommand(dir, "test", "-c", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build of the in-app tests of %s on %s: %v\n%s", name, store, err, text)
	}
	if builds.binaries == nil {
		builds.binaries = map[string]string{}
	}
	builds.binaries[name+"/"+store] = binary
	return binary
}

// both are the two event stores.
var both = []string{"eventsourcingdb", "postgres"}

// inApp runs one test of a variant's app on each of the stores.
func inApp(t *testing.T, name, test string, on ...string) {
	t.Helper()
	stores(t)
	if len(on) == 0 {
		on = both
	}
	for _, store := range on {
		t.Run(store, func(t *testing.T) {
			binary := testBinary(t, name, store)
			run := exec.Command(binary, "-test.run", "^"+test+"$", "-test.count=1", "-test.v", "-test.timeout=15m")
			run.Env = append(os.Environ(), "ESDM_KIT_BINARY="+binary, "ESDM_KIT_STORE="+store)
			text, err := run.CombinedOutput()
			if err == nil && strings.Contains(string(text), "--- SKIP: "+test) {
				t.Skip(lastLine(text))
			}
			if err != nil || !strings.Contains(string(text), "--- PASS: "+test) {
				t.Fatalf("%s in the app %s on %s: %v\n%s", test, name, store, err, tail(text))
			}
		})
	}
}

func lastLine(text []byte) string {
	lines := strings.Split(strings.TrimSpace(string(text)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.Contains(lines[i], ".go:") {
			return strings.TrimSpace(lines[i])
		}
	}
	return "skipped in the app"
}

// tail is the end of a long output, where a failure is told.
func tail(text []byte) string {
	const keep = 60_000
	if len(text) > keep {
		return fmt.Sprintf("[%d bytes before]\n%s", len(text)-keep, text[len(text)-keep:])
	}
	return string(text)
}
