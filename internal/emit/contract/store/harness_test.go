package store_test

import (
	"bufio"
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
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"
)

// The two event stores, by the name the testdata files carry, and the target and folder of each.
const (
	esdb     = "eventsourcingdb"
	postgres = "postgres"
)

var both = []string{esdb, postgres}

var targets = map[string][2]string{esdb: {"golang-eventsourcingdb", "golang-esdb"}, postgres: {"golang-postgres", "golang-postgres"}}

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
	dir, err := os.MkdirTemp("", "esdm-golang-contract-store-")
	if err != nil {
		panic(err)
	}
	work = dir
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// variant is an example app with the replacements in its model.
type variant struct {
	example string
	model   string
	changes [][2]string
}

var variants = map[string]variant{
	"todo":             {example: "todo"},
	"external-systems": {example: "external-systems"},
	"orders":           {example: "orders"},
	"directory":        {example: "directory"},
	"library":          {example: "library"},
	"search":           {example: "search"},
	// The id of list-company is declared, but no longer required.
	"external-optional-id": {example: "external-systems", model: "storefront.esdm.yaml",
		changes: [][2]string{{"required: [id, name, email]\npublishes: [listed]", "required: [name, email]\npublishes: [listed]"}}},
}

var builds struct {
	sync.Mutex
	done map[string]*built
}

type built struct {
	sync.Mutex
	path string
}

// once builds a thing of a key once per test process; a build may need another key's build.
func once(t *testing.T, key string, build func() string) string {
	t.Helper()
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

// generated is the app of a variant on a store, generated into a folder of its own.
func generated(t *testing.T, name, store string) string {
	t.Helper()
	return once(t, "generated/"+name+"/"+store, func() string {
		v, ok := variants[name]
		if !ok {
			t.Fatalf("no variant %s", name)
		}
		dir := filepath.Join(work, name+"-"+store)
		if err := os.CopyFS(dir, os.DirFS(filepath.Join(repo, "examples", v.example))); err != nil {
			t.Fatal(err)
		}
		_ = os.RemoveAll(filepath.Join(dir, "generated"))
		if len(v.changes) > 0 {
			path := filepath.Join(dir, "model", v.model)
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
		if code := emit.Main([]string{"generate", dir, "--target", targets[store][0]}, &out, &out); code != 0 {
			t.Fatalf("generate %s: %s", name, out.String())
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

// testBinary is the test binary of one package of an app, with the files of testdata/<package> in it: a file
// `x_test.go.txt` goes into the apps of both stores, `x_test.<store>.go.txt` only into the app of that store.
func testBinary(t *testing.T, name, store, pkg string) string {
	t.Helper()
	return once(t, "test/"+name+"/"+store+"/"+pkg, func() string {
		dir := generated(t, name, store)
		files, err := os.ReadDir(filepath.Join("testdata", pkg))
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
			text, err := os.ReadFile(filepath.Join("testdata", pkg, file.Name()))
			if err != nil {
				t.Fatal(err)
			}
			module := strings.TrimSpace(strings.Split(strings.SplitN(readFile(t, filepath.Join(dir, "go.mod")), "\n", 2)[0], " ")[1])
			out := strings.ReplaceAll(string(text), "__MODULE__", module)
			if err := os.WriteFile(filepath.Join(dir, folder(pkg), "zz_"+base+".go"), []byte(out), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		binary := filepath.Join(work, name+"-"+store+"-"+pkg+".test")
		goBuild(t, dir, "test", "-c", "-o", binary, "./"+folder(pkg))
		return binary
	})
}

// folder is where a package of an app lives: main is the app's root.
func folder(pkg string) string {
	if pkg == "main" {
		return "."
	}
	return pkg
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

// inApp runs one test of testdata/<package> in the app of a variant, on each store given.
func inApp(t *testing.T, name, pkg, test string, on ...string) {
	t.Helper()
	stores(t)
	for _, store := range on {
		t.Run(store, func(t *testing.T) {
			binary := testBinary(t, name, store, pkg)
			run := exec.Command(binary, "-test.run", "^"+test+"$", "-test.count=1", "-test.v", "-test.timeout=10m")
			run.Dir = filepath.Join(generated(t, name, store), folder(pkg))
			run.Env = os.Environ()
			if os.Getenv("FAMILY_DIR") == "" {
				family, err := filepath.Abs(vectors.Dir(t))
				if err != nil {
					t.Fatal(err)
				}
				run.Env = append(run.Env, "FAMILY_DIR="+family)
			}
			text, err := run.CombinedOutput()
			if err != nil || !strings.Contains(string(text), "--- PASS: "+test) {
				t.Fatalf("%s in the app %s on %s: %v\n%s", test, name, store, err, text)
			}
		})
	}
}

// appBinary is the app of a variant on a store, built.
func appBinary(t *testing.T, name, store string) string {
	t.Helper()
	return once(t, "app/"+name+"/"+store, func() string {
		binary := filepath.Join(work, name+"-"+store+".app")
		goBuild(t, generated(t, name, store), "build", "-o", binary, ".")
		return binary
	})
}

// syncLog is the output of a process, read while it runs.
type syncLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *syncLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *syncLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// running is an app process with stores of its own.
type running struct {
	base      string
	store     string
	log       *syncLog
	cmd       *exec.Cmd
	events    func() []storedEvent
	done      chan struct{}
	exit      int
	heartbeat string
	// mongoDB and database are the read store database and the PostgreSQL event store of the process.
	mongoDB, database string
}

func freePort(t *testing.T) string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return fmt.Sprint(listener.Addr().(*net.TCPAddr).Port)
}

// pgDatabase is a PostgreSQL database of its own, as a URL.
func pgDatabase(t *testing.T) string {
	t.Helper()
	name := fmt.Sprintf("st_%d_%d", os.Getpid(), time.Now().UnixNano()%1_000_000_000)
	out, err := exec.Command("docker", "exec", itPrefix()+"-pg", "psql", "-U", "app", "-d", "app", "-c", "CREATE DATABASE "+name).CombinedOutput()
	if err != nil {
		t.Fatalf("create database: %v\n%s", err, out)
	}
	admin := os.Getenv("ESDM_IT_POSTGRES_URL")
	return admin[:strings.LastIndex(admin, "/")+1] + name
}

// launchOptions say how an app is started: its role, the address it reaches its event store at (from the store's own
// URL), more of its environment.
type launchOptions struct {
	role     string
	eventURL func(own string) string
	env      []string
	noWait   bool
	// share is another process whose stores this one works on.
	share *running
}

// launch starts the app of a variant on a store, on a read store database and (PostgreSQL) a database of its own.
func launch(t *testing.T, name, store string, o launchOptions) *running {
	t.Helper()
	stores(t)
	binary := appBinary(t, name, store)
	port := freePort(t)
	db := fmt.Sprintf("st_%s_%s", strings.ReplaceAll(name, "-", "_"), port)
	if o.share != nil {
		db = o.share.mongoDB
	}
	if o.role == "" {
		o.role = "all"
	}
	beat := filepath.Join(t.TempDir(), "alive")
	env := append(os.Environ(), "APP_ROLE="+o.role, "HTTP_PORT="+port, "DEV_CONSOLE=true", "MONGO_URL="+os.Getenv("ESDM_IT_MONGO_URL"),
		"MONGO_DB="+db, "OPS_HEARTBEAT="+beat)
	a := &running{heartbeat: beat, base: "http://127.0.0.1:" + port, store: store, log: &syncLog{}, done: make(chan struct{}), mongoDB: db}
	if store == esdb {
		url := os.Getenv("ESDM_IT_ESDB_URL")
		token := os.Getenv("ESDM_IT_ESDB_TOKEN")
		env = append(env, "ESDB_API_TOKEN="+token)
		if o.eventURL != nil {
			env = append(env, "ESDB_URL="+o.eventURL(url))
		} else {
			env = append(env, "ESDB_URL="+url)
		}
		before := esdbCount(t, url, token)
		a.events = func() []storedEvent { return esdbEvents(t, url, token)[before:] }
	} else {
		database := pgDatabase(t)
		if o.share != nil {
			database = o.share.database
		}
		a.database = database
		if o.eventURL != nil {
			env = append(env, "DATABASE_URL="+o.eventURL(database))
		} else {
			env = append(env, "DATABASE_URL="+database)
		}
		a.events = func() []storedEvent { return pgEvents(t, database) }
	}
	a.cmd = exec.Command(binary)
	a.cmd.Env = append(env, o.env...)
	a.cmd.Stdout, a.cmd.Stderr = a.log, a.log
	if err := a.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		_ = a.cmd.Wait()
		a.exit = a.cmd.ProcessState.ExitCode()
		close(a.done)
	}()
	t.Cleanup(func() {
		_ = a.cmd.Process.Signal(os.Interrupt)
		select {
		case <-a.done:
		case <-time.After(15 * time.Second):
			_ = a.cmd.Process.Kill()
			<-a.done
		}
		_ = exec.Command("docker", "exec", itPrefix()+"-mongo", "mongosh", "--quiet", "--eval",
			fmt.Sprintf("db.getSiblingDB(%q).dropDatabase()", db)).Run()
		if t.Failed() {
			t.Logf("log of %s on %s:\n%s", name, store, a.log)
		}
	})
	if o.noWait {
		return a
	}
	ready := "/health/ready"
	if o.role != "worker" {
		for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
			if response, err := http.Get(a.base + ready); err == nil {
				response.Body.Close()
				if response.StatusCode == http.StatusOK {
					return a
				}
			}
			select {
			case <-a.done:
				t.Fatalf("%s ended with %d:\n%s", name, a.exit, a.log)
			default:
			}
		}
		t.Fatalf("%s never got ready:\n%s", name, a.log)
	}
	return a
}

// answer is what the app answered.
type answer struct {
	status int
	header http.Header
	text   string
}

func (a answer) json(t *testing.T) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(a.text), &out); err != nil {
		t.Fatalf("no JSON object: %q", a.text)
	}
	return out
}

// refusal is the status and `details.errorCode` of an answer.
func (a answer) refusal(t *testing.T) string {
	t.Helper()
	body := a.json(t)
	details, _ := body["details"].(map[string]any)
	return fmt.Sprintf("%d %v", a.status, details["errorCode"])
}

func (a *running) send(t *testing.T, method, path, body string, headers ...string) answer {
	t.Helper()
	request, err := http.NewRequest(method, a.base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(headers); i += 2 {
		request.Header.Set(headers[i], headers[i+1])
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	text, _ := io.ReadAll(response.Body)
	return answer{status: response.StatusCode, header: response.Header, text: string(text)}
}

func (a *running) post(t *testing.T, path string, body any) answer {
	t.Helper()
	text, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return a.send(t, http.MethodPost, path, string(text))
}

// storedEvent is an event as either store keeps it.
type storedEvent struct {
	ID          string
	Subject     string
	Type        string
	Payload     map[string]any
	Correlation any
	Causation   any
}

// esdbEvents is every event of the EventSourcingDB of the tests, oldest first.
func esdbEvents(t *testing.T, url, token string) []storedEvent {
	t.Helper()
	body := `{"subject":"/","options":{"recursive":true}}`
	request, err := http.NewRequest("QUERY", url+"/api/v2/data/read-events", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var out []storedEvent
	lines := bufio.NewScanner(response.Body)
	lines.Buffer(make([]byte, 1<<20), 64<<20)
	for lines.Scan() {
		var item struct {
			Type string `json:"type"`
			Data struct {
				ID      string `json:"id"`
				Subject string `json:"subject"`
				Type    string `json:"type"`
				Data    struct {
					Payload    map[string]any `json:"payload"`
					NimbusMeta map[string]any `json:"nimbusMeta"`
				} `json:"data"`
			} `json:"data"`
		}
		if json.Unmarshal(lines.Bytes(), &item) != nil || item.Type != "event" {
			continue
		}
		d := item.Data
		out = append(out, storedEvent{ID: d.ID, Subject: d.Subject, Type: d.Type, Payload: d.Data.Payload,
			Correlation: d.Data.NimbusMeta["correlationid"], Causation: d.Data.NimbusMeta["causationid"]})
	}
	return out
}

func esdbCount(t *testing.T, url, token string) int {
	return len(esdbEvents(t, url, token))
}

// pgEvents is every event of a PostgreSQL event store, oldest first.
func pgEvents(t *testing.T, database string) []storedEvent {
	t.Helper()
	name := database[strings.LastIndex(database, "/")+1:]
	query := "SELECT coalesce(json_agg(json_build_object('ID', id::text, 'Subject', subject, 'Type', type, 'Payload', payload, " +
		"'Correlation', correlation_id, 'Causation', causation_id) ORDER BY id), '[]') FROM eventstore"
	out, err := exec.Command("docker", "exec", itPrefix()+"-pg", "psql", "-U", "app", "-d", name, "-tAc", query).CombinedOutput()
	if err != nil {
		if strings.Contains(string(out), "does not exist") {
			return nil
		}
		t.Fatalf("read the events: %v\n%s", err, out)
	}
	var events []storedEvent
	if err := json.Unmarshal(bytes.TrimSpace(out), &events); err != nil {
		t.Fatalf("the events: %v\n%s", err, out)
	}
	return events
}

// eventually waits until a condition holds.
func eventually(t *testing.T, what string, holds func() bool) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if holds() {
			return
		}
	}
	t.Fatalf("never: %s", what)
}

// mongoEval runs a script in the read store of the tests.
func mongoEval(t *testing.T, script string) {
	t.Helper()
	out, err := exec.Command("docker", "exec", itPrefix()+"-mongo", "mongosh", "--quiet", "--eval", script).CombinedOutput()
	if err != nil {
		t.Fatalf("mongosh: %v\n%s", err, out)
	}
}

// unreadable stores an event past the app, as an older release or another writer could have.
func unreadable(t *testing.T, a *running, subject, ty, payload string) {
	t.Helper()
	if a.store == postgres {
		name := a.database[strings.LastIndex(a.database, "/")+1:]
		insert := fmt.Sprintf("INSERT INTO eventstore (subject, playhead, type, source, payload) VALUES ('%s', 1, '%s', 'https://it', '%s')", subject, ty, payload)
		if out, err := exec.Command("docker", "exec", itPrefix()+"-pg", "psql", "-U", "app", "-d", name, "-c", insert).CombinedOutput(); err != nil {
			t.Fatalf("insert: %v\n%s", err, out)
		}
		return
	}
	body := fmt.Sprintf(`{"events":[{"source":"https://it","subject":%q,"type":%q,"data":{"payload":%s,"nimbusMeta":{"correlationid":"c"}}}]}`, subject, ty, payload)
	request, err := http.NewRequest(http.MethodPost, os.Getenv("ESDM_IT_ESDB_URL")+"/api/v2/data/write-events", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+os.Getenv("ESDM_IT_ESDB_TOKEN"))
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if text, _ := io.ReadAll(response.Body); response.StatusCode != 200 {
		t.Fatalf("write: %d %s", response.StatusCode, text)
	}
}
