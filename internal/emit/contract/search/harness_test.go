package search_test

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/emit"
)

// The tests run inside the generated app of examples/search: testdata/scan_test.go.txt goes into its package listing
// with the seams of querylive, and the test binary is built with the tag that brings the scan of the runtime.

// targets are the two event stores with the target of the generator and its folder.
var targets = [][3]string{
	{"eventsourcingdb", "golang-eventsourcingdb", "golang-esdb"},
	{"postgres", "golang-postgres", "golang-postgres"},
}

// work is the folder of the apps and binaries of one run.
var work string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "esdm-golang-search-")
	if err != nil {
		panic(err)
	}
	work = dir
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

var builds struct {
	sync.Mutex
	binaries map[string]string
}

// testBinary is the test binary of package listing in the search app of a target, built once per run.
func testBinary(t *testing.T, target [3]string) string {
	t.Helper()
	builds.Lock()
	defer builds.Unlock()
	if binary, ok := builds.binaries[target[0]]; ok {
		return binary
	}
	dir := filepath.Join(work, target[0])
	app := filepath.Join(dir, "app")
	if err := os.CopyFS(app, os.DirFS(filepath.Join("..", "..", "..", "..", "examples", "search"))); err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(filepath.Join(app, "generated"))
	var out bytes.Buffer
	if code := emit.Main([]string{"generate", app, "--target", target[1]}, &out, &out); code != 0 {
		t.Fatalf("generate search on %s: %s", target[0], out.String())
	}
	generated := filepath.Join(app, "generated", target[2])
	// The seams of the search runtime are those of the querylive tests.
	for from, to := range map[string]string{
		filepath.Join("testdata", "scan_test.go.txt"):                      filepath.Join("listing", "zz_scan_test.go"),
		filepath.Join("..", "..", "querylive", "testdata", "hooks.go.txt"): filepath.Join("esdm", "zz_hooks.go"),
	} {
		text, err := os.ReadFile(from)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(generated, to), text, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	binary := filepath.Join(dir, "listing.test")
	build := exec.Command("nice", "-n", "19", "go", "test", "-c", "-tags", "esdmscan", "-o", binary, "./listing")
	build.Dir = generated
	build.Env = append(os.Environ(), "GOFLAGS=-p=2")
	if text, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build of the in-app tests on %s: %v\n%s", target[0], err, text)
	}
	if builds.binaries == nil {
		builds.binaries = map[string]string{}
	}
	builds.binaries[target[0]] = binary
	return binary
}

// inApp runs one test of testdata/scan_test.go.txt in the search app of each target.
func inApp(t *testing.T, name string) {
	t.Helper()
	if os.Getenv("ESDM_IT_MONGO_URL") == "" || testing.Short() {
		t.Skip("needs the stores: eval \"$(scripts/stores.sh up)\"")
	}
	family := os.Getenv("FAMILY_DIR")
	if family == "" {
		family, _ = filepath.Abs(filepath.Join("..", "..", "..", "..", "..", "esdm-extensions", "blueprint"))
	}
	for _, target := range targets {
		t.Run(target[0], func(t *testing.T) {
			run := exec.Command(testBinary(t, target), "-test.run", "^"+name+"$", "-test.count=1", "-test.v", "-test.timeout=30m")
			run.Env = append(os.Environ(), "FAMILY_DIR="+family)
			text, err := run.CombinedOutput()
			if err == nil && strings.Contains(string(text), "--- SKIP: "+name) {
				t.Skip(lastLines(text))
			}
			if err != nil || !strings.Contains(string(text), "--- PASS: "+name) {
				t.Fatalf("%s in the app on %s: %v\n%s", name, target[0], err, lastLines(text))
			}
		})
	}
}

// lastLines are the end of a long output, where a failure is told.
func lastLines(text []byte) string {
	const keep = 40_000
	if len(text) > keep {
		return fmt.Sprintf("[%d bytes before]\n%s", len(text)-keep, text[len(text)-keep:])
	}
	return strings.TrimSpace(string(text))
}
