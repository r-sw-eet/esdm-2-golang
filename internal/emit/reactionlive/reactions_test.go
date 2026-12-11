package reactionlive_test

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/r-sw-eet/esdm-2-golang/internal/emit"
)

// The reactions of models of their own: a policy with two targets, and a policy and a process manager that map null.

// ownModel is the app of a model given as one file, generated and built, with an extra file of the package esdm.
func ownModel(t *testing.T, model, hook string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "model"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "model", "model.esdm.yaml"), []byte(model), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "esdmgen.yaml"), []byte("model: model\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := emit.Main([]string{"generate", dir, "--target", "golang-eventsourcingdb"}, &out, &out); code != 0 {
		t.Fatalf("generate: %s", out.String())
	}
	app := filepath.Join(dir, "generated", "golang-esdb")
	if hook != "" {
		if err := os.WriteFile(filepath.Join(app, "esdm", "zz_hook.go"), []byte(hook), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	build := exec.Command("nice", "-n", "19", "go", "build", "-o", "app", ".")
	build.Dir = app
	build.Env = append(os.Environ(), "GOFLAGS=-p=4")
	if text, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, text)
	}
	return app
}

const lab = "apiVersion: schema.esdm.io/core/v1\nkind: domain\nname: lab\n---\napiVersion: schema.esdm.io/core/v1\nkind: bounded-context\nname: desk\nscope: { domain: lab }\n"

func head(kind, name string) string {
	return fmt.Sprintf("---\napiVersion: schema.esdm.io/core/v1\nkind: %s\nname: %s\n", kind, name)
}

// twoTargets is a policy whose one event sends a command to each of two aggregates.
func twoTargets() string {
	out := lab
	for _, a := range [][3]string{{"left", "id", "right"}, {"right", "right", "note"}} {
		name, id, other := a[0], a[1], a[2]
		scope := fmt.Sprintf("scope: { domain: lab, boundedContext: desk, aggregate: %s }\n", name)
		own := id + ": { type: string }"
		both := own + ", " + other + ": { type: string }"
		out += head("aggregate", name) + fmt.Sprintf("scope: { domain: lab, boundedContext: desk }\nidentifiedBy: { source: state, field: %s }\nstate: { type: object, properties: { %s }, required: [%s] }\n", id, both, id) +
			head("event", name+"-opened") + scope + fmt.Sprintf("data: { type: object, properties: { %s }, required: [%s, %s] }\n", both, id, other) +
			head("command", "open-"+name) + scope + fmt.Sprintf("data: { type: object, properties: { %s: { type: string } }, required: [%s] }\npublishes: [%s-opened]\n", other, other, name) +
			head("event", name+"-marked") + scope + fmt.Sprintf("data: { type: object, properties: { %s }, required: [%s] }\n", own, id) +
			head("command", "mark-"+name) + scope + fmt.Sprintf("data: { type: object, properties: { %s }, required: [%s] }\npublishes: [%s-marked]\n", own, id, name)
	}
	return out + head("policy", "mark-both") + "scope: { domain: lab }\ndeliveryGuarantee: at-most-once\nhandles: [{ boundedContext: desk, aggregate: left, event: left-opened }]\nemits:\n" +
		"  - { boundedContext: desk, aggregate: left, command: mark-left }\n  - { boundedContext: desk, aggregate: right, command: mark-right }\n"
}

// heldFirst holds the first append back for two seconds and notes the subject of every append in APPENDS.
const heldFirst = `package esdm

import (
	"os"
	"sync"
	"time"
)

func init() {
	var mu sync.Mutex
	first := true
	appendBegins = func(subject string) {
		mu.Lock()
		hold := first
		first = false
		if file, err := os.OpenFile(os.Getenv("APPENDS"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			_, _ = file.WriteString(subject + "\n")
			_ = file.Close()
		}
		mu.Unlock()
		if hold {
			time.Sleep(2 * time.Second)
		}
	}
}
`

// blueprint-test: R9-17.several-targets-have-one-lane
func TestSeveralTargetsHaveOneLane(t *testing.T) {
	needs(t, "ESDM_IT_ESDB_URL", "ESDM_IT_ESDB_TOKEN", "ESDM_IT_MONGO_URL")
	appends := filepath.Join(t.TempDir(), "appends")
	t.Setenv("APPENDS", appends)
	a := launch(t, "lab", filepath.Join(ownModel(t, twoTargets(), heldFirst), "app"), os.Getenv("ESDM_IT_ESDB_URL"))
	// The policy starts at the end of the log: wait until its start position is there.
	time.Sleep(2 * time.Second)
	run := fmt.Sprint(time.Now().UnixNano())
	right := "r" + run
	a.put(t, "https://esdm-extensions.io/lab", "/right/"+right, "lab.right.right-opened", map[string]any{"right": right, "note": "n"})
	for _, left := range []string{"l1", "l2"} {
		a.put(t, "https://esdm-extensions.io/lab", "/left/"+left+run, "lab.left.left-opened", map[string]any{"id": left + run, "right": right})
	}
	sent := func() string {
		text, _ := os.ReadFile(appends)
		return strings.ReplaceAll(strings.TrimSpace(string(text)), run, "")
	}
	for deadline := time.Now().Add(30 * time.Second); sent() == "" && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
	}
	time.Sleep(500 * time.Millisecond)
	want(t, "while the first waits", sent(), "/left/l1")
	for deadline := time.Now().Add(30 * time.Second); strings.Count(sent(), "\n") < 3 && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
	}
	want(t, "all commands", strings.Fields(sent()), []string{"/left/l1", "/right/r", "/left/l2", "/right/r"})
	if status := a.call(t, http.MethodGet, "health/ready", nil).status; status != http.StatusOK {
		t.Errorf("ready: %d", status)
	}
}

// blueprint-test: R8-9.mapped-null-leaves-an-optional-field-out
func TestMappedNullLeavesAnOptionalFieldOut(t *testing.T) {
	needs(t, "ESDM_IT_ESDB_URL", "ESDM_IT_ESDB_TOKEN")
	model, err := os.ReadFile(filepath.Join("testdata", "optional-fields.esdm.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	app := ownModel(t, string(model), "")
	test, err := os.ReadFile(filepath.Join("testdata", "optional_fields_test.go.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "managers", "zz_optional_test.go"), test, 0o644); err != nil {
		t.Fatal(err)
	}
	run := exec.Command("nice", "-n", "19", "go", "test", "-count=1", "-run", "^TestMappedNullLeavesAnOptionalFieldOut$", "-v", "./managers")
	run.Dir = app
	run.Env = append(os.Environ(), "GOFLAGS=-p=4", "ESDB_URL="+os.Getenv("ESDM_IT_ESDB_URL"), "ESDB_API_TOKEN="+os.Getenv("ESDM_IT_ESDB_TOKEN"))
	if out, err := run.CombinedOutput(); err != nil || !strings.Contains(string(out), "--- PASS") {
		t.Fatalf("in the app: %v\n%s", err, out)
	}
}
