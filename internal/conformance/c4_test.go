package conformance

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
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/r-sw-eet/esdm-2-golang/internal/emit"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"
)

func repo(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("no source path")
	}
	return filepath.Dir(filepath.Dir(filepath.Dir(file)))
}

func family(t *testing.T, path string) string {
	return filepath.Join(vectors.Spec(t), "examples", path)
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port
}

// blueprint-test: C4-3.override-publishes-only-the-api
func TestOverridePublishesOnlyTheAPI(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("no docker")
	}
	example := family(t, "0010-external-systems")
	wiring, err := LoadWiring(filepath.Join(example, "external-systems"))
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"golang-eventsourcingdb", "golang-postgres"} {
		out := t.TempDir()
		rel, err := filepath.Rel(example, out)
		if err != nil {
			t.Fatal(err)
		}
		var log bytes.Buffer
		args := []string{"generate", example, "--target", target, "--model", "model", "--wiring", "external-systems", "--out", rel, "--skip-lint"}
		if code := emit.Main(args, &log, &log); code != 0 {
			t.Fatalf("generate %s exited %d:\n%s", target, code, log.String())
		}
		t2, _ := emit.FindTarget(target)
		dir := filepath.Join(out, t2.Slug)
		files, override := ComposeFiles(dir)
		emitted, err := LoadYAML(files[0])
		if err != nil {
			t.Fatal(err)
		}
		overlay := filepath.Join(dir, "compose.c4.yaml")
		built := func(env [][2]string) map[string]any {
			text, err := OverrideYAML(emitted, 18150, env, !override)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(overlay, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
			args := []string{"compose"}
			for _, f := range append(append([]string{}, files...), overlay) {
				args = append(args, "-f", f)
			}
			cmd := exec.Command("docker", append(args, "config", "--format", "json")...)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			raw, err := cmd.Output()
			if err != nil {
				t.Fatalf("%s: %v\n%s", target, err, stderr.String())
			}
			var config struct {
				Services map[string]any `json:"services"`
			}
			if err := json.Unmarshal(raw, &config); err != nil {
				t.Fatal(err)
			}
			return config.Services
		}
		services := built(wiring.Environment("http://host.docker.internal:18159"))
		closed := built(nil)
		for name, service := range services {
			var ports []string
			list, _ := service.(map[string]any)["ports"].([]any)
			for _, p := range list {
				m := p.(map[string]any)
				ports = append(ports, fmt.Sprintf("%v %v %v", m["host_ip"], m["published"], m["target"]))
			}
			var want []string
			if name == "api" {
				want = []string{"127.0.0.1 18150 8080"}
			}
			if !reflect.DeepEqual(ports, want) {
				t.Errorf("%s %s ports %v, not %v", target, name, ports, want)
			}
		}
		env := func(all map[string]any, role, name string) string {
			e, _ := all[role].(map[string]any)["environment"].(map[string]any)
			s, _ := e[name].(string)
			return s
		}
		names := []string{"POSTBOX_BASE_URL", "PSP_BASE_URL", "POSTBOX_API_KEY", "PSP_API_KEY", "PSP_WEBHOOK_SECRET", "APP_ROLE"}
		for _, role := range []string{"api", "worker"} {
			wanted := []string{"http://host.docker.internal:18159/postbox", "http://host.docker.internal:18159/psp", MockKey, MockKey, MockSecret, role}
			for i, n := range names {
				if got := env(services, role, n); got != wanted[i] {
					t.Errorf("%s %s %s = %q, not %q", target, role, n, got, wanted[i])
				}
			}
			// A scenario without wiring must not reach the providers of the app either.
			for _, n := range names[:2] {
				if got := env(closed, role, n); got != closedURL {
					t.Errorf("%s %s without wiring: %s = %q", target, role, n, got)
				}
			}
		}
	}
}

// blueprint-test: C4-5.checkpoint-waits-until-it-settles
func TestCheckpointWaitsUntilItSettles(t *testing.T) {
	from := time.Now()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := `{"items": [], "total": 0}`
		if time.Since(from) >= 2*time.Second {
			body = `{"items": [{"id": "a"}], "total": 1}`
		}
		_, _ = io.WriteString(w, body)
	})}
	go func() { _ = server.Serve(listener) }()
	defer func() { _ = server.Close() }()
	client := NewClient("http://" + listener.Addr().String())
	read := func() ([]Record, error) {
		reply, err := client.Get("tasks/list-tasks")
		if err != nil {
			return nil, err
		}
		return []Record{{Kind: Checkpoint, Name: "list", Endpoint: "GET tasks/list-tasks", Status: pure.Number(reply.Status), Body: reply.Body}}, nil
	}
	records, settled, err := converge(read, NewOptions("", "", "golang-esdb"))
	if err != nil {
		t.Fatal(err)
	}
	if !settled || len(records) != 1 || Canonical(records[0].Body) != Canonical(ParseBody(`{"items": [{"id": "a"}], "total": 1}`)) {
		t.Errorf("settled %v, records %d, body %s", settled, len(records), pure.Text(records[0].Body))
	}
}

// blueprint-test: C4.mock-fails-the-first-call
func TestMockFailsTheFirstCall(t *testing.T) {
	wiring, err := LoadWiring(filepath.Join(family(t, "0010-external-systems"), "external-systems"))
	if err != nil {
		t.Fatal(err)
	}
	for system := range wiring.Outbound {
		if system != "postbox" {
			delete(wiring.Outbound, system)
		}
	}
	port := freePort(t)
	mock, err := StartMock(port, wiring)
	if err != nil {
		t.Fatal(err)
	}
	defer mock.Close()
	client := NewClient(fmt.Sprintf("http://127.0.0.1:%d", port))
	calls := func() string {
		reply, err := client.Get("mock/postbox/calls")
		if err != nil {
			t.Fatal(err)
		}
		return Canonical(reply.Body)
	}
	if got := calls(); got != `{"attempts":0,"capability":null}` {
		t.Errorf("before any call: %s", got)
	}
	var statuses []int
	for _, path := range []string{"postbox/smtp/email", "postbox/smtp/email", "postbox/unknown"} {
		reply, err := client.Post(path, pure.NewObject())
		if err != nil {
			t.Fatal(err)
		}
		statuses = append(statuses, reply.Status)
	}
	if !reflect.DeepEqual(statuses, []int{500, 200, 404}) {
		t.Errorf("statuses %v", statuses)
	}
	if got := calls(); got != `{"attempts":2,"capability":"send-transactional-template"}` {
		t.Errorf("after two calls: %s", got)
	}
}

// blueprint-test: C4-7.missing-golden-file-fails
func TestMissingGoldenFileFails(t *testing.T) {
	dir := t.TempDir()
	conformance := filepath.Join(dir, "esdm-extensions", "conformance")
	for _, d := range []string{filepath.Join(conformance, "scenarios"), filepath.Join(dir, "app")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, text string) {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(conformance, "scenarios", "some.yaml"), "app: some\nmodel: none\ntargets: [golang-esdb]\nsteps: []\ncheckpoints: []\n")
	write(filepath.Join(conformance, "registry.yaml"), "divergences: []\n")
	binary := filepath.Join(dir, "esdm-conformance")
	build := exec.Command("go", "build", "-o", binary, "./cmd/esdm-conformance")
	build.Dir = repo(t)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	run := exec.Command(binary, "some", "--app-dir", filepath.Join(dir, "app"), "--extensions", filepath.Join(dir, "esdm-extensions"),
		"--work-dir", filepath.Join(dir, "work"))
	var stderr bytes.Buffer
	run.Stderr = &stderr
	err := run.Run()
	said := stderr.String()
	if run.ProcessState == nil || run.ProcessState.ExitCode() != 1 || !strings.Contains(said, "no golden answers") {
		t.Errorf("%v %s", err, said)
	}
}
