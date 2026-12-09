package telemetry_test

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// blueprint-test: R3-5.spans-are-the-contract
func TestSpansAreTheContract(t *testing.T) {
	inApp(t, "directory", "TestTelemetrySpansAreTheContract")
}

// blueprint-test: R3-5.metrics-are-the-contract
func TestMetricsAreTheContract(t *testing.T) {
	inApp(t, "directory", "TestTelemetryMetricsAreTheContract")
}

// blueprint-test: R3-5.failed-append-is-an-error-span
func TestFailedAppendIsAnErrorSpan(t *testing.T) {
	inApp(t, "external-systems", "TestTelemetryFailedAppendIsAnErrorSpan")
}

// blueprint-test: R3-6.refused-field-is-a-router-error
func TestRefusedFieldIsARouterError(t *testing.T) {
	inApp(t, "directory", "TestTelemetryRefusedFieldIsARouterError")
}

// blueprint-test: R3-6.not-json-never-reaches-the-router
func TestNotJSONNeverReachesTheRouter(t *testing.T) {
	inApp(t, "directory", "TestTelemetryNotJSONNeverReachesTheRouter")
}

// collector is an OTLP endpoint that notes the paths it is sent to.
type collector struct {
	mu    sync.Mutex
	paths []string
}

func (c *collector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	c.paths = append(c.paths, r.URL.Path)
	c.mu.Unlock()
	w.WriteHeader(http.StatusOK)
}

func (c *collector) got() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.Join(c.paths, " ")
}

// The app without OTEL_EXPORTER_OTLP_ENDPOINT registers no exporter and dials no OTLP port; with it, the same app does
// export, so the silence is not that of an app that never exports.
//
// blueprint-test: R3-5.no-endpoint-no-telemetry
func TestNoEndpointNoTelemetry(t *testing.T) {
	inApp(t, "directory", "TestTelemetryNoEndpointNoExporter")
	for _, store := range both {
		t.Run(store+"/silent", func(t *testing.T) {
			// Only where the default port is free can a wrong export be seen at it.
			listener, err := net.Listen("tcp", "127.0.0.1:4318")
			if err != nil {
				t.Skipf("the default OTLP port is taken: %v", err)
			}
			defer listener.Close()
			accepted := make(chan struct{}, 1)
			go func() {
				if conn, err := listener.Accept(); err == nil {
					conn.Close()
					accepted <- struct{}{}
				}
			}()
			base, _ := launch(t, "directory", store)
			response, err := http.Get(base + "/health")
			if err != nil || response.StatusCode != http.StatusOK {
				t.Fatalf("/health: %v %v", err, response)
			}
			response.Body.Close()
			select {
			case <-accepted:
				t.Fatal("a connection to the default collector")
			case <-time.After(time.Second):
			}
		})
		t.Run(store+"/exporting", func(t *testing.T) {
			c := &collector{}
			server := httptest.NewServer(c)
			defer server.Close()
			base, cmd := launch(t, "directory", store, "OTEL_EXPORTER_OTLP_ENDPOINT="+server.URL)
			response, err := http.Get(base + "/health")
			if err != nil {
				t.Fatal(err)
			}
			response.Body.Close()
			_ = cmd.Process.Signal(os.Interrupt)
			for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
				if got := c.got(); strings.Contains(got, "/v1/traces") && strings.Contains(got, "/v1/metrics") {
					return
				}
			}
			t.Fatalf("the collector got %q", c.got())
		})
	}
}
