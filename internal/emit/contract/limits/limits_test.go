package limits_test

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"gopkg.in/yaml.v3"
)

// blueprint-test: S1-failure.kinds-and-states-are-the-family-names
func TestKindsAndStatesAreTheFamilyNames(t *testing.T) {
	inApp(t, "library", "esdm", "TestKindsAndStatesAreTheFamilyNames", both...)
}

// blueprint-test: S4.constants-have-their-values
func TestConstantsHaveTheirValues(t *testing.T) {
	inApp(t, "library", "main", "TestConstantsHaveTheirValues", both...)
}

// compose is the compose file of the library app on a store.
func compose(t *testing.T, store string) map[string]any {
	t.Helper()
	text, err := os.ReadFile(filepath.Join(generated(t, "library", store), "compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var file map[string]any
	if err := yaml.Unmarshal(text, &file); err != nil {
		t.Fatal(err)
	}
	return file
}

func at(value any, path ...string) any {
	for _, key := range path {
		object, _ := value.(map[string]any)
		value = object[key]
	}
	return value
}

// blueprint-test: S4.constants-have-their-values
func TestComposeHasTheConstants(t *testing.T) {
	for _, store := range both {
		file := compose(t, store)
		for _, service := range []string{"eventstore", "readstore", "api", "worker"} {
			check := at(file, "services", service, "healthcheck")
			var times []any
			for _, name := range []string{"interval", "timeout", "start_period", "start_interval", "retries"} {
				times = append(times, at(check, name))
			}
			if !slices.Equal(times, []any{"30s", "5s", "120s", "1s", 3}) {
				t.Errorf("%s %s: the healthcheck %v", store, service, times)
			}
		}
		for _, role := range []string{"api", "worker"} {
			service := at(file, "services", role)
			limits := []any{at(service, "cpus"), at(service, "mem_limit"), at(service, "environment", "MONGO_DB"), at(service, "stop_grace_period")}
			if !slices.Equal(limits, []any{"2", "1g", "app", "15s"}) {
				t.Errorf("%s %s: %v", store, role, limits)
			}
		}
		if cpus := at(file, "services", "api", "environment", "APP_CPUS"); cpus != "2" {
			t.Errorf("%s: APP_CPUS %v", store, cpus)
		}
	}
}

// blueprint-test: S4.api-healthcheck-needs-200
func TestApiHealthcheckNeeds200(t *testing.T) {
	for _, store := range both {
		var command []string
		raw, _ := json.Marshal(at(compose(t, store), "services", "api", "healthcheck", "test"))
		if err := json.Unmarshal(raw, &command); err != nil || len(command) < 2 || command[0] != "CMD" || command[1] != "app" {
			t.Fatalf("%s: the healthcheck %s", store, raw)
		}
		binary := appBinary(t, "library", store)
		probe := func(port string) int {
			run := exec.Command(binary, command[2:]...)
			run.Env = append(os.Environ(), "HTTP_PORT="+port)
			err := run.Run()
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				return exit.ExitCode()
			}
			if err != nil {
				t.Fatal(err)
			}
			return 0
		}
		var codes []int
		for _, status := range []int{200, 503} {
			var mu sync.Mutex
			var asked []string
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				asked = append(asked, r.URL.Path)
				mu.Unlock()
				w.WriteHeader(status)
				_, _ = w.Write([]byte("1"))
			}))
			codes = append(codes, probe(api.URL[strings.LastIndex(api.URL, ":")+1:]))
			api.Close()
			if !slices.Equal(asked, []string{"/health"}) {
				t.Fatalf("%s: the healthcheck asked %v", store, asked)
			}
		}
		closed, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := closed.Addr().(*net.TCPAddr).Port
		_ = closed.Close()
		codes = append(codes, probe(strconv.Itoa(port)))
		if codes[0] != 0 || codes[1] == 0 || codes[2] == 0 {
			t.Fatalf("%s: the healthcheck ends with %v for 200, 503 and no api", store, codes)
		}
	}
}

// blueprint-test: S4.silent-eventsourcingdb-ends-the-call
func TestSilentEventsourcingdbEndsTheCall(t *testing.T) {
	inApp(t, "library", "esdm", "TestSilentEventsourcingdbEndsTheCall", esdb)
}

// blueprint-test: S4.silent-postgres-ends-the-call
func TestSilentPostgresEndsTheCall(t *testing.T) {
	inApp(t, "library", "esdm", "TestSilentPostgresEndsTheCall", postgres)
}

// blueprint-test: S4.append-waits-for-the-lock-up-to-20-seconds
func TestAppendWaitsForTheLockUpTo20Seconds(t *testing.T) {
	inApp(t, "library", "esdm", "TestAppendWaitsForTheLockUpTo20Seconds", postgres)
}

// blueprint-test: S4.feeds-share-three-connections
func TestFeedsShareThreeConnections(t *testing.T) {
	inApp(t, "library", "esdm", "TestFeedsShareThreeConnections", postgres)
}

// blueprint-test: S4.cursor-is-saved-in-bursts
func TestCursorIsSavedInBursts(t *testing.T) {
	inApp(t, "library", "esdm", "TestCursorIsSavedInBursts", both...)
}

// blueprint-test: S4.in-flight-and-window-are-bounded
func TestInFlightAndWindowAreBounded(t *testing.T) {
	inApp(t, "library", "esdm", "TestInFlightAndWindowAreBounded", both...)
}

// blueprint-test: S4.memos-are-bounded-and-cleared-whole
func TestMemosAreBoundedAndClearedWhole(t *testing.T) {
	inApp(t, "library", "esdm", "TestMemosAreBoundedAndClearedWhole", both...)
}

// blueprint-test: S4.silent-postgres-ends-the-schema-change
func TestSilentPostgresEndsTheSchemaChange(t *testing.T) {
	inApp(t, "library", "esdm", "TestSilentPostgresEndsTheSchemaChange", postgres)
}

// blueprint-test: S5.postgres-append-is-one-round-trip
func TestPostgresAppendIsOneRoundTrip(t *testing.T) {
	inApp(t, "library", "esdm", "TestPostgresAppendIsOneRoundTrip", postgres)
}

// blueprint-test: S5.append-wakes-an-idle-feed
func TestAppendWakesAnIdleFeed(t *testing.T) {
	inApp(t, "library", "esdm", "TestAppendWakesAnIdleFeed", postgres)
}

// blueprint-test: S5.each-command-is-one-write-request
func TestEachCommandIsOneWriteRequest(t *testing.T) {
	inApp(t, "library", "policies", "TestEachCommandIsOneWriteRequest", esdb)
}

// blueprint-test: S5.independent-reads-run-together
func TestIndependentReadsRunTogether(t *testing.T) {
	inApp(t, "search", "listing", "TestIndependentReadsRunTogether", both...)
}
