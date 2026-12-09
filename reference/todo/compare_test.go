//go:build !postgres

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"todo/esdm"
)

// The Go app beside the Rust app of release 0.3 on both targets (ESDM_RUST_TODO_BIN from esdm-2-rust/examples/todo/generated/rust,
// ESDM_RUST_TODO_PG_BIN from generated/rust-postgres): the same requests, then answers and stored events side by side.

type running struct {
	name string
	// env is the app's settings of its event store.
	env    []string
	binary string
	base   string
	ids    map[string]string
	cmd    *exec.Cmd
	log    *syncBuffer
	// db and heartbeat are the read store database and the heartbeat file of this app.
	db        string
	heartbeat string
}

// syncBuffer is the log of an app, written by its process and read by the test.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func freePort(t *testing.T) string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return fmt.Sprint(listener.Addr().(*net.TCPAddr).Port)
}

// launchWith starts an app in a role on an event store and waits until the path answers 200.
func launchWith(t *testing.T, tg *target, name, binary, role, readyPath, store string) *running {
	port := freePort(t)
	cmd := exec.Command(binary)
	db, heartbeat := "compare_"+name+"_"+port, filepath.Join(t.TempDir(), "alive")
	cmd.Env = append(os.Environ(),
		"APP_ROLE="+role, "HTTP_PORT="+port, "DEV_CONSOLE=true", "RUST_LOG=warn",
		"MONGO_URL="+os.Getenv("ESDM_IT_MONGO_URL"), "MONGO_DB="+db, "OPS_HEARTBEAT="+heartbeat)
	cmd.Env = append(cmd.Env, tg.env(store)...)
	log := &syncBuffer{}
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	app := &running{name: name, env: tg.env(store), binary: binary, base: "http://127.0.0.1:" + port, ids: map[string]string{}, cmd: cmd, log: log,
		db: db, heartbeat: heartbeat}
	t.Cleanup(func() {
		_ = cmd.Process.Signal(os.Interrupt)
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("log of %s:\n%s", name, log)
		}
	})
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if response, err := http.Get(app.base + readyPath); err == nil {
			response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return app
			}
		}
	}
	t.Fatalf("%s never got ready:\n%s", name, log)
	return nil
}

type step struct {
	method, path, body string
	headers            map[string]string
}

type answer struct {
	Status      int    `json:"status"`
	ContentType string `json:"contentType"`
	Correlation string `json:"correlation"`
	Body        any    `json:"body"`
}

var ulidPattern = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)

// send sends a step with the ids of this app in place of <idN>.
func (a *running) send(t *testing.T, s step) answer {
	body := s.body
	for placeholder, id := range a.ids {
		body = strings.ReplaceAll(body, placeholder, id)
	}
	request, err := http.NewRequest(s.method, a.base+s.path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range s.headers {
		request.Header.Set(name, value)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	text, _ := io.ReadAll(response.Body)
	got := answer{Status: response.StatusCode, ContentType: response.Header.Get("Content-Type"), Correlation: response.Header.Get("X-Correlation-Id")}
	if ulidPattern.MatchString(got.Correlation) {
		got.Correlation = "<ulid>"
	}
	if parsed, err := esdm.ParseJSON(text); err == nil {
		got.Body = parsed
	} else {
		got.Body = string(text)
	}
	if o, ok := got.Body.(*esdm.Object); ok && s.path == "/tasks/add-task" && got.Status == http.StatusOK {
		a.ids[fmt.Sprintf("<id%d>", len(a.ids)+1)] = o.At("id").(string)
	}
	return got
}

// neutral is a value with the ids of this app as their placeholders.
func (a *running) neutral(value any) string {
	text := esdm.Text(value)
	for placeholder, id := range a.ids {
		text = strings.ReplaceAll(text, id, placeholder)
	}
	return quotedUlid.ReplaceAllString(text, `"<ulid>"`)
}

var quotedUlid = regexp.MustCompile(`"[0-9A-HJKMNP-TV-Z]{26}"`)

// esdbEvents are the events of one subject as EventSourcingDB holds them; what the store sets itself is only named.
func esdbEvents(t *testing.T, esdbURL, subject string) []any {
	body, _ := json.Marshal(map[string]any{"subject": subject, "options": map[string]any{"recursive": false}})
	request, _ := http.NewRequest("QUERY", esdbURL+"/api/v2/data/read-events", bytes.NewReader(body))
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
		parsed, err := esdm.ParseJSON(line)
		if err != nil {
			continue
		}
		item := parsed.(*esdm.Object)
		if item.At("type") != "event" {
			continue
		}
		event := item.At("data").(*esdm.Object)
		for _, own := range []string{"id", "time", "hash", "predecessorhash", "signature"} {
			if event.Has(own) {
				event.Set(own, "<set by the store>")
			}
		}
		events = append(events, event)
	}
	return events
}

func compare(t *testing.T, what string, rust, golang string) {
	t.Helper()
	if rust != golang {
		t.Errorf("DIFFERENCE %s\n  rust: %s\n  go:   %s", what, rust, golang)
	}
}

func deep(levels int) string {
	return `{"title":"x","n":` + strings.Repeat("[", levels) + strings.Repeat("]", levels) + `}`
}

func TestSameAsTheRustApp(t *testing.T) {
	eachTarget(t, true, sameAsTheRustApp)
}

func sameAsTheRustApp(t *testing.T, tg *target) {
	store := tg.shared(t)
	rustBinary, goBinary := os.Getenv(tg.rustEnv), tg.build(t)
	rust := launchWith(t, tg, "rust_"+tg.short, rustBinary, "all", "/health/ready", store)
	tg.schemaOf(t, "rust", store)
	apps := []*running{rust, launchWith(t, tg, "go_"+tg.short, goBinary, "all", "/health/ready", store)}
	tg.schemaOf(t, "rust, then go", store)

	correlated := func(n int) map[string]string {
		return map[string]string{"X-Correlation-Id": fmt.Sprintf("cmp-%02d", n)}
	}
	post := func(path, body string) step { return step{method: http.MethodPost, path: path, body: body} }
	steps := []step{
		post("/tasks/add-task", `{"title":"Buy milk"}`),
		post("/tasks/rename-task", `{"id":"<id1>","title":"Buy oat milk"}`),
		post("/tasks/set-completion", `{"id":"<id1>","completed":true}`),
		post("/tasks/set-completion", `{"id":"<id1>","completed":false}`),
		post("/tasks/delete-task", `{"id":"<id1>"}`),
		post("/tasks/rename-task", `{"id":"<id1>","title":"Hacked"}`),
		post("/tasks/delete-task", `{"id":"<id1>"}`),
		post("/tasks/rename-task", `{"id":"nope","title":"x"}`),
		post("/tasks/set-completion", `{"id":"a/b","completed":true}`),
		post("/tasks/delete-task", `{"id":5}`),
		post("/tasks/delete-task", `{"id":""}`),
		post("/tasks/rename-task", `{"title":"x"}`),
		post("/tasks/rename-task", `{"id":"<id1>","title":7}`),
		post("/tasks/set-completion", `{"id":"<id1>","completed":"yes"}`),
		post("/tasks/add-task", `{}`),
		post("/tasks/add-task", `{"title":5}`),
		post("/tasks/add-task", `{"title":null}`),
		post("/tasks/add-task", `not json`),
		post("/tasks/add-task", ``),
		post("/tasks/add-task", `[]`),
		post("/tasks/add-task", `"text"`),
		post("/tasks/add-task", `{"title":"a\u0000b"}`),
		post("/tasks/add-task", `{"title":"\ud800"}`),
		post("/tasks/add-task", `{"title":"\ud83d\ude00"}`),
		post("/tasks/add-task", "{\"title\":\"\xff\"}"),
		post("/tasks/add-task", deep(99)),
		post("/tasks/add-task", deep(100)),
		post("/tasks/add-task", deep(101)),
		post("/tasks/add-task", `{"title":"x"`+strings.Repeat("[", 120)),
		post("/tasks/add-task", `{"title":"x","extra":250.0}`),
		post("/tasks/add-task", `{"title":"`+strings.Repeat("x", 1_048_577)+`"}`),
		{method: http.MethodPost, path: "/tasks/add-task", body: `{"title":"x"}`, headers: map[string]string{"Content-Encoding": "gzip"}},
		{method: http.MethodPost, path: "/tasks/add-task", body: `{"title":"Read"}`, headers: map[string]string{"X-Request-Id": "req-1"}},
		{method: http.MethodPost, path: "/tasks/add-task", body: `{"title":"Read"}`, headers: map[string]string{"X-Correlation-Id": "has space"}},
		{method: http.MethodGet, path: "/tasks/add-task"},
		{method: http.MethodPut, path: "/tasks/add-task", body: `{}`},
		{method: http.MethodPost, path: "/nothing", body: `{}`},
		{method: http.MethodGet, path: "/_dev/catalog"},
		{method: http.MethodGet, path: "/_dev/bpmn"},
	}
	for n, s := range steps {
		if s.headers == nil {
			s.headers = correlated(n)
		}
		rust, golang := apps[0].send(t, s), apps[1].send(t, s)
		label := fmt.Sprintf("step %d %s %s %.60s", n, s.method, s.path, s.body)
		compare(t, label, apps[0].neutral(rust), apps[1].neutral(golang))
		if os.Getenv("ESDM_COMPARE_SHOW") != "" {
			t.Logf("%s\n  both: %.300s", label, apps[1].neutral(golang))
		}
	}

	var names []string
	for placeholder := range apps[0].ids {
		names = append(names, placeholder)
	}
	sort.Strings(names)

	// A burst of racing mutates on one subject: every answer is 200 or exactly CONCURRENCY_CONFLICT.
	burst := func(a *running) (map[string]int, int) {
		created := a.send(t, step{method: http.MethodPost, path: "/tasks/add-task", body: `{"title":"Race"}`, headers: correlated(90)})
		id := created.Body.(*esdm.Object).At("id").(string)
		shapes, wait, mu := map[string]int{}, sync.WaitGroup{}, sync.Mutex{}
		for i := range 24 {
			wait.Go(func() {
				got := a.send(t, step{method: http.MethodPost, path: "/tasks/set-completion", body: fmt.Sprintf(`{"id":"%s","completed":%v}`, id, i%2 == 0), headers: correlated(91)})
				mu.Lock()
				shapes[a.neutral(got)]++
				mu.Unlock()
			})
		}
		wait.Wait()
		return shapes, len(tg.stored(t, store, "/task/"+id))
	}
	for _, a := range apps {
		shapes, stored := burst(a)
		ok := 0
		for shape, count := range shapes {
			switch {
			case strings.Contains(shape, `"status":200`):
				ok += count
			case !strings.Contains(shape, `"message":"set-completion lost 3 concurrent writes","details":{"errorCode":"CONCURRENCY_CONFLICT","command":"set-completion"}`):
				t.Errorf("DIFFERENCE %s answered a racing mutate with %s", a.name, shape)
			}
		}
		if stored != ok+1 {
			t.Errorf("%s: %d answers 200 but %d events stored", a.name, ok, stored)
		}
		t.Logf("%s burst: %d of 24 passed, the rest lost 3 races", a.name, ok)
	}

	// The stored events of every task the steps made, by the placeholder of its id.
	for _, placeholder := range names {
		var both [2]string
		for i, a := range apps {
			both[i] = a.neutral(tg.stored(t, store, "/task/"+a.ids[placeholder]))
		}
		compare(t, "stored events of "+placeholder, both[0], both[1])
		if os.Getenv("ESDM_COMPARE_SHOW") != "" {
			t.Logf("stored events of %s\n  both: %.600s", placeholder, both[1])
		}
	}
	if len(apps[0].ids) != len(apps[1].ids) {
		t.Errorf("DIFFERENCE rust created %d tasks, go %d", len(apps[0].ids), len(apps[1].ids))
	}

	// Both read the same store, so the console rows of the newest events are the same rows.
	events := step{method: http.MethodGet, path: "/_dev/events"}
	compare(t, "/_dev/events", esdm.Text(apps[0].send(t, events)), esdm.Text(apps[1].send(t, events)))

	caughtUp(t, tg, store, apps...)
	queried := compareQueries(t, apps, apps[0].ids["<id1>"], names)
	compareHealth(t, "steady state", apps)
	compareOps(t, apps, false)
	t.Logf("%s: compared %d steps, %d tasks with their stored events, /_dev/events, %d queries, /health and ops", tg.name, len(steps), len(names), queried)
}

// exitOf runs a binary with the environment of the stores and these changes, and gives its exit code.
func exitOf(t *testing.T, tg *target, store, binary string, changes ...string) int {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary)
	cmd.Env = append(os.Environ(), "HTTP_PORT="+freePort(t), "MONGO_URL="+os.Getenv("ESDM_IT_MONGO_URL"), "MONGO_DB=compare_boot",
		"OPS_HEARTBEAT="+filepath.Join(t.TempDir(), "alive"))
	cmd.Env = append(cmd.Env, tg.env(store)...)
	cmd.Env = append(cmd.Env, changes...)
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	if err != nil {
		t.Fatal(err)
	}
	return 0
}

// The exit codes of 1002 section 11 and 1001 M16, of the Go app and, when it is there, of the Rust app.
func TestBootExitsLikeTheRustApp(t *testing.T) {
	eachTarget(t, false, bootExitsLikeTheRustApp)
}

func bootExitsLikeTheRustApp(t *testing.T, tg *target) {
	store := tg.shared(t)
	goBinary := tg.build(t)
	for _, c := range tg.boots(store) {
		changes := c.changes
		if c.name == "no role" {
			changes = nil
		}
		env := os.Getenv("APP_ROLE")
		os.Unsetenv("APP_ROLE")
		if got := exitOf(t, tg, store, goBinary, changes...); got != c.want {
			t.Errorf("go with %s: exit %d, want %d", c.name, got, c.want)
		}
		if rust := os.Getenv(tg.rustEnv); rust != "" {
			if got := exitOf(t, tg, store, rust, changes...); got != c.want {
				t.Errorf("DIFFERENCE rust with %s: exit %d, want %d", c.name, got, c.want)
			}
		}
		if env != "" {
			os.Setenv("APP_ROLE", env)
		}
	}
}

// caughtUp waits until every subscription of every app has a cursor at the newest event of the store.
func caughtUp(t *testing.T, tg *target, store string, apps ...*running) {
	t.Helper()
	ctx := context.Background()
	newest := tg.head(t, store)
	head := &newest
	for _, a := range apps {
		read, err := esdm.OpenReadStore(os.Getenv("ESDM_IT_MONGO_URL"), a.db)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"tasks_1", "deleted_tasks_1"} {
			deadline := time.Now().Add(60 * time.Second)
			for {
				position, err := esdm.LoadCursor(ctx, read.DB, id)
				if err == nil && position != nil && *position >= *head {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("%s: %s never reached event %d (at %v, %v)\n%s", a.name, id, *head, position, err, a.log)
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
		read.Close()
	}
}

var (
	millisZ = regexp.MustCompile(`"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z"`)
	rfc3339 = regexp.MustCompile(`"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?\+00:00"`)
)

// timeless is a text with its times as the form they are written in: a record time with milliseconds, or RFC 3339.
func timeless(text string) string {
	return rfc3339.ReplaceAllString(millisZ.ReplaceAllString(text, `"<millis>"`), `"<rfc3339>"`)
}

// compareQueries asks both apps the same queries; both read the same store, so the answers are the same text.
func compareQueries(t *testing.T, apps []*running, deleted string, names []string) int {
	t.Helper()
	known := apps[0].ids[names[len(names)-1]]
	paths := []string{
		"/tasks/list-tasks", "/tasks/list-tasks?pageSize=2", "/tasks/list-tasks?page=2&pageSize=2", "/tasks/list-tasks?page=9999",
		"/tasks/list-tasks?pageSize=200", "/tasks/list-tasks?pageSize=201", "/tasks/list-tasks?pageSize=0", "/tasks/list-tasks?page=0",
		"/tasks/list-tasks?page=-1", "/tasks/list-tasks?page=abc", "/tasks/list-tasks?pageSize=1.5", "/tasks/list-tasks?pageSize=01",
		"/tasks/list-tasks?page=99999999999999999999", "/tasks/list-tasks?pageSize=99999999999999999999", "/tasks/list-tasks?foo=1",
		"/tasks/list-tasks?page=1&page=2", "/tasks/list-tasks?pageSize=%zz", "/tasks/list-tasks?pageSize=%32", "/tasks/list-tasks?pageSize=+2",
		"/tasks/list-tasks?b=1&a=2", "/tasks/list-tasks?page", "/tasks/list-tasks?&&page=1&", "/tasks/list-tasks?sort=title",
		"/tasks/list-deleted-tasks", "/tasks/list-deleted-tasks?pageSize=1", "/tasks/list-deleted-tasks?page=2&pageSize=1",
		"/tasks/list-deleted-tasks?q=x",
		"/tasks/get-task?id=" + known, "/tasks/get-task?id=" + deleted, "/tasks/get-task", "/tasks/get-task?id=", "/tasks/get-task?id=nope",
		"/tasks/get-task?id=a&id=b", "/tasks/get-task?id=" + known + "&page=1", "/tasks/get-task?id=%C3%A9", "/tasks/get-task?id=e%CC%81",
	}
	for _, path := range paths {
		var both [2]string
		for i, a := range apps {
			got := a.send(t, step{method: http.MethodGet, path: path, headers: map[string]string{"X-Correlation-Id": "query"}})
			both[i] = esdm.Text(got)
		}
		compare(t, "GET "+path, both[0], both[1])
		if os.Getenv("ESDM_COMPARE_SHOW") != "" {
			t.Logf("GET %s\n  both: %.200s", path, both[1])
		}
	}
	for _, path := range []string{"/tasks/list-tasks", "/tasks/get-task?id=x"} {
		var both [2]string
		for i, a := range apps {
			both[i] = esdm.Text(a.send(t, step{method: http.MethodPost, path: path, body: `{}`, headers: map[string]string{"X-Correlation-Id": "query"}}))
		}
		compare(t, "POST "+path, both[0], both[1])
	}
	return len(paths) + 2
}

// compareHealth compares /health and /health/subscriptions of the apps, their times as the form they are written in.
func compareHealth(t *testing.T, when string, apps []*running) {
	t.Helper()
	for _, path := range []string{"/health", "/health/subscriptions"} {
		var both [2]string
		for i, a := range apps {
			both[i] = timeless(esdm.Text(a.send(t, step{method: http.MethodGet, path: path})))
		}
		compare(t, path+" "+when, both[0], both[1])
		if os.Getenv("ESDM_COMPARE_SHOW") != "" {
			t.Logf("%s %s: %s", path, when, both[1])
		}
	}
}

// ops runs the repair CLI of an app on its read store: what it prints on stdout, and its exit code.
func (a *running) ops(t *testing.T, changes []string, args ...string) (string, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, a.binary, append([]string{"ops"}, args...)...)
	cmd.Env = append(os.Environ(), "MONGO_URL="+os.Getenv("ESDM_IT_MONGO_URL"), "MONGO_DB="+a.db, "OPS_HEARTBEAT="+a.heartbeat, "RUST_LOG=off")
	cmd.Env = append(append(cmd.Env, a.env...), changes...)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		return stdout.String(), exit.ExitCode()
	case err != nil:
		t.Fatal(err)
	}
	return stdout.String(), 0
}

// opsCase is one call of the repair CLI; codeOnly compares the error code alone, where the text is the driver's own.
type opsCase struct {
	args     []string
	changes  []string
	codeOnly bool
}

// compareOps runs the same repair commands against both apps' read stores; with a halt the commands that would lift it
// are left to the extra cases.
func compareOps(t *testing.T, apps []*running, halted bool, extra ...opsCase) {
	t.Helper()
	cases := []opsCase{
		{args: []string{"status"}},
		{args: []string{"status", "--alive"}},
		{args: []string{"retry", "nope"}},
		{args: []string{"skip", "nope", "5"}},
		{args: []string{"retry-instance", "pm_x_1", "a"}},
		{args: []string{"skip-instance", "pm_x_1", "a", "b"}},
		{args: []string{}},
		{args: []string{"bogus"}},
		{args: []string{"status", "extra"}},
		{args: []string{"retry"}},
		{args: []string{"verify"}},
		{args: []string{"status"}, changes: []string{"MONGO_URL=mongodb://127.0.0.1:1/?serverSelectionTimeoutMS=500"}, codeOnly: true},
		{args: []string{"status"}, changes: []string{"MONGO_URL=nonsense"}, codeOnly: true},
		{args: []string{"status", "--alive"}, changes: []string{"OPS_HEARTBEAT=/nonexistent/alive"}},
	}
	if !halted {
		cases = append(cases, opsCase{args: []string{"retry", "tasks_1"}}, opsCase{args: []string{"skip", "tasks_1", "5"}})
	}
	for _, c := range append(cases, extra...) {
		var both [2]string
		for i, a := range apps {
			out, exit := a.ops(t, c.changes, c.args...)
			if c.codeOnly {
				if parsed, err := esdm.ParseJSON([]byte(out)); err == nil {
					out = esdm.Text(parsed.(*esdm.Object).At("error"))
				}
			}
			both[i] = fmt.Sprintf("exit %d: %s", exit, timeless(strings.TrimSpace(out)))
		}
		label := fmt.Sprintf("ops %s %s", strings.Join(c.args, " "), strings.Join(c.changes, " "))
		compare(t, label, both[0], both[1])
		if os.Getenv("ESDM_COMPARE_SHOW") != "" {
			t.Logf("%s\n  both: %.300s", label, both[1])
		}
	}
}

// The 503 STARTING answer: an api without a worker takes no command before the start positions are stored.
func TestStartingLikeTheRustApp(t *testing.T) {
	eachTarget(t, true, startingLikeTheRustApp)
}

func startingLikeTheRustApp(t *testing.T, tg *target) {
	store := tg.fresh(t)
	rustBinary, goBinary := os.Getenv(tg.rustEnv), tg.build(t)
	apps := []*running{launchWith(t, tg, "rust_api_"+tg.short, rustBinary, "api", "/health", store),
		launchWith(t, tg, "go_api_"+tg.short, goBinary, "api", "/health", store)}
	steps := []step{
		{method: http.MethodPost, path: "/tasks/add-task", body: `{"title":"Early"}`},
		{method: http.MethodPost, path: "/tasks/delete-task", body: `{"id":"x"}`},
		{method: http.MethodGet, path: "/health/ready"},
		{method: http.MethodGet, path: "/tasks/list-tasks"},
		{method: http.MethodGet, path: "/tasks/get-task?id=x"},
		{method: http.MethodGet, path: "/nothing"},
		{method: http.MethodPost, path: "/nothing", body: `{}`},
	}
	for n, s := range steps {
		s.headers = map[string]string{"X-Correlation-Id": fmt.Sprintf("start-%d", n)}
		compare(t, fmt.Sprintf("starting %s %s", s.method, s.path), esdm.Text(apps[0].send(t, s)), esdm.Text(apps[1].send(t, s)))
	}
	compareHealth(t, "of an api without a worker", apps)
	compareOps(t, apps, false)
}

// eventStore starts an EventSourcingDB of its own for a test that leaves events no other test may read.
func eventStore(t *testing.T) string {
	t.Helper()
	name := fmt.Sprintf("esdm-golang-it-halt-%d", os.Getpid())
	out, err := exec.Command("docker", "run", "-d", "--name", name, "-p", "127.0.0.1::3000", "thenativeweb/eventsourcingdb:1.3.0", "run",
		"--api-token="+os.Getenv("ESDM_IT_ESDB_TOKEN"), "--data-directory-temporary", "--http-enabled", "--https-enabled=false").CombinedOutput()
	if err != nil {
		t.Skipf("no event store of its own: %v %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", "-v", name).Run() })
	port, err := exec.Command("docker", "port", name, "3000/tcp").Output()
	if err != nil {
		t.Fatal(err)
	}
	url := "http://" + strings.TrimSpace(strings.Split(string(port), "\n")[0])
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(250 * time.Millisecond) {
		if response, err := http.Get(url + "/api/v2/system/ping"); err == nil {
			response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return url
			}
		}
	}
	t.Fatalf("the event store %s never answered", name)
	return ""
}

// writeEvent writes an event with this payload to EventSourcingDB as it is, past every check of the app.
func writeEvent(t *testing.T, esdbURL, subject, ty, payload string) {
	t.Helper()
	body := fmt.Sprintf(`{"events":[{"source":"https://compare","subject":%q,"type":%q,"data":{"payload":%s}}]}`, subject, ty, payload)
	request, _ := http.NewRequest(http.MethodPost, esdbURL+"/api/v2/data/write-events", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+os.Getenv("ESDM_IT_ESDB_TOKEN"))
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	answer, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusOK || strings.Contains(string(answer), `"type":"error"`) {
		t.Fatalf("the store took no event: %d %s", response.StatusCode, answer)
	}
}

// waitFor waits until the app's /health/subscriptions shows the subscription in the state.
func waitFor(t *testing.T, a *running, id, state string) {
	t.Helper()
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		got := a.send(t, step{method: http.MethodGet, path: "/health/subscriptions"})
		if body, ok := got.Body.(*esdm.Object); ok {
			for _, entry := range body.At("subscriptions").([]any) {
				if e := entry.(*esdm.Object); e.At("id") == id && e.At("state") == state {
					return
				}
			}
		}
	}
	t.Fatalf("%s: %s never got %s\n%s", a.name, id, state, a.log)
}

// An event that breaks its schema halts the projection on it; /health, ops status, ops retry and ops skip answer alike.
func TestHaltLikeTheRustApp(t *testing.T) {
	eachTarget(t, true, haltLikeTheRustApp)
}

func haltLikeTheRustApp(t *testing.T, tg *target) {
	store := tg.fresh(t)
	rustBinary, goBinary := os.Getenv(tg.rustEnv), tg.build(t)
	apps := []*running{launchWith(t, tg, "rust_halt_"+tg.short, rustBinary, "all", "/health/ready", store),
		launchWith(t, tg, "go_halt_"+tg.short, goBinary, "all", "/health/ready", store)}
	for _, a := range apps {
		a.send(t, step{method: http.MethodPost, path: "/tasks/add-task", body: `{"title":"Before"}`, headers: map[string]string{"X-Correlation-Id": "halt"}})
	}
	tg.write(t, store, "/task/poison", "todo.task.task-added", `{"id":"poison","title":7}`)
	// The poison's id and the one before it; EventSourcingDB counts from 0, PostgreSQL from 1.
	poison := tg.head(t, store)
	before, at := fmt.Sprint(poison-1), fmt.Sprint(poison)
	for _, a := range apps {
		waitFor(t, a, "tasks_1", "halted")
	}
	compareHealth(t, "halted", apps)
	compareOps(t, apps, true, opsCase{args: []string{"skip", "tasks_1", before}}, opsCase{args: []string{"skip", "deleted_tasks_1", at}},
		opsCase{args: []string{"skip", "tasks_1", "start"}})
	compareOps(t, apps, true, opsCase{args: []string{"retry", "tasks_1"}})
	for _, a := range apps {
		waitFor(t, a, "tasks_1", "halted")
	}
	compareHealth(t, "halted again after ops retry", apps)
	compareOps(t, apps, true, opsCase{args: []string{"skip", "tasks_1", at}})
	for _, a := range apps {
		waitFor(t, a, "tasks_1", "running")
		a.send(t, step{method: http.MethodPost, path: "/tasks/add-task", body: `{"title":"After"}`, headers: map[string]string{"X-Correlation-Id": "halt"}})
	}
	caughtUp(t, tg, store, apps...)
	compareHealth(t, "after ops skip", apps)
	compareOps(t, apps, false)
	for _, path := range []string{"/tasks/list-tasks", "/tasks/get-task?id=poison", "/tasks/list-deleted-tasks"} {
		var both [2]string
		for i, a := range apps {
			both[i] = esdm.Text(a.send(t, step{method: http.MethodGet, path: path, headers: map[string]string{"X-Correlation-Id": "halt"}}))
		}
		compare(t, "after the halt GET "+path, both[0], both[1])
	}
}
