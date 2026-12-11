package telemetry_test

import (
	"bytes"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/r-sw-eet/esdm-2-golang/internal/emit"
)

const (
	esdb     = "eventsourcingdb"
	postgres = "postgres"
)

var both = []string{esdb, postgres}

// targets are the target, the output folder and the store's name in the telemetry, by store.
var targets = map[string][3]string{esdb: {"golang-eventsourcingdb", "golang-esdb", "eventsourcingdb"}, postgres: {"golang-postgres", "golang-postgres", "postgresql"}}

var repo = filepath.Join("..", "..", "..", "..")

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

// work is the folder of every app this test process generates and builds.
var work string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "esdm-golang-contract-telemetry-")
	if err != nil {
		panic(err)
	}
	work = dir
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

var builds sync.Map

// once builds a thing of a key once per test process.
func once(t *testing.T, key string, build func() string) string {
	t.Helper()
	if path, ok := builds.Load(key); ok {
		return path.(string)
	}
	path := build()
	builds.Store(key, path)
	return path
}

// generated is an example app on a store, generated into a folder of its own.
func generated(t *testing.T, example, store string) string {
	t.Helper()
	return once(t, "generated/"+example+"/"+store, func() string {
		dir := filepath.Join(work, example+"-"+store)
		if err := os.CopyFS(dir, os.DirFS(filepath.Join(repo, "examples", example))); err != nil {
			t.Fatal(err)
		}
		_ = os.RemoveAll(filepath.Join(dir, "generated"))
		var out bytes.Buffer
		if code := emit.Main([]string{"generate", dir, "--target", targets[store][0], "--skip-lint"}, &out, &out); code != 0 {
			t.Fatalf("generate %s: %s", example, out.String())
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

// testBinary is the test binary of the app's main package with testdata/kit_test.go.txt and testdata/<example>/* in it.
func testBinary(t *testing.T, example, store string) string {
	t.Helper()
	return once(t, "test/"+example+"/"+store, func() string {
		dir := generated(t, example, store)
		module := strings.Fields(strings.SplitN(readFile(t, filepath.Join(dir, "go.mod")), "\n", 2)[0])[1]
		sources, err := filepath.Glob(filepath.Join("testdata", example, "*.go.txt"))
		if err != nil {
			t.Fatal(err)
		}
		for _, source := range append(sources, filepath.Join("testdata", "kit_test.go.txt")) {
			text := strings.ReplaceAll(readFile(t, source), "__MODULE__", module)
			name := "zz_telemetry_" + strings.TrimSuffix(filepath.Base(source), ".go.txt") + ".go"
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		binary := filepath.Join(work, example+"-"+store+".test")
		goBuild(t, dir, "test", "-c", "-o", binary, ".")
		return binary
	})
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

// pgDatabase is a PostgreSQL database of its own, as a URL.
func pgDatabase(t *testing.T) string {
	t.Helper()
	name := fmt.Sprintf("tm_%d_%d", os.Getpid(), time.Now().UnixNano()%1_000_000_000)
	out, err := exec.Command("docker", "exec", itPrefix()+"-pg", "psql", "-U", "app", "-d", "app", "-c", "CREATE DATABASE "+name).CombinedOutput()
	if err != nil {
		t.Fatalf("create database: %v\n%s", err, out)
	}
	admin := os.Getenv("ESDM_IT_POSTGRES_URL")
	return admin[:strings.LastIndex(admin, "/")+1] + name
}

// appEnv is the environment of an app on the stores of the tests, with a read store database of its own and no
// OpenTelemetry setting of the caller.
func appEnv(t *testing.T, store string) []string {
	t.Helper()
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "OTEL_") {
			env = append(env, kv)
		}
	}
	env = append(env, "MONGO_URL="+os.Getenv("ESDM_IT_MONGO_URL"), fmt.Sprintf("MONGO_DB=tm_%d", time.Now().UnixNano()),
		"TELEMETRY_STORE="+targets[store][2])
	if store == esdb {
		return append(env, "ESDB_URL="+os.Getenv("ESDM_IT_ESDB_URL"), "ESDB_API_TOKEN="+os.Getenv("ESDM_IT_ESDB_TOKEN"))
	}
	return append(env, "DATABASE_URL="+pgDatabase(t))
}

// inApp runs one test of testdata in the app of an example, on both stores.
func inApp(t *testing.T, example, test string) {
	t.Helper()
	stores(t)
	for _, store := range both {
		t.Run(store, func(t *testing.T) {
			run := exec.Command(testBinary(t, example, store), "-test.run", "^"+test+"$", "-test.count=1", "-test.v", "-test.timeout=5m")
			run.Dir = generated(t, example, store)
			run.Env = appEnv(t, store)
			text, err := run.CombinedOutput()
			if err != nil || !strings.Contains(string(text), "--- PASS: "+test) {
				t.Fatalf("%s in the app %s on %s: %v\n%s", test, example, store, err, text)
			}
		})
	}
}

// appBinary is the app of an example on a store, built.
func appBinary(t *testing.T, example, store string) string {
	t.Helper()
	return once(t, "app/"+example+"/"+store, func() string {
		binary := filepath.Join(work, example+"-"+store+".app")
		goBuild(t, generated(t, example, store), "build", "-o", binary, ".")
		return binary
	})
}

func freePort(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return fmt.Sprint(listener.Addr().(*net.TCPAddr).Port)
}

// launch starts the app of an example on a store with more environment, and waits until it is ready.
func launch(t *testing.T, example, store string, more ...string) (string, *exec.Cmd) {
	t.Helper()
	port := freePort(t)
	var log bytes.Buffer
	cmd := exec.Command(appBinary(t, example, store))
	cmd.Env = append(appEnv(t, store), append([]string{"APP_ROLE=all", "HTTP_PORT=" + port,
		"OPS_HEARTBEAT=" + filepath.Join(t.TempDir(), "alive")}, more...)...)
	cmd.Stdout, cmd.Stderr = &log, &log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Signal(os.Interrupt)
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
		if t.Failed() {
			t.Logf("log of %s on %s:\n%s", example, store, log.String())
		}
	})
	base := "http://127.0.0.1:" + port
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if response, err := http.Get(base + "/health/ready"); err == nil {
			response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return base, cmd
			}
		}
		select {
		case <-done:
			t.Fatalf("%s ended:\n%s", example, log.String())
		default:
		}
	}
	t.Fatalf("%s never got ready", example)
	return "", nil
}
