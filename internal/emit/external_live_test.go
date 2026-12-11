package emit_test

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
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
	"syscall"
	"testing"
	"time"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// The external systems (0010) of the generated app of the spec's example on the stores of scripts/stores.sh: a receiver
// in this process stands in for the mail provider, the webhooks are signed here.

const (
	extExample  = "0010-external-systems"
	extHandler  = "handler_send_welcome_mail_1"
	extSecret   = "it-webhook-secret"
	extKey      = "it-key"
	extMailPath = "/smtp/email"
)

// reply is what the receiver answers one request with: end "broken" cuts the body and resets the connection, "drip"
// sends a byte a second without end; late holds the answer back.
type reply struct {
	status  int
	body    string
	end     string
	late    time.Duration
	headers map[string]string
}

type askedCall struct {
	method, path string
	header       http.Header
	body         []byte
}

// receiver records every request and answers each with its reply.
type receiver struct {
	url      string
	listener net.Listener
	mu       sync.Mutex
	calls    []askedCall
	answer   func(n int) reply
}

func newReceiver(t *testing.T, answer func(n int) reply) *receiver {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return serveReceiver(t, listener, answer)
}

func serveReceiver(t *testing.T, listener net.Listener, answer func(n int) reply) *receiver {
	r := &receiver{url: "http://" + listener.Addr().String(), listener: listener, answer: answer}
	server := &http.Server{Handler: http.HandlerFunc(r.serve)}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return r
}

func (r *receiver) serve(w http.ResponseWriter, request *http.Request) {
	body, _ := io.ReadAll(request.Body)
	r.mu.Lock()
	r.calls = append(r.calls, askedCall{method: request.Method, path: request.URL.EscapedPath(), header: request.Header.Clone(), body: body})
	n := len(r.calls)
	r.mu.Unlock()
	given := r.answer(n)
	time.Sleep(given.late)
	for k, v := range given.headers {
		w.Header().Set(k, v)
	}
	switch given.end {
	case "broken", "drip":
		conn, buffered, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		fmt.Fprintf(buffered, "HTTP/1.1 %d X\r\nContent-Length: %d\r\n\r\n%s", given.status, len(given.body)+1000, given.body)
		_ = buffered.Flush()
		if given.end == "broken" {
			if tcp, ok := conn.(*net.TCPConn); ok {
				_ = tcp.SetLinger(0)
			}
			return
		}
		for i := 0; i < 60; i++ {
			if _, err := conn.Write([]byte("x")); err != nil {
				return
			}
			time.Sleep(time.Second)
		}
	default:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(given.status)
		_, _ = io.WriteString(w, given.body)
	}
}

func (r *receiver) asked() []askedCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]askedCall{}, r.calls...)
}

// keys are the Idempotency-Key of every request, in order.
func (r *receiver) keys() []string {
	var out []string
	for _, c := range r.asked() {
		out = append(out, c.header.Get("Idempotency-Key"))
	}
	return out
}

func always(status int, body string) func(int) reply {
	return func(int) reply { return reply{status: status, body: body} }
}

// extLive is an app of the example that runs, and how to stop it before the test ends.
type extLive struct {
	*liveApp
	stop    func()
	process *os.Process
}

// extApp boots a built app of the example on its own read store database, with the settings of its wiring.
func extApp(t *testing.T, dir string, target liveTarget, db string, extra ...string) *extLive {
	t.Helper()
	port := freeLivePort(t)
	env := append(append([]string{}, target.env...), "APP_ROLE=all", "HTTP_PORT="+port, "DEV_CONSOLE=true",
		"MONGO_URL="+os.Getenv("ESDM_IT_MONGO_URL"), "MONGO_DB="+db, "OPS_HEARTBEAT="+filepath.Join(t.TempDir(), "alive"),
		"PSP_WEBHOOK_SECRET="+extSecret, "PSP_API_KEY="+extKey, "POSTBOX_API_KEY="+extKey)
	env = append(env, extra...)
	cmd := exec.Command(filepath.Join(dir, "app"))
	cmd.Env = append(os.Environ(), env...)
	app := &liveApp{dir: dir, base: "http://127.0.0.1:" + port, env: env, target: target, log: &lockedBuffer{}}
	cmd.Stdout, cmd.Stderr = app.log, app.log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stopped := false
	stop := func() {
		if !stopped {
			stopped = true
			_ = cmd.Process.Signal(os.Interrupt)
			_ = cmd.Wait()
		}
	}
	t.Cleanup(func() {
		stop()
		if t.Failed() {
			t.Logf("log of %s:\n%s", dir, app.log)
		}
	})
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if response, err := http.Get(app.base + "/health/ready"); err == nil {
			response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return &extLive{liveApp: app, stop: stop, process: cmd.Process}
			}
		}
	}
	t.Fatalf("%s never got ready:\n%s", dir, app.log)
	return nil
}

var extDB struct {
	sync.Mutex
	n int
}

// uid is an id no other test of this run uses: the event store of EventSourcingDB is shared.
func uid(name string) string {
	extDB.Lock()
	defer extDB.Unlock()
	extDB.n++
	return fmt.Sprintf("%s-%d-%d", name, time.Now().UnixNano()%1_000_000_000, extDB.n)
}

func extDatabase() string {
	extDB.Lock()
	defer extDB.Unlock()
	extDB.n++
	return fmt.Sprintf("ext_%d_%d_%d", os.Getpid(), time.Now().UnixNano()%1_000_000, extDB.n)
}

// mailApp is the example app on a target whose mail goes to the receiver.
func mailApp(t *testing.T, target liveTarget, mail *receiver, edits ...any) *extLive {
	t.Helper()
	dir := generated(t, extExample, target, edits...)
	return extApp(t, dir, target, extDatabase(), "POSTBOX_BASE_URL="+mail.url)
}

// listed lists a company and fails on any other answer than 200.
func listed(t *testing.T, a *extLive, id, name, email string) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"id": id, "name": name, "email": email})
	if status, answer := a.post(t, "/listing/list-company", string(body)); status != http.StatusOK {
		t.Fatalf("list-company: %d %s", status, pure.Text(answer))
	}
}

// handlerStatus is the entry of the mail handler in `ops status`.
func handlerStatus(t *testing.T, a *extLive) *pure.Object {
	t.Helper()
	list, _ := a.ops(t, "status").At("subscriptions").([]any)
	for _, item := range list {
		if entry := item.(*pure.Object); entry.At("id") == extHandler {
			return entry
		}
	}
	t.Fatalf("no %s in ops status", extHandler)
	return nil
}

// until waits for a state of the mail handler and gives its entry.
func until(t *testing.T, a *extLive, state string) *pure.Object {
	t.Helper()
	var entry *pure.Object
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if entry = handlerStatus(t, a); entry.At("state") == state {
			return entry
		}
	}
	t.Fatalf("%s never became %s: %s", extHandler, state, pure.Text(entry))
	return nil
}

// settled waits until the mail handler runs and the receiver has had at least so many requests and no new one for a
// while.
func settled(t *testing.T, a *extLive, mail *receiver, atLeast int) {
	t.Helper()
	count, since := -1, time.Now()
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if n := len(mail.asked()); n != count {
			count, since = n, time.Now()
		} else if n >= atLeast && time.Since(since) > 1500*time.Millisecond && handlerStatus(t, a).At("state") == "running" {
			return
		}
	}
	t.Fatalf("the handler never settled at %d requests or more: %d", atLeast, count)
}

func signed(body string) string {
	mac := hmac.New(sha256.New, []byte(extSecret))
	mac.Write([]byte(body))
	return hex.EncodeToString(mac.Sum(nil))
}

// webhook posts a body to the inbound route of the example with headers and gives the status and the answer.
func webhook(t *testing.T, a *extLive, body string, headers ...string) (int, *pure.Object) {
	t.Helper()
	request, _ := http.NewRequest(http.MethodPost, a.base+"/hooks/psp/payment-settled", strings.NewReader(body))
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
	parsed, _ := pure.ParseJSON(text)
	answer, _ := parsed.(*pure.Object)
	return response.StatusCode, answer
}

func errorCode(answer *pure.Object) any {
	details, _ := answer.At("details").(*pure.Object)
	return details.At("errorCode")
}

// inApp runs a Go test of the package of the external systems inside a generated app.
func inApp(t *testing.T, dir, test string, env ...string) {
	t.Helper()
	module, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	name := strings.TrimSpace(strings.TrimPrefix(strings.SplitN(string(module), "\n", 2)[0], "module"))
	code := strings.ReplaceAll(inAppExternal, "__APP__", name)
	if err := os.WriteFile(filepath.Join(dir, "external", "zz_external_test.go"), []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("nice", "-n", "19", "go", "test", "-count=1", "-run", "^"+test+"$", "-v", "./external")
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), "GOFLAGS=-p=4"), env...)
	out, err := cmd.CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte("--- PASS: "+test)) {
		t.Fatalf("%s in the app: %v\n%s", test, err, out)
	}
}

// eachTarget runs a test on both event stores, side by side.
func eachTarget(t *testing.T, test func(t *testing.T, target liveTarget)) {
	for _, target := range liveTargets(t) {
		t.Run(target.slug, func(t *testing.T) {
			t.Parallel()
			test(t, target)
		})
	}
}

// blueprint-test: R4-4.cut-off-answer-retries-one-key-and-halts
func TestCutOffAnswerRetriesOneKeyAndHalts(t *testing.T) {
	eachTarget(t, func(t *testing.T, target liveTarget) {
		var mu sync.Mutex
		cut := true
		mail := newReceiver(t, func(int) reply {
			mu.Lock()
			defer mu.Unlock()
			if cut {
				return reply{status: 201, body: `{"trunca`, end: "broken"}
			}
			return reply{status: 201, body: "{}"}
		})
		a := mailApp(t, target, mail)
		listed(t, a, uid("a"), "Firma", "a@example.org")
		halted := until(t, a, "halted")
		if halted.At("attempts") != json.Number("3") || !strings.HasSuffix(fmt.Sprint(halted.At("error")), "POST /smtp/email: broken-answer") {
			t.Fatalf("halted: %s", pure.Text(halted))
		}
		event := halted.At("event").(*pure.Object).At("id").(string)
		tried := mail.keys()
		for _, key := range tried {
			if key != extHandler+":"+event+":0" {
				t.Fatalf("keys of the first event: %v", tried)
			}
		}
		if len(tried) < 3 {
			t.Fatalf("only %d requests", len(tried))
		}
		mu.Lock()
		cut = false
		mu.Unlock()
		if answer := a.ops(t, "skip", extHandler, event); answer == nil {
			t.Fatal("ops skip")
		}
		until(t, a, "running")
		listed(t, a, uid("b"), "Firma", "b@example.org")
		settled(t, a, mail, len(tried)+1)
		after := mail.keys()[len(tried):]
		if len(after) != 1 || after[0] == tried[0] {
			t.Fatalf("keys after the skip: %v", after)
		}
	})
}

// blueprint-test: R4-4.cut-off-error-answer-counts
func TestCutOffErrorAnswerCounts(t *testing.T) {
	eachTarget(t, func(t *testing.T, target liveTarget) {
		mail := newReceiver(t, func(int) reply { return reply{status: 500, body: `{"trunca`, end: "broken"} })
		a := mailApp(t, target, mail)
		listed(t, a, uid("a"), "Firma", "a@example.org")
		want(t, "attempts", until(t, a, "halted").At("attempts"), 3)
		want(t, "requests", len(mail.asked()), 6)
	})
}

// blueprint-test: R4-4.no-answer-is-transient
func TestNoAnswerIsTransient(t *testing.T) {
	eachTarget(t, func(t *testing.T, target liveTarget) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		address := listener.Addr().String()
		_ = listener.Close()
		dir := generated(t, extExample, target)
		a := extApp(t, dir, target, extDatabase(), "POSTBOX_BASE_URL=http://"+address)
		listed(t, a, uid("a"), "Firma", "a@example.org")
		until(t, a, "retrying")
		for range 10 {
			entry := handlerStatus(t, a)
			if entry.At("state") != "retrying" || entry.At("attempts") != json.Number("0") {
				t.Fatalf("while no one answers: %s", pure.Text(entry))
			}
			time.Sleep(300 * time.Millisecond)
		}
		again, err := net.Listen("tcp", address)
		if err != nil {
			t.Fatal(err)
		}
		mail := serveReceiver(t, again, always(201, "{}"))
		settled(t, a, mail, 1)
		want(t, "requests", len(mail.asked()), 1)
	})
}

// blueprint-test: P0010.answer-after-6-seconds-is-one-call
func TestAnswerAfter6SecondsIsOneCall(t *testing.T) {
	eachTarget(t, func(t *testing.T, target liveTarget) {
		mail := newReceiver(t, func(int) reply { return reply{status: 201, body: "{}", late: 6 * time.Second} })
		a := mailApp(t, target, mail)
		listed(t, a, uid("a"), "Firma", "a@example.org")
		time.Sleep(7 * time.Second)
		settled(t, a, mail, 1)
		want(t, "requests", len(mail.asked()), 1)
	})
}

// blueprint-test: P1002-16.at-most-once-follows-the-rule
func TestAtMostOnceFollowsTheRule(t *testing.T) {
	eachTarget(t, func(t *testing.T, target liveTarget) {
		mail := newReceiver(t, always(500, "broken"))
		a := mailApp(t, target, mail)
		listed(t, a, uid("a"), "Firma", "a@example.org")
		halted := until(t, a, "halted")
		want(t, "attempts", halted.At("attempts"), 3)
		// Two rounds per attempt.
		want(t, "requests", len(mail.asked()), 6)
		want(t, "the event of the halt", halted.At("event").(*pure.Object).At("type"), "storefront.company.listed")
	})
}

// blueprint-test: P1003.external-systems-have-one-shape
func TestExternalSystemsHaveOneShape(t *testing.T) {
	eachTarget(t, func(t *testing.T, target liveTarget) {
		a := mailApp(t, target, newReceiver(t, always(201, "{}")))
		response, err := http.Get(a.base + "/_dev/catalog")
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		text, _ := io.ReadAll(response.Body)
		parsed, _ := pure.ParseJSON(text)
		path := "/hooks/psp/payment-settled"
		sameJSON(t, "externalSystems", parsed.(*pure.Object).At("externalSystems"), `[
			{"name": "psp", "direction": "bidirectional", "category": "payment",
			 "capabilities": [{"name": "create-charge", "wired": "call", "method": "POST", "path": "/charges"},
			                  {"name": "receive-payment-settled", "wired": "route", "method": "POST", "path": "`+path+`"}],
			 "routes": [{"capability": "receive-payment-settled", "path": "`+path+`", "command": "settle-payment"}]},
			{"name": "postbox", "direction": "outbound", "category": "mail",
			 "capabilities": [{"name": "send-transactional-template", "wired": "call", "method": "POST", "path": "/smtp/email"}],
			 "routes": []}]`)
	})
}

// blueprint-test: R11-7.overloaded-receiver-is-transient
func TestOverloadedReceiverIsTransient(t *testing.T) {
	eachTarget(t, func(t *testing.T, target liveTarget) {
		mail := newReceiver(t, func(n int) reply {
			switch {
			case n > 12:
				return reply{status: 201, body: "{}"}
			case n%4 == 3:
				return reply{status: 503, body: "<html", end: "broken"}
			}
			return reply{status: []int{429, 502, 503, 504}[(n-1)%4], body: "{}"}
		})
		a := mailApp(t, target, mail)
		listed(t, a, uid("a"), "Firma", "a@example.org")
		seen := map[string]bool{}
		for deadline := time.Now().Add(90 * time.Second); len(mail.asked()) < 13 && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			entry := handlerStatus(t, a)
			state := fmt.Sprintf("%v %v", entry.At("state"), entry.At("attempts"))
			if entry.At("state") == "halted" || entry.At("attempts") != json.Number("0") {
				t.Fatalf("an overloaded receiver counted: %s", pure.Text(entry))
			}
			seen[state] = true
		}
		settled(t, a, mail, 13)
		if !seen["retrying 0"] {
			t.Errorf("never retrying: %v", seen)
		}
		keys := mail.keys()
		for _, key := range keys {
			if key != keys[0] {
				t.Fatalf("more than one key: %v", keys)
			}
		}
		want(t, "requests", len(keys), 13)
	})
}

// blueprint-test: R10-5.redirect-is-not-followed
func TestRedirectIsNotFollowed(t *testing.T) {
	eachTarget(t, func(t *testing.T, target liveTarget) {
		dir := generated(t, extExample, target)
		inApp(t, dir, "TestRedirectIsNotFollowed")
		other := newReceiver(t, always(200, "{}"))
		mail := newReceiver(t, func(int) reply {
			return reply{status: 308, body: "{}", headers: map[string]string{"Location": other.url + "/caught"}}
		})
		a := extApp(t, dir, target, extDatabase(), "POSTBOX_BASE_URL="+mail.url)
		listed(t, a, uid("a"), "Firma", "a@example.org")
		halted := until(t, a, "halted")
		want(t, "attempts", halted.At("attempts"), 3)
		want(t, "error", halted.At("error"), "postbox.send-transactional-template POST /smtp/email: HTTP 308")
		want(t, "requests", len(mail.asked()), 6)
		want(t, "requests of the other", len(other.asked()), 0)
	})
}

// blueprint-test: R9-20.answer-is-not-logged
func TestAnswerIsNotLogged(t *testing.T) {
	eachTarget(t, func(t *testing.T, target liveTarget) {
		mail := newReceiver(t, always(201, `{"note":"`+strings.Repeat("x", 5000)+`","mail":"firma@example.org"}`))
		a := mailApp(t, target, mail)
		listed(t, a, uid("a"), "Firma", "firma@example.org")
		settled(t, a, mail, 1)
		told := a.log.String()
		if !strings.Contains(told, "status=201") || !strings.Contains(told, "postbox.send-transactional-template") {
			t.Fatalf("no line of the call:\n%s", told)
		}
		for _, text := range []string{extKey, "firma@example.org", "xxx"} {
			if strings.Contains(told, text) {
				t.Errorf("%q is in the log", text)
			}
		}
	})
}

// blueprint-test: R11-24.call-without-its-key-is-not-sent
func TestCallWithoutItsKeyIsNotSent(t *testing.T) {
	eachTarget(t, func(t *testing.T, target liveTarget) {
		dir := generated(t, extExample, target)
		inApp(t, dir, "TestCallWithoutItsKeyIsNotSent")
		mail := newReceiver(t, always(201, "{}"))
		db := extDatabase()
		a := extApp(t, dir, target, db, "POSTBOX_BASE_URL="+mail.url, "POSTBOX_API_KEY=")
		listed(t, a, uid("a"), "Firma", "a@example.org")
		halted := until(t, a, "halted")
		want(t, "attempts", halted.At("attempts"), 3)
		want(t, "error", halted.At("error"), "postbox.send-transactional-template POST /smtp/email: POSTBOX_API_KEY is not set")
		want(t, "requests", len(mail.asked()), 0)
		a.stop()
		// The key is set where the app starts: the next worker has it, and the repair sends the call once.
		b := extApp(t, dir, target, db, "POSTBOX_BASE_URL="+mail.url)
		b.ops(t, "retry", extHandler)
		settled(t, b, mail, 1)
		want(t, "requests", len(mail.asked()), 1)
	})
}

// blueprint-test: P0010.slow-answer-ends-after-10-seconds
func TestSlowAnswerEndsAfter10Seconds(t *testing.T) {
	eachTarget(t, func(t *testing.T, target liveTarget) {
		inApp(t, generated(t, extExample, target), "TestSlowAnswerEndsAfter10Seconds")
	})
}

// blueprint-test: R11-7.counting-answer-makes-the-call-count
func TestCountingAnswerMakesTheCallCount(t *testing.T) {
	eachTarget(t, func(t *testing.T, target liveTarget) {
		inApp(t, generated(t, extExample, target), "TestCountingAnswerMakesTheCallCount")
	})
}

var withoutPostbox = pure.NewObject("file", "external-systems/outbound/postbox.yaml")

// blueprint-test: P0010.unwired-capability-fails-by-name
func TestUnwiredCapabilityFailsByName(t *testing.T) {
	eachTarget(t, func(t *testing.T, target liveTarget) {
		inApp(t, generated(t, extExample, target, withoutPostbox), "TestUnwiredCapabilityFailsByName")
	})
}

// blueprint-test: R7-11.unwired-handler-halts
func TestUnwiredHandlerHalts(t *testing.T) {
	eachTarget(t, func(t *testing.T, target liveTarget) {
		a := extApp(t, generated(t, extExample, target, withoutPostbox), target, extDatabase())
		listed(t, a, uid("a"), "Firma", "a@example.org")
		halted := until(t, a, "halted")
		want(t, "attempts", halted.At("attempts"), 3)
		want(t, "error", halted.At("error"), "postbox.send-transactional-template is not wired")
		response, err := http.Get(a.base + "/health")
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		text, _ := io.ReadAll(response.Body)
		parsed, _ := pure.ParseJSON(text)
		health := parsed.(*pure.Object)
		want(t, "health", response.StatusCode, 200)
		want(t, "subscriptions", health.At("status").(*pure.Object).At("subscriptions"), "HALTED")
		haltedList, _ := health.At("haltedSubscriptions").([]any)
		if len(haltedList) != 1 || haltedList[0].(*pure.Object).At("id") != extHandler {
			t.Errorf("haltedSubscriptions: %s", pure.Text(haltedList))
		}
	})
}

var (
	reachable = edit("storefront.esdm.yaml", "sideEffects:\n",
		"metadata: { annotations: { esdm-extensions.io/lang: feel } }\nconstraints: [{ name: reachable, rule: email != \"\" }]\nsideEffects:\n")
	listPath = []any{
		pure.NewObject("file", "external-systems/outbound/postbox.yaml", "from", "    path: /smtp/email\n",
			"to", "    path: /smtp/{list}/mails\n    params:\n      list:\n        type: string\n        from: event.name\n"),
	}
	loggedAnswer = pure.NewObject("file", "external-systems/outbound/postbox.yaml", "from", "    path: /smtp/email\n",
		"to", "    path: /smtp/email\n    response:\n      log: true\n")
	settleMutates = edit("storefront.esdm.yaml", "publishes: [settled]\n# The webhook is the first word about a payment, so settling starts its stream.\nmetadata:\n  annotations:\n    esdm-extensions.io/lifecycle: create",
		"publishes: [settled]\nmetadata:\n  annotations:\n    esdm-extensions.io/lifecycle: mutate")
	amountFromOne = edit("storefront.esdm.yaml", "    id: { type: string }\n    amount: { type: integer }\n  required: [id, amount]\npublishes: [settled]",
		"    id: { type: string }\n    amount: { type: integer, minimum: 1 }\n  required: [id, amount]\npublishes: [settled]")
)

// blueprint-test: R9-4.handler-constraint-stops-the-call
func TestHandlerConstraintStopsTheCall(t *testing.T) {
	eachTarget(t, func(t *testing.T, target liveTarget) {
		mail := newReceiver(t, always(201, "{}"))
		a := mailApp(t, target, mail, reachable)
		listed(t, a, uid("a"), "A", "")
		listed(t, a, uid("b"), "B", "b@example.org")
		settled(t, a, mail, 1)
		calls := mail.asked()
		if len(calls) != 1 || !strings.Contains(string(calls[0].body), `"to":"b@example.org"`) {
			t.Fatalf("calls: %d, first %s", len(calls), calls[0].body)
		}
		info := 0
		for _, line := range strings.Split(a.log.String(), "\n") {
			if strings.Contains(line, "level=INFO") && strings.Contains(line, "reachable") {
				info++
			}
		}
		want(t, "info lines naming reachable", info, 1)
	})
}

// blueprint-test: R9-9.path-value-is-one-segment
func TestPathValueIsOneSegment(t *testing.T) {
	eachTarget(t, func(t *testing.T, target liveTarget) {
		mail := newReceiver(t, always(201, "{}"))
		a := mailApp(t, target, mail, listPath...)
		listed(t, a, uid("a"), "a/b?c=1#d ü%", "a@example.org")
		settled(t, a, mail, 1)
		want(t, "path", mail.asked()[0].path, "/smtp/a%2Fb%3Fc%3D1%23d%20%C3%BC%25/mails")
	})
}

// blueprint-test: R9-9.path-value-that-leaves-the-path-counts
func TestPathValueThatLeavesThePathCounts(t *testing.T) {
	eachTarget(t, func(t *testing.T, target liveTarget) {
		mail := newReceiver(t, always(201, "{}"))
		a := mailApp(t, target, mail, listPath...)
		for _, c := range [][2]string{{"a", ""}, {"b", "."}, {"c", ".."}} {
			listed(t, a, uid(c[0]), c[1], "a@example.org")
			halted := until(t, a, "halted")
			want(t, "attempts of "+c[1], halted.At("attempts"), 3)
			want(t, "requests", len(mail.asked()), 0)
			a.ops(t, "skip", extHandler, halted.At("event").(*pure.Object).At("id").(string))
			until(t, a, "running")
		}
	})
}

// blueprint-test: R9-20.logged-answer-is-cut
func TestLoggedAnswerIsCut(t *testing.T) {
	eachTarget(t, func(t *testing.T, target liveTarget) {
		mail := newReceiver(t, always(201, `{"note":"`+strings.Repeat("x", 5000)+`"}`))
		a := mailApp(t, target, mail, loggedAnswer)
		listed(t, a, uid("a"), "Firma", "a@example.org")
		settled(t, a, mail, 1)
		told := a.log.String()
		kept := 2000 - len(`{"note":"`)
		if !strings.Contains(told, strings.Repeat("x", kept)) || strings.Contains(told, strings.Repeat("x", kept+1)) || strings.Contains(told, extKey) {
			t.Fatalf("the logged answer is not the first 2000 characters:\n%.3000s", told)
		}
	})
}

// blueprint-test: R10-3.webhook-values-are-checked
func TestWebhookValuesAreChecked(t *testing.T) {
	eachTarget(t, func(t *testing.T, target liveTarget) {
		a := mailApp(t, target, newReceiver(t, always(201, "{}")), amountFromOne)
		id := uid("p")
		for _, c := range []struct {
			amount int
			want   string
		}{{0, "400 INVALID_INPUT"}, {1, "200"}} {
			body := fmt.Sprintf(`{"paymentId":%q,"amount":%d}`, id, c.amount)
			status, answer := webhook(t, a, body, "X-Signature", signed(body))
			got := fmt.Sprint(status)
			if status != 200 {
				got += fmt.Sprintf(" %v", errorCode(answer))
			}
			want(t, "amount "+fmt.Sprint(c.amount), got, c.want)
		}
		stored := target.stored(t, "/payment/"+id)
		if len(stored) != 1 || fmt.Sprint(stored[0].Payload.At("amount")) != "1" {
			t.Fatalf("stored: %v", stored)
		}
	})
}

// blueprint-test: R10-6.failed-call-names-one-word
func TestFailedCallNamesOneWord(t *testing.T) {
	eachTarget(t, func(t *testing.T, target liveTarget) {
		dir := generated(t, extExample, target, listPath...)
		inApp(t, dir, "TestFailedCallNamesOneWord")
		mail := newReceiver(t, always(500, "{}"))
		a := extApp(t, dir, target, extDatabase(), "POSTBOX_BASE_URL="+mail.url)
		listed(t, a, uid("a"), "Secret", "a@example.org")
		halted := until(t, a, "halted")
		want(t, "attempts", halted.At("attempts"), 3)
		want(t, "error", halted.At("error"), "postbox.send-transactional-template POST /smtp/{list}/mails: HTTP 500")
		for _, text := range []string{"Secret", extKey, "a@example.org"} {
			if strings.Contains(a.log.String(), text) {
				t.Errorf("%q is in the log", text)
			}
		}
	})
}

// repeated sends the same webhook eight times at once, then once more after the read store forgot every inbound call.
func repeated(t *testing.T, a *extLive, target liveTarget, id string, before int) {
	t.Helper()
	body := `{"paymentId":"` + id + `","amount":5}`
	var wg sync.WaitGroup
	answers := make([]string, 8)
	for i := range answers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			status, answer := webhook(t, a, body, "x-signature", signed(body))
			answers[i] = fmt.Sprintf("%d %s", status, pure.Text(answer))
		}()
	}
	wg.Wait()
	for _, answer := range answers {
		want(t, "answer", answer, `200 {"id":"`+id+`"}`)
	}
	want(t, "events", len(target.stored(t, "/payment/"+id)), before+1)
	db := strings.TrimPrefix(envOf(a, "MONGO_DB"), "MONGO_DB=")
	out, err := exec.Command("docker", "exec", itPrefix()+"-mongo", "mongosh", "--quiet", db, "--eval",
		"db.inbound_calls.countDocuments() + ' ' + db.inbound_calls.deleteMany({}).deletedCount").CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "1 1" {
		t.Fatalf("the notes of inbound calls: %v %s", err, out)
	}
	status, answer := webhook(t, a, body, "x-signature", signed(body))
	want(t, "late answer", fmt.Sprintf("%d %s", status, pure.Text(answer)), `200 {"id":"`+id+`"}`)
	want(t, "events", len(target.stored(t, "/payment/"+id)), before+1)
}

func envOf(a *extLive, name string) string {
	for _, kv := range a.env {
		if strings.HasPrefix(kv, name+"=") {
			return kv
		}
	}
	return ""
}

// blueprint-test: R10-8.webhook-repeat-is-known-to-the-event-store
func TestWebhookRepeatIsKnownToTheEventStore(t *testing.T) {
	eachTarget(t, func(t *testing.T, target liveTarget) {
		a := mailApp(t, target, newReceiver(t, always(201, "{}")))
		repeated(t, a, target, uid("p"), 0)
		b := mailApp(t, target, newReceiver(t, always(201, "{}")), settleMutates)
		id := uid("p")
		storePayment(t, b, target, id)
		repeated(t, b, target, id, 1)
	})
}

// storePayment stores a settled payment p1 as another writer would, so a mutate finds it.
func storePayment(t *testing.T, a *extLive, target liveTarget, id string) {
	t.Helper()
	payload := `{"id":"` + id + `","amount":1,"status":"settled"}`
	if target.slug == "golang-esdb" {
		body := `{"events":[{"source":"https://esdm-extensions.io/storefront","subject":"/payment/` + id + `","type":"storefront.payment.settled","data":{"payload":` + payload + `}}]}`
		request, _ := http.NewRequest(http.MethodPost, os.Getenv("ESDM_IT_ESDB_URL")+"/api/v2/data/write-events", strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+os.Getenv("ESDM_IT_ESDB_TOKEN"))
		request.Header.Set("Content-Type", "application/json")
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		text, _ := io.ReadAll(response.Body)
		response.Body.Close()
		if response.StatusCode != 200 {
			t.Fatalf("write-events: %d %s", response.StatusCode, text)
		}
		return
	}
	database := envOf(a, "DATABASE_URL")
	database = database[strings.LastIndex(database, "/")+1:]
	psql(t, database, "INSERT INTO eventstore (subject, playhead, type, source, correlation_id, payload) VALUES ('/payment/"+id+"', 1, 'storefront.payment.settled', 'https://esdm-extensions.io/storefront', 'it', '"+payload+"')")
}

// blueprint-test: R7-11.inbound-mutate-answers-the-id
func TestInboundMutateAnswersTheId(t *testing.T) {
	eachTarget(t, func(t *testing.T, target liveTarget) {
		a := mailApp(t, target, newReceiver(t, always(201, "{}")), settleMutates)
		id := uid("p")
		storePayment(t, a, target, id)
		body := `{"paymentId":"` + id + `","amount":7}`
		status, answer := webhook(t, a, body, "X-Signature", signed(body))
		want(t, "answer", fmt.Sprintf("%d %s", status, pure.Text(answer)), `200 {"id":"`+id+`"}`)
	})
}

// blueprint-test: R4-6.webhook-command-carries-the-request-correlation
func TestWebhookCommandCarriesTheRequestCorrelation(t *testing.T) {
	eachTarget(t, func(t *testing.T, target liveTarget) {
		a := mailApp(t, target, newReceiver(t, always(201, "{}")))
		id := uid("hook")
		body := `{"paymentId":"` + id + `","amount":3}`
		if status, answer := webhook(t, a, body, "X-Signature", signed(body), "x-correlation-id", "hook-1"); status != 200 {
			t.Fatalf("webhook: %d %s", status, pure.Text(answer))
		}
		want(t, "correlation", correlationOf(t, a, target, "/payment/"+id), "hook-1")
	})
}

// correlationOf is the correlation id of the first event of a subject, as the event store keeps it.
func correlationOf(t *testing.T, a *extLive, target liveTarget, subject string) string {
	t.Helper()
	if target.slug == "golang-postgres" {
		database := envOf(a, "DATABASE_URL")
		database = database[strings.LastIndex(database, "/")+1:]
		return psql(t, database, "SELECT correlation_id FROM eventstore WHERE subject = '"+subject+"' ORDER BY playhead LIMIT 1")[0]
	}
	body, _ := json.Marshal(map[string]any{"subject": subject, "options": map[string]any{"recursive": false}})
	request, _ := http.NewRequest("QUERY", os.Getenv("ESDM_IT_ESDB_URL")+"/api/v2/data/read-events", bytes.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+os.Getenv("ESDM_IT_ESDB_TOKEN"))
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
		data, _ := parsed.(*pure.Object).At("data").(*pure.Object)
		inner, _ := data.At("data").(*pure.Object)
		meta, _ := inner.At("nimbusMeta").(*pure.Object)
		if id, ok := meta.At("correlationid").(string); ok {
			return id
		}
	}
	return ""
}

// inAppExternal are the tests that call the generated functions of the external systems themselves.
const inAppExternal = `package external

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"__APP__/esdm"
)

func init() { esdm.Pause = func(time.Duration) {} }

func failureOf(t *testing.T, err error) *esdm.Failure {
	t.Helper()
	var failure *esdm.Failure
	if !errors.As(err, &failure) {
		t.Fatalf("no failure: %v", err)
	}
	return failure
}

type counted struct {
	sync.Mutex
	n int
}

func (c *counted) add() int {
	c.Lock()
	defer c.Unlock()
	c.n++
	return c.n
}

func (c *counted) count() int {
	c.Lock()
	defer c.Unlock()
	return c.n
}

func mail(t *testing.T) any {
	t.Setenv("POSTBOX_API_KEY", "it-key")
	return esdm.NewObject("name", "Secret", "email", "a@example.org")
}

func TestSlowAnswerEndsAfter10Seconds(t *testing.T) {
	var asked counted
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.add()
		w.Header().Set("Content-Length", "1000")
		w.WriteHeader(201)
		for range 30 {
			if _, err := w.Write([]byte("x")); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(time.Second):
			}
		}
	}))
	defer server.Close()
	t.Setenv("POSTBOX_BASE_URL", server.URL)
	from := time.Now()
	_, err := PostboxSendTransactionalTemplate(mail(t), nil, nil)
	took := time.Since(from)
	failure := failureOf(t, err)
	if took < 10*time.Second || took >= 19*time.Second || failure.IsTransient() || !strings.HasSuffix(failure.Message, ": broken-answer") || asked.count() != 1 {
		t.Fatalf("after %v: %+v, %d requests", took, failure, asked.count())
	}
}

// charged is a charge while the receiver gives these answers in turn: "" when it passes, else whether it is transient.
func charged(t *testing.T, answers ...int) string {
	var asked counted
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(answers[asked.add()-1])
	}))
	defer server.Close()
	t.Setenv("PSP_BASE_URL", server.URL)
	t.Setenv("PSP_API_KEY", "it-key")
	_, err := PspCreateCharge(nil, esdm.NewObject("amount", esdm.Number(1), "currency", "EUR"), nil)
	if asked.count() != len(answers) {
		t.Fatalf("%v: %d requests", answers, asked.count())
	}
	if err == nil {
		return ""
	}
	return fmt.Sprint(failureOf(t, err).IsTransient())
}

func TestCountingAnswerMakesTheCallCount(t *testing.T) {
	for _, c := range []struct {
		answers []int
		want    string
	}{{[]int{500, 503, 503}, "false"}, {[]int{503, 503, 301}, "false"}, {[]int{429, 502, 504}, "true"}, {[]int{503, 503, 200}, ""}} {
		if got := charged(t, c.answers...); got != c.want {
			t.Errorf("%v: transient %q, want %q", c.answers, got, c.want)
		}
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	var caught counted
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { caught.add() }))
	defer other.Close()
	statuses := []int{301, 302, 303, 307, 308}
	var asked counted
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", other.URL+"/caught")
		w.WriteHeader(statuses[asked.add()-1])
	}))
	defer server.Close()
	t.Setenv("POSTBOX_BASE_URL", server.URL)
	for _, status := range statuses {
		_, err := PostboxSendTransactionalTemplate(mail(t), nil, nil)
		failure := failureOf(t, err)
		if !strings.HasSuffix(failure.Message, fmt.Sprintf(": HTTP %d", status)) || failure.IsTransient() {
			t.Errorf("%d: %+v", status, failure)
		}
	}
	if caught.count() != 0 {
		t.Errorf("the address of the redirect got %d requests", caught.count())
	}
}

func TestCallWithoutItsKeyIsNotSent(t *testing.T) {
	var asked counted
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { asked.add() }))
	defer server.Close()
	t.Setenv("POSTBOX_BASE_URL", server.URL)
	unset := "postbox.send-transactional-template POST /smtp/email: POSTBOX_API_KEY is not set"
	t.Setenv("POSTBOX_API_KEY", "")
	_, err := PostboxSendTransactionalTemplate(esdm.NewObject("email", "a@x"), nil, nil)
	if failure := failureOf(t, err); failure.Message != unset || failure.IsTransient() {
		t.Errorf("empty: %+v", failure)
	}
	t.Setenv("PSP_API_KEY", "it-key")
	t.Setenv("PSP_BASE_URL", "")
	_, err = PspCreateCharge(nil, esdm.NewObject("amount", esdm.Number(1), "currency", "EUR"), nil)
	if failure := failureOf(t, err); failure.Message != "psp.create-charge POST /charges: PSP_BASE_URL is not set" || failure.IsTransient() {
		t.Errorf("no base: %+v", failure)
	}
	if asked.count() != 0 {
		t.Errorf("%d requests", asked.count())
	}
}

func TestUnwiredCapabilityFailsByName(t *testing.T) {
	_, err := PostboxSendTransactionalTemplate(esdm.NewObject("email", "a@x"), nil, nil)
	if failure := failureOf(t, err); failure.Message != "postbox.send-transactional-template is not wired" || failure.IsTransient() {
		t.Errorf("%+v", failure)
	}
}

// server answers the first bytes it reads with these and ends; with reset it leaves bytes unread, so the end is a reset.
func server(t *testing.T, answer string, reset bool) string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			first := make([]byte, 65536)
			if reset {
				first = first[:1]
			}
			_, _ = conn.Read(first)
			_, _ = io.WriteString(conn, answer)
			time.Sleep(50 * time.Millisecond)
			_ = conn.Close()
		}
	}()
	return "http://" + listener.Addr().String()
}

func TestFailedCallNamesOneWord(t *testing.T) {
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	refused := "http://" + closed.Addr().String()
	_ = closed.Close()
	cases := []struct {
		word, url string
		transient bool
	}{
		{"refused", refused, true},
		{"dns", "http://no-such-host.invalid", true},
		{"tls", strings.Replace(server(t, "", false), "http:", "https:", 1), true},
		{"reset", server(t, "", true), true},
		{"broken-answer", server(t, "HTTP/1.1 201 Created\r\ncontent-length: 40\r\n\r\n{\"trunca", false), false},
		{"HTTP 500", server(t, "HTTP/1.1 500 X\r\ncontent-length: 0\r\nconnection: close\r\n\r\n", false), false},
	}
	for _, c := range cases {
		t.Setenv("POSTBOX_BASE_URL", c.url)
		_, err := PostboxSendTransactionalTemplate(mail(t), nil, nil)
		failure := failureOf(t, err)
		if want := "postbox.send-transactional-template POST /smtp/{list}/mails: " + c.word; failure.Message != want || failure.IsTransient() != c.transient {
			t.Errorf("%s: %+v", c.word, failure)
		}
	}
}
`

// blueprint-test: R11-12.stopped-worker-sends-nothing-twice
func TestStoppedWorkerSendsNothingTwice(t *testing.T) {
	eachTarget(t, func(t *testing.T, target liveTarget) {
		mail := newReceiver(t, func(int) reply { return reply{status: 201, body: "{}", late: 1500 * time.Millisecond} })
		dir := generated(t, extExample, target)
		db := extDatabase()
		a := extApp(t, dir, target, db, "POSTBOX_BASE_URL="+mail.url)
		for _, name := range []string{"a", "b", "c"} {
			listed(t, a, uid(name), "Firma", name+"@example.org")
		}
		for deadline := time.Now().Add(30 * time.Second); len(mail.asked()) == 0; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("no call was sent")
			}
		}
		from := time.Now()
		if err := a.process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		state, _ := a.process.Wait()
		if took := time.Since(from); took > 8*time.Second || state.ExitCode() != 0 {
			t.Fatalf("the first worker ended after %v with %v", took, state)
		}
		b := extApp(t, dir, target, db, "POSTBOX_BASE_URL="+mail.url)
		time.Sleep(6 * time.Second)
		settled(t, b, mail, 3)
		keys := mail.keys()
		seen := map[string]bool{}
		for _, key := range keys {
			seen[key] = true
		}
		if len(keys) != 3 || len(seen) != 3 {
			t.Fatalf("calls: %v", keys)
		}
	})
}
