// Package query answers the queries of 0008 and the searches of 0009: constraints become MongoDB filter and sort
// documents, which Rows runs against a read store; Memory is such a store in memory.
package query

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/feel"
	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/gates"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

const (
	defaultPageSize    = 50
	defaultMaxPageSize = 200
	// KeyPath is where a stored row keeps its key.
	KeyPath = "_id"
)

// Reserved are the parameter names with a fixed meaning (0008 section 3, 0009 section 3 and 6).
var Reserved = []string{"page", "pageSize", "sort", "q", "near"}

// SortKind tells a field of a sort value from the two values of 0009.
type SortKind int

const (
	ByField SortKind = iota
	ByRelevance
	ByDistance
)

// SortKey is one field of a sort value.
type SortKey struct {
	Kind       SortKind
	Field      string
	Descending bool
	// Text sorts by the sort copy, then by the bytes (0008 section 4).
	Text bool
}

// Plan is what a query compiles to: everything a request needs besides the rows.
type Plan struct {
	Query  string
	IsList bool
	// Key is the column that addresses a row; Columns are all of them in model order.
	Key     string
	Columns []string
	// Schema is `{ properties, required }` of the parameters a request is checked against.
	Schema      *pure.Object
	Constraints []Constraint
	// Orders are the fields of each value of the `sort` enum.
	Orders map[string][]SortKey
	// Lookup is the parameter of the old lookup by key: a one-row query without constraints (0008).
	Lookup string
	// Search is the search index of the read model, nil for a plain query.
	Search *Spec
	Facets []string
}

// Compile reads a query of the model; the gates have judged it already.
func Compile(q *model.Query, rm *model.ReadModel) (*Plan, error) {
	plan := &Plan{Query: q.Name, IsList: q.IsList, Key: rm.Key(), Schema: paramsSchema(q), Orders: map[string][]SortKey{}}
	for _, column := range rm.Columns.Fields {
		plan.Columns = append(plan.Columns, column.Name)
	}
	if sort := q.Parameters.Field("sort"); sort != nil {
		values, _ := sort.Schema.At("enum").([]any)
		for _, raw := range values {
			value, _ := raw.(string)
			plan.Orders[value] = sortKeys(value, rm)
		}
	}
	names := gates.NamesOf(&q.Parameters).With("row", feel.ObjectType(gates.NamesOf(&rm.Columns)))
	for _, rule := range q.Constraints {
		if !rule.Feel {
			continue
		}
		node, err := feel.Parse(rule.Rule)
		if err != nil {
			return nil, fmt.Errorf("%s constraint %s: %w", q.Name, rule.Name, err)
		}
		if found := feel.Check(node, names, feel.WantPredicate); len(found) > 0 {
			return nil, fmt.Errorf("%s constraint %s: %s", q.Name, rule.Name, found[0].Message)
		}
		c := Constraint{Name: rule.Name}
		b := builder{query: q, rm: rm, key: plan.Key, c: &c}
		if c.selector, err = b.selector(node, true); err != nil {
			return nil, fmt.Errorf("%s constraint %s: %w", q.Name, rule.Name, err)
		}
		plan.Constraints = append(plan.Constraints, c)
	}
	if !q.IsList && len(plan.Constraints) == 0 && len(q.Parameters.Fields) > 0 {
		plan.Lookup = q.Parameters.Fields[0].Name
	}
	spec, err := ParseSpec(rm)
	if err != nil {
		return nil, err
	}
	if spec != nil {
		plan.Search = spec
		if facets, ok := q.Annotation(facetsAnnotation); ok {
			plan.Facets = listed(facets)
		}
	}
	return plan, nil
}

// paramsSchema is the schema a request is checked against; a list query always pages.
func paramsSchema(q *model.Query) *pure.Object {
	properties := pure.NewObject()
	var required []any
	for _, field := range q.Parameters.Fields {
		properties.Set(field.Name, pure.Clone(field.Schema))
		if field.Required {
			required = append(required, field.Name)
		}
	}
	if q.IsList {
		if !properties.Has("page") {
			properties.Set("page", pure.NewObject("type", "integer", "minimum", pure.Number(1), "default", pure.Number(1)))
		}
		if !properties.Has("pageSize") {
			properties.Set("pageSize", pure.NewObject("type", "integer", "minimum", pure.Number(1),
				"maximum", pure.Number(defaultMaxPageSize), "default", pure.Number(defaultPageSize)))
		}
		if size := properties.At("pageSize").(*pure.Object); !size.Has("default") {
			size.Set("default", pure.Number(defaultPageSize))
		}
	}
	if required == nil {
		required = []any{}
	}
	return pure.NewObject("properties", properties, "required", required)
}

// isText is a string column that sorts by its sort copy: not a `date` or `date-time`.
func isText(field *model.Field) bool {
	return field != nil && field.JSONType == "string" && field.Format != "date" && field.Format != "date-time"
}

func sortKeys(value string, rm *model.ReadModel) []SortKey {
	var keys []SortKey
	for _, part := range strings.Split(value, ",") {
		name, descending := strings.CutPrefix(strings.TrimSpace(part), "-")
		switch name {
		case "relevance":
			keys = append(keys, SortKey{Kind: ByRelevance})
		case "distance":
			keys = append(keys, SortKey{Kind: ByDistance})
		default:
			keys = append(keys, SortKey{Kind: ByField, Field: name, Descending: descending, Text: isText(rm.Columns.Field(name))})
		}
	}
	return keys
}

// SortedText are the text fields the plan sorts by, whose sort copy the projector keeps under `_sort`.
func (p *Plan) SortedText() []string {
	var out []string
	for _, keys := range p.Orders {
		for _, key := range keys {
			if key.Kind == ByField && key.Text && !slices.Contains(out, key.Field) {
				out = append(out, key.Field)
			}
		}
	}
	slices.Sort(out)
	return out
}

// Order is the sort value a request asks for; without one the list goes by key alone.
func (p *Plan) Order(params *pure.Object) []SortKey {
	value, _ := params.At("sort").(string)
	return p.Orders[value]
}

// SortDocument is the store's sort: each field (a text by its copy first), then the key ascending.
func SortDocument(keys []SortKey) *pure.Object {
	sort := pure.NewObject()
	for _, key := range keys {
		if key.Kind != ByField {
			continue
		}
		direction := pure.Number(1)
		if key.Descending {
			direction = pure.Number(-1)
		}
		if key.Text {
			sort.Set("_sort."+key.Field, direction)
		}
		sort.Set(key.Field, direction)
	}
	sort.Set(KeyPath, pure.Number(1))
	return sort
}

// Paging is the page a list asks for, as its size and the rows before it.
func Paging(params *pure.Object) (size, before int64) {
	number := func(key string, fallback int64) int64 {
		if n, ok := params.At(key).(interface{ Int64() (int64, error) }); ok {
			if v, err := n.Int64(); err == nil {
				return v
			}
		}
		return fallback
	}
	size = number("pageSize", defaultPageSize)
	page := max(number("page", 1), 1)
	if size > 0 && page-1 > (1<<63-1)/size {
		return size, 1<<63 - 1
	}
	return size, (page - 1) * size
}

func listed(text string) []string {
	var out []string
	for _, part := range strings.Split(text, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func wholeNumber(text string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(text))
	return n, err == nil
}
