package store_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const list = "/listing/list-company"

// fresh is an id no earlier run stored: the EventSourcingDB of the tests keeps its events.
func fresh(id string) string {
	return fmt.Sprintf("%s-%d", id, time.Now().UnixNano())
}

func firm(id any) map[string]any {
	return map[string]any{"id": id, "name": "Firma", "email": "firma@example.org"}
}

// counter is a TCP proxy in front of a store that counts the bytes the app sends it.
type counter struct {
	sent atomic.Int64
}

// countBefore puts a counting proxy in front of the host of a URL and gives the URL through it.
func countBefore(t *testing.T, c *counter, raw string) string {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	target := parsed.Host
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				upstream, err := net.Dial("tcp", target)
				if err != nil {
					return
				}
				defer upstream.Close()
				go func() {
					_, _ = io.Copy(upstream, countingReader{conn, c})
					_ = upstream.(*net.TCPConn).CloseWrite()
				}()
				_, _ = io.Copy(conn, upstream)
			}()
		}
	}()
	parsed.Host = listener.Addr().String()
	return parsed.String()
}

type countingReader struct {
	r io.Reader
	c *counter
}

func (r countingReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	r.c.sent.Add(int64(n))
	return n, err
}

// blueprint-test: R3-1.unsafe-create-id-never-reaches-the-store
// blueprint-test: R4-3.invalid-id-message-names-the-alphabet
func TestUnsafeCreateIdNeverReachesTheStore(t *testing.T) {
	for _, store := range both {
		t.Run(store, func(t *testing.T) {
			var calls counter
			// The worker reads its feeds directly; only the api's calls of the event store are counted.
			worker := launch(t, "external-systems", store, launchOptions{role: "worker"})
			app := launch(t, "external-systems", store, launchOptions{role: "api", share: worker,
				eventURL: func(own string) string { return countBefore(t, &calls, own) }})
			time.Sleep(300 * time.Millisecond)
			before := calls.sent.Load()
			for _, id := range []string{"a.1", "a~1", "..", "a:1"} {
				refused := app.post(t, list, firm(id))
				if got := refused.refusal(t); got != "400 INVALID_ID" {
					t.Fatalf("%s: %s %s", id, got, refused.text)
				}
				if message := refused.json(t)["message"]; message != "The id may only hold ASCII letters, digits, underscore and hyphen" {
					t.Fatalf("%s: the message %q", id, message)
				}
			}
			if after := calls.sent.Load(); after != before {
				t.Fatalf("the event store was called: %d bytes", after-before)
			}
			safe := fresh("A-b_9")
			stored := app.post(t, list, firm(safe))
			if stored.status != 200 || stored.json(t)["id"] != safe {
				t.Fatalf("A-b_9: %d %s", stored.status, stored.text)
			}
			if calls.sent.Load() == before {
				t.Fatal("the counter counts nothing")
			}
		})
	}
}

// blueprint-test: R3-1.unsafe-mutate-id-is-an-unknown-subject
func TestUnsafeMutateIdIsAnUnknownSubject(t *testing.T) {
	for _, store := range both {
		t.Run(store, func(t *testing.T) {
			app := launch(t, "orders", store, launchOptions{})
			if got := app.post(t, "/orders/pay-order", map[string]any{"id": "a.1", "paidAmount": 5}).refusal(t); got != "409 ILLEGAL_TRANSITION" {
				t.Fatal(got)
			}
			if events := app.events(); len(events) != 0 {
				t.Fatalf("stored: %v", events)
			}
		})
	}
}

// blueprint-test: R4-2.wrong-typed-id-on-a-create-is-invalid-id
func TestWrongTypedIdOnACreateIsInvalidId(t *testing.T) {
	for _, store := range both {
		t.Run(store, func(t *testing.T) {
			app := launch(t, "external-systems", store, launchOptions{})
			for _, id := range []any{7, true, map[string]any{"x": 1}, nil} {
				body := map[string]any{"id": id, "name": "Firma", "email": "f@example.org"}
				if got := app.post(t, list, body).refusal(t); got != "400 INVALID_ID" {
					t.Fatalf("%v: %s", id, got)
				}
			}
			if events := app.events(); len(events) != 0 {
				t.Fatalf("stored: %v", events)
			}
		})
	}
}

// issuePaths are the paths of `details.issues`, in order.
func issuePaths(t *testing.T, a answer) string {
	t.Helper()
	details, _ := a.json(t)["details"].(map[string]any)
	issues, _ := details["issues"].([]any)
	paths := make([]any, len(issues))
	for i, issue := range issues {
		paths[i] = issue.(map[string]any)["path"]
	}
	text, _ := json.Marshal(paths)
	return string(text)
}

// blueprint-test: R4-2.absent-required-id-names-its-field
func TestAbsentRequiredIdNamesItsField(t *testing.T) {
	for _, store := range both {
		t.Run(store, func(t *testing.T) {
			app := launch(t, "external-systems", store, launchOptions{})
			refused := app.post(t, list, map[string]any{"name": "Firma", "email": "f@example.org"})
			if got := refused.refusal(t); got != "400 INVALID_INPUT" {
				t.Fatal(got)
			}
			if paths := issuePaths(t, refused); !strings.Contains(paths, `["data","id"]`) {
				t.Fatalf("issues %s", paths)
			}
			if events := app.events(); len(events) != 0 {
				t.Fatalf("stored: %v", events)
			}
		})
	}
}

var uuidV7 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// blueprint-test: R4-2.absent-optional-id-is-minted
func TestAbsentOptionalIdIsMinted(t *testing.T) {
	for _, store := range both {
		t.Run(store, func(t *testing.T) {
			app := launch(t, "external-optional-id", store, launchOptions{})
			minted := app.post(t, list, map[string]any{"name": "Firma", "email": "f@example.org"})
			if id, _ := minted.json(t)["id"].(string); minted.status != 200 || !uuidV7.MatchString(id) {
				t.Fatalf("%d %s", minted.status, minted.text)
			}
			if got := app.post(t, list, map[string]any{"id": nil, "name": "Firma", "email": "f@example.org"}).refusal(t); got != "400 INVALID_ID" {
				t.Fatal(got)
			}
		})
	}
}

// blueprint-test: R4-2.wrong-typed-id-on-a-mutate-is-an-unknown-subject
func TestWrongTypedIdOnAMutateIsAnUnknownSubject(t *testing.T) {
	for _, store := range both {
		t.Run(store, func(t *testing.T) {
			app := launch(t, "orders", store, launchOptions{})
			for _, c := range []struct {
				body map[string]any
				want string
			}{
				{map[string]any{"id": 7, "paidAmount": 5}, "409 ILLEGAL_TRANSITION"},
				{map[string]any{"id": nil, "paidAmount": 5}, "409 ILLEGAL_TRANSITION"},
				{map[string]any{"paidAmount": 5}, "400 INVALID_INPUT"},
				{map[string]any{"id": "gone-1", "paidAmount": 5}, "409 ILLEGAL_TRANSITION"},
			} {
				if got := app.post(t, "/orders/pay-order", c.body).refusal(t); got != c.want {
					t.Fatalf("%v: %s, want %s", c.body, got, c.want)
				}
			}
		})
	}
}

// blueprint-test: R4-5.empty-or-non-json-body-is-invalid-body
func TestEmptyOrNonJsonBodyIsInvalidBody(t *testing.T) {
	for _, store := range both {
		t.Run(store, func(t *testing.T) {
			app := launch(t, "external-systems", store, launchOptions{})
			for _, body := range []string{"", "firm("} {
				refused := app.send(t, http.MethodPost, list, body)
				if got := refused.refusal(t); got != "400 INVALID_BODY" {
					t.Fatalf("%q: %s", body, got)
				}
				parsed := refused.json(t)
				if _, issues := parsed["details"].(map[string]any)["issues"]; parsed["error"] != "INVALID_INPUT" || issues {
					t.Fatalf("%q: %s", body, refused.text)
				}
			}
			if events := app.events(); len(events) != 0 {
				t.Fatalf("stored: %v", events)
			}
		})
	}
}

// blueprint-test: R4-5.field-issues-name-their-path
func TestFieldIssuesNameTheirPath(t *testing.T) {
	for _, store := range both {
		t.Run(store, func(t *testing.T) {
			app := launch(t, "external-systems", store, launchOptions{})
			for _, c := range []struct {
				body  map[string]any
				paths string
			}{
				{map[string]any{"id": "m-1", "email": "f@example.org"}, `[["data","name"]]`},
				{map[string]any{}, `[["data","id"],["data","name"],["data","email"]]`},
				{map[string]any{"id": "w-1", "name": 7, "email": "f@example.org"}, `[["data","name"]]`},
			} {
				refused := app.post(t, list, c.body)
				if got := refused.refusal(t); got != "400 INVALID_INPUT" || refused.json(t)["error"] != "INVALID_INPUT" {
					t.Fatalf("%v: %s", c.body, refused.text)
				}
				if paths := issuePaths(t, refused); paths != c.paths {
					t.Fatalf("%v: the paths %s, want %s", c.body, paths, c.paths)
				}
			}
			if events := app.events(); len(events) != 0 {
				t.Fatalf("stored: %v", events)
			}
		})
	}
}

var ulid = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)

// blueprint-test: R4-6.correlation-header-order
func TestCorrelationHeaderOrder(t *testing.T) {
	for _, store := range both {
		t.Run(store, func(t *testing.T) {
			app := launch(t, "external-systems", store, launchOptions{})
			all := []string{"x-correlation-id", "a", "x-request-id", "b", "request-id", "c"}
			for from, want := range []string{"a", "b", "c"} {
				body, _ := json.Marshal(firm(fresh(want)))
				got := app.send(t, http.MethodPost, list, string(body), all[2*from:]...)
				if got.status != 200 || got.header.Get("x-correlation-id") != want {
					t.Fatalf("%s: %d %q %s", want, got.status, got.header.Get("x-correlation-id"), got.text)
				}
			}
			minted := app.post(t, list, firm(fresh("d"))).header.Get("x-correlation-id")
			if !ulid.MatchString(minted) {
				t.Fatalf("no ULID: %q", minted)
			}
		})
	}
}

// blueprint-test: R4-6.http-command-events-keep-the-correlation
func TestHttpCommandEventsKeepTheCorrelation(t *testing.T) {
	for _, store := range both {
		t.Run(store, func(t *testing.T) {
			app := launch(t, "external-systems", store, launchOptions{})
			body, _ := json.Marshal(firm(fresh("c1")))
			if got := app.send(t, http.MethodPost, list, string(body), "x-correlation-id", "corr-1"); got.status != 200 {
				t.Fatal(got.text)
			}
			events := app.events()
			if len(events) != 1 || events[0].Correlation != "corr-1" {
				t.Fatalf("events %+v", events)
			}
		})
	}
}

func company(codes []any) map[string]any {
	return map[string]any{"slug": "firma", "name": "Firma", "district": "ML", "branchCodes": codes, "listedOn": "2026-01-01"}
}

// blueprint-test: R3-8.minted-ids-are-uuidv7
func TestMintedIdsAreUuidv7(t *testing.T) {
	for _, store := range both {
		t.Run(store, func(t *testing.T) {
			app := launch(t, "directory", store, launchOptions{})
			var ids []string
			for range 2 {
				listed := app.post(t, list, company([]any{}))
				id, _ := listed.json(t)["id"].(string)
				if listed.status != 200 || !uuidV7.MatchString(id) {
					t.Fatalf("%d %s", listed.status, listed.text)
				}
				ids = append(ids, id)
				time.Sleep(5 * time.Millisecond)
			}
			if ids[1] <= ids[0] {
				t.Fatalf("not in order: %v", ids)
			}
		})
	}
}

// blueprint-test: S3-write.event-that-breaks-its-schema-is-not-stored
func TestEventThatBreaksItsSchemaIsNotStored(t *testing.T) {
	inApp(t, "directory", "listing", "TestEventThatBreaksItsSchemaIsNotStored", both...)
	for _, store := range both {
		t.Run(store+"/http", func(t *testing.T) {
			app := launch(t, "directory", store, launchOptions{})
			if got := app.post(t, list, company([]any{"CT-1", 7})); got.status != 400 {
				t.Fatalf("%d %s", got.status, got.text)
			}
			if events := app.events(); len(events) != 0 {
				t.Fatalf("stored: %v", events)
			}
		})
	}
}

// pathRecorder is a reverse proxy in front of EventSourcingDB that notes the path of every request.
type pathRecorder struct {
	mu    sync.Mutex
	paths []string
}

func (p *pathRecorder) all() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.paths...)
}

// blueprint-test: R3-9.ping-is-never-called
func TestPingIsNeverCalled(t *testing.T) {
	stores(t)
	var seen pathRecorder
	app := launch(t, "todo", esdb, launchOptions{eventURL: func(own string) string {
		target, err := url.Parse(own)
		if err != nil {
			t.Fatal(err)
		}
		proxy := httputil.NewSingleHostReverseProxy(target)
		proxy.FlushInterval = -1
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen.mu.Lock()
			seen.paths = append(seen.paths, r.URL.Path)
			seen.mu.Unlock()
			proxy.ServeHTTP(w, r)
		}))
		t.Cleanup(server.Close)
		return server.URL
	}})
	if got := app.send(t, http.MethodGet, "/health", ""); got.status != 200 {
		t.Fatalf("health %d %s", got.status, got.text)
	}
	paths := seen.all()
	if len(paths) == 0 {
		t.Fatal("the recorder saw nothing")
	}
	for _, path := range paths {
		if strings.HasSuffix(path, "/ping") || strings.HasPrefix(path, "/api/v1") {
			t.Fatalf("a call to %s among %v", path, paths)
		}
	}
	t.Log(fmt.Sprint(paths))
}

// blueprint-test: S3-app.dead-feed-ends-the-worker
func TestDeadFeedEndsTheWorker(t *testing.T) {
	inApp(t, "library", "main", "TestDeadFeedEndsTheWorker", both...)
}

// blueprint-test: S3-app.dead-feed-ends-the-worker
func TestWorkerWhoseFeedDiedExits1(t *testing.T) {
	for _, store := range both {
		t.Run(store, func(t *testing.T) {
			worker := launch(t, "library", store, launchOptions{role: "worker"})
			eventually(t, "the heartbeat", func() bool { _, err := os.Stat(worker.heartbeat); return err == nil })
			time.Sleep(2 * time.Second)
			// Without its document no feed can hold its halt.
			mongoEval(t, fmt.Sprintf("db.getSiblingDB(%q).subscriptions.deleteMany({})", worker.mongoDB))
			unreadable(t, worker, "/fine/f1", "library.fine.fine-charged", `{"id":7}`)
			select {
			case <-worker.done:
			case <-time.After(30 * time.Second):
				t.Fatal("the worker did not end")
			}
			if _, err := os.Stat(worker.heartbeat); worker.exit != 1 || err == nil {
				t.Fatalf("exit %d, heartbeat %v", worker.exit, err)
			}
		})
	}
}

// blueprint-test: R4-1.insufficient-privilege-at-boot-exits-78
func TestInsufficientPrivilegeAtBootExits78(t *testing.T) {
	owner := launch(t, "todo", postgres, launchOptions{})
	role := "r" + strings.ReplaceAll(fmt.Sprint(time.Now().UnixNano()), "-", "")
	name := owner.database[strings.LastIndex(owner.database, "/")+1:]
	create := fmt.Sprintf("CREATE ROLE %s LOGIN PASSWORD 'pw'", role)
	if out, err := exec.Command("docker", "exec", itPrefix()+"-pg", "psql", "-U", "app", "-d", name, "-c", create).CombinedOutput(); err != nil {
		t.Fatalf("a role: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		_ = exec.Command("docker", "exec", itPrefix()+"-pg", "psql", "-U", "app", "-d", "app", "-c", "DROP ROLE "+role).Run()
	})
	app := launch(t, "todo", postgres, launchOptions{role: "api", share: owner, noWait: true,
		eventURL: func(own string) string { return strings.Replace(own, "app:app@", role+":pw@", 1) }})
	select {
	case <-app.done:
	case <-time.After(60 * time.Second):
		t.Fatal("the app did not end")
	}
	if app.exit != 78 || !strings.Contains(app.log.String(), "configuration error: eventStore") {
		t.Fatalf("exit %d:\n%s", app.exit, app.log)
	}
}
