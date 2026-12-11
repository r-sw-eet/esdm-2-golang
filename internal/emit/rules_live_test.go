package emit_test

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

// The generated apps of the family's examples on the real stores of scripts/stores.sh: built, booted and asked over
// HTTP, with the stored events read from the event store itself.

// liveTarget is one event store of the tests.
type liveTarget struct {
	name, slug string
	// env is the settings an app of this target needs for the store of one test.
	env []string
	// stored are the events of a subject, oldest first.
	stored func(t *testing.T, subject string) []storedEvent
}

type storedEvent struct {
	Type    string
	Payload *pure.Object
}

func itPrefix() string {
	if prefix := os.Getenv("ESDM_IT_PREFIX"); prefix != "" {
		return prefix
	}
	return "esdm-golang-it"
}

// liveTargets are both targets on the stores, each with a PostgreSQL database of its own; without the stores none.
func liveTargets(t *testing.T) []liveTarget {
	t.Helper()
	if os.Getenv("ESDM_IT_ESDB_URL") == "" || os.Getenv("ESDM_IT_POSTGRES_URL") == "" || testing.Short() {
		t.Skip("needs the stores: eval \"$(scripts/stores.sh up)\"")
	}
	esdbURL, token := os.Getenv("ESDM_IT_ESDB_URL"), os.Getenv("ESDM_IT_ESDB_TOKEN")
	admin := os.Getenv("ESDM_IT_POSTGRES_URL")
	database := fmt.Sprintf("rules_%d_%d", os.Getpid(), time.Now().UnixNano()%1_000_000_000)
	psql(t, "app", "CREATE DATABASE "+database)
	return []liveTarget{
		{name: "golang-eventsourcingdb", slug: "golang-esdb", env: []string{"ESDB_URL=" + esdbURL, "ESDB_API_TOKEN=" + token},
			stored: func(t *testing.T, subject string) []storedEvent { return esdbStored(t, esdbURL, token, subject) }},
		{name: "golang-postgres", slug: "golang-postgres", env: []string{"DATABASE_URL=" + admin[:strings.LastIndex(admin, "/")+1] + database},
			stored: func(t *testing.T, subject string) []storedEvent { return pgStored(t, database, subject) }},
	}
}

// psql runs SQL in the PostgreSQL of the stores and gives its rows, one line each.
func psql(t *testing.T, database, sql string) []string {
	t.Helper()
	out, err := exec.Command("docker", "exec", itPrefix()+"-pg", "psql", "-U", "app", "-d", database, "-At", "-c", sql).CombinedOutput()
	if err != nil {
		t.Fatalf("psql %s: %v\n%s", sql, err, out)
	}
	return strings.Split(strings.TrimSpace(string(out)), "\n")
}

func pgStored(t *testing.T, database, subject string) []storedEvent {
	t.Helper()
	rows := psql(t, database, fmt.Sprintf("SELECT json_build_object('type', type, 'payload', payload) FROM eventstore WHERE subject = '%s' ORDER BY playhead",
		strings.ReplaceAll(subject, "'", "''")))
	var out []storedEvent
	for _, row := range rows {
		if row == "" {
			continue
		}
		parsed, err := pure.ParseJSON([]byte(row))
		if err != nil {
			t.Fatal(err)
		}
		o := parsed.(*pure.Object)
		payload, _ := o.At("payload").(*pure.Object)
		out = append(out, storedEvent{Type: o.At("type").(string), Payload: payload})
	}
	return out
}

func esdbStored(t *testing.T, url, token, subject string) []storedEvent {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"subject": subject, "options": map[string]any{"recursive": false}})
	request, _ := http.NewRequest("QUERY", url+"/api/v2/data/read-events", bytes.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	text, _ := io.ReadAll(response.Body)
	var out []storedEvent
	for _, line := range bytes.Split(text, []byte("\n")) {
		parsed, err := pure.ParseJSON(line)
		if err != nil {
			continue
		}
		item := parsed.(*pure.Object)
		if item.At("type") != "event" {
			continue
		}
		event := item.At("data").(*pure.Object)
		data, _ := event.At("data").(*pure.Object)
		payload, _ := data.At("payload").(*pure.Object)
		out = append(out, storedEvent{Type: event.At("type").(string), Payload: payload})
	}
	return out
}

// liveApp is a generated app that runs.
type liveApp struct {
	dir, base string
	env       []string
	target    liveTarget
	log       *lockedBuffer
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

func edit(file, from, to string) any {
	return pure.NewObject("file", "model/"+file, "from", from, "to", to)
}

// generated is the app of an example of the spec after edits on a target, built.
func generated(t *testing.T, example string, target liveTarget, edits ...any) string {
	t.Helper()
	return builtApp(t, modeltest.Copy(t, example, edits), target)
}

// builtApp is the app of the model in dir on a target, generated and built.
func builtApp(t *testing.T, dir string, target liveTarget) string {
	t.Helper()
	run := generate(t, dir, target.name)
	if run.code != 0 {
		t.Fatalf("generate: %s", strings.Join(run.lines, "\n"))
	}
	cmd := exec.Command("nice", "-n", "19", "go", "build", "-o", "app", ".")
	cmd.Dir = run.dir
	cmd.Env = append(os.Environ(), "GOFLAGS=-p=4")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return run.dir
}

func freeLivePort(t *testing.T) string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return fmt.Sprint(listener.Addr().(*net.TCPAddr).Port)
}

// boot starts an app in the role `all` and waits until it is ready.
func boot(t *testing.T, dir string, target liveTarget) *liveApp {
	t.Helper()
	port := freeLivePort(t)
	env := append(append([]string{}, target.env...), "APP_ROLE=all", "HTTP_PORT="+port, "DEV_CONSOLE=true",
		"MONGO_URL="+os.Getenv("ESDM_IT_MONGO_URL"), "MONGO_DB=rules_"+port, "OPS_HEARTBEAT="+filepath.Join(t.TempDir(), "alive"))
	cmd := exec.Command(filepath.Join(dir, "app"))
	cmd.Env = append(os.Environ(), env...)
	app := &liveApp{dir: dir, base: "http://127.0.0.1:" + port, env: env, target: target, log: &lockedBuffer{}}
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
			response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return app
			}
		}
	}
	t.Fatalf("%s never got ready:\n%s", dir, app.log)
	return nil
}

// post sends a JSON body and gives the status and the parsed answer.
func (a *liveApp) post(t *testing.T, path, body string) (int, *pure.Object) {
	t.Helper()
	response, err := http.Post(a.base+path, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	text, _ := io.ReadAll(response.Body)
	parsed, _ := pure.ParseJSON(text)
	o, _ := parsed.(*pure.Object)
	return response.StatusCode, o
}

// told is an answer in short: "200", or the status, the code and what the refusal names.
func (a *liveApp) told(t *testing.T, path, body string) string {
	t.Helper()
	status, answer := a.post(t, path, body)
	if status < 300 {
		return fmt.Sprint(status)
	}
	details, _ := answer.At("details").(*pure.Object)
	out := fmt.Sprintf("%d %v", status, details.At("errorCode"))
	if invariant, ok := details.At("invariant").(string); ok {
		out += " " + invariant
	}
	return out
}

// open opens a course and gives its id.
func (a *liveApp) open(t *testing.T, body string) string {
	t.Helper()
	status, answer := a.post(t, "/enrolment/open-course", body)
	if status != http.StatusOK {
		t.Fatalf("open-course %s: %d %s", body, status, pure.Text(answer))
	}
	return answer.At("id").(string)
}

func (a *liveApp) types(t *testing.T, subject string) []string {
	var out []string
	for _, e := range a.target.stored(t, subject) {
		out = append(out, strings.TrimPrefix(e.Type, "courses.course."))
	}
	return out
}

// rows are the items of a query, once the condition holds for them.
func (a *liveApp) rows(t *testing.T, path string, until func([]any) bool) []any {
	t.Helper()
	var items []any
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		response, err := http.Get(a.base + path)
		if err != nil {
			t.Fatal(err)
		}
		text, _ := io.ReadAll(response.Body)
		response.Body.Close()
		parsed, _ := pure.ParseJSON(text)
		if o, ok := parsed.(*pure.Object); ok {
			items, _ = o.At("items").([]any)
		}
		if until(items) {
			return items
		}
	}
	t.Fatalf("%s never gave the rows; last: %s", path, pure.Text(items))
	return nil
}

func rowOf(items []any, id string) *pure.Object {
	for _, item := range items {
		if row, ok := item.(*pure.Object); ok && row.At("id") == id {
			return row
		}
	}
	return nil
}

// ops runs the ops CLI of the app with its settings and gives its JSON.
func (a *liveApp) ops(t *testing.T, args ...string) *pure.Object {
	t.Helper()
	cmd := exec.Command(filepath.Join(a.dir, "app"), append([]string{"ops"}, args...)...)
	cmd.Env = append(os.Environ(), a.env...)
	out, _ := cmd.Output()
	parsed, err := pure.ParseJSON(out)
	if err != nil {
		t.Fatalf("ops %v: %s", args, out)
	}
	return parsed.(*pure.Object)
}

// inProcess runs a Go test of package main inside the app's folder, with a hook into the append of its store.
func (a *liveApp) inProcess(t *testing.T, test string, env ...string) string {
	t.Helper()
	hook := "package esdm\n\n// OnAppend sets what runs before each append reaches the store.\nfunc OnAppend(f func(subject string)) { appendBegins = f }\n"
	if err := os.WriteFile(filepath.Join(a.dir, "esdm", "zz_hook.go"), []byte(hook), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.dir, "zz_rules_test.go"), []byte(test), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("nice", "-n", "19", "go", "test", "-count=1", "-run", "TestInProcess", "-v", ".")
	cmd.Dir = a.dir
	cmd.Env = append(append(os.Environ(), a.env...), env...)
	cmd.Env = append(cmd.Env, "GOFLAGS=-p=4")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("in process: %v\n%s", err, out)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if answer, ok := strings.CutPrefix(line, "ANSWER "); ok {
			return answer
		}
	}
	t.Fatalf("no answer:\n%s", out)
	return ""
}

const inProcessTest = `package main

import (
	"context"
	"fmt"
	"os"
	"testing"

	"courses/enrolment"
	"courses/esdm"
)

func TestInProcess(t *testing.T) {
	ctx := context.Background()
	store, err := openEventStore(settingsFromEnv())
	if err != nil {
		t.Fatal(err)
	}
	id := os.Getenv("RULES_COURSE")
	appends := 0
	esdm.OnAppend(func(subject string) {
		appends++
		if os.Getenv("RULES_CASE") != "race" || appends > 1 {
			return
		}
		rival := esdm.Written{Type: "courses.course.course-opened", Payload: esdm.NewObject("id", id, "title", "Yoga", "seats", esdm.Number(2), "minimum", esdm.Number(0), "status", "open")}
		if err := store.Append(ctx, subject, []esdm.Written{rival}, nil, "rival", nil); err != nil {
			t.Fatal(err)
		}
	})
	data, _ := esdm.ParseJSON([]byte(os.Getenv("RULES_BODY")))
	run := enrolment.AcceptChangeMinimum
	if os.Getenv("RULES_CASE") == "appends" {
		run = enrolment.AcceptCloseCourse
	}
	_, refused := run(ctx, store, data, "rules", nil)
	answer := "200"
	if refused != nil {
		answer = fmt.Sprintf("%d %s", refused.Status, refused.Message)
	}
	fmt.Printf("ANSWER %s, %d appends\n", answer, appends)
}
`

// sameJSON compares a stored payload with JSON text whatever the order of the keys, which PostgreSQL does not keep.
func sameJSON(t *testing.T, what string, got any, wanted string) {
	t.Helper()
	parsed, err := pure.ParseJSON([]byte(wanted))
	if err != nil {
		t.Fatal(err)
	}
	if !pure.Same(got, parsed) {
		t.Errorf("%s: got %s, want %s", what, pure.Text(got), wanted)
	}
}

func want(t *testing.T, what string, got, wanted any) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(wanted) {
		t.Errorf("%s: got %v, want %v", what, got, wanted)
	}
}

var (
	noInvariants = edit("courses.esdm.yaml", "invariants:\n  - name: a-course-has-seats\n    rule: seats >= 1\n  - name: the-minimum-fits-the-seats\n    rule: minimum >= 0 and minimum <= seats\n", "")
	closeDeletes = edit("courses.esdm.yaml", "name: close-course\nmetadata:\n  annotations:\n    esdm-extensions.io/lifecycle: mutate", "name: close-course\nmetadata:\n  annotations:\n    esdm-extensions.io/lifecycle: delete")
	roomsRule    = edit("courses.esdm.yaml", "rule: seats >= 1", "rule: details.rooms >= 1")
	// more is the course of R10-1, R10-2, R9-15 and R10-10 at once: their edits touch different parts of the model.
	more = []any{
		edit("courses.esdm.yaml", "    details: { type: object, description: 'Open: whatever the school writes down, kept as it is.' }\n  required: [id, title, seats, minimum]\ninvariants:\n",
			"    details: { type: object, description: 'Open: whatever the school writes down, kept as it is.' }\n    note: { type: string }\n    rooms: { type: integer, default: 3 }\n  required: [id, title, seats, minimum]\ninvariants:\n  - name: a-note-is-not-empty\n    rule: note = null or note != \"\"\n  - name: three-rooms\n    rule: rooms = 3\n"),
		edit("courses.esdm.yaml", "    id: { type: string }\n    minimum: { type: integer }\n  required: [id, minimum]\n---\napiVersion: schema.esdm.io/core/v1\nkind: event\nname: details-changed",
			"    id: { type: string }\n    minimum: { type: integer }\n    note: { type: string }\n  required: [id, minimum]\n---\napiVersion: schema.esdm.io/core/v1\nkind: event\nname: details-changed"),
		edit("courses.esdm.yaml", "name: change-minimum\nscope: { domain: courses, boundedContext: enrolment, aggregate: course }\ndata:\n  type: object\n  properties:\n    id: { type: string }\n    minimum: { type: integer }\n",
			"name: change-minimum\nmetadata:\n  annotations:\n    esdm-extensions.io/allowed-while-broken: the-minimum-fits-the-seats\nscope: { domain: courses, boundedContext: enrolment, aggregate: course }\ndata:\n  type: object\n  properties:\n    id: { type: string }\n    minimum: { type: integer }\n    note: { type: string }\n"),
		edit("course.statemachine.yaml", "- { command: change-minimum, from: [open] }", "- { command: change-minimum, from: [open], when: \"note = null\" }"),
		edit("courses.esdm.yaml", "    id: { type: string }\n    status: { type: string, default: closed }\n  required: [id, status]",
			"    id: { type: string }\n    status: { type: string, default: closed }\n    title: { type: string }\n    details: { type: object }\n  required: [id, status, title]"),
		edit("courses.esdm.yaml", "    status: { type: string, default: open }\n    details: { type: object, description: 'Open: whatever the school writes down, kept as it is.' }\n  required: [id, title, seats, minimum, status]",
			"    status: { type: string, default: open }\n    details: { type: object, description: 'Open: whatever the school writes down, kept as it is.' }\n    starts: { type: string, format: date-time }\n    breaks: { type: array, items: { type: string, format: date-time } }\n  required: [id, title, seats, minimum, status]"),
		edit("courses.esdm.yaml", "    minimum: { type: integer, default: 0 }\n    details: { type: object, description: 'Open: whatever the school writes down, kept as it is.' }\n  required: [title, seats]",
			"    minimum: { type: integer, default: 0 }\n    details: { type: object, description: 'Open: whatever the school writes down, kept as it is.' }\n    starts: { type: string, format: date-time }\n    breaks: { type: array, items: { type: string, format: date-time } }\n  required: [title, seats]"),
	}
)

const yoga = `{"title":"Yoga","seats":5}`

func TestCoursesRulesLive(t *testing.T) {
	for _, target := range liveTargets(t) {
		t.Run(target.slug, func(t *testing.T) {
			// The courses that break the rules are stored by an app of the model before it had them.
			old := boot(t, generated(t, "courses", target, noInvariants), target)
			brokenOnce := old.open(t, `{"title":"Old","seats":1,"minimum":9}`)
			bothBroken := old.open(t, `{"title":"Old","seats":0,"minimum":5}`)
			minimumTooHigh := old.open(t, `{"title":"Old","seats":5,"minimum":9}`)

			app := boot(t, generated(t, "courses", target), target)

			// blueprint-test: R9-1.several-events-are-one-write
			t.Run("several events are one write", func(t *testing.T) {
				id := app.open(t, yoga)
				body := func(minimum int) string { return fmt.Sprintf(`{"id":%q,"minimum":%d}`, id, minimum) }
				want(t, "minimum 99", app.inProcess(t, inProcessTest, "RULES_CASE=appends", "RULES_COURSE="+id, "RULES_BODY="+body(99)),
					"409 close-course breaks the-minimum-fits-the-seats, 0 appends")
				want(t, "stored", app.types(t, "/course/"+id), []string{"course-opened"})
				want(t, "minimum 3", app.inProcess(t, inProcessTest, "RULES_CASE=appends", "RULES_COURSE="+id, "RULES_BODY="+body(3)), "200, 1 appends")
				stored := target.stored(t, "/course/"+id)
				want(t, "stored", app.types(t, "/course/"+id), []string{"course-opened", "minimum-changed", "course-closed"})
				sameJSON(t, "minimum-changed", stored[1].Payload, fmt.Sprintf(`{"id":%q,"minimum":3}`, id))
				sameJSON(t, "course-closed", stored[2].Payload, fmt.Sprintf(`{"id":%q,"status":"closed"}`, id))
			})

			// blueprint-test: R9-2.broken-invariant-stores-nothing
			t.Run("broken invariant stores nothing", func(t *testing.T) {
				for _, body := range []string{`{"title":"Yoga","seats":0,"minimum":0}`, `{"title":"Yoga","seats":0,"minimum":5}`} {
					status, answer := app.post(t, "/enrolment/open-course", body)
					want(t, "open "+body, fmt.Sprint(status, " ", pure.Text(answer)),
						`409 {"error":"CONFLICT","message":"open-course breaks a-course-has-seats","details":{"errorCode":"INVARIANT_VIOLATION","command":"open-course","invariant":"a-course-has-seats"}}`)
				}
				id := app.open(t, yoga)
				status, answer := app.post(t, "/enrolment/change-minimum", fmt.Sprintf(`{"id":%q,"minimum":6}`, id))
				want(t, "minimum 6", fmt.Sprint(status, " ", pure.Text(answer)),
					`409 {"error":"CONFLICT","message":"change-minimum breaks the-minimum-fits-the-seats","details":{"errorCode":"INVARIANT_VIOLATION","command":"change-minimum","invariant":"the-minimum-fits-the-seats"}}`)
				want(t, "minimum 5", app.told(t, "/enrolment/change-minimum", fmt.Sprintf(`{"id":%q,"minimum":5}`, id)), "200")
				want(t, "stored", app.types(t, "/course/"+id), []string{"course-opened", "minimum-changed"})
			})

			// blueprint-test: R9-2.lost-race-judges-again
			t.Run("lost race judges again", func(t *testing.T) {
				id := app.open(t, yoga)
				want(t, "minimum 4", app.inProcess(t, inProcessTest, "RULES_CASE=race", "RULES_COURSE="+id, "RULES_BODY="+fmt.Sprintf(`{"id":%q,"minimum":4}`, id)),
					"409 change-minimum breaks the-minimum-fits-the-seats, 2 appends")
				want(t, "stored", app.types(t, "/course/"+id), []string{"course-opened", "course-opened"})
			})

			// blueprint-test: R9-2.stored-events-are-not-judged
			t.Run("stored events are not judged", func(t *testing.T) {
				row := rowOf(app.rows(t, "/enrolment/list-courses", func(items []any) bool { return rowOf(items, brokenOnce) != nil }), brokenOnce)
				want(t, "the row", pure.Text(row.At("minimum")), "9")
				for _, s := range app.ops(t, "status").At("subscriptions").([]any) {
					sub := s.(*pure.Object)
					want(t, "subscription "+pure.Text(sub.At("id")), pure.Text(sub.At("state"))+" "+pure.Text(sub.At("attempts")), `"running" 0`)
				}
				want(t, "change-details", app.told(t, "/enrolment/change-details", fmt.Sprintf(`{"id":%q,"details":{}}`, brokenOnce)),
					"409 INVARIANT_VIOLATION the-minimum-fits-the-seats")
				want(t, "change-minimum", app.told(t, "/enrolment/change-minimum", fmt.Sprintf(`{"id":%q,"minimum":1}`, brokenOnce)), "200")
			})

			deleting := boot(t, generated(t, "courses", target, closeDeletes), target)

			// blueprint-test: R9-1.only-the-last-event-deletes
			t.Run("only the last event deletes", func(t *testing.T) {
				id := deleting.open(t, yoga)
				want(t, "minimum 2", deleting.told(t, "/enrolment/change-minimum", fmt.Sprintf(`{"id":%q,"minimum":2}`, id)), "200")
				row := rowOf(deleting.rows(t, "/enrolment/list-courses", func(items []any) bool {
					row := rowOf(items, id)
					return row != nil && pure.Text(row.At("minimum")) == "2"
				}), id)
				want(t, "the row", pure.Text(row.At("minimum")), "2")
				want(t, "close", deleting.told(t, "/enrolment/close-course", fmt.Sprintf(`{"id":%q,"minimum":3}`, id)), "200")
				deleting.rows(t, "/enrolment/list-courses", func(items []any) bool { return rowOf(items, id) == nil })
			})

			// blueprint-test: R10-2.delete-is-not-judged-by-its-aggregate
			t.Run("delete is not judged by its aggregate", func(t *testing.T) {
				want(t, "minimum 0", deleting.told(t, "/enrolment/change-minimum", fmt.Sprintf(`{"id":%q,"minimum":0}`, bothBroken)),
					"409 INVARIANT_VIOLATION a-course-has-seats")
				want(t, "close", deleting.told(t, "/enrolment/close-course", fmt.Sprintf(`{"id":%q,"minimum":7}`, bothBroken)), "200")
				want(t, "stored", deleting.types(t, "/course/"+bothBroken), []string{"course-opened", "minimum-changed", "course-closed"})
			})

			nulls := boot(t, generated(t, "courses", target, roomsRule), target)

			// blueprint-test: R9-2.null-does-not-hold
			t.Run("null does not hold", func(t *testing.T) {
				for _, details := range []string{``, `,"details":{}`} {
					want(t, "details "+details, nulls.told(t, "/enrolment/open-course", `{"title":"Yoga","seats":5`+details+`}`),
						"409 INVARIANT_VIOLATION a-course-has-seats")
				}
				want(t, "one room", nulls.told(t, "/enrolment/open-course", `{"title":"Yoga","seats":5,"details":{"rooms":1}}`), "200")
			})

			further := boot(t, generated(t, "courses", target, more...), target)

			// blueprint-test: R10-1.unset-state-field-is-null
			t.Run("unset state field is null", func(t *testing.T) {
				id := further.open(t, yoga)
				var told []string
				for _, extra := range []string{``, `,"note":"x"`, ``} {
					told = append(told, further.told(t, "/enrolment/change-minimum", fmt.Sprintf(`{"id":%q,"minimum":2%s}`, id, extra)))
				}
				want(t, "answers", told, []string{"200", "200", "409 GUARD_VIOLATION"})
			})

			// blueprint-test: R10-2.allowed-command-repairs-an-aggregate
			t.Run("allowed command repairs an aggregate", func(t *testing.T) {
				var told []string
				for _, minimum := range []int{8, 3, 6, 5} {
					told = append(told, further.told(t, "/enrolment/change-minimum", fmt.Sprintf(`{"id":%q,"minimum":%d}`, minimumTooHigh, minimum)))
				}
				want(t, "answers", told, []string{"200", "200", "409 INVARIANT_VIOLATION the-minimum-fits-the-seats", "200"})
			})

			// blueprint-test: R9-15.event-takes-a-field-of-the-state
			t.Run("event takes a field of the state", func(t *testing.T) {
				id := further.open(t, yoga)
				want(t, "close", further.told(t, "/enrolment/close-course", fmt.Sprintf(`{"id":%q,"minimum":1}`, id)), "200")
				stored := target.stored(t, "/course/"+id)
				sameJSON(t, "course-closed", stored[len(stored)-1].Payload, fmt.Sprintf(`{"id":%q,"status":"closed","title":"Yoga"}`, id))
			})

			// blueprint-test: R10-10.date-time-is-stored-in-utc
			t.Run("date-time is stored in utc", func(t *testing.T) {
				id := further.open(t, `{"title":"Yoga","seats":5,"starts":"2026-01-01T00:30:00+02:00","breaks":["2026-06-01T12:00:00.1239Z"]}`)
				opened := target.stored(t, "/course/"+id)[0].Payload
				want(t, "stored", pure.Text(opened.At("starts"))+" "+pure.Text(opened.At("breaks")), `"2025-12-31T22:30:00.000Z" ["2026-06-01T12:00:00.123Z"]`)
				for _, starts := range []string{"2026-01-01T00:30:00", "2026-02-30T00:30:00Z"} {
					status, answer := further.post(t, "/enrolment/open-course", `{"title":"Yoga","seats":5,"starts":"`+starts+`"}`)
					want(t, starts, fmt.Sprint(status, " ", answer.At("error")), "400 INVALID_INPUT")
				}
			})
		})
	}
}

var _ = emit.Targets

// The fold of a generated app, in a test of its own package.
//
// blueprint-test: P0001.transition-events-set-the-state
func TestTransitionEventsSetTheState(t *testing.T) {
	if testing.Short() {
		t.Skip("builds an app")
	}
	dir := modeltest.Copy(t, "library", nil)
	run := generate(t, dir, "golang-eventsourcingdb")
	if run.code != 0 {
		t.Fatalf("generate: %s", strings.Join(run.lines, "\n"))
	}
	test := `package circulation

import (
	"testing"

	"library/esdm"
)

func TestFoldAfterEach(t *testing.T) {
	data := esdm.NewObject("id", "l1", "copyId", "c1", "readerId", "r1", "dueAt", "2099-01-01T00:00:00.000Z", "remindAt", "2098-12-01T00:00:00.000Z", "renewals", esdm.Number(0))
	var events []LoanEvent
	var after []string
	for _, name := range []string{"loan-opened", "loan-renewed", "loan-overdue", "loan-returned"} {
		event, ok := DecodeLoan("library.loan."+name, data)
		if !ok {
			t.Fatal(name)
		}
		events = append(events, event)
		after = append(after, FoldLoan("l1", events).Status)
	}
	if got := esdm.Text(after); got != ` + "`" + `["on-loan","on-loan","overdue","returned"]` + "`" + ` {
		t.Fatal(got)
	}
}
`
	if err := os.WriteFile(filepath.Join(run.dir, "circulation", "zz_fold_test.go"), []byte(test), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("nice", "-n", "19", "go", "test", "-count=1", "-run", "TestFoldAfterEach", "./circulation")
	cmd.Dir = run.dir
	cmd.Env = append(os.Environ(), "GOFLAGS=-p=4")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// blueprint-test: R8-17.create-under-admits-is-accepted
func TestCreateUnderAdmitsIsAccepted(t *testing.T) {
	for _, target := range liveTargets(t) {
		t.Run(target.slug, func(t *testing.T) {
			guarded := edit("fine.statemachine.yaml", "  - { command: waive-fine, from: [outstanding] }",
				"  - { command: waive-fine, from: [outstanding] }\n  - { command: charge-fine, from: [paid], when: \"amount > 1000000\" }")
			app := boot(t, generated(t, "library", target, guarded), target)
			status, answer := app.post(t, "/fines/charge-fine", `{"loanId":"l1","readerId":"r1","amount":200}`)
			if status != http.StatusOK {
				t.Fatalf("%d %s", status, pure.Text(answer))
			}
			var types []string
			for _, e := range target.stored(t, "/fine/"+answer.At("id").(string)) {
				types = append(types, e.Type)
			}
			want(t, "stored", types, []string{"library.fine.fine-charged"})
		})
	}
}
