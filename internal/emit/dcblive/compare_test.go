package dcblive_test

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
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// The Go apps of users and courses beside the Rust apps of release 0.3 (ESDM_RUST_DCB_DIR holds app-<example>-dcb and
// app-<example>-dcb-postgres), each app on an event store of its own: the same commands one at a time, then two at
// once for one key, then the answers, the stored events and the rows side by side.

type cmpApp struct {
	name, base string
	events     func(t *testing.T) []any
	log        *bytes.Buffer
	mu         sync.Mutex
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

// freshEventStore is an EventSourcingDB of its own for one app, removed after the test.
func freshEventStore(t *testing.T, name string) string {
	t.Helper()
	container := itPrefix() + "-cmp-" + name
	_ = exec.Command("docker", "rm", "-f", "-v", container).Run()
	out, err := exec.Command("docker", "run", "-d", "--name", container, "-p", "127.0.0.1::3000", "thenativeweb/eventsourcingdb:1.3.0", "run",
		"--api-token=it-token", "--data-directory-temporary", "--http-enabled", "--https-enabled=false").CombinedOutput()
	if err != nil {
		t.Fatalf("docker run: %v\n%s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", "-v", container).Run() })
	port, err := exec.Command("docker", "port", container, "3000/tcp").Output()
	if err != nil {
		t.Fatal(err)
	}
	url := "http://127.0.0.1:" + strings.TrimSpace(string(port[strings.LastIndex(string(port[:len(port)-1]), ":")+1:]))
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

func esdbEvents(url string) func(t *testing.T) []any {
	return func(t *testing.T) []any {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"subject": "/", "options": map[string]any{"recursive": true}})
		request, _ := http.NewRequest("QUERY", url+"/api/v2/data/read-events", bytes.NewReader(body))
		request.Header.Set("Authorization", "Bearer it-token")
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
			if item, ok := parsed.(*pure.Object); err == nil && ok && item.At("type") == "event" {
				e := item.At("data").(*pure.Object)
				events = append(events, pure.NewObject("subject", e.At("subject"), "type", e.At("type"), "data", e.At("data")))
			}
		}
		return events
	}
}

func pgEvents(database string) func(t *testing.T) []any {
	return func(t *testing.T) []any {
		t.Helper()
		out, err := exec.Command("docker", "exec", itPrefix()+"-pg", "psql", "-U", "app", "-d", database, "-At", "-c",
			"SELECT json_build_object('subject', subject, 'type', type, 'payload', payload, 'correlation', correlation_id, 'causation', causation_id) FROM eventstore ORDER BY id").CombinedOutput()
		if err != nil {
			t.Fatalf("psql: %v\n%s", err, out)
		}
		var events []any
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if parsed, err := pure.ParseJSON([]byte(line)); err == nil {
				events = append(events, parsed)
			}
		}
		return events
	}
}

// goApp is the Go app of an example on a target, generated and built.
func goApp(t *testing.T, example, store string) string {
	t.Helper()
	dir := generated(t, example, store)
	binary := filepath.Join(binaries, example+"-"+store+"-app")
	build := exec.Command("nice", "-n", "19", "go", "build", "-o", binary, ".")
	build.Dir = dir
	build.Env = append(os.Environ(), "GOFLAGS=-p=4")
	if text, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", example, err, text)
	}
	return binary
}

func (a *cmpApp) Write(p []byte) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.log.Write(p)
}

func launchCmp(t *testing.T, name, binary string, env []string) *cmpApp {
	t.Helper()
	port := freePort(t)
	db := fmt.Sprintf("dcbcmp_%s_%s", name, port)
	cmd := exec.Command(binary)
	cmd.Env = append(os.Environ(), append(env, "APP_ROLE=all", "HTTP_PORT="+port, "DEV_CONSOLE=true", "RUST_LOG=warn",
		"MONGO_URL="+os.Getenv("ESDM_IT_MONGO_URL"), "MONGO_DB="+db, "OPS_HEARTBEAT="+filepath.Join(t.TempDir(), "alive"))...)
	a := &cmpApp{name: name, base: "http://127.0.0.1:" + port, log: &bytes.Buffer{}}
	cmd.Stdout, cmd.Stderr = a, a
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Signal(os.Interrupt)
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("log of %s:\n%.4000s", name, a.log)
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

func (a *cmpApp) call(t *testing.T, method, path, body string) string {
	t.Helper()
	request, err := http.NewRequest(method, a.base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Correlation-Id", "dcb-compare")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	text, _ := io.ReadAll(response.Body)
	return fmt.Sprintf("%d %s", response.StatusCode, bytes.TrimSpace(text))
}

var uuid = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// neutral is a text with every id as its number of first appearance in the app's run.
type neutral struct{ ids map[string]int }

func (n *neutral) of(text string) string {
	return uuid.ReplaceAllStringFunc(text, func(id string) string {
		if _, ok := n.ids[id]; !ok {
			n.ids[id] = len(n.ids) + 1
		}
		return fmt.Sprintf("<id%d>", n.ids[id])
	})
}

// pair is the Rust app and the Go app of one example on one target, with what each answered.
type pair struct {
	apps     [2]*cmpApp
	neutrals [2]*neutral
	// last are the raw answers of the last step, by app.
	last        [2]string
	differences int
}

func (p *pair) differ(t *testing.T, what, rust, golang string) {
	t.Helper()
	if rust != golang {
		p.differences++
		t.Errorf("DIFFERENCE %s\n  rust: %.1500s\n  go:   %.1500s", what, rust, golang)
	} else if os.Getenv("ESDM_COMPARE_SHOW") != "" {
		t.Logf("%s\n  both: %.400s", what, golang)
	}
}

// post sends one command to both apps; {idN} stands for the id the N-th answer of that app gave.
func (p *pair) post(t *testing.T, path, body string, answered *[2][]string) {
	t.Helper()
	var got [2]string
	for i, a := range p.apps {
		sent := body
		for n, id := range answered[i] {
			sent = strings.ReplaceAll(sent, fmt.Sprintf("{id%d}", n+1), id)
		}
		raw := a.call(t, http.MethodPost, path, sent)
		var parsed struct {
			ID string `json:"id"`
		}
		if strings.HasPrefix(raw, "200 ") && json.Unmarshal([]byte(raw[4:]), &parsed) == nil && parsed.ID != "" {
			answered[i] = append(answered[i], parsed.ID)
		}
		got[i] = p.neutrals[i].of(raw)
	}
	p.differ(t, "POST "+path+" "+body, got[0], got[1])
}

// race sends one command twice at once to each app and compares what each answered, in a fixed order.
func (p *pair) race(t *testing.T, path, body string) {
	t.Helper()
	var got [2]string
	for i, a := range p.apps {
		answers := make([]string, 2)
		var wg sync.WaitGroup
		for k := range 2 {
			wg.Go(func() { answers[k] = a.call(t, http.MethodPost, path, body) })
		}
		wg.Wait()
		var short []string
		for _, answer := range answers {
			short = append(short, uuid.ReplaceAllString(regexp.MustCompile(`"message":"[^"]*",`).ReplaceAllString(answer, ""), "<id>"))
		}
		slices.Sort(short)
		won := 0
		for _, s := range short {
			if strings.HasPrefix(s, "200 ") {
				won++
			}
		}
		if won != 1 {
			t.Errorf("%s: %d of 2 won the race: %v", a.name, won, short)
		}
		got[i] = fmt.Sprintf("%d won", won)
	}
	p.differ(t, "RACE "+path+" "+body, got[0], got[1])
}

// settle waits until the event stores of both apps hold still.
func (p *pair) settle(t *testing.T) {
	t.Helper()
	for _, a := range p.apps {
		count, since := -1, time.Now()
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
			if n := len(a.events(t)); n != count {
				count, since = n, time.Now()
			} else if time.Since(since) >= 700*time.Millisecond {
				break
			}
		}
	}
}

func (p *pair) get(t *testing.T, path string) {
	t.Helper()
	var got [2]string
	for i, a := range p.apps {
		got[i] = p.neutrals[i].of(a.call(t, http.MethodGet, path, ""))
	}
	p.differ(t, "GET "+path, got[0], got[1])
}

func (p *pair) compareEvents(t *testing.T) int {
	t.Helper()
	events := [2][]any{p.apps[0].events(t), p.apps[1].events(t)}
	for i := range max(len(events[0]), len(events[1])) {
		var both [2]string
		for j := range 2 {
			if i < len(events[j]) {
				both[j] = p.neutrals[j].of(pure.Text(events[j][i]))
			}
		}
		p.differ(t, fmt.Sprintf("stored event %d", i), both[0], both[1])
	}
	return len(events[1])
}

func startPair(t *testing.T, example, store string) *pair {
	t.Helper()
	stores(t)
	dir := os.Getenv("ESDM_RUST_DCB_DIR")
	if dir == "" {
		t.Skip("ESDM_RUST_DCB_DIR is not set")
	}
	rustBinary := filepath.Join(dir, "app-"+example+"-dcb")
	if store == "postgres" {
		rustBinary += "-postgres"
	}
	goBinary := goApp(t, example, store)
	p := &pair{neutrals: [2]*neutral{{ids: map[string]int{}}, {ids: map[string]int{}}}}
	for i, side := range []struct{ name, binary string }{{"rust", rustBinary}, {"go", goBinary}} {
		name := side.name + "_" + example
		if store == "eventsourcingdb" {
			url := freshEventStore(t, name)
			p.apps[i] = launchCmp(t, name, side.binary, []string{"ESDB_URL=" + url, "ESDB_API_TOKEN=it-token"})
			p.apps[i].events = esdbEvents(url)
		} else {
			url := database(t)
			p.apps[i] = launchCmp(t, name, side.binary, []string{"DATABASE_URL=" + url})
			p.apps[i].events = pgEvents(url[strings.LastIndex(url, "/")+1:])
		}
	}
	return p
}

func TestUsersLikeTheRustApp(t *testing.T) {
	for _, store := range []string{"eventsourcingdb", "postgres"} {
		t.Run(store, func(t *testing.T) {
			p := startPair(t, "users", store)
			var ids [2][]string
			r := "/identity/register-user"
			p.post(t, r, `{"email":"ada@example.org","name":"Ada"}`, &ids)
			p.post(t, r, `{"email":"ada@example.org","name":"Ada Two"}`, &ids)
			p.post(t, "/identity/remove-user", `{"id":"{id1}"}`, &ids)
			p.post(t, r, `{"email":"ada@example.org","name":"Ada Again"}`, &ids)
			p.post(t, r, `{"email":"ada@example.org","name":"Ada Three"}`, &ids)
			p.post(t, "/identity/remove-user", `{"id":"{id1}"}`, &ids)
			p.post(t, "/identity/remove-user", `{"id":"nope"}`, &ids)
			p.post(t, r, `{"email":5,"name":"N"}`, &ids)
			p.post(t, r, `{"name":"N"}`, &ids)
			for _, email := range []string{`a\" || true || \"@x`, `a\\@x`, `a\n@x`, `ü@x`, `a'@x`} {
				p.post(t, r, `{"email":"`+email+`","name":"K"}`, &ids)
				p.post(t, r, `{"email":"`+email+`","name":"K"}`, &ids)
			}
			p.race(t, r, `{"email":"race@x","name":"R"}`)
			p.settle(t)
			p.get(t, "/identity/list-users?pageSize=100&sort=name")
			n := p.compareEvents(t)
			t.Logf("users on %s: %d events in each store, %d differences", store, n, p.differences)
		})
	}
}

func TestCoursesLikeTheRustApp(t *testing.T) {
	for _, store := range []string{"eventsourcingdb", "postgres"} {
		t.Run(store, func(t *testing.T) {
			p := startPair(t, "courses", store)
			var ids [2][]string
			e := "/enrolment/"
			steps := []struct{ path, body string }{
				{"open-course", `{"title":"Yoga","seats":2}`},
				{"book-seat", `{"course":"{id1}","student":"s1","price":10}`},
				{"book-guest", `{"course":"{id1}","student":"s2"}`},
				{"book-seat", `{"course":"{id1}","student":"s3","price":10}`},
				{"book-seat", `{"course":"{id1}","student":"s1","price":10}`},
				{"release-seat", `{"course":"{id1}","student":"s2"}`},
				{"release-seat", `{"course":"{id1}","student":"s9"}`},
				{"book-guest", `{"course":"{id1}","student":"s1","price":5}`},
				{"book-seat", `{"course":"nope","student":"s1","price":10}`},
				{"book-seat", `{"course":"{id1}","student":"s4","price":-1}`},
				{"book-seat", `{"course":"{id1}","student":"s4"}`},
				{"book-guest", `{"course":"{id1}","student":"s4","price":0}`},
				{"close-course", `{"id":"{id1}","minimum":0}`},
				{"book-seat", `{"course":"{id1}","student":"s5","price":10}`},
				{"release-seat", `{"course":"{id1}","student":"s1"}`},
				{"open-course", `{"title":"Pilates","seats":1}`},
			}
			for _, s := range steps {
				p.post(t, e+s.path, s.body, &ids)
				p.settle(t)
			}
			// The second course is the last answer with an id in both apps.
			var bodies [2]string
			for i := range 2 {
				bodies[i] = fmt.Sprintf(`{"course":%q,"student":"x","price":10}`, ids[i][len(ids[i])-1])
			}
			p.raceEach(t, e+"book-seat", bodies)
			p.settle(t)
			for _, q := range []string{"enrolment/list-courses", "enrolment/list-bookings", "office/list-invoices", "office/list-notices"} {
				p.get(t, "/"+q+"?pageSize=100")
			}
			n := p.compareEvents(t)
			t.Logf("courses on %s: %d events in each store, %d differences", store, n, p.differences)
		})
	}
}

// raceEach is race with a body of its own for each app.
func (p *pair) raceEach(t *testing.T, path string, bodies [2]string) {
	t.Helper()
	var got [2]string
	for i, a := range p.apps {
		answers := make([]string, 2)
		var wg sync.WaitGroup
		for k := range 2 {
			wg.Go(func() { answers[k] = a.call(t, http.MethodPost, path, bodies[i]) })
		}
		wg.Wait()
		won := 0
		var codes []string
		for _, answer := range answers {
			if strings.HasPrefix(answer, "200 ") {
				won++
				continue
			}
			codes = append(codes, regexp.MustCompile(`"errorCode":"[A-Z_]+"`).FindString(answer))
		}
		if won != 1 {
			t.Errorf("%s: %d of 2 won the race: %v", a.name, won, answers)
		}
		got[i] = fmt.Sprintf("%d won, refused with %v", won, codes)
	}
	p.differ(t, "RACE "+path, got[0], got[1])
}
