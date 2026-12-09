package emit

import (
	"math"
	"slices"
	"strconv"

	"github.com/r-sw-eet/esdm-2-golang/internal/feel"
	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// fieldHint is what the guards of an aggregate tell a console about one field (1003): a date picker for a field they
// compare with the clock, a list of the literals they compare it with.
type fieldHint struct {
	field    string
	temporal string
	values   []string
	rules    []string
}

// feelHints are the hints of the aggregate's guards by field, in the order the guards first name them. A guard that
// does not parse is left out: the gates report it.
func feelHints(a *model.Aggregate) map[string]*pure.Object {
	machine := a.StateMachine
	if machine == nil {
		return nil
	}
	var hints []*fieldHint
	entry := func(field string) *fieldHint {
		for _, h := range hints {
			if h.field == field {
				return h
			}
		}
		h := &fieldHint{field: field}
		hints = append(hints, h)
		return h
	}
	add := func(list *[]string, value string) {
		if !slices.Contains(*list, value) {
			*list = append(*list, value)
		}
	}
	literal := func(field string, node feel.Node, rule string) {
		var value string
		switch n := node.(type) {
		case *feel.Str:
			value = n.Value
		case *feel.Num:
			if n.Value == math.Trunc(n.Value) && !math.IsInf(n.Value, 0) {
				value = strconv.FormatInt(int64(n.Value), 10)
			} else {
				value = strconv.FormatFloat(n.Value, 'f', -1, 64)
			}
		case *feel.Bool:
			value = strconv.FormatBool(n.Value)
		default:
			return
		}
		h := entry(field)
		add(&h.values, value)
		add(&h.rules, rule)
	}
	record := func(field, other feel.Node, rule string) {
		id, ok := field.(*feel.Id)
		if !ok {
			return
		}
		if call, ok := other.(*feel.Call); ok {
			h := entry(id.Name)
			h.temporal = "date"
			if call.Func == "now" {
				h.temporal = "datetime"
			}
			add(&h.rules, rule)
			return
		}
		literal(id.Name, other, rule)
	}
	var collect func(node feel.Node, rule string)
	collect = func(node feel.Node, rule string) {
		switch n := node.(type) {
		case *feel.And:
			collect(n.L, rule)
			collect(n.R, rule)
		case *feel.Or:
			collect(n.L, rule)
			collect(n.R, rule)
		case *feel.Not:
			collect(n.E, rule)
		case *feel.Bin:
			record(n.L, n.R, rule)
			record(n.R, n.L, rule)
		case *feel.In:
			if id, ok := n.E.(*feel.Id); ok {
				for _, item := range n.List {
					literal(id.Name, item, rule)
				}
			}
		}
	}
	for _, admit := range machine.Admits {
		if admit.When == "" {
			continue
		}
		if node, err := feel.Parse(admit.When); err == nil {
			collect(node, admit.When)
		}
	}
	out := map[string]*pure.Object{}
	for _, h := range hints {
		var temporal any
		if h.temporal != "" {
			temporal = h.temporal
		}
		out[h.field] = pure.NewObject("temporal", temporal, "values", texts(h.values), "rules", texts(h.rules))
	}
	return out
}
