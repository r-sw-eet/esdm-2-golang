package emit_test

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// The Go and the Rust apps of orders, trials and courses on one EventSourcingDB: the same requests, then answers and
// stored events side by side. ESDM_RUST_<APP>_BIN names the binary built from esdm-2-rust/examples/<app>/generated/rust.

type compared struct {
	example, rustEnv string
	// creates are the paths whose answer names a new instance, <id1> and on.
	creates []string
	steps   []string
	// explained are the steps that differ for a known reason: a part of the model a later phase emits.
	explained map[int]string
}

var comparedApps = []compared{
	{example: "orders", rustEnv: "ESDM_RUST_ORDERS_BIN", creates: []string{"/orders/place-order"}, steps: []string{
		`POST /orders/place-order {"customerName":"Ada Lovelace","total":100}`,
		`POST /orders/pay-order {"id":"<id1>","paidAmount":50}`,
		`POST /orders/ship-order {"id":"<id1>"}`,
		`POST /orders/pay-order {"id":"<id1>","paidAmount":100}`,
		`POST /orders/place-order {"customerName":"Grace","total":80}`,
		`POST /orders/ship-order {"id":"<id2>"}`,
		`POST /orders/pay-order {"id":"<id2>","paidAmount":80}`,
		`POST /orders/ship-order {"id":"<id2>"}`,
		`POST /orders/cancel-order {"id":"<id2>"}`,
		`POST /orders/place-order {"customerName":"Hedy","total":10.5}`,
		`POST /orders/cancel-order {"id":"<id3>"}`,
		`POST /orders/pay-order {"id":"<id3>","paidAmount":10.5}`,
		`POST /orders/ship-order {"id":"nope"}`,
		`POST /orders/pay-order {"id":"<id1>","paidAmount":"x"}`,
		`POST /orders/place-order {"customerName":"x"}`,
		`GET /_dev/catalog`,
	}},
	{example: "trials", rustEnv: "ESDM_RUST_TRIALS_BIN", creates: []string{"/billing/start-trial"}, steps: []string{
		`POST /billing/start-trial {"plan":"pro","paid":false}`,
		`POST /billing/subscribe {"id":"<id1>","plan":"pro"}`,
		`POST /billing/subscribe {"id":"<id1>","plan":"pro"}`,
		`POST /billing/move-to-free-plan {"id":"<id1>"}`,
		`POST /billing/move-to-free-plan {"id":"<id1>","plan":"free"}`,
		`POST /billing/subscribe {"id":"<id1>","plan":"team"}`,
		`POST /billing/start-trial {"plan":"pro","paid":true}`,
		`POST /billing/move-to-free-plan {"id":"<id2>","plan":"free"}`,
		`GET /_dev/catalog`,
	}},
	{example: "courses", rustEnv: "ESDM_RUST_COURSES_BIN", creates: []string{"/enrolment/open-course"}, steps: []string{
		`POST /enrolment/open-course {"title":"Yoga","seats":5}`,
		`POST /enrolment/open-course {"title":"Yoga","seats":0}`,
		`POST /enrolment/open-course {"title":"Yoga","seats":0,"minimum":5}`,
		`POST /enrolment/open-course {"title":"Yoga","seats":5,"minimum":9}`,
		`POST /enrolment/open-course {"title":"Yoga","seats":5,"minimum":-1}`,
		`POST /enrolment/change-minimum {"id":"<id1>","minimum":6}`,
		`POST /enrolment/change-minimum {"id":"<id1>","minimum":5}`,
		`POST /enrolment/change-details {"id":"<id1>","details":{"rooms":2,"note":null}}`,
		`POST /enrolment/close-course {"id":"<id1>","minimum":99}`,
		`POST /enrolment/close-course {"id":"<id1>","minimum":3}`,
		`POST /enrolment/change-minimum {"id":"<id1>","minimum":2}`,
		`POST /enrolment/open-course {"title":"Pilates","seats":1,"details":{"rooms":1}}`,
		`POST /enrolment/change-minimum {"id":"<id2>","minimum":1}`,
		`POST /enrolment/change-minimum {"id":"<id2>","minimum":2}`,
		`POST /enrolment/open-course {"title":"","seats":5}`,
		`GET /_dev/catalog`,
	}, explained: map[int]string{15: "the catalog lacks book-seat, book-guest and release-seat: bound commands (0007) are not emitted yet"}},
}

var ulidQuoted = regexp.MustCompile(`"[0-9A-HJKMNP-TV-Z]{26}"`)

// comparedRun is one app of a comparison: its ids by placeholder.
type comparedRun struct {
	app *liveApp
	ids map[string]string
}

func (r *comparedRun) neutral(text string) string {
	for placeholder, id := range r.ids {
		text = strings.ReplaceAll(text, id, placeholder)
	}
	return ulidQuoted.ReplaceAllString(text, `"<ulid>"`)
}

func (r *comparedRun) send(t *testing.T, step string, n int, creates []string) string {
	t.Helper()
	method, rest, _ := strings.Cut(step, " ")
	path, body, _ := strings.Cut(rest, " ")
	for placeholder, id := range r.ids {
		body = strings.ReplaceAll(body, placeholder, id)
	}
	request, err := http.NewRequest(method, r.app.base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Correlation-Id", fmt.Sprintf("cmp-%02d", n))
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	text, _ := io.ReadAll(response.Body)
	if parsed, err := pure.ParseJSON(text); err == nil {
		if o, ok := parsed.(*pure.Object); ok && response.StatusCode == http.StatusOK && slices.Contains(creates, path) {
			r.ids[fmt.Sprintf("<id%d>", len(r.ids)+1)] = o.At("id").(string)
		}
		text = []byte(pure.Text(parsed))
	}
	return r.neutral(fmt.Sprintf("%d %s %s", response.StatusCode, response.Header.Get("Content-Type"), text))
}

func TestRulesSameAsTheRustApps(t *testing.T) {
	targets := liveTargets(t)
	esdb := targets[0]
	for _, c := range comparedApps {
		t.Run(c.example, func(t *testing.T) {
			rustBinary := os.Getenv(c.rustEnv)
			if rustBinary == "" {
				t.Skipf("%s names no Rust app", c.rustEnv)
			}
			dir := builtApp(t, localExample(t, c.example), esdb)
			rustDir := t.TempDir()
			if err := os.Symlink(rustBinary, rustDir+"/app"); err != nil {
				t.Fatal(err)
			}
			runs := []*comparedRun{{app: boot(t, rustDir, esdb), ids: map[string]string{}}, {app: boot(t, dir, esdb), ids: map[string]string{}}}
			differences := 0
			for n, step := range c.steps {
				rust, golang := runs[0].send(t, step, n, c.creates), runs[1].send(t, step, n, c.creates)
				if reason, ok := c.explained[n]; ok && rust != golang {
					t.Logf("explained difference at step %d %s: %s", n, step, reason)
				} else if rust != golang {
					differences++
					t.Errorf("DIFFERENCE step %d %s\n  rust: %s\n  go:   %s", n, step, rust, golang)
				} else if os.Getenv("ESDM_COMPARE_SHOW") != "" {
					t.Logf("step %d %s\n  both: %.300s", n, step, golang)
				}
			}
			if len(runs[0].ids) != len(runs[1].ids) {
				t.Fatalf("DIFFERENCE rust made %d instances, go %d", len(runs[0].ids), len(runs[1].ids))
			}
			for placeholder := range runs[0].ids {
				var both [2]string
				for i, run := range runs {
					subject := subjectOf(t, run, placeholder)
					both[i] = run.neutral(pure.Text(esdbEvents(t, subject)))
				}
				if both[0] != both[1] {
					differences++
					t.Errorf("DIFFERENCE stored events of %s\n  rust: %s\n  go:   %s", placeholder, both[0], both[1])
				} else if os.Getenv("ESDM_COMPARE_SHOW") != "" {
					t.Logf("stored events of %s\n  both: %.600s", placeholder, both[1])
				}
			}
			t.Logf("%s: %d steps and %d instances compared, %d differences", c.example, len(c.steps), len(runs[0].ids), differences)
		})
	}
}

// subjectOf is the subject of an instance: the one of its first event in the store.
func subjectOf(t *testing.T, run *comparedRun, placeholder string) string {
	t.Helper()
	response, err := http.Get(run.app.base + "/_dev/events")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	text, _ := io.ReadAll(response.Body)
	parsed, _ := pure.ParseJSON(text)
	rows, _ := parsed.([]any)
	for _, raw := range rows {
		row := raw.(*pure.Object)
		if row.At("aggregate_id") == run.ids[placeholder] {
			return "/" + row.At("aggregate").(string) + "/" + run.ids[placeholder]
		}
	}
	t.Fatalf("no event of %s", placeholder)
	return ""
}

// esdbEvents are the events of a subject as EventSourcingDB holds them; what the store sets itself is only named.
func esdbEvents(t *testing.T, subject string) []any {
	t.Helper()
	var out []any
	for _, e := range esdbRaw(t, subject) {
		for _, own := range []string{"id", "time", "hash", "predecessorhash", "signature"} {
			if e.Has(own) {
				e.Set(own, "<set by the store>")
			}
		}
		out = append(out, e)
	}
	return out
}

func esdbRaw(t *testing.T, subject string) []*pure.Object {
	t.Helper()
	url, token := os.Getenv("ESDM_IT_ESDB_URL"), os.Getenv("ESDM_IT_ESDB_TOKEN")
	body := fmt.Sprintf(`{"subject":%q,"options":{"recursive":false}}`, subject)
	request, _ := http.NewRequest("QUERY", url+"/api/v2/data/read-events", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	text, _ := io.ReadAll(response.Body)
	var out []*pure.Object
	for _, line := range strings.Split(string(text), "\n") {
		parsed, err := pure.ParseJSON([]byte(line))
		if err != nil {
			continue
		}
		if item := parsed.(*pure.Object); item.At("type") == "event" {
			out = append(out, item.At("data").(*pure.Object))
		}
	}
	return out
}

// localExample is a copy of an example of this repository, without what was generated in it.
func localExample(t *testing.T, example string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("..", "..", "examples", example))); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(dir, "generated")); err != nil {
		t.Fatal(err)
	}
	return dir
}
