package reactionlive_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/r-sw-eet/esdm-2-golang/internal/emit"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/modeltest"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// The policies of generated apps on the stores of scripts/stores.sh. A free-standing event (0007), which the Go app does
// not emit yet, is written to the event store directly, as another writer would.

const billAndTell = "policy_bill_and_tell_1"

func edit(file, from, to string) any {
	return pure.NewObject("file", "model/"+file, "from", from, "to", to)
}

// noNoticeTwice makes the first two appends of a notice fail like an error that counts.
const noNoticeTwice = `package esdm

import "strings"

func init() {
	left := 2
	appendBegins = func(subject string) {
		if strings.HasPrefix(subject, "/notice/") && left > 0 {
			left--
			panic("no notice yet")
		}
	}
}
`

// built is the app of an example after the edits, with a file of its own in the package esdm.
func built(t *testing.T, example, hook string, edits ...any) string {
	t.Helper()
	dir := modeltest.Copy(t, example, edits)
	_ = os.RemoveAll(filepath.Join(dir, "generated"))
	var out bytes.Buffer
	if code := emit.Main([]string{"generate", dir, "--target", "golang-eventsourcingdb"}, &out, &out); code != 0 {
		t.Fatalf("generate %s: %s", example, out.String())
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
		t.Fatalf("build %s: %v\n%s", example, err, text)
	}
	return filepath.Join(app, "app")
}

func started(t *testing.T, example, hook string, edits ...any) *app {
	t.Helper()
	needs(t, "ESDM_IT_ESDB_URL", "ESDM_IT_ESDB_TOKEN", "ESDM_IT_MONGO_URL")
	return launch(t, example, built(t, example, hook, edits...), os.Getenv("ESDM_IT_ESDB_URL"))
}

// put writes one event to the event store as another writer would, and gives its id.
func (a *app) put(t *testing.T, source, subject, ty string, payload any) string {
	t.Helper()
	event := map[string]any{"source": source, "subject": subject, "type": ty,
		"data": map[string]any{"payload": payload, "nimbusMeta": map[string]any{"correlationid": "react-test"}}}
	body, _ := json.Marshal(map[string]any{"events": []any{event}})
	request, _ := http.NewRequest(http.MethodPost, a.esdb+"/api/v2/data/write-events", bytes.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+os.Getenv("ESDM_IT_ESDB_TOKEN"))
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	text, _ := io.ReadAll(response.Body)
	for _, line := range bytes.Split(text, []byte("\n")) {
		if parsed, err := pure.ParseJSON(line); err == nil && response.StatusCode == http.StatusOK {
			if item, ok := parsed.(*pure.Object); ok && item.At("type") == "event" {
				return item.At("data").(*pure.Object).At("id").(string)
			}
		}
	}
	t.Fatalf("write-events: %d %s", response.StatusCode, text)
	return ""
}

// of are the payloads of the stored events of a type whose payload has the field with the value, oldest first.
func (a *app) of(t *testing.T, ty, field string, value any) []*pure.Object {
	t.Helper()
	var out []*pure.Object
	for _, item := range a.events(t) {
		event := item.(*pure.Object)
		data, _ := event.At("data").(*pure.Object)
		payload, _ := data.At("payload").(*pure.Object)
		if strings.HasSuffix(fmt.Sprint(event.At("type")), "."+ty) && payload != nil && fmt.Sprint(payload.At(field)) == fmt.Sprint(value) {
			meta, _ := data.At("nimbusMeta").(*pure.Object)
			payload.Set("_causation", meta.At("causationid"))
			payload.Set("_subject", event.At("subject"))
			out = append(out, payload)
		}
	}
	return out
}

// settled waits until the course has at least so many invoices and notices and they hold still for a while: the cursor
// of a subscription is only stored now and then, so it cannot tell.
func (s *school) settled(t *testing.T, atLeast int) {
	t.Helper()
	count, since := -1, time.Now()
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if n := len(s.invoices(t)) + len(s.notices(t)); n != count {
			count, since = n, time.Now()
		} else if n >= atLeast && time.Since(since) >= 3*time.Second {
			return
		}
	}
	t.Fatalf("the reactions never held still:\n%s", s.log)
}

// state is the state and the attempts of a subscription as ops status shows them.
func (a *app) state(t *testing.T, binary, subscription string) string {
	t.Helper()
	cmd := exec.Command(binary, "ops", "status")
	cmd.Env = append(os.Environ(), "ESDB_URL="+a.esdb, "ESDB_API_TOKEN="+os.Getenv("ESDM_IT_ESDB_TOKEN"), "MONGO_URL="+os.Getenv("ESDM_IT_MONGO_URL"), "MONGO_DB="+a.db)
	out, _ := cmd.Output()
	parsed, err := pure.ParseJSON(out)
	if err != nil {
		t.Fatalf("ops status: %s", out)
	}
	list, _ := parsed.(*pure.Object).At("subscriptions").([]any)
	for _, item := range list {
		if entry := item.(*pure.Object); entry.At("id") == subscription {
			return fmt.Sprintf("%v %v", entry.At("state"), entry.At("attempts"))
		}
	}
	return "absent"
}

func lines(log, has string) []string {
	var out []string
	for _, line := range strings.Split(log, "\n") {
		if strings.Contains(line, has) {
			out = append(out, line)
		}
	}
	return out
}

// school is the courses app with a course of its own; bookings are free-standing events of that course.
type school struct {
	*app
	binary, course string
}

func courses(t *testing.T, hook string, edits ...any) *school {
	t.Helper()
	needs(t, "ESDM_IT_ESDB_URL", "ESDM_IT_ESDB_TOKEN", "ESDM_IT_MONGO_URL")
	binary := built(t, "courses", hook, edits...)
	a := launch(t, "courses", binary, os.Getenv("ESDM_IT_ESDB_URL"))
	opened := a.call(t, http.MethodPost, "enrolment/open-course", map[string]any{"title": "Yoga", "seats": 5})
	// The api takes no command before the worker placed its subscriptions.
	for deadline := time.Now().Add(30 * time.Second); opened.status == http.StatusServiceUnavailable && time.Now().Before(deadline); {
		time.Sleep(200 * time.Millisecond)
		opened = a.call(t, http.MethodPost, "enrolment/open-course", map[string]any{"title": "Yoga", "seats": 5})
	}
	id, _ := opened.body.(*pure.Object).At("id").(string)
	if opened.status != http.StatusOK || id == "" {
		t.Fatalf("open-course: %d %s", opened.status, pure.Text(opened.body))
	}
	return &school{app: a, binary: binary, course: id}
}

// book stores a booking of the course; price nil leaves it out.
func (s *school) book(t *testing.T, ty, student string, price any, more ...any) string {
	t.Helper()
	booking := fmt.Sprintf("b-%s-%d", student, time.Now().UnixNano())
	payload := pure.NewObject("booking", booking, "course", s.course, "student", student)
	if price != nil {
		payload.Set("price", price)
	}
	if ty == "seat-booked" {
		payload.Set("channel", "web")
	}
	for i := 0; i+1 < len(more); i += 2 {
		payload.Set(more[i].(string), more[i+1])
	}
	return s.put(t, "https://esdm-extensions.io/courses", "/enrolment/"+booking, "courses.enrolment."+ty, payload)
}

func (s *school) invoices(t *testing.T) []*pure.Object {
	return s.of(t, "invoice-raised", "course", s.course)
}
func (s *school) notices(t *testing.T) []*pure.Object {
	return s.of(t, "notice-written", "course", s.course)
}

func students(events []*pure.Object) []string {
	var out []string
	for _, e := range events {
		out = append(out, fmt.Sprint(e.At("student")))
	}
	return out
}

func want(t *testing.T, what string, got, wanted any) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(wanted) {
		t.Errorf("%s: got %v, want %v", what, got, wanted)
	}
}

var (
	cheapInvoices = edit("courses.esdm.yaml", "kind: aggregate\nname: invoice\nscope: { domain: courses, boundedContext: office }\n",
		"kind: aggregate\nname: invoice\nscope: { domain: courses, boundedContext: office }\nmetadata: { annotations: { esdm-extensions.io/lang: feel } }\ninvariants: [{ name: cheap, rule: price < 100 }]\n")
	guestPriceOptional = edit("courses.esdm.yaml", "    price: { type: number, default: 0 }\n  required: [booking, course, student, price]",
		"    price: { type: number }\n  required: [booking, course, student]")
)

// blueprint-test: R9-3.every-event-sends-every-command
func TestEveryEventSendsEveryCommand(t *testing.T) {
	s := courses(t, "")
	seat := s.book(t, "seat-booked", "s1", 10)
	guest := s.book(t, "guest-booked", "s2", 20)
	s.settled(t, 4)
	var causes []string
	for _, e := range append(s.invoices(t), s.notices(t)...) {
		causes = append(causes, fmt.Sprint(e.At("student"), " ", e.At("_causation")))
	}
	want(t, "invoices and notices", causes, []string{
		"s1 " + billAndTell + ":" + seat + ":0", "s2 " + billAndTell + ":" + guest + ":0",
		"s1 " + billAndTell + ":" + seat + ":1", "s2 " + billAndTell + ":" + guest + ":1"})
}

// blueprint-test: R9-18.field-nothing-gives-has-its-default
func TestFieldNothingGivesHasItsDefault(t *testing.T) {
	s := courses(t, "")
	s.book(t, "seat-booked", "s1", 10)
	s.settled(t, 2)
	var texts []any
	for _, notice := range s.notices(t) {
		texts = append(texts, notice.At("text"))
	}
	want(t, "texts", texts, []any{"Your seat is paid for."})
}

// blueprint-test: R9-4.false-constraint-ends-the-reaction
func TestFalseConstraintEndsTheReaction(t *testing.T) {
	s := courses(t, "")
	free := s.book(t, "seat-booked", "s1", 0)
	s.book(t, "seat-booked", "s2", 1)
	s.settled(t, 2)
	want(t, "state", s.state(t, s.binary, billAndTell), "running 0")
	want(t, "invoiced", students(s.invoices(t)), []string{"s2"})
	want(t, "noticed", students(s.notices(t)), []string{"s2"})
	told := lines(s.log.String(), "only-paid-seats")
	if len(told) != 1 || !strings.Contains(told[0], "level=INFO") || !strings.Contains(told[0], free) {
		t.Errorf("the info line: %q", told)
	}
}

// blueprint-test: R9-4.null-does-not-hold
func TestNullDoesNotHold(t *testing.T) {
	s := courses(t, "", guestPriceOptional)
	s.book(t, "guest-booked", "s1", nil)
	s.settled(t, 0)
	want(t, "state", s.state(t, s.binary, billAndTell), "running 0")
	want(t, "sent", len(s.invoices(t))+len(s.notices(t)), 0)
	if told := lines(s.log.String(), "only-paid-seats"); len(told) != 1 || !strings.Contains(told[0], "level=INFO") {
		t.Errorf("the info line: %q", told)
	}
}

// blueprint-test: R9-3.refused-command-does-not-stop-the-next
func TestRefusedCommandDoesNotStopTheNext(t *testing.T) {
	s := courses(t, "", cheapInvoices)
	s.book(t, "seat-booked", "s1", 500)
	s.settled(t, 1)
	want(t, "state", s.state(t, s.binary, billAndTell), "running 0")
	want(t, "invoices", len(s.invoices(t)), 0)
	want(t, "notices", students(s.notices(t)), []string{"s1"})
	var warned []string
	for _, line := range lines(s.log.String(), "raise-invoice") {
		if strings.Contains(line, "level=WARN") {
			warned = append(warned, line)
		}
	}
	want(t, "warnings that name raise-invoice", len(warned), 1)
}

// blueprint-test: R9-3.retry-sends-only-what-is-missing
func TestRetrySendsOnlyWhatIsMissing(t *testing.T) {
	s := courses(t, noNoticeTwice)
	s.book(t, "seat-booked", "s1", 10)
	s.settled(t, 2)
	want(t, "invoices", students(s.invoices(t)), []string{"s1"})
	want(t, "notices", students(s.notices(t)), []string{"s1"})
	want(t, "state", s.state(t, s.binary, billAndTell), "running 0")
}

// blueprint-test: R10-7.refused-command-before-a-failing-one
func TestRefusedCommandBeforeAFailingOne(t *testing.T) {
	s := courses(t, noNoticeTwice, cheapInvoices)
	s.book(t, "seat-booked", "s1", 500)
	s.settled(t, 1)
	want(t, "invoices", len(s.invoices(t)), 0)
	want(t, "notices", students(s.notices(t)), []string{"s1"})
	want(t, "state", s.state(t, s.binary, billAndTell), "running 0")
}

// moreFields is the courses model whose booking, invoice and raise-invoice have an open `details`, and raise-invoice
// rules for its values.
var moreFields = []any{
	edit("courses.esdm.yaml", "    channel: { type: string }\n  required: [booking, course, student, price, channel]\n",
		"    channel: { type: string }\n    details: { type: object }\n  required: [booking, course, student, price, channel]\n"),
	edit("courses.esdm.yaml", "    price: { type: number }\n  required: [id, course, student, price]\n---\napiVersion: schema.esdm.io/core/v1\nkind: command\nname: raise-invoice\n",
		"    price: { type: number }\n    details: { type: object }\n  required: [id, course, student, price]\n---\napiVersion: schema.esdm.io/core/v1\nkind: command\nname: raise-invoice\n"),
	edit("courses.esdm.yaml", "    student: { type: string }\n    price: { type: number }\n  required: [course, student, price]\npublishes: [invoice-raised]\n",
		"    student: { type: string, maxLength: 3 }\n    price: { type: number, maximum: 5 }\n    details: { type: object }\n"+
			"    lines: { type: array, items: { type: object, properties: { text: { type: string, enum: [a, b] } } } }\n  required: [course, student, price]\npublishes: [invoice-raised]\n"),
}

// blueprint-test: R10-3.values-are-checked-at-the-door
func TestValuesAreCheckedAtTheDoor(t *testing.T) {
	s := courses(t, "", moreFields...)
	for _, c := range []struct {
		more map[string]any
		path string
	}{
		{map[string]any{}, ""},
		{map[string]any{"price": 6}, `["data","price"]`},
		{map[string]any{"student": "😀😀😀"}, ""},
		{map[string]any{"student": "😀😀😀😀"}, `["data","student"]`},
		{map[string]any{"lines": []any{map[string]any{"text": "a"}, map[string]any{"text": "c"}}}, `["data","lines",1,"text"]`},
	} {
		body := map[string]any{"course": s.course, "student": "s", "price": 5}
		for key, value := range c.more {
			body[key] = value
		}
		got := s.call(t, http.MethodPost, "office/raise-invoice", body)
		if c.path == "" {
			want(t, fmt.Sprint(c.more), got.status, 200)
			continue
		}
		details, _ := got.body.(*pure.Object).At("details").(*pure.Object)
		issues, _ := details.At("issues").([]any)
		var first any
		if len(issues) > 0 {
			first = issues[0].(*pure.Object).At("path")
		}
		want(t, fmt.Sprint(c.more), fmt.Sprintf("%d %v %d %s", got.status, details.At("errorCode"), len(issues), pure.Text(first)),
			fmt.Sprintf("400 INVALID_INPUT 1 %s", c.path))
	}
	want(t, "open-course without a title", s.call(t, http.MethodPost, "enrolment/open-course", map[string]any{"title": "", "seats": 2}).status, 400)
	s.book(t, "seat-booked", "student", 10)
	s.settled(t, 4)
	want(t, "state", s.state(t, s.binary, billAndTell), "running 0")
	var invoices []string
	for _, e := range s.invoices(t) {
		invoices = append(invoices, fmt.Sprint(e.At("student"), " ", pure.Text(e.At("price"))))
	}
	want(t, "invoices", invoices, []string{"s 5", "😀😀😀 5", "student 10"})
}

// blueprint-test: R10-9.stored-open-value-passes-a-policy
func TestStoredOpenValuePassesAPolicy(t *testing.T) {
	s := courses(t, "", moreFields...)
	details := pure.NewObject("$kind", "x", "n", pure.Number(2))
	s.book(t, "seat-booked", "s1", 5, "details", details)
	s.settled(t, 2)
	want(t, "state", s.state(t, s.binary, billAndTell), "running 0")
	var got []string
	for _, e := range s.invoices(t) {
		got = append(got, pure.Text(e.At("details")))
	}
	want(t, "details", got, []string{pure.Text(details)})
}

// libraryInApp runs one test of testdata/library_policies_test.go.txt in the policies of the library app after the edits.
func libraryInApp(t *testing.T, name string, edits ...any) {
	t.Helper()
	needs(t, "ESDM_IT_ESDB_URL", "ESDM_IT_ESDB_TOKEN")
	binary := built(t, "library", "", edits...)
	app := filepath.Dir(binary)
	text, err := os.ReadFile(filepath.Join("testdata", "library_policies_test.go.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "policies", "zz_policies_test.go"), text, 0o644); err != nil {
		t.Fatal(err)
	}
	run := exec.Command("nice", "-n", "19", "go", "test", "-count=1", "-run", "^"+name+"$", "-v", "./policies")
	run.Dir = app
	run.Env = append(os.Environ(), "GOFLAGS=-p=4", "ESDB_URL="+os.Getenv("ESDM_IT_ESDB_URL"), "ESDB_API_TOKEN="+os.Getenv("ESDM_IT_ESDB_TOKEN"))
	out, err := run.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "--- PASS: "+name) {
		t.Fatalf("%s in the app: %v\n%s", name, err, out)
	}
}

const (
	blockMapping = "metadata:\n  annotations:\n    esdm-extensions.io/mapping: '{ id: readerId, reason: \"unpaid fee\" }'\n"
	blockReason  = "    reason: { type: string }\n  required: [id, reason]\npublishes:\n  - reader-blocked"
)

var reasonDefault = edit("members.esdm.yaml", blockReason, strings.Replace(blockReason, "type: string }", "type: string, default: \"unpaid fee\" }", 1))

// blueprint-test: P0005.default-mapping-changes-nothing
func TestDefaultMappingChangesNothing(t *testing.T) {
	for name, mapping := range map[string]string{"none": "", "same names": "metadata:\n  annotations:\n    esdm-extensions.io/mapping: '{ id: id }'\n"} {
		t.Run(name, func(t *testing.T) {
			libraryInApp(t, "TestDefaultMappingChangesNothing", edit("members.esdm.yaml", blockMapping, mapping), reasonDefault)
		})
	}
}

// blueprint-test: P0005.mapped-identity-is-the-target
func TestMappedIdentityIsTheTarget(t *testing.T) { libraryInApp(t, "TestMappedIdentityIsTheTarget") }

// blueprint-test: P0005.omitted-field-is-not-filled-by-name
func TestOmittedFieldIsNotFilledByName(t *testing.T) {
	first := "properties:\n    titleId: { type: string }\n"
	added := "aggregate: copy\ndata:\n  type: object\n  " + strings.Replace(first, "    titleId", "    id: { type: string }\n    titleId", 1)
	add := "io/lifecycle: create\ndata:\n  type: object\n  " + first
	libraryInApp(t, "TestOmittedFieldIsNotFilledByName", edit("circulation.esdm.yaml", added, added+"    isbn: { type: string }\n"),
		edit("circulation.esdm.yaml", add, add+"    id: { type: string }\n    isbn: { type: string }\n"))
}
