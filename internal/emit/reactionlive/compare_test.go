package reactionlive_test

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
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/r-sw-eet/esdm-2-golang/internal/emit"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"
)

// The Go app of an example beside its Rust app, each on a fresh EventSourcingDB (ESDM_REACT_RUST_ESDB_URL, _GO_): one
// command at a time after the reactions settle, then answers, events, instances and queries side by side.

type scenario struct {
	Steps       []scenarioStep `yaml:"steps"`
	Checkpoints []scenarioStep `yaml:"checkpoints"`
}

type scenarioStep struct {
	Name    string         `yaml:"name"`
	Post    string         `yaml:"post"`
	Get     string         `yaml:"get"`
	Body    any            `yaml:"body"`
	Poll    bool           `yaml:"poll"`
	MinRows int            `yaml:"min_rows"`
	RowHas  map[string]any `yaml:"row_has"`
	Capture string         `yaml:"capture"`
}

// examples are the four apps of the comparison and where their steps are; steps of 0007 and 0010 stay out.
var examples = map[string]string{
	"factory":       "testdata/factory.yaml",
	"commerce":      "testdata/commerce.yaml",
	"manufacturing": "spec:conformance/scenarios/manufacturing.yaml",
	"library":       "spec:conformance/scenarios/library.yaml",
}

type app struct {
	name, base, esdb, db string
	log                  *syncLog
	// ids are the captured ids by their placeholder.
	ids map[string]string
}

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

func needs(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		if os.Getenv(name) == "" {
			t.Skipf("%s is not set", name)
		}
	}
}

func freePort(t *testing.T) string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return fmt.Sprint(listener.Addr().(*net.TCPAddr).Port)
}

// goBinary is the Go app of an example on EventSourcingDB, generated from the example's model and built.
func goBinary(t *testing.T, example string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), example)
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("..", "..", "..", "examples", example))); err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(filepath.Join(dir, "generated"))
	var out bytes.Buffer
	if code := emit.Main([]string{"generate", dir, "--target", "golang-eventsourcingdb"}, &out, &out); code != 0 {
		t.Fatalf("generate %s: %s", example, out.String())
	}
	binary := filepath.Join(dir, "app")
	build := exec.Command("nice", "-n", "19", "go", "build", "-o", binary, ".")
	build.Dir = filepath.Join(dir, "generated", "golang-esdb")
	build.Env = append(os.Environ(), "GOFLAGS=-p=4")
	if text, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", example, err, text)
	}
	return binary
}

// launch starts an app in the role all on an event store and a read store database of its own.
func launch(t *testing.T, name, binary, esdb string) *app {
	t.Helper()
	port := freePort(t)
	db := fmt.Sprintf("react_%s_%s", name, port)
	cmd := exec.Command(binary)
	cmd.Env = append(os.Environ(), "APP_ROLE=all", "HTTP_PORT="+port, "DEV_CONSOLE=true", "RUST_LOG=warn",
		"ESDB_URL="+esdb, "ESDB_API_TOKEN="+os.Getenv("ESDM_IT_ESDB_TOKEN"), "MONGO_URL="+os.Getenv("ESDM_IT_MONGO_URL"), "MONGO_DB="+db,
		"OPS_HEARTBEAT="+filepath.Join(t.TempDir(), "alive"))
	a := &app{name: name, base: "http://127.0.0.1:" + port, esdb: esdb, db: db, log: &syncLog{}, ids: map[string]string{}}
	cmd.Stdout, cmd.Stderr = a.log, a.log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Signal(os.Interrupt)
		_ = cmd.Wait()
		mongo(t, fmt.Sprintf("db.getSiblingDB(%q).dropDatabase()", db))
		if t.Failed() || os.Getenv("ESDM_COMPARE_SHOW") != "" {
			t.Logf("log of %s:\n%s", name, a.log)
		}
	})
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if response, err := http.Get(a.base + "/health/ready"); err == nil {
			response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return a
			}
		}
	}
	t.Fatalf("%s never got ready:\n%s", name, a.log)
	return nil
}

// mongo runs a script in the read store of the tests and gives what it prints.
func mongo(t *testing.T, script string) string {
	t.Helper()
	prefix := os.Getenv("ESDM_IT_PREFIX")
	if prefix == "" {
		prefix = "esdm-golang-it"
	}
	out, err := exec.Command("docker", "exec", prefix+"-mongo", "mongosh", "--quiet", "--eval", script).CombinedOutput()
	if err != nil {
		t.Fatalf("mongosh: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}

// substituted is a value with every `$NAME` of a captured id replaced by the id of this app.
func (a *app) substituted(text string) string {
	return regexp.MustCompile(`\$([A-Z][A-Z0-9]*)`).ReplaceAllStringFunc(text, func(name string) string {
		if id, ok := a.ids[name[1:]]; ok {
			return id
		}
		return name
	})
}

type answer struct {
	status int
	body   any
}

func (a *app) call(t *testing.T, method, path string, body any) answer {
	t.Helper()
	var reader io.Reader
	if body != nil {
		text, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = strings.NewReader(a.substituted(string(text)))
	}
	request, err := http.NewRequest(method, a.base+"/"+a.substituted(path), reader)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Correlation-Id", "react-compare")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	text, _ := io.ReadAll(response.Body)
	parsed, err := pure.ParseJSON(text)
	if err != nil {
		return answer{response.StatusCode, string(text)}
	}
	return answer{response.StatusCode, parsed}
}

func rowsOf(body any) []any {
	if o, ok := body.(*pure.Object); ok {
		for _, field := range []string{"items", "rows", "results"} {
			if items, ok := o.At(field).([]any); ok {
				return items
			}
		}
	}
	items, _ := body.([]any)
	return items
}

func (a *app) captured(id string) bool {
	for _, known := range a.ids {
		if known == id {
			return true
		}
	}
	return false
}

func hasAll(row *pure.Object, want map[string]any) bool {
	for key, value := range want {
		if fmt.Sprint(row.At(key)) != fmt.Sprint(value) {
			return false
		}
	}
	return true
}

// step runs one step; a polled read waits for its rows and captures the first row it has not captured before.
func (a *app) step(t *testing.T, s scenarioStep) answer {
	t.Helper()
	if s.Post != "" {
		got := a.call(t, http.MethodPost, s.Post, s.Body)
		if o, ok := got.body.(*pure.Object); ok && s.Capture != "" && got.status < 300 {
			if id, ok := o.At("id").(string); ok {
				a.ids[s.Capture] = id
			}
		}
		return got
	}
	var got answer
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		got = a.call(t, http.MethodGet, s.Get, nil)
		rows := rowsOf(got.body)
		var fitting *pure.Object
		for _, item := range rows {
			row, _ := item.(*pure.Object)
			id, _ := row.At("id").(string)
			if row != nil && hasAll(row, s.RowHas) && (s.Capture == "" || !a.captured(id) || a.ids[s.Capture] == id) {
				fitting = row
				break
			}
		}
		if !s.Poll || got.status == http.StatusOK && len(rows) >= max(s.MinRows, 1) && fitting != nil {
			if fitting != nil && s.Capture != "" {
				a.ids[s.Capture], _ = fitting.At("id").(string)
			}
			return got
		}
		if time.Now().After(deadline) {
			return answer{status: -1, body: "the rows never came: " + pure.Text(got.body)}
		}
	}
}

// events are every event of the app's event store, oldest first.
func (a *app) events(t *testing.T) []any {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"subject": "/", "options": map[string]any{"recursive": true}})
	request, _ := http.NewRequest("QUERY", a.esdb+"/api/v2/data/read-events", bytes.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+os.Getenv("ESDM_IT_ESDB_TOKEN"))
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	text, _ := io.ReadAll(response.Body)
	var events []any
	for _, line := range bytes.Split(text, []byte("\n")) {
		parsed, err := pure.ParseJSON(line)
		if err != nil {
			continue
		}
		if item, ok := parsed.(*pure.Object); ok && item.At("type") == "event" {
			event := item.At("data").(*pure.Object)
			for _, own := range []string{"time", "hash", "predecessorhash", "signature", "traceparent", "tracestate"} {
				event.Delete(own)
			}
			events = append(events, event)
		}
	}
	return events
}

// settle waits until the app's event store holds still: every reaction of the last write is stored.
func (a *app) settle(t *testing.T, quiet time.Duration) int {
	t.Helper()
	count, since := -1, time.Now()
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if n := len(a.events(t)); n != count {
			count, since = n, time.Now()
		} else if time.Since(since) >= quiet {
			return count
		}
	}
	return count
}

// instances are the process instances of the app, by collection, in id order.
func (a *app) instances(t *testing.T) string {
	t.Helper()
	return mongo(t, fmt.Sprintf(`const d = db.getSiblingDB(%q); const out = {};
d.getCollectionNames().filter(n => n.startsWith("pm_")).sort().forEach(n => { out[n] = d.getCollection(n).find().sort({_id: 1}).toArray(); });
print(EJSON.stringify(out, {relaxed: true}))`, a.db))
}

var stamp = regexp.MustCompile(`"20\d\d-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?(Z|[+-]\d\d:\d\d)"`)

// neutral is a value as text with the ids of this app as their placeholders, and the times of this run as one word.
func (a *app) neutral(value any) string {
	text, ok := value.(string)
	if !ok {
		text = pure.Text(value)
	}
	for name, id := range a.ids {
		if id != "" {
			text = strings.ReplaceAll(text, id, "$"+name)
		}
	}
	now := time.Now()
	text = stamp.ReplaceAllStringFunc(text, func(quoted string) string {
		at, err := time.Parse(time.RFC3339Nano, strings.Trim(quoted, `"`))
		if err == nil && at.After(now.Add(-2*time.Hour)) && at.Before(now.Add(2*time.Hour)) {
			return `"<now>"`
		}
		return quoted
	})
	return text
}

func TestReactionsLikeTheRustApps(t *testing.T) {
	needs(t, "ESDM_REACT_RUST_ESDB_URL", "ESDM_REACT_GO_ESDB_URL", "ESDM_IT_ESDB_TOKEN", "ESDM_IT_MONGO_URL", "ESDM_RUST_REACT_DIR")
	for _, example := range []string{"factory", "commerce", "manufacturing", "library"} {
		t.Run(example, func(t *testing.T) { compareExample(t, example) })
	}
}

func compareExample(t *testing.T, example string) {
	path := examples[example]
	if rest, ok := strings.CutPrefix(path, "spec:"); ok {
		path = filepath.Join(vectors.Spec(t), rest)
	}
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var plan scenario
	if err := yaml.Unmarshal(text, &plan); err != nil {
		t.Fatal(err)
	}
	rustBinary := filepath.Join(os.Getenv("ESDM_RUST_REACT_DIR"), "app-"+example+"-react")
	apps := [2]*app{
		launch(t, "rust_"+example, rustBinary, os.Getenv("ESDM_REACT_RUST_ESDB_URL")),
		launch(t, "go_"+example, goBinary(t, example), os.Getenv("ESDM_REACT_GO_ESDB_URL")),
	}
	before := [2]int{apps[0].settle(t, 300*time.Millisecond), apps[1].settle(t, 300*time.Millisecond)}
	differences := 0
	differ := func(what, rust, golang string) {
		t.Helper()
		if rust != golang {
			differences++
			t.Errorf("DIFFERENCE %s %s\n  rust: %.1500s\n  go:   %.1500s", example, what, rust, golang)
		} else if os.Getenv("ESDM_COMPARE_SHOW") != "" {
			t.Logf("%s %s\n  both: %.400s", example, what, golang)
		}
	}
	// The logs of both stores have to start alike, so each app's events take the same positions.
	differ("events before the steps", fmt.Sprint(before[0]), fmt.Sprint(before[1]))
	for n, s := range plan.Steps {
		var got [2]string
		for i, a := range apps {
			answered := a.step(t, s)
			if s.Post != "" {
				a.settle(t, 1500*time.Millisecond)
			}
			got[i] = fmt.Sprintf("%d %s", answered.status, a.neutral(answered.body))
		}
		differ(fmt.Sprintf("step %d %s", n, s.Name), got[0], got[1])
	}
	for n, s := range plan.Checkpoints {
		if s.Get == "" || strings.HasPrefix(s.Get, "_dev/") || strings.HasPrefix(s.Get, "mock/") {
			continue
		}
		var got [2]string
		for i, a := range apps {
			answered := a.step(t, s)
			got[i] = fmt.Sprintf("%d %s", answered.status, a.neutral(answered.body))
		}
		differ(fmt.Sprintf("query %d %s", n, s.Get), got[0], got[1])
	}
	var instances [2]string
	for i, a := range apps {
		instances[i] = a.neutral(a.instances(t))
	}
	rustEvents, goEvents := apps[0].events(t), apps[1].events(t)
	for i := range max(len(rustEvents), len(goEvents)) {
		var both [2]string
		for j, list := range [2][]any{rustEvents, goEvents} {
			if i < len(list) {
				both[j] = apps[j].neutral(list[i])
			}
		}
		differ(fmt.Sprintf("stored event %d", i), both[0], both[1])
	}
	differ("process instances", instances[0], instances[1])
	t.Logf("%s: %d steps, %d events in each store, %d differences", example, len(plan.Steps), len(goEvents), differences)
}
