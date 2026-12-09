package query_test

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/modeltest"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/internal/query"
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"
)

var refusal = []string{"error", "errorCode", "query", "parameter"}

// app is the queries of one example model, compiled.
type app struct {
	model *model.Model
	plans map[string]*query.Plan
}

func load(t *testing.T, example string, edits []any) *app {
	t.Helper()
	m, err := model.Load(filepath.Join(modeltest.Copy(t, example, edits), "model"))
	if err != nil {
		t.Fatal(err)
	}
	a := &app{model: m, plans: map[string]*query.Plan{}}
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

// joined is the parts of a request that are not empty, as its query text.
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

// pageOf is the part of a full order that a page shows.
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

// places are the sort order and the page of every request of a product suite: those of the sample, or all of them.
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

// blueprint-test: V.list
func TestVList(t *testing.T) {
	suite := vectors.Load(t, "list", []string{"query", "rows", "request"}, refusal)
	a := load(t, "0008-query-parameters", nil)
	vectors.Check(t, "list", suite.Cases, func(c vectors.Case) any {
		plan := a.plan(t, vectors.Text(t, c.Input, "query"))
		rows := query.NewMemory(plan, list(t, suite.Data.At(vectors.Text(t, c.Input, "rows"))))
		return asked(t, plan, rows, vectors.Text(t, c.Input, "request"))
	})
}

func listProduct(t *testing.T, sample bool) {
	suite := vectors.Load(t, "list-product", []string{"query", "filter"}, nil)
	directory := object(t, object(t, suite.Data.At("models")).At("directory"))
	a := load(t, vectors.Text(t, directory, "example"), list(t, directory.At("edits")))
	orders, pages := list(t, suite.Data.At("orders")), list(t, suite.Data.At("pages"))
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
	vectors.Check(t, "list-product", requests, func(c vectors.Case) any {
		name := vectors.Text(t, c.Input, "query")
		plan := a.plan(t, name)
		if memory[name] == nil {
			memory[name] = query.NewMemory(plan, list(t, suite.Data.At("rows")))
		}
		return asked(t, plan, memory[name], vectors.Text(t, c.Input, "request"))
	})
}

// withRequest is the input of one request of a product suite.
func withRequest(input *pure.Object, request string) *pure.Object {
	out := pure.Clone(input).(*pure.Object)
	out.Set("request", request)
	return out
}

// blueprint-test: V.list-product-sample
func TestVListProductSample(t *testing.T) { listProduct(t, true) }

// blueprint-test: V.list-product
func TestVListProduct(t *testing.T) { listProduct(t, false) }

// blueprint-test: V.search-cases
func TestVSearchCases(t *testing.T) {
	suite := vectors.Load(t, "search-cases", []string{"query", "rows", "request"}, refusal)
	a := load(t, "0009-search-index", nil)
	vectors.Check(t, "search-cases", suite.Cases, func(c vectors.Case) any {
		plan := a.plan(t, vectors.Text(t, c.Input, "query"))
		rows := query.NewMemory(plan, list(t, suite.Data.At(vectors.Text(t, c.Input, "rows"))))
		return asked(t, plan, rows, vectors.Text(t, c.Input, "request"))
	})
}

func searchProduct(t *testing.T, sample bool) {
	suite := vectors.Load(t, "search", []string{"query", "words", "filter"}, nil)
	data := suite.Data
	of := func(part, name string) []any { return list(t, object(t, data.At(part)).At(name)) }
	a := load(t, "0009-search-index", nil)
	tuned := a.plan(t, "find-companies-tuned")
	if got, want := slices.Sorted(slices.Values(tuned.Columns)), list(t, data.At("tunedFields")); len(got) != len(want) ||
		slices.ContainsFunc(want, func(f any) bool { return !slices.Contains(got, f.(string)) }) {
		t.Fatalf("the tuned read model has %v, the suite says %s", got, pure.Text(want))
	}
	memory := map[string]query.Rows{}
	for _, name := range []string{"find-companies", "find-companies-tuned"} {
		memory[name] = query.NewMemory(a.plan(t, name), list(t, data.At("rows")))
	}
	count := func(c vectors.Case) (int, int) {
		name := vectors.Text(t, c.Input, "query")
		return len(of("orders", name)), len(of("pages", name))
	}
	var requests []vectors.Case
	for _, at := range places(t, suite, sample, count) {
		c := suite.Cases[at[0]]
		name := vectors.Text(t, c.Input, "query")
		order, page := of("orders", name)[at[1]].(string), of("pages", name)[at[2]].(string)
		all := object(t, c.Expect.At("value"))
		ids := pageOf(t, list(t, list(t, all.At("ids"))[at[1]]), page, 15)
		want := pure.NewObject("total", all.At("total"), "ids", ids)
		if facets, ok := all.Get("facets"); ok {
			want.Set("facets", facets)
		}
		near, hasNear := parameter(t, order, "near")
		words, _ := parameter(t, vectors.Text(t, c.Input, "words"), "q")
		if hasNear || len(pure.Words(words)) > 0 {
			hits := make([]any, 0, len(ids))
			for _, id := range ids {
				byID, _ := all.At("matchedIn").(*pure.Object)
				matched, ok := byID.Get(id.(string))
				if !ok {
					matched = []any{}
				}
				hit := pure.NewObject("matchedIn", matched)
				if hasNear {
					hit.Set("distance", object(t, object(t, data.At("distances")).At(near)).At(id.(string)))
				}
				hits = append(hits, hit)
			}
			want.Set("hits", hits)
		}
		request := joined(vectors.Text(t, c.Input, "words"), vectors.Text(t, c.Input, "filter"), order, page)
		requests = append(requests, vectors.Case{ID: c.ID + " " + request, Input: withRequest(c.Input, request), Expect: vectors.Value(want)})
	}
	vectors.Check(t, "search", requests, func(c vectors.Case) any {
		name := vectors.Text(t, c.Input, "query")
		return asked(t, a.plan(t, name), memory[name], vectors.Text(t, c.Input, "request"))
	})
}

// blueprint-test: V.search-sample
func TestVSearchSample(t *testing.T) { searchProduct(t, true) }

// blueprint-test: V.search
func TestVSearch(t *testing.T) { searchProduct(t, false) }
