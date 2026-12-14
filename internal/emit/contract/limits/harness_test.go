package limits_test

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
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"
)

// The tests inside an app: testdata/<app>/<package>/x_test.go.txt goes into that package of the app of both stores,
// x_test.<store>.go.txt only into the app of that store. Package esdm and policies of the library app also carry the kit
// of internal/emit/contract/store.

const (
	esdb     = "eventsourcingdb"
	postgres = "postgres"
)

var both = []string{esdb, postgres}

var targets = map[string][2]string{esdb: {"golang-eventsourcingdb", "golang-esdb"}, postgres: {"golang-postgres", "golang-postgres"}}

var repo = filepath.Join("..", "..", "..", "..")

// storeKits are the packages whose kit of the store tests comes along, by app.
var storeKits = map[string][]string{"library": {"esdm", "policies"}}

func stores(t *testing.T) {
	t.Helper()
	for _, name := range []string{"ESDM_IT_ESDB_URL", "ESDM_IT_POSTGRES_URL", "ESDM_IT_MONGO_URL"} {
		if os.Getenv(name) == "" || testing.Short() {
			t.Skip("needs the stores: eval \"$(scripts/stores.sh up)\"")
		}
	}
}

// work is the folder of every app this test process generates and builds.
var work string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "esdm-golang-contract-limits-")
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
	done map[string]*built
}

type built struct {
	sync.Mutex
	path string
}

// once builds a thing of a key once per test process.
func once(key string, build func() string) string {
	builds.Lock()
	if builds.done == nil {
		builds.done = map[string]*built{}
	}
	b, ok := builds.done[key]
	if !ok {
		b = &built{}
		builds.done[key] = b
	}
	builds.Unlock()
	b.Lock()
	defer b.Unlock()
	if b.path == "" {
		b.path = build()
	}
	return b.path
}

// generated is the app of an example on a store, generated into a folder of its own.
func generated(t *testing.T, app, store string) string {
	t.Helper()
	return once("generated/"+app+"/"+store, func() string {
		dir := filepath.Join(work, app+"-"+store)
		if err := os.CopyFS(dir, os.DirFS(filepath.Join(repo, "examples", app))); err != nil {
			t.Fatal(err)
		}
		_ = os.RemoveAll(filepath.Join(dir, "generated"))
		var out bytes.Buffer
		if code := emit.Main([]string{"generate", dir, "--target", targets[store][0], "--skip-lint"}, &out, &out); code != 0 {
			t.Fatalf("generate %s: %s", app, out.String())
		}
		return filepath.Join(dir, "generated", targets[store][1])
	})
}

func goBuild(t *testing.T, dir string, args ...string) {
	t.Helper()
	build := exec.Command("nice", append([]string{"-n", "19", "go"}, args...)...)
	build.Dir = dir
	build.Env = append(os.Environ(), "GOFLAGS=-p=2")
	if text, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go %s in %s: %v\n%s", strings.Join(args, " "), dir, err, text)
	}
}

var moduleLine = regexp.MustCompile(`(?m)^module (\S+)$`)

// copyTests writes the test files of a folder into a package of an app, each under a prefix of its own.
func copyTests(t *testing.T, from, into, store, prefix string, module []byte) {
	t.Helper()
	files, err := os.ReadDir(from)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		base := strings.TrimSuffix(file.Name(), ".go.txt")
		if parts := strings.Split(base, "."); len(parts) == 2 {
			if parts[1] != store {
				continue
			}
			base = parts[0]
		}
		text, err := os.ReadFile(filepath.Join(from, file.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(into, prefix+base+".go"), bytes.ReplaceAll(text, []byte("__MODULE__"), module), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// folder is where a package of an app lives: main is the app's root.
func folder(pkg string) string {
	if pkg == "main" {
		return "."
	}
	return pkg
}

// testBinary is the test binary of one package of an app with the test files of testdata/<app>/<package> in it.
func testBinary(t *testing.T, app, store, pkg string) string {
	t.Helper()
	return once("test/"+app+"/"+store+"/"+pkg, func() string {
		dir := generated(t, app, store)
		goMod, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err != nil {
			t.Fatal(err)
		}
		module := moduleLine.FindSubmatch(goMod)[1]
		into := filepath.Join(dir, folder(pkg))
		for _, kit := range storeKits[app] {
			if kit == pkg {
				copyTests(t, filepath.Join("..", "store", "testdata", pkg), into, store, "zz_store_", module)
			}
		}
		copyTests(t, filepath.Join("testdata", app, pkg), into, store, "zz_limits_", module)
		binary := filepath.Join(work, app+"-"+store+"-"+pkg+".test")
		goBuild(t, dir, "test", "-c", "-o", binary, "./"+folder(pkg))
		return binary
	})
}

// inApp runs one test of testdata/<app>/<package> in the app on each store given.
func inApp(t *testing.T, app, pkg, test string, on ...string) {
	t.Helper()
	stores(t)
	for _, store := range on {
		t.Run(store, func(t *testing.T) {
			binary := testBinary(t, app, store, pkg)
			run := exec.Command(binary, "-test.run", "^"+test+"$", "-test.count=1", "-test.v", "-test.timeout=15m")
			run.Dir = filepath.Join(generated(t, app, store), folder(pkg))
			run.Env = os.Environ()
			if os.Getenv("FAMILY_DIR") == "" {
				family, err := filepath.Abs(vectors.Dir(t))
				if err != nil {
					t.Fatal(err)
				}
				run.Env = append(run.Env, "FAMILY_DIR="+family)
			}
			text, err := run.CombinedOutput()
			if err == nil && strings.Contains(string(text), "--- SKIP: "+test) {
				t.Skip(lastLine(text))
			}
			if err != nil || !strings.Contains(string(text), "--- PASS: "+test) {
				t.Fatalf("%s in the app %s on %s: %v\n%s", test, app, store, err, tail(text))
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

// appBinary is the app of an example on a store, built.
func appBinary(t *testing.T, app, store string) string {
	t.Helper()
	return once("app/"+app+"/"+store, func() string {
		binary := filepath.Join(work, app+"-"+store+".app")
		goBuild(t, generated(t, app, store), "build", "-o", binary, ".")
		return binary
	})
}
