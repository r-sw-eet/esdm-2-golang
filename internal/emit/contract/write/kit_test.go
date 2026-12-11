package write_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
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
	"github.com/r-sw-eet/esdm-2-golang/internal/model/modeltest"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// The kit of the package: generated apps of this repo's examples, built once per run, on stores of their own on the
// containers of scripts/stores.sh; an app is asked from outside, or runs test files copied into it.

type target struct{ name, slug, store string }

var (
	esdbTarget = target{"golang-eventsourcingdb", "golang-esdb", "eventsourcingdb"}
	pgTarget   = target{"golang-postgres", "golang-postgres", "postgres"}
	bothStores = []target{esdbTarget, pgTarget}
)

func itPrefix() string {
	if prefix := os.Getenv("ESDM_IT_PREFIX"); prefix != "" {
		return prefix
	}
	return "esdm-golang-it"
}

func needStores(t *testing.T) {
	t.Helper()
	for _, name := range []string{"ESDM_IT_ESDB_URL", "ESDM_IT_POSTGRES_URL", "ESDM_IT_MONGO_URL"} {
		if os.Getenv(name) == "" || testing.Short() {
			t.Skip("needs the stores: eval \"$(scripts/stores.sh up)\"")
		}
	}
}

// root is the folder of the runs: apps, binaries and test binaries, removed at the end.
var root string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "contract-write-")
	if err != nil {
		panic(err)
	}
	root = dir
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// change is one replacement in a model file, which must hold `from` exactly once; an empty `from` writes a new file.
type change struct{ file, from, to string }

// variant is an app of the tests: an example of this repo with changes to its model.
type variant struct {
	example string
	changes []change
	// family names an example of the spec instead, with the edits of a vector.
	family string
	edits  []any
	// own is a model of testdata instead, as the one file of the model.
	own string
}

var counter struct {
	sync.Mutex
	n int
}

func next() int {
	counter.Lock()
	defer counter.Unlock()
	counter.n++
	return counter.n
}

// generate writes the app of a variant on a target into a fresh folder and gives the app's folder.
func generate(t *testing.T, v variant, tg target) string {
	t.Helper()
	dir := filepath.Join(root, fmt.Sprintf("%s%s%s-%d", v.example, v.family, strings.TrimSuffix(v.own, ".esdm.yaml"), next()))
	if v.own != "" {
		if err := os.MkdirAll(filepath.Join(dir, "model"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "model", v.own), []byte(testdata(t, v.own)), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "esdmgen.yaml"), []byte("model: model\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	} else if v.family != "" {
		if err := os.CopyFS(dir, os.DirFS(modeltest.Copy(t, v.family, v.edits))); err != nil {
			t.Fatal(err)
		}
	} else if err := os.CopyFS(dir, os.DirFS(filepath.Join("..", "..", "..", "..", "examples", v.example))); err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(filepath.Join(dir, "generated"))
	for _, c := range v.changes {
		path := filepath.Join(dir, "model", c.file)
		if c.from == "" {
			if err := os.WriteFile(path, []byte(c.to), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(string(text), c.from); n != 1 {
			t.Fatalf("%q stands %d times in %s", c.from, n, c.file)
		}
		if err := os.WriteFile(path, []byte(strings.Replace(string(text), c.from, c.to, 1)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if code := emit.Main([]string{"generate", dir, "--skip-lint", "--target", tg.name}, &out, &out); code != 0 {
		t.Fatalf("generate %s: %s", v.example, out.String())
	}
	return filepath.Join(dir, "generated", tg.slug)
}

var builds struct {
	sync.Mutex
	done map[string]string
}

// built is a build of a variant on a target, made once per run under key: the app, or with pkg the test binary of that
// package with the files of testdata copied in (name in testdata -> path in the app).
func built(t *testing.T, key string, v variant, tg target, pkg string, files map[string]string) string {
	t.Helper()
	builds.Lock()
	defer builds.Unlock()
	key += "/" + tg.slug
	if binary, ok := builds.done[key]; ok {
		return binary
	}
	dir := generate(t, v, tg)
	module := moduleOf(t, dir)
	for from, to := range files {
		text, err := os.ReadFile(filepath.Join("testdata", from))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, to), []byte(strings.ReplaceAll(string(text), "__MODULE__", module)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	binary := filepath.Join(root, fmt.Sprintf("bin-%d", next()))
	args := []string{"-n", "19", "go", "build", "-o", binary, "."}
	if pkg != "" {
		args = []string{"-n", "19", "go", "test", "-c", "-o", binary, pkg}
	}
	build := exec.Command("nice", args...)
	build.Dir = dir
	build.Env = append(os.Environ(), "GOFLAGS=-p=2")
	if text, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build of %s on %s: %v\n%s", key, tg.slug, err, text)
	}
	if builds.done == nil {
		builds.done = map[string]string{}
	}
	builds.done[key] = binary
	return binary
}

func moduleOf(t *testing.T, dir string) string {
	t.Helper()
	text, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	first, _, _ := strings.Cut(string(text), "\n")
	return strings.TrimPrefix(first, "module ")
}

// appBinary is the built app of a variant on a target.
func appBinary(t *testing.T, key string, v variant, tg target) string {
	t.Helper()
	return built(t, key, v, tg, "", nil)
}

// stores are the event store and the read store of one test.
type stores struct {
	tg       target
	env      []string
	esdbURL  string
	database string
	mongoDB  string
}

// freshStores are stores no other test writes to: an EventSourcingDB of its own, or a PostgreSQL database of its own,
// and a database in the shared MongoDB.
func freshStores(t *testing.T, tg target) *stores {
	t.Helper()
	needStores(t)
	s := &stores{tg: tg, mongoDB: fmt.Sprintf("cw_%d_%d", os.Getpid(), next())}
	if tg.store == "eventsourcingdb" {
		s.esdbURL = freshEventStore(t)
		s.env = []string{"ESDB_URL=" + s.esdbURL, "ESDB_API_TOKEN=it-token"}
	} else {
		s.database = fmt.Sprintf("cw_%d_%d_%d", os.Getpid(), time.Now().UnixNano()%1_000_000, next())
		psql(t, "app", "CREATE DATABASE "+s.database)
		s.env = []string{"DATABASE_URL=" + s.databaseURL()}
	}
	s.env = append(s.env, "MONGO_URL="+os.Getenv("ESDM_IT_MONGO_URL"), "MONGO_DB="+s.mongoDB)
	return s
}

func (s *stores) databaseURL() string {
	admin := os.Getenv("ESDM_IT_POSTGRES_URL")
	return admin[:strings.LastIndex(admin, "/")+1] + s.database
}

// freshEventStore is an EventSourcingDB of its own, removed after the test.
func freshEventStore(t *testing.T) string {
	t.Helper()
	container := fmt.Sprintf("%s-cw-%d", itPrefix(), next())
	// A free port may be taken by another process before Docker binds it; the next try takes another one.
	for try := 1; ; try++ {
		_ = exec.Command("docker", "rm", "-f", "-v", container).Run()
		out, err := exec.Command("docker", "run", "-d", "--name", container, "-p", "127.0.0.1:"+freePort(t)+":3000", "thenativeweb/eventsourcingdb:1.3.0", "run",
			"--api-token=it-token", "--data-directory-temporary", "--http-enabled", "--https-enabled=false").CombinedOutput()
		if err == nil {
			break
		}
		if try == 5 || !strings.Contains(string(out), "address already in use") {
			t.Fatalf("docker run: %v\n%s", err, out)
		}
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", "-v", container).Run() })
	port, err := exec.Command("docker", "port", container, "3000/tcp").Output()
	if err != nil {
		t.Fatal(err)
	}
	first, _, _ := strings.Cut(strings.TrimSpace(string(port)), "\n")
	url := "http://127.0.0.1:" + first[strings.LastIndex(first, ":")+1:]
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if response, err := http.Get(url + "/api/v2/system/ping"); err == nil {
			response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return url
			}
		}
	}
	t.Fatalf("%s never answered", container)
	return ""
}

// psql runs SQL in the PostgreSQL of the stores and gives its rows, one line each.
func psql(t *testing.T, database, sql string) []string {
	t.Helper()
	out, err := exec.Command("docker", "exec", itPrefix()+"-pg", "psql", "-U", "app", "-d", database, "-At", "-c", sql).CombinedOutput()
	if err != nil {
		t.Fatalf("psql %s: %v\n%s", sql, err, out)
	}
	text := strings.TrimSpace(string(out))
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

// mongosh runs a script in the read store's database of the test and gives what it prints.
func (s *stores) mongosh(t *testing.T, script string) string {
	t.Helper()
	out, err := exec.Command("docker", "exec", itPrefix()+"-mongo", "mongosh", "--quiet", s.mongoDB, "--eval", script).CombinedOutput()
	if err != nil {
		t.Fatalf("mongosh %s: %v\n%s", script, err, out)
	}
	return strings.TrimSpace(string(out))
}

type storedEvent struct {
	Subject, Type, Source string
	Payload               *pure.Object
}

// events are all events of the event store, oldest first.
func (s *stores) events(t *testing.T) []storedEvent {
	t.Helper()
	var out []storedEvent
	if s.tg.store == "postgres" {
		for _, row := range psql(t, s.database, "SELECT json_build_object('subject', subject, 'type', type, 'payload', payload) FROM eventstore ORDER BY id") {
			parsed, err := pure.ParseJSON([]byte(row))
			if err != nil {
				t.Fatal(err)
			}
			o := parsed.(*pure.Object)
			payload, _ := o.At("payload").(*pure.Object)
			out = append(out, storedEvent{Subject: o.At("subject").(string), Type: o.At("type").(string), Payload: payload})
		}
		return out
	}
	body, _ := json.Marshal(map[string]any{"subject": "/", "options": map[string]any{"recursive": true}})
	request, _ := http.NewRequest("QUERY", s.esdbURL+"/api/v2/data/read-events", bytes.NewReader(body))
	request.Header.Set("Authorization", "Bearer it-token")
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	text, _ := io.ReadAll(response.Body)
	for _, line := range bytes.Split(text, []byte("\n")) {
		parsed, err := pure.ParseJSON(line)
		if err != nil {
			continue
		}
		item, ok := parsed.(*pure.Object)
		if !ok || item.At("type") != "event" {
			continue
		}
		e := item.At("data").(*pure.Object)
		data, _ := e.At("data").(*pure.Object)
		payload, _ := data.At("payload").(*pure.Object)
		source, _ := e.At("source").(string)
		out = append(out, storedEvent{Subject: e.At("subject").(string), Type: e.At("type").(string), Source: source, Payload: payload})
	}
	return out
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// liveApp is a process of a built app.
type liveApp struct {
	binary, base string
	env          []string
	log          *lockedBuffer
	cmd          *exec.Cmd
	stopped      bool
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

// launch starts the app in a role on the stores; it does not wait.
func launch(t *testing.T, binary string, s *stores, role string, extra ...string) *liveApp {
	t.Helper()
	port := freePort(t)
	env := append(append([]string{}, s.env...), "APP_ROLE="+role, "HTTP_PORT="+port, "DEV_CONSOLE=true",
		"OPS_HEARTBEAT="+filepath.Join(t.TempDir(), "alive"))
	env = append(env, extra...)
	a := &liveApp{binary: binary, base: "http://127.0.0.1:" + port, env: env, log: &lockedBuffer{}}
	a.cmd = exec.Command(binary)
	a.cmd.Env = append(os.Environ(), env...)
	a.cmd.Stdout, a.cmd.Stderr = a.log, a.log
	if err := a.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		a.stop()
		if t.Failed() {
			t.Logf("log of the app:\n%.6000s", a.log)
		}
	})
	return a
}

func (a *liveApp) stop() {
	if !a.stopped {
		a.stopped = true
		_ = a.cmd.Process.Signal(os.Interrupt)
		_ = a.cmd.Wait()
	}
}

// boot starts the app in the role `all` and waits until it is ready.
func boot(t *testing.T, binary string, s *stores, extra ...string) *liveApp {
	t.Helper()
	a := launch(t, binary, s, "all", extra...)
	a.waitReady(t)
	return a
}

func (a *liveApp) waitReady(t *testing.T) {
	t.Helper()
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if response, err := http.Get(a.base + "/health/ready"); err == nil {
			response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return
			}
		}
	}
	t.Fatalf("the app never got ready:\n%s", a.log)
}

// answer is an HTTP answer.
type answer struct {
	status int
	header http.Header
	text   string
}

func (r answer) json(t *testing.T) *pure.Object {
	t.Helper()
	parsed, err := pure.ParseJSON([]byte(r.text))
	if err != nil {
		t.Fatalf("no JSON: %d %s", r.status, r.text)
	}
	o, _ := parsed.(*pure.Object)
	return o
}

// refusal is the status and the errorCode of the answer.
func (r answer) refusal(t *testing.T) string {
	t.Helper()
	o := r.json(t)
	details, _ := o.At("details").(*pure.Object)
	return fmt.Sprintf("%d %v", r.status, details.At("errorCode"))
}

func (a *liveApp) call(t *testing.T, method, path, body string) answer {
	t.Helper()
	request, err := http.NewRequest(method, a.base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	text, _ := io.ReadAll(response.Body)
	return answer{response.StatusCode, response.Header, strings.TrimSpace(string(text))}
}

func (a *liveApp) post(t *testing.T, path, body string) answer {
	t.Helper()
	return a.call(t, http.MethodPost, path, body)
}

func (a *liveApp) get(t *testing.T, path string) answer {
	t.Helper()
	return a.call(t, http.MethodGet, path, "")
}

// ran is a run of the app's CLI.
type ran struct {
	code     int
	out, err string
}

// run runs the binary with args and the env, within a time limit.
func run(t *testing.T, binary string, env []string, limit time.Duration, args ...string) ran {
	t.Helper()
	cmd := exec.Command(binary, args...)
	cmd.Env = append(os.Environ(), env...)
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(limit):
		_ = cmd.Process.Kill()
		<-done
		t.Fatalf("%v ran longer than %s:\n%s%s", args, limit, out.String(), errs.String())
	}
	return ran{cmd.ProcessState.ExitCode(), out.String(), errs.String()}
}

// eventually waits until the condition holds.
func eventually(t *testing.T, what string, holds func() bool) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if holds() {
			return
		}
	}
	t.Fatalf("never: %s", what)
}

// inApp runs one test of a test binary built from inside an app, on the stores.
func inApp(t *testing.T, binary, test string, s *stores, extra ...string) string {
	t.Helper()
	cmd := exec.Command(binary, "-test.run", "^"+test+"$", "-test.count=1", "-test.v", "-test.timeout=10m")
	cmd.Env = append(append(append(os.Environ(), s.env...), "OPS_HEARTBEAT="+filepath.Join(t.TempDir(), "alive")), extra...)
	cmd.Dir = t.TempDir()
	text, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(text), "--- PASS: "+test) {
		t.Fatalf("%s in the app: %v\n%s", test, err, text)
	}
	return string(text)
}

// silentListener takes connections and never answers; its address.
func silentListener(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var held []net.Conn
	var mu sync.Mutex
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			held = append(held, conn)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, conn := range held {
			_ = conn.Close()
		}
	})
	return listener.Addr().String()
}
