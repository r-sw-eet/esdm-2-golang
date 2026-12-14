package mongovectors

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/modeltest"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/internal/query"
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"

	"todo/esdm"
)

var refusal = []string{"error", "errorCode", "query", "parameter"}

// store is one database of the read store for this run, dropped at its end.
func store(t *testing.T) *mongo.Database {
	t.Helper()
	address := os.Getenv("ESDM_IT_MONGO_URL")
	if address == "" {
		t.Skip("ESDM_IT_MONGO_URL is not set: eval \"$(scripts/stores.sh up)\"")
	}
	read, err := esdm.OpenReadStore(address, fmt.Sprintf("vectors_%d", os.Getpid()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = read.DB.Drop(context.Background())
		read.Close()
	})
	return read.DB
}

func toApp(t *testing.T, value *pure.Object) *esdm.Object {
	parsed, err := esdm.ParseJSON([]byte(pure.Text(value)))
	if err != nil {
		t.Fatal(err)
	}
	return parsed.(*esdm.Object)
}

func fromApp(value *esdm.Object) *pure.Object {
	parsed, err := pure.ParseJSON([]byte(esdm.Text(value)))
	if err != nil {
		panic(err)
	}
	return parsed.(*pure.Object)
}

func fromAppAll(docs []*esdm.Object) []*pure.Object {
	out := make([]*pure.Object, len(docs))
	for i, doc := range docs {
		out[i] = fromApp(doc)
	}
	return out
}

// adapter is the app's rows of one collection, behind the Rows of internal/query: every document goes over as JSON.
type adapter struct {
	t    *testing.T
	rows esdm.MongoRows
}

func (a adapter) Page(filter, sort *pure.Object, size, before int64) ([]*pure.Object, int64, error) {
	docs, total, err := a.rows.Page(toApp(a.t, filter), toApp(a.t, sort), size, before)
	return fromAppAll(docs), total, err
}

func (a adapter) Find(filter *pure.Object) ([]*pure.Object, error) {
	docs, err := a.rows.Find(toApp(a.t, filter))
	return fromAppAll(docs), err
}

func (a adapter) Vocabulary() (map[string]bool, error) {
	return a.rows.Vocabulary()
}

func (a adapter) Distinct(path string) (map[string]bool, error) {
	return a.rows.Distinct(path)
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9_]`)

// filled are the collections of this run, by the rows they hold as one plan stores them.
type filled struct {
	t    *testing.T
	db   *mongo.Database
	done map[string]query.Rows
}

func (f *filled) rows(plan *query.Plan, name string, rows []any) query.Rows {
	key := name + "_" + plan.Query
	if found, ok := f.done[key]; ok {
		return found
	}
	collection := f.db.Collection("rm_" + unsafeName.ReplaceAllString(key, "_"))
	var docs []any
	for _, raw := range rows {
		if row, ok := raw.(*pure.Object); ok {
			docs = append(docs, esdm.Doc(toApp(f.t, plan.Stored(row))))
		}
	}
	if len(docs) > 0 {
		if _, err := collection.InsertMany(context.Background(), docs); err != nil {
			f.t.Fatal(err)
		}
	}
	found := adapter{t: f.t, rows: esdm.MongoRows{Ctx: context.Background(), Collection: collection}}
	f.done[key] = found
	return found
}

// app is the queries of one example model, compiled.
type app struct {
	plans map[string]*query.Plan
}

func load(t *testing.T, example string, edits []any) *app {
	t.Helper()
	m, err := model.Load(filepath.Join(modeltest.Copy(t, example, edits), "model"))
	if err != nil {
		t.Fatal(err)
	}
	a := &app{plans: map[string]*query.Plan{}}
	for i := range m.BoundedContexts {
		c := &m.BoundedContexts[i]
		for j := range c.Queries {
			q := &c.Queries[j]
			plan, err := query.Compile(q, c.ReadModel(q.ReadModel))
			if err != nil {
				t.Fatal(err)
			}
			a.plans[q.Name] = plan
		}
	}
	return a
}

func (a *app) plan(t *testing.T, name string) *query.Plan {
	t.Helper()
	plan, ok := a.plans[name]
	if !ok {
		t.Fatalf("no query %s", name)
	}
	return plan
}

// asked is the answer as the vectors write it: the ids of the items, or the refusal.
func asked(t *testing.T, plan *query.Plan, rows query.Rows, request string) *pure.Object {
	t.Helper()
	answer, err := query.Run(plan, rows, request)
	var refused *pure.APIError
	if errors.As(err, &refused) {
		return pure.NewObject("error", refused.Kind, "errorCode", refused.Details.At("errorCode"),
			"query", refused.Details.At("query"), "parameter", refused.Details.At("parameter"))
	}
	if err != nil {
		t.Fatal(err)
	}
	items, _ := answer.At("items").([]any)
	ids := make([]any, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.(*pure.Object).At("id"))
	}
	answer.Delete("items")
	answer.Set("ids", ids)
	return vectors.Value(answer)
}

// differs runs every case on MongoDB and in memory and tells each case where the two answers are not the same.
func differs(t *testing.T, name string, cases []vectors.Case, onMongo, inMemory func(vectors.Case) any) {
	t.Helper()
	apart := 0
	for _, c := range cases {
		if a, b := onMongo(c), inMemory(c); !pure.Same(a, b) {
			apart++
			if apart <= 20 {
				t.Errorf("%s/%s: MongoDB %s, in memory %s", name, c.ID, pure.Text(a), pure.Text(b))
			}
		}
	}
	t.Logf("%s: %d cases on MongoDB and in memory, %d apart", name, len(cases), apart)
}

func list(t *testing.T, value any) []any {
	t.Helper()
	items, ok := value.([]any)
	if !ok {
		t.Fatalf("no list: %s", pure.Text(value))
	}
	return items
}

func object(t *testing.T, value any) *pure.Object {
	t.Helper()
	o, ok := value.(*pure.Object)
	if !ok {
		t.Fatalf("no object: %s", pure.Text(value))
	}
	return o
}

func joined(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), "&")
}

func parameter(t *testing.T, request, name string) (string, bool) {
	t.Helper()
	values, err := url.ParseQuery(request)
	if err != nil {
		t.Fatal(err)
	}
	value, ok := values[name]
	if !ok {
		return "", false
	}
	return value[0], true
}

func pageOf(t *testing.T, ids []any, page string, size int) []any {
	t.Helper()
	number := func(name string, fallback int) int {
		text, ok := parameter(t, page, name)
		if !ok {
			return fallback
		}
		n, err := strconv.Atoi(text)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	at, size := (number("page", 1)-1)*number("pageSize", size), number("pageSize", size)
	if at >= len(ids) {
		return []any{}
	}
	return ids[at:min(len(ids), at+size)]
}

func places(t *testing.T, suite vectors.Suite, sample bool, count func(vectors.Case) (int, int)) [][3]int {
	t.Helper()
	var out [][3]int
	if sample {
		for _, raw := range list(t, suite.Data.At("sample")) {
			s := object(t, raw)
			at := slices.IndexFunc(suite.Cases, func(c vectors.Case) bool { return c.ID == s.At("case") })
			if at < 0 {
				t.Fatalf("no case %s", pure.Text(s.At("case")))
			}
			out = append(out, [3]int{at, int(vectors.Int(t, s, "order")), int(vectors.Int(t, s, "page"))})
		}
		return out
	}
	for i, c := range suite.Cases {
		orders, pages := count(c)
		for o := range orders {
			for p := range pages {
				out = append(out, [3]int{i, o, p})
			}
		}
	}
	return out
}

func withRequest(input *pure.Object, request string) *pure.Object {
	out := pure.Clone(input).(*pure.Object)
	out.Set("request", request)
	return out
}

// simple runs a suite whose cases name their query, their rows and their request.
func simple(t *testing.T, suiteName, example string) {
	suite := vectors.Load(t, suiteName, []string{"query", "rows", "request"}, refusal)
	a := load(t, example, nil)
	rows := &filled{t: t, db: store(t), done: map[string]query.Rows{}}
	onMongo := func(c vectors.Case) any {
		plan := a.plan(t, vectors.Text(t, c.Input, "query"))
		name := vectors.Text(t, c.Input, "rows")
		return asked(t, plan, rows.rows(plan, name, list(t, suite.Data.At(name))), vectors.Text(t, c.Input, "request"))
	}
	inMemory := func(c vectors.Case) any {
		plan := a.plan(t, vectors.Text(t, c.Input, "query"))
		memory := query.NewMemory(plan, list(t, suite.Data.At(vectors.Text(t, c.Input, "rows"))))
		return asked(t, plan, memory, vectors.Text(t, c.Input, "request"))
	}
	vectors.Check(t, suiteName, suite.Cases, onMongo)
	differs(t, suiteName, suite.Cases, onMongo, inMemory)
}

// blueprint-test: V.list
func TestVListOnMongo(t *testing.T) { simple(t, "list", "0008-query-parameters") }

// blueprint-test: V.search-cases
func TestVSearchCasesOnMongo(t *testing.T) { simple(t, "search-cases", "0009-search-index") }

func listProduct(t *testing.T, sample bool) {
	suite := vectors.Load(t, "list-product", []string{"query", "filter"}, nil)
	directory := object(t, object(t, suite.Data.At("models")).At("directory"))
	a := load(t, vectors.Text(t, directory, "example"), list(t, directory.At("edits")))
	orders, pages := list(t, suite.Data.At("orders")), list(t, suite.Data.At("pages"))
	rows := &filled{t: t, db: store(t), done: map[string]query.Rows{}}
	memory := map[string]query.Rows{}
	var requests []vectors.Case
	for _, at := range places(t, suite, sample, func(vectors.Case) (int, int) { return len(orders), len(pages) }) {
		c := suite.Cases[at[0]]
		page := pages[at[2]].(string)
		request := joined(vectors.Text(t, c.Input, "filter"), orders[at[1]].(string), page)
		all := object(t, c.Expect.At("value"))
		want := pure.NewObject("total", all.At("total"), "ids", pageOf(t, list(t, list(t, all.At("ids"))[at[1]]), page, 10))
		requests = append(requests, vectors.Case{ID: fmt.Sprintf("%s %s", c.ID, request), Input: withRequest(c.Input, request), Expect: vectors.Value(want)})
	}
	onMongo := func(c vectors.Case) any {
		plan := a.plan(t, vectors.Text(t, c.Input, "query"))
		return asked(t, plan, rows.rows(plan, "rows", list(t, suite.Data.At("rows"))), vectors.Text(t, c.Input, "request"))
	}
	inMemory := func(c vectors.Case) any {
		name := vectors.Text(t, c.Input, "query")
		plan := a.plan(t, name)
		if memory[name] == nil {
			memory[name] = query.NewMemory(plan, list(t, suite.Data.At("rows")))
		}
		return asked(t, plan, memory[name], vectors.Text(t, c.Input, "request"))
	}
	vectors.Check(t, "list-product", requests, onMongo)
	differs(t, "list-product", requests, onMongo, inMemory)
}

// blueprint-test: V.list-product-sample
func TestVListProductSampleOnMongo(t *testing.T) { listProduct(t, true) }

// blueprint-test: V.list-product
func TestVListProductOnMongo(t *testing.T) {
	if os.Getenv("ESDM_FULL") == "" {
		t.Skip("the full tier: set ESDM_FULL=1")
	}
	listProduct(t, false)
}

// The blueprint of the spec copy pinned by scripts/spec-pin.sh beside the repository, three folders above this module.
func TestMain(m *testing.M) {
	if os.Getenv("FAMILY_DIR") == "" {
		if here, err := os.Getwd(); err == nil {
			_ = os.Setenv("FAMILY_DIR", filepath.Join(here, "..", "..", "..", "..", "esdm-extensions-pin", "v0.3.1", "esdm-extensions", "blueprint"))
		}
	}
	os.Exit(m.Run())
}
