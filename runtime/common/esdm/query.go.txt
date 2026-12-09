package esdm

import (
	"context"
	"log/slog"
	"net/http"

	"go.mongodb.org/mongo-driver/v2/mongo"
)

const (
	// keyPath is where a stored row keeps its key.
	keyPath         = "_id"
	defaultPageSize = 50
)

// Rows is the read store of one read model as a query sees it: the filter and sort documents of a query run there.
type Rows interface {
	// Page is the rows of one page in sort order, and how many rows the filter admits across all pages.
	Page(filter, sort *Object, size, before int64) ([]*Object, int64, error)
	// Find is every row the filter admits, whole.
	Find(filter *Object) ([]*Object, error)
	// Vocabulary is every word the rows hold, first and second spellings alike.
	Vocabulary() (map[string]bool, error)
	// Distinct are the texts at a path over all rows, the items of a list each on its own.
	Distinct(path string) (map[string]bool, error)
}

// Filter is one constraint that applies when its parameters are present: the row fields its rule names, and its filter
// document.
type Filter struct {
	Fields []string
	Filter *Object
}

// Present tells whether a constraint applies: every parameter it names is present (0008 section 2).
func Present(params *Object, names ...string) bool {
	for _, name := range names {
		if !params.Has(name) {
			return false
		}
	}
	return true
}

// Combined is every filter, or every filter but those that name `except` (a facet ignores its own filter).
func Combined(filters []Filter, except string) *Object {
	var parts []any
	for _, f := range filters {
		if except != "" && containsText(f.Fields, except) {
			continue
		}
		parts = append(parts, f.Filter)
	}
	switch len(parts) {
	case 0:
		return NewObject()
	case 1:
		return parts[0].(*Object)
	}
	return NewObject("$and", parts)
}

func containsText(list []string, text string) bool {
	for _, one := range list {
		if one == text {
			return true
		}
	}
	return false
}

// SortField is one field of an order and its direction, 1 or -1.
type SortField struct {
	Field     string
	Direction int64
}

// Order is the sort document: each field in turn, then the key ascending.
func Order(fields ...SortField) *Object {
	sort := NewObject()
	for _, f := range fields {
		sort.Set(f.Field, Number(f.Direction))
	}
	sort.Set(keyPath, Number(1))
	return sort
}

// Paging is the page a list asks for, as its size and the rows before it.
func Paging(params *Object) (size, before int64) {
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

// QueryModel is a query's read model in the store.
func QueryModel(ctx context.Context, db *mongo.Database, model *ReadModel) MongoRows {
	return MongoRows{Ctx: ctx, Collection: model.Rows(db)}
}

// RunList is M14 `run` of a list query: one page in sort order, and how many rows match across all pages.
func RunList(rows Rows, columns []string, filters []Filter, sort *Object, params *Object) (*Object, *APIError) {
	size, before := Paging(params)
	return answer(rows, columns, filters, sort, size, before)
}

// One is a one-row query: the first match in key order, or none, never 404 (0008 section 5). Its total says whether
// the key is ambiguous.
func One(rows Rows, columns []string, filters []Filter) (*Object, *APIError) {
	return answer(rows, columns, filters, Order(), 1, 0)
}

func answer(rows Rows, columns []string, filters []Filter, sort *Object, size, before int64) (*Object, *APIError) {
	found, total, err := rows.Page(Combined(filters, ""), sort, size, before)
	if err != nil {
		return nil, ReadModelError(err)
	}
	items := make([]any, 0, len(found))
	for _, row := range found {
		items = append(items, Shown(columns, row))
	}
	return NewObject("items", items, "total", Number(total)), nil
}

// Shown is a stored row as an answer shows it: the columns in model order, null where the row has none.
func Shown(columns []string, row *Object) *Object {
	out := NewObject()
	for _, column := range columns {
		out.Set(column, row.At(column))
	}
	return out
}

// Given is what a comparison of a parameter with a literal leaves: every row, or none (0008 section 2).
func Given(holds bool) *Object {
	if holds {
		return NewObject()
	}
	return NewObject(keyPath, NewObject("$exists", false))
}

// ReadModelError is the answer to a read model that failed: an outage is 503, anything else 500.
func ReadModelError(err error) *APIError {
	slog.Error("read model request failed", "error", err)
	failure := Classify(err)
	answer := Unavailable("read model unavailable", failure.IsTransient())
	answer.Cause = Chain(err)
	return answer
}

// QueryRoute is the door of one query: the raw parameters of the request, then the handler's answer, routed.
func QueryRoute(messageType string, answer func(ctx context.Context, raw string) (*Object, *APIError)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		found, refused := Routed(r.Context(), "queryRouter", messageType, CorrelationId(r), func(ctx context.Context) (*Object, *APIError) {
			return answer(ctx, r.URL.RawQuery)
		})
		if refused != nil {
			refused.WriteHTTP(w)
			return
		}
		WriteJSON(w, found)
	}
}
