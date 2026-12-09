package emit_test

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/r-sw-eet/esdm-2-golang/internal/model/modeltest"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// The 1003 console surface of generated apps on the real stores of scripts/stores.sh.

// consoleApp starts a built app in the role `all` with DEV_CONSOLE set to the value, or unset for nil.
func consoleApp(t *testing.T, dir string, target liveTarget, console *string) *liveApp {
	t.Helper()
	port := freeLivePort(t)
	env := append(append([]string{}, target.env...), "APP_ROLE=all", "HTTP_PORT="+port,
		"MONGO_URL="+os.Getenv("ESDM_IT_MONGO_URL"), "MONGO_DB=dev_"+port, "OPS_HEARTBEAT="+filepath.Join(t.TempDir(), "alive"))
	if console != nil {
		env = append(env, "DEV_CONSOLE="+*console)
	}
	var inherited []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "DEV_CONSOLE=") {
			inherited = append(inherited, kv)
		}
	}
	app := &liveApp{dir: dir, base: "http://127.0.0.1:" + port, env: env, target: target, log: &lockedBuffer{}}
	cmd := exec.Command(filepath.Join(dir, "app"))
	cmd.Env = append(inherited, env...)
	cmd.Stdout, cmd.Stderr = app.log, app.log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Signal(os.Interrupt)
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("log of %s:\n%s", dir, app.log)
		}
	})
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if response, err := http.Get(app.base + "/health/ready"); err == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return app
			}
		}
	}
	t.Fatalf("%s never got ready:\n%s", dir, app.log)
	return nil
}

type devReply struct {
	status int
	header http.Header
	text   string
}

func (r devReply) json(t *testing.T) any {
	t.Helper()
	parsed, err := pure.ParseJSON([]byte(r.text))
	if err != nil {
		t.Fatalf("no JSON: %q", r.text)
	}
	return parsed
}

// devCall sends a request with headers and an optional JSON body.
func (a *liveApp) devCall(t *testing.T, method, path, body string, headers ...string) devReply {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request, err := http.NewRequest(method, a.base+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(headers); i += 2 {
		request.Header.Set(headers[i], headers[i+1])
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	text, _ := io.ReadAll(response.Body)
	return devReply{status: response.StatusCode, header: response.Header, text: string(text)}
}

// devRows are the rows of /_dev/events.
func (a *liveApp) devRows(t *testing.T) []any {
	t.Helper()
	reply := a.devCall(t, http.MethodGet, "/_dev/events", "")
	if reply.status != http.StatusOK {
		t.Fatalf("/_dev/events: %d %s", reply.status, reply.text)
	}
	rows, _ := reply.json(t).([]any)
	return rows
}

func todoApp(t *testing.T, target liveTarget) *liveApp {
	t.Helper()
	dir := todoCopy(t, "kind: domain\n", "kind: domain\n")
	return boot(t, builtApp(t, dir, target), target)
}

func addTask(t *testing.T, app *liveApp, title string) string {
	t.Helper()
	status, answer := app.post(t, "/tasks/add-task", fmt.Sprintf(`{"title": %q}`, title))
	if status != http.StatusOK {
		t.Fatalf("add-task: %d %s", status, pure.Text(answer))
	}
	return answer.At("id").(string)
}

// blueprint-test: P1003.dev-events-carry-a-playhead-or-null
// blueprint-test: P1003-4.event-rows-have-the-stated-fields
func TestDevEventsHaveTheStatedFields(t *testing.T) {
	for _, target := range liveTargets(t) {
		t.Run(target.slug, func(t *testing.T) {
			app := todoApp(t, target)
			id := addTask(t, app, "first")
			if status, answer := app.post(t, "/tasks/rename-task", fmt.Sprintf(`{"id": %q, "title": "second"}`, id)); status != http.StatusOK {
				t.Fatalf("rename-task: %d %s", status, pure.Text(answer))
			}
			// The EventSourcingDB of the stores is shared by every test, so only this task's rows count.
			var mine []*pure.Object
			for _, raw := range app.devRows(t) {
				if row := raw.(*pure.Object); row.At("aggregate_id") == id {
					mine = append(mine, row)
				}
			}
			if len(mine) != 2 {
				t.Fatalf("rows of the task: %s", pure.Text(mine))
			}
			var playheads []any
			for i, row := range mine {
				if got := strings.Join(row.Keys(), ","); got != "id,aggregate,aggregate_id,playhead,event,payload,recorded_on" {
					t.Errorf("row %d has the fields %s", i, got)
				}
				_, idText := row.At("id").(string)
				_, idNumber := row.At("id").(interface{ Int64() (int64, error) })
				_, event := row.At("event").(string)
				_, recorded := row.At("recorded_on").(string)
				payload, _ := row.At("payload").(*pure.Object)
				if !(idText || idNumber) || row.At("aggregate") != "task" || !event || !recorded || payload == nil {
					t.Errorf("row %d: %s", i, pure.Text(row))
				}
				playheads = append(playheads, row.At("playhead"))
			}
			if mine[0].At("payload").(*pure.Object).At("title") != "second" || mine[1].At("payload").(*pure.Object).At("title") != "first" {
				t.Errorf("newest first, each with its own title: %s", pure.Text(mine))
			}
			want := "[null,null]"
			if target.slug == "golang-postgres" {
				want = "[2,1]"
			}
			if got := pure.Text(playheads); got != want {
				t.Errorf("playheads %s, want %s", got, want)
			}
		})
	}
}

// blueprint-test: R7-18.dev-events-answers-the-newest-fifty
func TestDevEventsAnswersTheNewestFifty(t *testing.T) {
	for _, target := range liveTargets(t) {
		t.Run(target.slug, func(t *testing.T) {
			app := todoApp(t, target)
			run := fmt.Sprintf("fifty-%d", time.Now().UnixNano())
			for i := 1; i <= 60; i++ {
				addTask(t, app, fmt.Sprintf("%s %d", run, i))
			}
			rows := app.devRows(t)
			if len(rows) != 50 {
				t.Fatalf("%d rows", len(rows))
			}
			for i, raw := range rows {
				title := raw.(*pure.Object).At("payload").(*pure.Object).At("title")
				if want := fmt.Sprintf("%s %d", run, 60-i); title != want {
					t.Fatalf("row %d is %v, want %s", i, title, want)
				}
			}
		})
	}
}

// blueprint-test: P1003-5.every-route-answers-another-origin
func TestEveryRouteAnswersAnotherOrigin(t *testing.T) {
	for _, target := range liveTargets(t) {
		t.Run(target.slug, func(t *testing.T) {
			app := todoApp(t, target)
			for _, path := range []string{"/tasks/add-task", "/tasks/list-tasks", "/_dev/catalog"} {
				reply := app.devCall(t, http.MethodOptions, path, "", "Origin", "http://console.example",
					"Access-Control-Request-Method", "POST", "Access-Control-Request-Headers", "content-type")
				methods := reply.header.Get("Access-Control-Allow-Methods")
				allowed := strings.ToLower(reply.header.Get("Access-Control-Allow-Headers"))
				if reply.status/100 != 2 || reply.header.Get("Access-Control-Allow-Origin") != "*" {
					t.Errorf("OPTIONS %s: %d %v", path, reply.status, reply.header)
				}
				for _, method := range []string{"GET", "POST", "OPTIONS"} {
					if methods != "*" && !strings.Contains(methods, method) {
						t.Errorf("OPTIONS %s allows the methods %q", path, methods)
					}
				}
				if allowed != "*" && !strings.Contains(allowed, "content-type") {
					t.Errorf("OPTIONS %s allows the headers %q", path, allowed)
				}
			}
			for _, path := range []string{"/tasks/list-tasks", "/_dev/catalog"} {
				reply := app.devCall(t, http.MethodGet, path, "", "Origin", "http://console.example")
				if reply.status != http.StatusOK || reply.header.Get("Access-Control-Allow-Origin") != "*" {
					t.Errorf("GET %s: %d %v", path, reply.status, reply.header)
				}
			}
		})
	}
}

// blueprint-test: R9-7.console-routes-need-the-switch
func TestConsoleRoutesNeedTheSwitch(t *testing.T) {
	for _, target := range liveTargets(t) {
		t.Run(target.slug, func(t *testing.T) {
			dir := builtApp(t, modeltest.Copy(t, "courses", nil), target)
			values := []*string{nil}
			for _, v := range []string{"", "1", "TRUE", "true ", "true"} {
				values = append(values, &v)
			}
			for _, value := range values {
				app := consoleApp(t, dir, target, value)
				on := value != nil && *value == "true"
				console, origin := http.StatusNotFound, ""
				if on {
					console, origin = http.StatusOK, "*"
				}
				for i, path := range []string{"/_dev/catalog", "/_dev/bpmn", "/_dev/events", "/enrolment/list-courses"} {
					reply := app.devCall(t, http.MethodGet, path, "", "Origin", "http://elsewhere")
					want := console
					if i == 3 {
						want = http.StatusOK
					}
					if reply.status != want || reply.header.Get("Access-Control-Allow-Origin") != origin {
						shown := "unset"
						if value != nil {
							shown = fmt.Sprintf("%q", *value)
						}
						t.Errorf("DEV_CONSOLE %s, GET %s: %d, origin %q", shown, path, reply.status, reply.header.Get("Access-Control-Allow-Origin"))
					}
				}
			}
		})
	}
}

// blueprint-test: R10-16.unknown-path-has-the-envelope
func TestUnknownPathHasTheEnvelope(t *testing.T) {
	for _, target := range liveTargets(t) {
		t.Run(target.slug, func(t *testing.T) {
			app := consoleApp(t, builtApp(t, modeltest.Copy(t, "courses", nil), target), target, nil)
			replies := map[string]devReply{}
			for _, path := range []string{"/", "/nowhere/at-all", "/_dev/catalog", "/_dev/events", "/enrolment/open-course"} {
				replies["GET "+path] = app.devCall(t, http.MethodGet, path, "")
			}
			replies["POST /enrolment/close-everything"] = app.devCall(t, http.MethodPost, "/enrolment/close-everything", `{"id": "c1"}`)
			for what, reply := range replies {
				if reply.status != http.StatusNotFound || reply.header.Get("Content-Type") != "application/json" {
					t.Errorf("%s: %d %s", what, reply.status, reply.header.Get("Content-Type"))
					continue
				}
				sameCatalogJSON(t, what, reply.json(t), `{"error": "NOT_FOUND", "message": "There is nothing at this path", "details": {"errorCode": "NOT_FOUND"}}`)
			}
		})
	}
}

// blueprint-test: P1003-3.app-without-a-diagram-answers-empty
// blueprint-test: P1003-3.app-serves-its-diagram
func TestAppServesItsDiagram(t *testing.T) {
	diagram, err := os.ReadFile(filepath.Join("..", "..", "examples", "orders", "authoring", "order.bpmn"))
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range liveTargets(t) {
		t.Run(target.slug, func(t *testing.T) {
			library := boot(t, builtApp(t, modeltest.Copy(t, "library", nil), target), target)
			if reply := library.devCall(t, http.MethodGet, "/_dev/bpmn", ""); reply.status != http.StatusOK || reply.text != "" {
				t.Errorf("library: %d %q", reply.status, reply.text)
			}
			orders := t.TempDir()
			if err := os.CopyFS(orders, os.DirFS(filepath.Join("..", "..", "examples", "orders"))); err != nil {
				t.Fatal(err)
			}
			_ = os.RemoveAll(filepath.Join(orders, "generated"))
			app := boot(t, builtApp(t, orders, target), target)
			reply := app.devCall(t, http.MethodGet, "/_dev/bpmn", "")
			if reply.status != http.StatusOK || reply.header.Get("Content-Type") != "application/xml" || reply.text != string(diagram) {
				t.Errorf("orders: %d %s, %d bytes of %d", reply.status, reply.header.Get("Content-Type"), len(reply.text), len(diagram))
			}
		})
	}
}
