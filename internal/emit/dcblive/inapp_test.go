package dcblive_test

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/r-sw-eet/esdm-2-golang/internal/emit"
)

// The tests that need the boundary runtime from inside: testdata/<app>_test.go.txt goes into package dcb of the
// generated app with the seams of testdata/hooks_*.go.txt, and runs there on the stores of scripts/stores.sh.

func itPrefix() string {
	if prefix := os.Getenv("ESDM_IT_PREFIX"); prefix != "" {
		return prefix
	}
	return "esdm-golang-it"
}

func stores(t *testing.T) {
	t.Helper()
	for _, name := range []string{"ESDM_IT_ESDB_URL", "ESDM_IT_POSTGRES_URL", "ESDM_IT_MONGO_URL"} {
		if os.Getenv(name) == "" || testing.Short() {
			t.Skip("needs the stores: eval \"$(scripts/stores.sh up)\"")
		}
	}
}

// targets are the two event stores, by the store name of the runtime.
var targets = map[string]string{"eventsourcingdb": "golang-eventsourcingdb", "postgres": "golang-postgres"}

// variant is an app of the tests: an example, the replacements in its model and the test files it carries.
type variant struct {
	example string
	changes [][2]string
	tests   []string
}

const allowedNote = "  - name: no-more-students-than-seats\n"

var variants = map[string]variant{
	"users":   {example: "users", tests: []string{"users_test.go.txt"}},
	"courses": {example: "courses", tests: []string{"courses_test.go.txt"}},
	// close-course ends its course, which a boundary allows only without a booked seat.
	"courses-delete": {example: "courses", tests: []string{"courses_delete_test.go.txt"}, changes: [][2]string{
		{"esdm-extensions.io/lifecycle: mutate", "esdm-extensions.io/lifecycle: delete"},
		{allowedNote, "  - name: nobody-is-left-behind\n    rule: >-\n      count(events[type = \"course-closed\"]) = 0 or\n" +
			"      count(events[type in [\"seat-booked\", \"guest-booked\"]]) = count(events[type = \"seat-released\"])\n" + allowedNote},
		{"  - boundedContext: enrolment\n    aggregate: course\n    event: course-opened\n    criteria: event.id = course\n  - boundedContext: enrolment\n    event: seat-booked\n",
			"  - boundedContext: enrolment\n    aggregate: course\n    event: course-closed\n    criteria: event.id = course\n" +
				"  - boundedContext: enrolment\n    aggregate: course\n    event: course-opened\n    criteria: event.id = course\n  - boundedContext: enrolment\n    event: seat-booked\n"},
	}},
	// A boundary that allows one invoice for each student.
	"courses-invoice": {example: "courses", tests: []string{"courses_invoice_test.go.txt"}, changes: [][2]string{
		{"kind: policy\nname: bill-and-tell\n", "kind: dynamic-consistency-boundary\nname: one-invoice-per-student\n" +
			"metadata: { annotations: { esdm-extensions.io/lang: feel } }\nscope: { domain: courses, boundedContext: office }\n" +
			"identifiedBy:\n  - { name: student, source: command-payload, field: student }\nconsults:\n" +
			"  - { boundedContext: office, aggregate: invoice, event: invoice-raised, criteria: event.student = student }\n" +
			"invariants:\n  - { name: only-one, rule: count(events) <= 1 }\n---\napiVersion: schema.esdm.io/core/v1\n" +
			"kind: policy\nname: bill-and-tell\n"},
	}},
}

// generated is the app of a variant on a target, generated into a folder of its own.
func generated(t *testing.T, name, store string) string {
	t.Helper()
	v := variants[name]
	dir := filepath.Join(t.TempDir(), name)
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("..", "..", "..", "examples", v.example))); err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(filepath.Join(dir, "generated"))
	if len(v.changes) > 0 {
		path := filepath.Join(dir, "model", v.example+".esdm.yaml")
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		model := string(text)
		for _, c := range v.changes {
			if strings.Count(model, c[0]) != 1 {
				t.Fatalf("variant %s: the model does not have %q once", name, c[0])
			}
			model = strings.Replace(model, c[0], c[1], 1)
		}
		if err := os.WriteFile(path, []byte(model), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if code := emit.Main([]string{"generate", dir, "--target", targets[store]}, &out, &out); code != 0 {
		t.Fatalf("generate %s: %s", name, out.String())
	}
	return filepath.Join(dir, "generated", map[string]string{"eventsourcingdb": "golang-esdb", "postgres": "golang-postgres"}[store])
}

// binaries is the folder of the test binaries of one run.
var binaries string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "dcblive-")
	if err != nil {
		panic(err)
	}
	binaries = dir
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

var builds struct {
	sync.Mutex
	binaries map[string]string
}

// testBinary is the test binary of package dcb in the app of a variant on a target, built once.
func testBinary(t *testing.T, name, store string) string {
	t.Helper()
	builds.Lock()
	defer builds.Unlock()
	if binary, ok := builds.binaries[name+"/"+store]; ok {
		return binary
	}
	dir := generated(t, name, store)
	module := map[string]string{"users": "users"}[variants[name].example]
	if module == "" {
		module = "courses"
	}
	files := map[string]string{"hooks_esdm.go.txt": "esdm/zz_hooks.go", "hooks_dcb.go.txt": "dcb/zz_hooks.go", "kit_test.go.txt": "dcb/zz_kit_test.go",
		"store_" + store + "_test.go.txt": "dcb/zz_store_test.go"}
	for _, test := range variants[name].tests {
		files[test] = "dcb/zz_" + strings.TrimSuffix(test, ".txt")
	}
	for from, to := range files {
		text, err := os.ReadFile(filepath.Join("testdata", from))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, to), []byte(strings.ReplaceAll(string(text), "__MODULE__", module)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	binary := filepath.Join(binaries, name+"-"+store+".test")
	build := exec.Command("nice", "-n", "19", "go", "test", "-c", "-o", binary, "./dcb")
	build.Dir = dir
	build.Env = append(os.Environ(), "GOFLAGS=-p=4")
	if text, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build of the in-app tests of %s on %s: %v\n%s", name, store, err, text)
	}
	if builds.binaries == nil {
		builds.binaries = map[string]string{}
	}
	builds.binaries[name+"/"+store] = binary
	return binary
}

// database is a PostgreSQL database of its own for one run, as a URL.
func database(t *testing.T) string {
	t.Helper()
	name := fmt.Sprintf("dcb_%d_%d", os.Getpid(), time.Now().UnixNano()%1_000_000_000)
	out, err := exec.Command("docker", "exec", itPrefix()+"-pg", "psql", "-U", "app", "-d", "app", "-c", "CREATE DATABASE "+name).CombinedOutput()
	if err != nil {
		t.Fatalf("create database: %v\n%s", err, out)
	}
	admin := os.Getenv("ESDM_IT_POSTGRES_URL")
	return admin[:strings.LastIndex(admin, "/")+1] + name
}

// inApp runs one test of a variant's app on both targets.
func inApp(t *testing.T, name, test string) {
	t.Helper()
	stores(t)
	for _, store := range []string{"eventsourcingdb", "postgres"} {
		t.Run(store, func(t *testing.T) {
			binary := testBinary(t, name, store)
			run := exec.Command(binary, "-test.run", "^"+test+"$", "-test.count=1", "-test.v", "-test.timeout=10m")
			run.Env = os.Environ()
			if store == "postgres" {
				run.Env = append(run.Env, "ESDM_DCB_DATABASE_URL="+database(t))
			} else if len(variants[name].changes) > 0 {
				// A variant's events break the schemas of the example, whose live tests read the shared store whole.
				run.Env = append(run.Env, "ESDM_IT_ESDB_URL="+freshEventStore(t, name))
			}
			text, err := run.CombinedOutput()
			if err != nil || !strings.Contains(string(text), "--- PASS: "+test) {
				t.Fatalf("%s in the app %s on %s: %v\n%s", test, name, store, err, text)
			}
		})
	}
}

// blueprint-test: R10-15.every-character-of-a-key-is-data
func TestEveryCharacterOfAKeyIsData(t *testing.T) {
	inApp(t, "users", "TestEveryCharacterOfAKeyIsData")
}

// blueprint-test: S3-boundary.guard-reads-only-its-instance
func TestGuardReadsOnlyItsInstance(t *testing.T) { inApp(t, "users", "TestGuardReadsOnlyItsInstance") }

// blueprint-test: S3-boundary.changed-boundary-is-read-again
func TestChangedBoundaryIsReadAgain(t *testing.T) {
	inApp(t, "users", "TestChangedBoundaryIsReadAgain")
}

// blueprint-test: R10-11.sixteen-lost-races-name-the-boundary
func TestSixteenLostRacesNameTheBoundary(t *testing.T) {
	inApp(t, "users", "TestSixteenLostRacesNameTheBoundary")
}

// blueprint-test: R9-5.bound-command-writes-its-own-stream
func TestBoundCommandWritesItsOwnStream(t *testing.T) {
	inApp(t, "courses", "TestBoundCommandWritesItsOwnStream")
}

// blueprint-test: R9-5.last-seat-goes-to-one-of-eight
func TestLastSeatGoesToOneOfEight(t *testing.T) { inApp(t, "courses", "TestLastSeatGoesToOneOfEight") }

// blueprint-test: R9-6.each-free-standing-event-inserts-its-row
func TestEachFreeStandingEventInsertsItsRow(t *testing.T) {
	inApp(t, "courses", "TestEachFreeStandingEventInsertsItsRow")
}

// blueprint-test: R9-15.event-default-stands-in
func TestEventDefaultStandsIn(t *testing.T) { inApp(t, "courses", "TestEventDefaultStandsIn") }

// blueprint-test: R10-2.allowed-command-repairs-a-boundary
func TestAllowedCommandRepairsABoundary(t *testing.T) {
	inApp(t, "courses", "TestAllowedCommandRepairsABoundary")
}

// blueprint-test: R10-11.twenty-bookings-on-twenty-seats
func TestTwentyBookingsOnTwentySeats(t *testing.T) {
	inApp(t, "courses", "TestTwentyBookingsOnTwentySeats")
}

// blueprint-test: R10-12.one-read-for-all-boundaries
func TestOneReadForAllBoundaries(t *testing.T) { inApp(t, "courses", "TestOneReadForAllBoundaries") }

// blueprint-test: R10-2.boundary-judges-a-delete
func TestBoundaryJudgesADelete(t *testing.T) { inApp(t, "courses-delete", "TestBoundaryJudgesADelete") }

// blueprint-test: R9-16.repeated-create-is-recognised-first
func TestRepeatedCreateIsRecognisedFirst(t *testing.T) {
	inApp(t, "courses-invoice", "TestRepeatedCreateIsRecognisedFirst")
}
