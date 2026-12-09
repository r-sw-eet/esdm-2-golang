package query

import (
	"errors"
	"fmt"
	"slices"

	"github.com/r-sw-eet/esdm-2-golang/internal/feel"
	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/gates"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// Constraint is one compiled constraint: the parameters it needs and the row fields it names (0008 section 2).
type Constraint struct {
	Name     string
	Params   []string
	Fields   []string
	selector selector
}

// selector gives the filter document of the rows where its rule holds.
type selector interface {
	filter(params *pure.Object) *pure.Object
}

type operand struct {
	param   string
	literal any
}

func (o operand) value(params *pure.Object) any {
	if o.param != "" {
		return pure.Clone(params.At(o.param))
	}
	return o.literal
}

type (
	junction struct {
		all  bool
		l, r selector
	}
	compare struct {
		path, op string
		value    operand
	}
	// oneOf is `list contains(<list parameter>, row.f)`, or the `some` form on a list field: the field equals one of them.
	oneOf struct {
		path   string
		value  operand
		negate bool
		list   bool
	}
	// holds is `list contains(row.f, <parameter>)`: the list field holds the value.
	holds struct {
		path   string
		value  operand
		negate bool
	}
	// given compares a parameter with a literal: every row or none.
	given struct {
		node  feel.Node
		truth bool
	}
	// nothing is an order with null or a boolean, which FEEL never holds.
	nothing struct{}
)

func (j junction) filter(params *pure.Object) *pure.Object {
	op := "$or"
	if j.all {
		op = "$and"
	}
	return pure.NewObject(op, []any{j.l.filter(params), j.r.filter(params)})
}

func (c compare) filter(params *pure.Object) *pure.Object {
	return pure.NewObject(c.path, pure.NewObject(c.op, c.value.value(params)))
}

func (o oneOf) filter(params *pure.Object) *pure.Object {
	if !o.negate {
		return pure.NewObject(o.path, pure.NewObject("$in", o.value.value(params)))
	}
	if o.list {
		return pure.NewObject(o.path, pure.NewObject("$type", "array", "$nin", o.value.value(params)))
	}
	return pure.NewObject(o.path, pure.NewObject("$nin", o.value.value(params)))
}

func (h holds) filter(params *pure.Object) *pure.Object {
	if !h.negate {
		return pure.NewObject(h.path, h.value.value(params))
	}
	return pure.NewObject(h.path, pure.NewObject("$type", "array", "$ne", h.value.value(params)))
}

func (g given) filter(params *pure.Object) *pure.Object {
	value, err := feel.Eval(g.node, func(name string) (feel.Value, bool) {
		v, ok := params.Get(name)
		return gates.Plain(v), ok
	})
	held, isBool := value.(bool)
	return Given(err == nil && isBool && held == g.truth)
}

func (nothing) filter(*pure.Object) *pure.Object { return Given(false) }

// Given is the filter of every row, or of none.
func Given(holds bool) *pure.Object {
	if holds {
		return pure.NewObject()
	}
	return pure.NewObject(KeyPath, pure.NewObject("$exists", false))
}

// builder compiles the FEEL of one constraint.
type builder struct {
	query *model.Query
	rm    *model.ReadModel
	key   string
	c     *Constraint
}

var errNoSelector = errors.New("not a selector of 0008 section 2")

var mongoOps = map[feel.Op]string{feel.OpEq: "$eq", feel.OpNe: "$ne", feel.OpLt: "$lt", feel.OpLe: "$lte", feel.OpGt: "$gt", feel.OpGe: "$gte"}

func flipped(op feel.Op) feel.Op {
	switch op {
	case feel.OpLt:
		return feel.OpGt
	case feel.OpLe:
		return feel.OpGe
	case feel.OpGt:
		return feel.OpLt
	case feel.OpGe:
		return feel.OpLe
	}
	return op
}

func negated(op feel.Op) feel.Op {
	switch op {
	case feel.OpEq:
		return feel.OpNe
	case feel.OpNe:
		return feel.OpEq
	case feel.OpLt:
		return feel.OpGe
	case feel.OpLe:
		return feel.OpGt
	case feel.OpGt:
		return feel.OpLe
	case feel.OpGe:
		return feel.OpLt
	}
	return op
}

// column is the field of `row.<field>`, "" for another node.
func (b *builder) column(node feel.Node) (string, error) {
	p, ok := node.(*feel.Path)
	if !ok {
		return "", nil
	}
	if root, ok := p.Target.(*feel.Id); !ok || root.Name != "row" {
		return "", nil
	}
	if !b.rm.Columns.Has(p.Property) {
		return "", fmt.Errorf("row.%s is not a field of read model %s", p.Property, b.rm.Name)
	}
	if !slices.Contains(b.c.Fields, p.Property) {
		b.c.Fields = append(b.c.Fields, p.Property)
	}
	return p.Property, nil
}

// path is where the store keeps a field; the key is the `_id`.
func (b *builder) path(field string) string {
	if field == b.key {
		return KeyPath
	}
	return field
}

func literal(node feel.Node) (any, bool) {
	switch n := node.(type) {
	case *feel.Str:
		return n.Value, true
	case *feel.Num:
		return pure.Number(n.Value), true
	case *feel.Bool:
		return n.Value, true
	case *feel.Null:
		return nil, true
	}
	return nil, false
}

// operand is a parameter or a literal.
func (b *builder) operand(node feel.Node) (operand, error) {
	if id, ok := node.(*feel.Id); ok {
		if !b.query.Parameters.Has(id.Name) {
			return operand{}, fmt.Errorf("%s is neither row nor a parameter", id.Name)
		}
		if !slices.Contains(b.c.Params, id.Name) {
			b.c.Params = append(b.c.Params, id.Name)
		}
		return operand{param: id.Name}, nil
	}
	if value, ok := literal(node); ok {
		return operand{literal: value}, nil
	}
	return operand{}, errors.New("a comparison needs a parameter or a literal")
}

func (b *builder) param(node feel.Node) (operand, error) {
	if _, ok := node.(*feel.Id); !ok {
		return operand{}, errNoSelector
	}
	return b.operand(node)
}

// selector is the filter of the rows where the rule is truth. A row where it is null is in neither.
func (b *builder) selector(node feel.Node, truth bool) (selector, error) {
	switch n := node.(type) {
	case *feel.And, *feel.Or:
		parts := node.Parts()
		_, isAnd := node.(*feel.And)
		l, err := b.selector(parts[0], truth)
		if err != nil {
			return nil, err
		}
		r, err := b.selector(parts[1], truth)
		if err != nil {
			return nil, err
		}
		return junction{all: isAnd == truth, l: l, r: r}, nil
	case *feel.Not:
		return b.selector(n.E, !truth)
	case *feel.Bin:
		if !n.Op.IsComparison() {
			return nil, errors.New("arithmetic is not part of a selector")
		}
		left, err := b.column(n.L)
		if err != nil {
			return nil, err
		}
		right, err := b.column(n.R)
		if err != nil {
			return nil, err
		}
		field, other, op := left, n.R, n.Op
		switch {
		case left != "" && right != "":
			return nil, errors.New("a comparison needs exactly one row.<field>")
		case left == "" && right == "":
			return b.given(n, truth)
		case right != "":
			field, other, op = right, n.L, flipped(n.Op)
		}
		if !truth {
			op = negated(op)
		}
		value, isLiteral := literal(other)
		_, isBool := value.(bool)
		if op.IsOrder() && isLiteral && (value == nil || isBool) {
			// FEEL orders numbers and texts alone, MongoDB orders null and booleans too.
			if _, err := b.operand(other); err != nil {
				return nil, err
			}
			return nothing{}, nil
		}
		o, err := b.operand(other)
		if err != nil {
			return nil, err
		}
		return compare{path: b.path(field), op: mongoOps[op], value: o}, nil
	case *feel.Call:
		if n.Func != "list contains" || len(n.Args) != 2 {
			return nil, errNoSelector
		}
		if field, err := b.column(n.Args[1]); err != nil || field != "" {
			if err != nil {
				return nil, err
			}
			o, err := b.param(n.Args[0])
			return oneOf{path: b.path(field), value: o, negate: !truth}, err
		}
		field, err := b.column(n.Args[0])
		if err != nil || field == "" {
			return nil, errors.Join(err, errNoSelector)
		}
		o, err := b.param(n.Args[1])
		return holds{path: b.path(field), value: o, negate: !truth}, err
	case *feel.Quant:
		field, err := b.column(n.Collection)
		if err != nil || field == "" || n.Every {
			return nil, errors.Join(err, errNoSelector)
		}
		call, ok := n.Predicate.(*feel.Call)
		if !ok || call.Func != "list contains" || len(call.Args) != 2 {
			return nil, errNoSelector
		}
		if id, ok := call.Args[1].(*feel.Id); !ok || id.Name != n.Variable {
			return nil, errNoSelector
		}
		o, err := b.param(call.Args[0])
		return oneOf{path: b.path(field), value: o, negate: !truth, list: true}, err
	}
	return nil, errNoSelector
}

// given is a comparison of a parameter with a literal.
func (b *builder) given(n *feel.Bin, truth bool) (selector, error) {
	_, leftLiteral := literal(n.L)
	_, rightLiteral := literal(n.R)
	if leftLiteral == rightLiteral {
		return nil, errors.New("a comparison needs one row.<field>, or a parameter and a literal")
	}
	for _, side := range []feel.Node{n.L, n.R} {
		if _, err := b.operand(side); err != nil {
			return nil, err
		}
	}
	return given{node: n, truth: truth}, nil
}

// Present tells whether the request has every parameter a constraint names: else it is skipped (0008 section 2).
func (c *Constraint) Present(params *pure.Object) bool {
	for _, name := range c.Params {
		if !params.Has(name) {
			return false
		}
	}
	return true
}

// Filter is the filter of the applied constraints; with except, of those that do not name that field (a facet
// ignores its own filter).
func (p *Plan) Filter(params *pure.Object, except string) *pure.Object {
	var parts []any
	for i := range p.Constraints {
		c := &p.Constraints[i]
		if !c.Present(params) || except != "" && slices.Contains(c.Fields, except) {
			continue
		}
		parts = append(parts, c.selector.filter(params))
	}
	if p.Lookup != "" {
		if value, ok := params.Get(p.Lookup); ok {
			parts = append(parts, pure.NewObject(KeyPath, pure.Clone(value)))
		}
	}
	switch len(parts) {
	case 0:
		return pure.NewObject()
	case 1:
		return parts[0].(*pure.Object)
	}
	return pure.NewObject("$and", parts)
}

// names reports whether a facet's filter differs from the whole one.
func (p *Plan) names(params *pure.Object, field string) bool {
	for i := range p.Constraints {
		if p.Constraints[i].Present(params) && slices.Contains(p.Constraints[i].Fields, field) {
			return true
		}
	}
	return false
}

// both is the filter of the rows two filters admit.
func both(a, b *pure.Object) *pure.Object {
	switch {
	case a.Len() == 0:
		return b
	case b.Len() == 0:
		return a
	}
	return pure.NewObject("$and", []any{a, b})
}
