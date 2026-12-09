package write_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// Commands over HTTP: what the door refuses before the store, and what open values keep on their way.

var wiringSecrets = []string{"PSP_WEBHOOK_SECRET=whsec-contract-write-0123456789abcdef", "PSP_API_KEY=key-contract-write", "POSTBOX_API_KEY=key-contract-write"}

// listingWithBranches is external-systems with a list of texts in list-company and its event.
var listingWithBranches = variant{example: "external-systems", changes: []change{
	{"storefront.esdm.yaml", "name: listed\nscope:\n  domain: storefront\n  boundedContext: listing\n  aggregate: company\ndata:\n  type: object\n  properties:\n    id: { type: string }\n",
		"name: listed\nscope:\n  domain: storefront\n  boundedContext: listing\n  aggregate: company\ndata:\n  type: object\n  properties:\n    id: { type: string }\n    branchCodes: { type: array, items: { type: string } }\n"},
	{"storefront.esdm.yaml", "name: list-company\nscope:\n  domain: storefront\n  boundedContext: listing\n  aggregate: company\ndata:\n  type: object\n  properties:\n    id: { type: string }\n",
		"name: list-company\nscope:\n  domain: storefront\n  boundedContext: listing\n  aggregate: company\ndata:\n  type: object\n  properties:\n    id: { type: string }\n    branchCodes: { type: array, items: { type: string } }\n"},
}}

func listingApp(t *testing.T, tg target) (*liveApp, *stores) {
	t.Helper()
	s := freshStores(t, tg)
	return boot(t, appBinary(t, "listing-branches", listingWithBranches, tg), s, wiringSecrets...), s
}

// blueprint-test: R7-4.nul-in-a-text-is-refused-before-the-store
func TestNulInATextIsRefusedBeforeTheStore(t *testing.T) {
	for _, tg := range bothStores {
		t.Run(tg.store, func(t *testing.T) {
			app, s := listingApp(t, tg)
			for _, body := range []string{`{"id":"n1","name":"Fir\u0000ma","email":"firma@example.org"}`,
				`{"id":"n2","name":"Firma","email":"firma@example.org","branchCodes":["25\u0000.62"]}`} {
				refused := app.post(t, "/listing/list-company", body)
				if refused.refusal(t) != "400 INVALID_INPUT" || refused.json(t).At("error") != "INVALID_INPUT" {
					t.Errorf("%s: %d %s", body, refused.status, refused.text)
				}
			}
			if n := len(s.events(t)); n != 0 {
				t.Errorf("%d events stored", n)
			}
		})
	}
}

// blueprint-test: R8-8.deep-body-is-invalid-input
func TestDeepBodyIsInvalidInput(t *testing.T) {
	nested := func(levels int) string { return strings.Repeat("[", levels) + strings.Repeat("]", levels) }
	body := func(levels int) string {
		return fmt.Sprintf(`{"id":"d%d","name":"Firma","email":"f@example.org","extra":%s}`, levels, nested(levels-1))
	}
	for _, tg := range bothStores {
		t.Run(tg.store, func(t *testing.T) {
			app, s := listingApp(t, tg)
			if deepest := app.post(t, "/listing/list-company", body(100)); deepest.status != 200 {
				t.Errorf("100 levels: %d %s", deepest.status, deepest.text)
			}
			deepID := fmt.Sprintf(`{"id":%s,"name":"Firma","email":"f@example.org"}`, nested(50_000))
			for _, refused := range []string{body(101), body(50_000), deepID, nested(50_000)} {
				if got := app.post(t, "/listing/list-company", refused); got.refusal(t) != "400 INVALID_INPUT" {
					t.Errorf("%d bytes: %d %.300s", len(refused), got.status, got.text)
				}
			}
			if n := len(s.events(t)); n != 1 {
				t.Errorf("%d events stored", n)
			}
		})
	}
}

// blueprint-test: R7-2.default-source-is-the-domain
func TestDefaultSourceIsTheDomain(t *testing.T) {
	for _, tg := range bothStores {
		t.Run(tg.store, func(t *testing.T) {
			s := freshStores(t, tg)
			app := boot(t, appBinary(t, "directory", variant{example: "directory"}, tg), s)
			listed := app.post(t, "/listing/list-company", `{"slug":"a","name":"A","city":"Olda","district":"ML","branchCodes":["25"],"listedOn":"2026-01-01"}`)
			if listed.status != 200 {
				t.Fatalf("%d %s", listed.status, listed.text)
			}
			var sources []string
			if tg.store == "postgres" {
				sources = psql(t, s.database, "SELECT DISTINCT source FROM eventstore")
			} else {
				for _, e := range s.events(t) {
					sources = append(sources, e.Source)
				}
			}
			if !slices.Equal(sources, []string{"https://esdm-extensions.io/directory"}) {
				t.Errorf("sources %v", sources)
			}
			shown := app.get(t, "/_dev/events")
			parsed, _ := pure.ParseJSON([]byte(shown.text))
			list, _ := parsed.([]any)
			if len(list) != 1 || list[0].(*pure.Object).At("event") != "directory.company.listed" {
				t.Errorf("console: %s", shown.text)
			}
		})
	}
}

// openValues are the open values of R9-12.
var openValues = []string{
	`{}`,
	`{"a":{"b":{"c":[1,[2,[3]],{"d":null}]}},"e":[],"f":""}`,
	`{"whole":[0,-5,2147483648,9007199254740991],"decimal":[1.5,0.1,1e-7,12345.678901]}`,
	`{"a.b":1,"c":{"d.e":{"f":2}},".":3,"":{"":[{"":4}],"g":{"":6}},"x$y":5}`,
	`{"_id":1,"_position":5,"revision":"x","snake_case":1,"camelCase":2,"n":{"_id":2}}`,
	`{"text":"$title","list":["$$ROOT"],"date":"2020-01-01T00:00:00Z","ü\n":"😀"}`,
	`{"10":"a","2":"b","constructor":1,"toString":2,"length":3}`,
}

func coursesApp(t *testing.T, tg target) (*liveApp, *stores) {
	t.Helper()
	s := freshStores(t, tg)
	return boot(t, appBinary(t, "courses", variant{example: "courses"}, tg), s), s
}

func (a *liveApp) opened(t *testing.T, body string) string {
	t.Helper()
	got := a.post(t, "/enrolment/open-course", body)
	id, ok := got.json(t).At("id").(string)
	if got.status != 200 || !ok {
		t.Fatalf("open-course %s: %d %s", body, got.status, got.text)
	}
	return id
}

// rows are the items of a query once until holds for them.
func (a *liveApp) rows(t *testing.T, path string, until func([]any) bool) []any {
	t.Helper()
	var items []any
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		got := a.get(t, path)
		if o, ok := mustJSON(got.text).(*pure.Object); ok {
			items, _ = o.At("items").([]any)
		}
		if until(items) {
			return items
		}
	}
	t.Fatalf("%s never gave the rows; last: %s", path, pure.Text(items))
	return nil
}

func mustJSON(text string) any {
	parsed, _ := pure.ParseJSON([]byte(text))
	return parsed
}

func rowOf(items []any, id string) *pure.Object {
	for _, item := range items {
		if row, ok := item.(*pure.Object); ok && row.At("id") == id {
			return row
		}
	}
	return nil
}

// blueprint-test: R9-12.open-value-travels-unchanged
func TestOpenValueTravelsUnchanged(t *testing.T) {
	for _, tg := range bothStores {
		t.Run(tg.store, func(t *testing.T) {
			app, s := coursesApp(t, tg)
			for _, details := range openValues {
				want := mustJSON(details)
				inserted := app.opened(t, `{"title":"T","seats":5,"details":`+details+`}`)
				updated := app.opened(t, `{"title":"T","seats":5,"details":{"old":{"left":1}}}`)
				if got := app.post(t, "/enrolment/change-details", fmt.Sprintf(`{"id":%q,"details":%s}`, updated, details)); got.status != 200 {
					t.Fatalf("change-details %s: %d %s", details, got.status, got.text)
				}
				app.rows(t, "/enrolment/list-courses?pageSize=200", func(items []any) bool {
					for _, id := range []string{inserted, updated} {
						if row := rowOf(items, id); row == nil || !pure.Same(row.At("details"), want) {
							return false
						}
					}
					return true
				})
				var stored []any
				events := s.events(t)
				for i := len(events) - 1; i >= 0 && len(stored) < 2; i-- {
					d, _ := events[i].Payload.At("details").(*pure.Object)
					if d == nil || d.At("old") == nil {
						stored = append(stored, events[i].Payload.At("details"))
					}
				}
				if len(stored) != 2 || !pure.Same(stored[0], want) || !pure.Same(stored[1], want) {
					t.Errorf("stored %s for %s", pure.Text(stored), details)
				}
			}
		})
	}
}

// blueprint-test: R9-12.open-value-that-cannot-be-kept-is-refused
func TestOpenValueThatCannotBeKeptIsRefused(t *testing.T) {
	for _, tg := range bothStores {
		t.Run(tg.store, func(t *testing.T) {
			app, s := coursesApp(t, tg)
			id := app.opened(t, `{"title":"T","seats":5}`)
			for _, details := range []string{`{"$set":{"a":1}}`, `{"a":[{"$ref":"x"}]}`, `{"a":{"__proto__":{"b":1}}}`, `{"_bsontype":"ObjectId"}`, `{"n":9007199254740993}`, `{"n":[1e300]}`} {
				for _, command := range [][2]string{{"open-course", `"title":"T","seats":5,"minimum":1`}, {"change-details", fmt.Sprintf(`"id":%q`, id)}} {
					refused := app.post(t, "/enrolment/"+command[0], fmt.Sprintf(`{%s,"details":%s}`, command[1], details))
					issues, _ := refused.json(t).At("details").(*pure.Object).At("issues").([]any)
					if refused.refusal(t) != "400 INVALID_INPUT" || len(issues) != 1 || pure.Text(issues[0].(*pure.Object).At("path")) != `["data","details"]` {
						t.Errorf("%s %s: %d %s", command[0], details, refused.status, refused.text)
					}
				}
			}
			if n := len(s.events(t)); n != 1 {
				t.Errorf("%d events stored", n)
			}
		})
	}
}

// blueprint-test: R9-12.stored-open-value-is-not-refused
func TestStoredOpenValueIsNotRefused(t *testing.T) {
	for _, tg := range bothStores {
		t.Run(tg.store, func(t *testing.T) {
			app, s := coursesApp(t, tg)
			s.put(t, "courses.course.course-opened", "/course/old", `{"id":"old","title":"Old","seats":5,"minimum":1,"status":"open","details":{"$kind":"x"}}`)
			rows := app.rows(t, "/enrolment/list-courses", func(items []any) bool { return len(items) == 1 })
			if got := pure.Text(rows[0].(*pure.Object).At("details")); got != `{"$kind":"x"}` {
				t.Errorf("details %s", got)
			}
			if state := subscriptionState(t, app, "courses_1"); state != "running" {
				t.Errorf("courses_1 is %s", state)
			}
			if got := app.post(t, "/enrolment/change-minimum", `{"id":"old","minimum":2}`); got.status != 200 {
				t.Errorf("change-minimum: %d %s", got.status, got.text)
			}
		})
	}
}

// blueprint-test: R9-13.half-a-character-is-refused
func TestHalfACharacterIsRefused(t *testing.T) {
	for _, tg := range bothStores {
		t.Run(tg.store, func(t *testing.T) {
			app, s := coursesApp(t, tg)
			for _, body := range []string{`{"title":"\ud800","seats":5}`, `{"title":"T","seats":5,"details":{"a":["\udc00x"]}}`, `{"title":"T","seats":5,"details":{"\ud800":1}}`} {
				if got := app.post(t, "/enrolment/open-course", body); got.refusal(t) != "400 INVALID_INPUT" {
					t.Errorf("%s: %d %s", body, got.status, got.text)
				}
			}
			if got := app.post(t, "/enrolment/open-course", `{"title":"😀","seats":5}`); got.status != 200 {
				t.Errorf("a whole pair: %d %s", got.status, got.text)
			}
			var titles []any
			for _, e := range s.events(t) {
				titles = append(titles, e.Payload.At("title"))
			}
			if pure.Text(titles) != `["😀"]` {
				t.Errorf("titles %s", pure.Text(titles))
			}
		})
	}
}

// subscriptionState is the state of a subscription in `ops status`, once it has handled what is stored.
func subscriptionState(t *testing.T, app *liveApp, id string) string {
	t.Helper()
	ended := run(t, app.binary, app.env, 30*time.Second, "ops", "status")
	list, _ := mustJSON(ended.out).(*pure.Object).At("subscriptions").([]any)
	for _, item := range list {
		if entry := item.(*pure.Object); entry.At("id") == id {
			state, _ := entry.At("state").(string)
			return state
		}
	}
	t.Fatalf("no %s in %s", id, ended.out)
	return ""
}

// put stores an event as another writer would, beside the app.
func (s *stores) put(t *testing.T, ty, subject, payload string) {
	t.Helper()
	if s.tg.store == "postgres" {
		item := fmt.Sprintf(`{"preconditions":[],"events":[{"type":%q,"payload":%s}],"subject":%q,"source":"https://esdm-extensions.io/test","correlation":"put","origin":"test"}`,
			ty, payload, subject)
		psql(t, s.database, fmt.Sprintf("SELECT eventstore_append_batch_v1(jsonb_build_array('%s'::jsonb), 4711)", strings.ReplaceAll(item, "'", "''")))
		return
	}
	body := fmt.Sprintf(`{"events":[{"source":"https://esdm-extensions.io/test","subject":%q,"type":%q,"data":{"payload":%s,"nimbusMeta":{"correlationid":"put"}}}]}`,
		subject, ty, payload)
	request, _ := http.NewRequest(http.MethodPost, s.esdbURL+"/api/v2/data/write-events", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer it-token")
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatalf("write-events: %d", response.StatusCode)
	}
}
