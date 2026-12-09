package write_test

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"
)

// Reads and the readiness of a process: the list parameters of 0008, and what an api answers before the worker started.

// blueprint-test: R7-17.absent-parameter-skips-the-literal-comparison
func TestAbsentParameterSkipsTheLiteralComparison(t *testing.T) {
	suite := vectors.Load(t, "list-product", []string{"query", "filter"}, nil)
	model := suite.Data.At("models").(*pure.Object).At("directory").(*pure.Object)
	edits, _ := model.At("edits").([]any)
	for i, raw := range edits {
		edit := raw.(*pure.Object)
		edits[i] = pure.NewObject("file", edit.At("file"), "from", edit.At("from"), "to", edit.At("to"))
	}
	v := variant{family: model.At("example").(string), edits: edits}
	rows, _ := suite.Data.At("rows").([]any)
	for _, tg := range bothStores {
		t.Run(tg.store, func(t *testing.T) {
			s := freshStores(t, tg)
			app := boot(t, appBinary(t, "list-product", v, tg), s)
			s.fill(t, "rm_companies", rows)
			ids := func(request string) []string {
				got := app.get(t, "/listing/filter-companies?"+request)
				if got.status != 200 {
					t.Fatalf("%s: %d %s", request, got.status, got.text)
				}
				var out []string
				for _, item := range got.json(t).At("items").([]any) {
					out = append(out, item.(*pure.Object).At("id").(string))
				}
				slices.Sort(out)
				return out
			}
			if n := len(ids("pageSize=24")); n != 24 {
				t.Errorf("%d items", n)
			}
			var small []string
			for _, raw := range rows {
				row := raw.(*pure.Object)
				if staff, _ := row.At("staff").(json.Number).Float64(); staff < 50 {
					small = append(small, row.At("id").(string))
				}
			}
			slices.Sort(small)
			if len(small) == 0 || len(small) >= 24 {
				t.Fatalf("%d small rows", len(small))
			}
			if got := ids("pageSize=24&size=small"); !slices.Equal(got, small) {
				t.Errorf("small: %v, want %v", got, small)
			}
			refused := app.get(t, "/listing/filter-companies?size=medium")
			details, _ := refused.json(t).At("details").(*pure.Object)
			if refused.refusal(t) != "400 INVALID_PARAMETER" || refused.json(t).At("error") != "INVALID_INPUT" ||
				details.At("query") != "filter-companies" || details.At("parameter") != "size" {
				t.Errorf("size=medium: %d %s", refused.status, refused.text)
			}
		})
	}
}

// fill replaces the rows of a collection with these, each with its first column as the key and its place as the position.
func (s *stores) fill(t *testing.T, collection string, rows []any) {
	t.Helper()
	var docs []string
	for i, raw := range rows {
		row := raw.(*pure.Object)
		text := pure.Text(row)
		docs = append(docs, fmt.Sprintf(`Object.assign(EJSON.parse(%q), {_id: %q, _position: NumberLong(%d)})`, text, row.At("id"), i+1))
	}
	s.mongosh(t, fmt.Sprintf("db.%s.deleteMany({}); db.%s.insertMany([%s]).insertedIds.length", collection, collection, strings.Join(docs, ",")))
}

// blueprint-test: R9-8.ready-once-the-worker-has-started
func TestReadyOnceTheWorkerHasStarted(t *testing.T) {
	for _, tg := range bothStores {
		t.Run(tg.store, func(t *testing.T) {
			s := freshStores(t, tg)
			binary := appBinary(t, "courses", variant{example: "courses"}, tg)
			api := launch(t, binary, s, "api")
			starting := func() {
				t.Helper()
				var got answer
				for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
					if got = api.get(t, "/health/ready"); got.status != 0 && !strings.Contains(got.text, "connection refused") {
						break
					}
				}
				if got.refusal(t) != "503 STARTING" || got.header.Get("Retry-After") != "1" {
					t.Fatalf("ready: %d %s %v", got.status, got.text, got.header)
				}
			}
			waitListening(t, api)
			starting()
			// The rows of courses derive nothing, so they are upgraded from the start; the subscriptions are not placed.
			starting()
			worker := launch(t, binary, s, "worker")
			eventually(t, "the api is ready", func() bool { return api.get(t, "/health/ready").status == 200 })
			if got := api.get(t, "/health/ready"); got.text != `{"ready":true}` {
				t.Errorf("ready: %s", got.text)
			}
			worker.stop()
		})
	}
}

// waitListening waits until the process answers on its port.
func waitListening(t *testing.T, a *liveApp) {
	t.Helper()
	eventually(t, "the app listens", func() bool {
		response, err := http.Get(a.base + "/health")
		if err == nil {
			response.Body.Close()
		}
		return err == nil
	})
}

const charge = `{"id":"%s","loanId":"l1","readerId":"r1","amount":200}`

// blueprint-test: R7-10.command-before-start-positions-is-refused
func TestCommandBeforeStartPositionsIsRefused(t *testing.T) {
	for _, tg := range bothStores {
		t.Run(tg.store, func(t *testing.T) {
			s := freshStores(t, tg)
			binary := appBinary(t, "library", variant{example: "library"}, tg)
			api := launch(t, binary, s, "api")
			waitListening(t, api)
			early := api.post(t, "/fines/charge-fine", fmt.Sprintf(charge, "f1"))
			if early.refusal(t) != "503 STARTING" || early.header.Get("Retry-After") != "1" {
				t.Fatalf("early: %d %s", early.status, early.text)
			}
			if n := len(s.events(t)); n != 0 {
				t.Fatalf("%d events", n)
			}
			// The worker stores the start positions; it stops before the command, so nothing reacts to it.
			worker := launch(t, binary, s, "worker")
			eventually(t, "the start positions are stored", func() bool { return api.get(t, "/health/ready").status == 200 })
			worker.stop()
			taken := api.post(t, "/fines/charge-fine", fmt.Sprintf(charge, "f1"))
			if n := len(s.events(t)); taken.status != 200 || n != 1 {
				t.Errorf("taken: %d %s, %d events", taken.status, taken.text, n)
			}
		})
	}
}

// blueprint-test: R7-10.old-heartbeat-is-removed-before-the-probe
func TestOldHeartbeatIsRemovedBeforeTheProbe(t *testing.T) {
	for _, tg := range bothStores {
		t.Run(tg.store, func(t *testing.T) {
			s := freshStores(t, tg)
			binary := appBinary(t, "library", variant{example: "library"}, tg)
			beat := filepath.Join(t.TempDir(), "alive")
			if err := os.WriteFile(beat, []byte(time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano)), 0o644); err != nil {
				t.Fatal(err)
			}
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = listener.Close() })
			there := make(chan bool, 1)
			go func() {
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				_, statErr := os.Stat(beat)
				there <- statErr == nil
				time.Sleep(10 * time.Second)
			}()
			store := "ESDB_URL=http://" + listener.Addr().String()
			if tg.store == "postgres" {
				store = "DATABASE_URL=postgres://app:app@" + listener.Addr().String() + "/app"
			}
			launch(t, binary, s, "worker", store, "OPS_HEARTBEAT="+beat)
			select {
			case left := <-there:
				if left {
					t.Error("the old heartbeat was still there at the first probe")
				}
			case <-time.After(30 * time.Second):
				t.Fatal("the worker never probed its event store")
			}
			if ended := run(t, binary, []string{"OPS_HEARTBEAT=" + beat}, 10*time.Second, "ops", "status", "--alive"); ended.code != 1 {
				t.Errorf("ops status --alive: exit %d %s", ended.code, ended.out)
			}
		})
	}
}
