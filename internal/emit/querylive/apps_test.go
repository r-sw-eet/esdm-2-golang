package querylive_test

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/r-sw-eet/esdm-2-golang/internal/emit"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// The read side of generated apps on the real stores of scripts/stores.sh: an app of an example is generated, built and
// started, then asked over HTTP like a client would.

// readStores skips a test without the stores.
func readStores(t *testing.T) {
	t.Helper()
	for _, name := range []string{"ESDM_IT_ESDB_URL", "ESDM_IT_MONGO_URL"} {
		if os.Getenv(name) == "" {
			t.Skipf("%s is not set: eval \"$(scripts/stores.sh up)\"", name)
		}
	}
}

var readBuilt sync.Map

// readGenerated is the folder of the app of an example on EventSourcingDB, generated once per test run and key; edits
// change the model first, each `["<file>:<from>", to]` once. An example with a slash is a folder of its own.
func readGenerated(t *testing.T, cacheKey, example string, edits ...[2]string) string {
	t.Helper()
	cacheKey += example + fmt.Sprint(edits)
	if dir, ok := readBuilt.Load(cacheKey); ok {
		return dir.(string)
	}
	dir, err := os.MkdirTemp("", "esdm-golang-reads-")
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join("..", "..", "..", "examples", example)
	if strings.Contains(example, "/") {
		source = example
	}
	if err := os.CopyFS(filepath.Join(dir, "app"), os.DirFS(source)); err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(filepath.Join(dir, "app", "generated"))
	for _, edit := range edits {
		file, from, _ := strings.Cut(edit[0], ":")
		path := filepath.Join(dir, "app", file)
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(string(text), from) != 1 {
			t.Fatalf("%q does not stand once in %s", from, path)
		}
		if err := os.WriteFile(path, []byte(strings.Replace(string(text), from, edit[1], 1)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "app", "esdmgen.yaml")); err != nil {
		if err := os.WriteFile(filepath.Join(dir, "app", "esdmgen.yaml"), []byte("model: model\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if code := emit.Main([]string{"generate", filepath.Join(dir, "app"), "--target", "golang-eventsourcingdb"}, &out, &out); code != 0 {
		t.Fatalf("generate %s: %s", example, out.String())
	}
	generated := filepath.Join(dir, "app", "generated", "golang-esdb")
	readBuilt.Store(cacheKey, generated)
	return generated
}

// readBinary is the binary of the app of an example on EventSourcingDB.
func readBinary(t *testing.T, example string, edits ...[2]string) string {
	t.Helper()
	dir := readGenerated(t, "binary", example, edits...)
	binary := filepath.Join(dir, "..", "..", "..", "bin")
	if _, err := os.Stat(binary); err == nil {
		return binary
	}
	build := exec.Command("nice", "-n", "19", "go", "build", "-o", binary, ".")
	build.Dir = dir
	if text, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", example, err, text)
	}
	return binary
}

// readLog is the log of an app, written by its process and read by the test.
type readLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *readLog) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *readLog) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// readApp is a started app.
type readApp struct {
	name, base, db string
	cmd            *exec.Cmd
	log            *readLog
}

func readPort(t *testing.T) string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return fmt.Sprint(listener.Addr().(*net.TCPAddr).Port)
}

// launchRead starts an app in the role all on the test stores, with its own read store database, and waits until it is
// ready.
func launchRead(t *testing.T, name, binary, db string) *readApp {
	t.Helper()
	port := readPort(t)
	cmd := exec.Command(binary)
	cmd.Env = append(os.Environ(), "APP_ROLE=all", "HTTP_PORT="+port, "RUST_LOG=warn",
		"MONGO_URL="+os.Getenv("ESDM_IT_MONGO_URL"), "MONGO_DB="+db, "OPS_HEARTBEAT="+filepath.Join(t.TempDir(), "alive"),
		"ESDB_URL="+os.Getenv("ESDM_IT_ESDB_URL"), "ESDB_API_TOKEN="+os.Getenv("ESDM_IT_ESDB_TOKEN"))
	log := &readLog{}
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	app := &readApp{name: name, base: "http://127.0.0.1:" + port, db: db, cmd: cmd, log: log}
	t.Cleanup(func() { app.stop(t) })
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if response, err := http.Get(app.base + "/health/ready"); err == nil {
			response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return app
			}
		}
	}
	t.Fatalf("%s never got ready:\n%s", name, log)
	return nil
}

func (a *readApp) stop(t *testing.T) {
	if a.cmd.ProcessState != nil {
		return
	}
	_ = a.cmd.Process.Signal(os.Interrupt)
	_ = a.cmd.Wait()
	if t.Failed() {
		t.Logf("log of %s:\n%.4000s", a.name, a.log)
	}
}

// readReply is the status and the parsed body of an answer.
type readReply struct {
	status int
	body   any
}

func (r readReply) String() string { return fmt.Sprintf("%d %s", r.status, pure.Text(r.body)) }

func (a *readApp) call(t *testing.T, method, path, body string) readReply {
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
	parsed, err := pure.ParseJSON(text)
	if err != nil {
		return readReply{response.StatusCode, string(text)}
	}
	return readReply{response.StatusCode, parsed}
}

func (a *readApp) get(t *testing.T, path string) readReply {
	return a.call(t, http.MethodGet, path, "")
}

func (a *readApp) post(t *testing.T, path, body string) readReply {
	return a.call(t, http.MethodPost, path, body)
}

// readQuery is a path with its readQuery string as written: the parameters keep their order and their spelling.
func readQuery(path string, params ...string) string {
	if len(params) == 0 {
		return path
	}
	return path + "?" + strings.Join(params, "&")
}

func readEscaped(text string) string { return url.QueryEscape(text) }

// readEventually waits until the condition holds.
func readEventually(t *testing.T, what string, holds func() bool) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if holds() {
			return
		}
	}
	t.Fatalf("never: %s", what)
}

// readDB is a read store database no other test uses.
func readDB(prefix string) string {
	return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
}

// readTexts are the items of a list as texts.
func readTexts(value any) []string {
	list, _ := value.([]any)
	out := make([]string, 0, len(list))
	for _, item := range list {
		out = append(out, fmt.Sprint(item))
	}
	return out
}
