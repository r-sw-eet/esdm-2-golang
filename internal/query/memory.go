package query

import (
	"cmp"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// Rows is the read store of one read model: the filter and sort documents of a plan run there.
type Rows interface {
	// Page is the rows of one page in sort order, and how many rows the filter admits across all pages.
	Page(filter, sort *pure.Object, size, before int64) ([]*pure.Object, int64, error)
	// Find is every row the filter admits, whole.
	Find(filter *pure.Object) ([]*pure.Object, error)
	// Vocabulary is every word the rows hold, first and second spellings alike.
	Vocabulary() (map[string]bool, error)
	// Distinct are the texts at a path over all rows, the items of a list each on its own.
	Distinct(path string) (map[string]bool, error)
}

// Stored is a row as the projector writes it: the key as `_id`, the columns, the sort copies and the words.
func (p *Plan) Stored(row *pure.Object) *pure.Object {
	doc := pure.NewObject(KeyPath, pure.Clone(row.At(p.Key)))
	for _, column := range p.Columns {
		if value, ok := row.Get(column); ok {
			doc.Set(column, pure.Clone(value))
		}
	}
	copies := pure.NewObject()
	for _, field := range p.SortedText() {
		text, _ := row.At(field).(string)
		copies.Set(field, pure.SortCopy(text))
	}
	doc.Set("_sort", copies)
	if p.Search != nil {
		words, second := p.Search.Index(row)
		doc.Set("_words", words)
		doc.Set("_second", second)
	}
	return doc
}

// Memory is a read store in memory that answers filter and sort documents as MongoDB does.
type Memory struct {
	docs []*pure.Object
}

// NewMemory holds the rows as the plan's read model stores them.
func NewMemory(plan *Plan, rows []any) *Memory {
	m := &Memory{}
	for _, raw := range rows {
		if row, ok := raw.(*pure.Object); ok {
			m.docs = append(m.docs, plan.Stored(row))
		}
	}
	return m
}

// Page implements Rows.
func (m *Memory) Page(filter, sort *pure.Object, size, before int64) ([]*pure.Object, int64, error) {
	found, _ := m.Find(filter)
	slices.SortStableFunc(found, func(a, b *pure.Object) int { return compareBySort(a, b, sort) })
	total := int64(len(found))
	if before >= total {
		return nil, total, nil
	}
	return found[before:min(total, before+size)], total, nil
}

// Find implements Rows.
func (m *Memory) Find(filter *pure.Object) ([]*pure.Object, error) {
	var out []*pure.Object
	for _, doc := range m.docs {
		if Matches(doc, filter) {
			out = append(out, doc)
		}
	}
	return out, nil
}

// Vocabulary implements Rows.
func (m *Memory) Vocabulary() (map[string]bool, error) {
	out := map[string]bool{}
	for _, doc := range m.docs {
		for _, part := range []string{"_words", "_second"} {
			lists, _ := doc.At(part).(*pure.Object)
			for _, field := range lists.Keys() {
				for _, word := range textsOf(lists.At(field)) {
					out[word] = true
				}
			}
		}
	}
	return out, nil
}

// Distinct implements Rows.
func (m *Memory) Distinct(path string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, doc := range m.docs {
		if value, ok := resolve(doc, path); ok {
			for _, text := range textsOf(value) {
				out[text] = true
			}
		}
	}
	return out, nil
}

func resolve(doc *pure.Object, path string) (any, bool) {
	var at any = doc
	for _, step := range strings.Split(path, ".") {
		o, ok := at.(*pure.Object)
		if !ok {
			return nil, false
		}
		if at, ok = o.Get(step); !ok {
			return nil, false
		}
	}
	return at, true
}

// Matches tells whether a stored row passes a filter document, in the subset of MongoDB's query language the plans
// write: `$and`, `$or`, equality, `$eq`, `$ne`, the orders, `$in`, `$nin`, `$type: "array"` and `$exists`.
func Matches(doc, filter *pure.Object) bool {
	for _, key := range filter.Keys() {
		condition := filter.At(key)
		switch key {
		case "$and", "$or":
			list, _ := condition.([]any)
			some := false
			for _, part := range list {
				sub, _ := part.(*pure.Object)
				held := Matches(doc, sub)
				if key == "$and" && !held {
					return false
				}
				some = some || held
			}
			if key == "$or" && !some {
				return false
			}
			continue
		}
		value, present := resolve(doc, key)
		if !holdsCondition(value, present, condition) {
			return false
		}
	}
	return true
}

func isOperators(condition any) bool {
	o, ok := condition.(*pure.Object)
	return ok && o.Len() > 0 && strings.HasPrefix(o.Keys()[0], "$")
}

func holdsCondition(value any, present bool, condition any) bool {
	if !isOperators(condition) {
		return equals(value, present, condition)
	}
	ops := condition.(*pure.Object)
	for _, op := range ops.Keys() {
		arg := ops.At(op)
		var held bool
		switch op {
		case "$eq":
			held = equals(value, present, arg)
		case "$ne":
			held = !equals(value, present, arg)
		case "$lt", "$lte", "$gt", "$gte":
			held = ordered(value, present, op, arg)
		case "$in", "$nin":
			list, _ := arg.([]any)
			held = slices.ContainsFunc(list, func(one any) bool { return equals(value, present, one) }) == (op == "$in")
		case "$type":
			_, isList := value.([]any)
			held = arg == "array" && present && isList
		case "$exists":
			held = present == (arg == true)
		default:
			return false
		}
		if !held {
			return false
		}
	}
	return true
}

// equals is MongoDB's equality: null also matches a missing field, and a list matches when one item does.
func equals(value any, present bool, want any) bool {
	if want == nil && (!present || value == nil) {
		return true
	}
	if !present {
		return false
	}
	if same(value, want) {
		return true
	}
	if list, ok := value.([]any); ok {
		return slices.ContainsFunc(list, func(item any) bool { return same(item, want) })
	}
	return false
}

func ordered(value any, present bool, op string, want any) bool {
	if !present {
		return false
	}
	if list, ok := value.([]any); ok {
		return slices.ContainsFunc(list, func(item any) bool { return ordered(item, true, op, want) })
	}
	if rank(value) != rank(want) || value == nil {
		return false
	}
	c := compareValues(value, want)
	switch op {
	case "$lt":
		return c < 0
	case "$lte":
		return c <= 0
	case "$gt":
		return c > 0
	}
	return c >= 0
}

func same(a, b any) bool {
	if rank(a) != rank(b) {
		return false
	}
	return compareValues(a, b) == 0
}

func float(value any) float64 {
	switch v := value.(type) {
	case json.Number:
		f, _ := strconv.ParseFloat(string(v), 64)
		return f
	case float64:
		return v
	case int:
		return float64(v)
	case int64:
		return float64(v)
	}
	return 0
}

// rank is the place of a type in MongoDB's order of types.
func rank(value any) int {
	switch value.(type) {
	case nil:
		return 1
	case json.Number, float64, int, int64:
		return 2
	case string:
		return 3
	case *pure.Object:
		return 4
	case []any:
		return 5
	case bool:
		return 8
	}
	return 9
}

// compareValues orders two values of MongoDB without a collation: strings by their bytes.
func compareValues(a, b any) int {
	if c := cmp.Compare(rank(a), rank(b)); c != 0 {
		return c
	}
	switch x := a.(type) {
	case string:
		return strings.Compare(x, b.(string))
	case bool:
		y := b.(bool)
		switch {
		case x == y:
			return 0
		case !x:
			return -1
		}
		return 1
	case []any:
		y := b.([]any)
		for i := 0; i < len(x) && i < len(y); i++ {
			if c := compareValues(x[i], y[i]); c != 0 {
				return c
			}
		}
		return cmp.Compare(len(x), len(y))
	case *pure.Object:
		return strings.Compare(pure.Text(x), pure.Text(b))
	case nil:
		return 0
	}
	return cmp.Compare(float(a), float(b))
}

func compareBySort(a, b, sort *pure.Object) int {
	for _, path := range sort.Keys() {
		x, _ := resolve(a, path)
		y, _ := resolve(b, path)
		c := compareValues(x, y)
		if float(sort.At(path)) < 0 {
			c = -c
		}
		if c != 0 {
			return c
		}
	}
	return 0
}
