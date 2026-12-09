package conformance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

func parsed(t *testing.T, text string) any {
	t.Helper()
	v, err := pure.ParseJSON([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func obj(t *testing.T, text string) *pure.Object {
	t.Helper()
	o, _ := parsed(t, text).(*pure.Object)
	return o
}

func TestAPolledReadWaitsForItsRow(t *testing.T) {
	step := obj(t, `{"row_has": {"minimum": 2, "note": null}}`)
	cases := []struct {
		step *pure.Object
		body string
		want bool
	}{
		{step, `[{"minimum": 1}]`, false},
		{step, `[{"minimum": 2, "note": "x"}]`, false},
		{step, `{"items": [{"minimum": 1}, {"minimum": 2}], "total": 2}`, true},
		{obj(t, `{"min_rows": 2, "row_has": {"minimum": 2}}`), `[{"minimum": 2}]`, false},
		{obj(t, `{}`), `[{}]`, true},
		{obj(t, `{}`), `[]`, false},
	}
	for _, c := range cases {
		if got := hasRows(c.step, parsed(t, c.body)); got != c.want {
			t.Errorf("hasRows(%s, %s) = %v", pure.Text(c.step), c.body, got)
		}
	}
}

func TestExpectationsReadStatusFieldsTextAndRowCounts(t *testing.T) {
	record := func(status int, body string) Record {
		var b any
		if body != "" {
			b = parsed(t, body)
		}
		return Record{Kind: Checkpoint, Name: "x", Endpoint: "GET x", Status: pure.Number(status), Body: b}
	}
	calls := record(200, `{"capability": "send", "attempts": 2}`)
	cases := []struct {
		cp     string
		record Record
		held   bool
		has    bool
	}{
		{`{"expect": 401}`, record(401, ""), true, true},
		{`{"expect": 200}`, record(404, ""), false, true},
		{`{"expect": {"attempts": 2}}`, calls, true, true},
		{`{"expect": {"attempts": 1}}`, calls, false, true},
		{`{"contains": "settled"}`, record(200, `[{"type": "x.settled"}]`), true, true},
		{`{"count": 2}`, record(200, `[1, 2]`), true, true},
		{`{"count": 2}`, record(200, `{"items": [1], "total": 2}`), false, true},
		{`{}`, record(200, ""), false, false},
	}
	for _, c := range cases {
		held, has := Expectation(obj(t, c.cp), c.record)
		if held != c.held || has != c.has {
			t.Errorf("Expectation(%s) = %v, %v", c.cp, held, has)
		}
	}
}

func TestTheSignatureIsLowerCaseHexHMACSHA256(t *testing.T) {
	// Computed independently: printf '<body>' | openssl dgst -sha256 -hmac c4-webhook-secret
	if got := Sign([]byte(`{"paymentId":"com-1","amount":49}`)); got != "fb249445a09575a90e5c2d2f407c08debb6a588dbd2bb72aa07938862708bfe4" {
		t.Errorf("Sign = %s", got)
	}
	if Sign([]byte("{}")) == Sign([]byte("{ }")) {
		t.Error("the raw bytes are signed, not a re-serialization")
	}
}

func TestTheOverlayPublishesOnlyTheAPIOnLoopback(t *testing.T) {
	compose := parsed(t, `{"services": {"eventstore": {"image": "x", "ports": ["3000:3000"]},
		"api": {"build": ".", "ports": ["8080:8080"], "environment": {"PSP_BASE_URL": "", "OTHER": "1"}},
		"worker": {"build": ".", "environment": {"POSTBOX_BASE_URL": ""}}}}`)
	text, err := OverrideYAML(compose, 18160, [][2]string{{"PSP_BASE_URL", "http://host.docker.internal:18169/psp"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"  eventstore:\n    ports: !reset []\n  api:\n",
		"    ports: !override\n      - \"127.0.0.1:18160:8080\"\n",
		"      PSP_BASE_URL: \"http://host.docker.internal:18169/psp\"\n      DEV_CONSOLE: \"true\"\n",
		"  worker:\n    ports: !reset []\n    extra_hosts:\n      - \"host.docker.internal:host-gateway\"\n    environment:\n" +
			"      PSP_BASE_URL: \"http://host.docker.internal:18169/psp\"\n      POSTBOX_BASE_URL: \"http://127.0.0.1:1\"\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the overlay lacks %q:\n%s", want, text)
		}
	}
	if strings.Count(text, "DEV_CONSOLE") != 1 {
		t.Errorf("only the api gets the console:\n%s", text)
	}
	if _, err := OverrideYAML(parsed(t, `{"services": {"web": {}}}`), 1, nil, false); err == nil {
		t.Error("a compose file without an api service is refused")
	}
}

func TestAPIPortForms(t *testing.T) {
	for text, want := range map[string]int{
		`{"ports": ["127.0.0.1:1:9000/tcp"]}`:           9000,
		`{"ports": [{"target": 7000, "published": 1}]}`: 7000,
		`{"ports": [3100]}`:                             3100,
		`{}`:                                            8080,
	} {
		if got := APIContainerPort(obj(t, text)); got != want {
			t.Errorf("APIContainerPort(%s) = %d", text, got)
		}
	}
}

func TestTheMockFailsTheFirstCallOfACapability(t *testing.T) {
	m := &Mock{Wiring: &Wiring{Outbound: map[string][]MockRoute{"psp": {{Method: "POST", Path: "/charges", Capability: "create-charge"}}}},
		seen: map[[2]string]*attempts{}}
	if got := pure.Text(m.Read("mock/psp/calls")); got != `{"capability":null,"attempts":0}` {
		t.Errorf("before any call: %s", got)
	}
	statuses := []int{m.answer("POST", "/psp/charges"), m.answer("POST", "/psp/charges?x=1"), m.answer("POST", "/psp/other")}
	if statuses[0] != 500 || statuses[1] != 200 || statuses[2] != 404 {
		t.Errorf("statuses %v", statuses)
	}
	if got := pure.Text(m.Read("mock/psp/calls")); got != `{"capability":"create-charge","attempts":2}` {
		t.Errorf("after two calls: %s", got)
	}
}

func TestSortedQueriesNameTheQueriesWithASort(t *testing.T) {
	dir := t.TempDir()
	model := "kind: query\nname: by-name\nparameters:\n  properties:\n    sort: {type: string}\n---\nkind: query\nname: plain\n"
	if err := os.WriteFile(filepath.Join(dir, "q.yaml"), []byte(model), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := SortedQueries(dir); len(got) != 1 || got[0] != "by-name" {
		t.Errorf("SortedQueries = %v", got)
	}
}

func TestNormalizedTreatsEveryEventTapReadAsEvents(t *testing.T) {
	rows := parsed(t, `[{"aggregate": "B", "aggregate_id": "x", "event": "a.b_c", "playhead": null, "payload": {}},
		{"aggregate": "A", "aggregate_id": "y", "event": "a.d", "playhead": null, "payload": {}}]`)
	o := Observations{
		Steps:       []Record{{Kind: Step, Name: "events", Endpoint: "GET tasks/list", Status: pure.Number(200), Body: rows}},
		Checkpoints: []Record{{Kind: Checkpoint, Name: "tap", Endpoint: "GET _dev/events", Status: pure.Number(200), Body: rows}},
	}
	n := o.Normalized(&Captures{}, nil)
	if first := n.Checkpoints[0].Body.([]any)[0].(*pure.Object); first.At("aggregate") != "b" || first.At("event") != "b-c" {
		t.Errorf("the tap keeps its order and gets the event shape: %s", pure.Text(first))
	}
	if first := n.Steps[0].Body.([]any)[0].(*pure.Object); first.At("aggregate") != "A" {
		t.Errorf("a step is sorted like any list: %s", pure.Text(first))
	}
}
