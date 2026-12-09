package emit

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/feel"
	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/internal/query"
	"github.com/r-sw-eet/esdm-2-golang/runtime"
)

// The query parameters (0008) and the search index (0009): a FEEL constraint becomes Go code that builds its Mongo
// filter from the request, a `sort` value a sort document, or on a search index the sort keys of the runtime.

// compiled is one constraint as code: the parameters it needs, the row fields it names, the filter expression over p.
type compiled struct {
	name, filter   string
	params, fields []string
}

var errNoSelector = errors.New("not a selector of 0008 section 2")

var mongoOps = map[feel.Op]string{feel.OpEq: "$eq", feel.OpNe: "$ne", feel.OpLt: "$lt", feel.OpLe: "$lte", feel.OpGt: "$gt", feel.OpGe: "$gte"}

func flippedOp(op feel.Op) feel.Op {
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

func negatedOp(op feel.Op) feel.Op {
	return map[feel.Op]feel.Op{feel.OpEq: feel.OpNe, feel.OpNe: feel.OpEq, feel.OpLt: feel.OpGe, feel.OpLe: feel.OpGt, feel.OpGt: feel.OpLe, feel.OpGe: feel.OpLt}[op]
}

// selectorCompiler compiles the FEEL of one constraint of a query over its read model.
type selectorCompiler struct {
	q  *model.Query
	rm *model.ReadModel
	c  *compiled
}

// column is the field of `row.<field>`, "" for another node.
func (s *selectorCompiler) column(node feel.Node) (string, error) {
	p, ok := node.(*feel.Path)
	if !ok {
		return "", nil
	}
	if root, ok := p.Target.(*feel.Id); !ok || root.Name != "row" {
		return "", nil
	}
	if !s.rm.Columns.Has(p.Property) {
		return "", fmt.Errorf("row.%s is not a field of read model %s", p.Property, s.rm.Name)
	}
	if !slices.Contains(s.c.fields, p.Property) {
		s.c.fields = append(s.c.fields, p.Property)
	}
	return p.Property, nil
}

// stored is where the store keeps a field; the key column is the `_id`, which has the index.
func (s *selectorCompiler) stored(field string) string {
	if field == s.rm.Key() {
		return "_id"
	}
	return key(field)
}

func feelLiteral(node feel.Node) (any, bool) {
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

// operand is a parameter (`p.At("name")`) or a literal, as Go code.
func (s *selectorCompiler) operand(node feel.Node) (string, error) {
	if id, ok := node.(*feel.Id); ok {
		if !s.q.Parameters.Has(id.Name) {
			return "", fmt.Errorf("%s is neither row nor a parameter", id.Name)
		}
		if !slices.Contains(s.c.params, id.Name) {
			s.c.params = append(s.c.params, id.Name)
		}
		return fmt.Sprintf("p.At(%q)", id.Name), nil
	}
	if value, ok := feelLiteral(node); ok {
		return literal(value), nil
	}
	return "", errors.New("a comparison needs a parameter or a literal")
}

func (s *selectorCompiler) param(node feel.Node) (string, error) {
	if _, ok := node.(*feel.Id); !ok {
		return "", errNoSelector
	}
	return s.operand(node)
}

func filterOn(path, condition string) string {
	return fmt.Sprintf("esdm.NewObject(%q, %s)", path, condition)
}

// selector is the filter of the rows where the rule is truth, as Go code. A row where it is null is in neither.
func (s *selectorCompiler) selector(node feel.Node, truth bool) (string, error) {
	switch n := node.(type) {
	case *feel.And, *feel.Or:
		parts := node.Parts()
		_, isAnd := node.(*feel.And)
		l, err := s.selector(parts[0], truth)
		if err != nil {
			return "", err
		}
		r, err := s.selector(parts[1], truth)
		if err != nil {
			return "", err
		}
		op := "$or"
		if isAnd == truth {
			op = "$and"
		}
		return fmt.Sprintf("esdm.NewObject(%q, []any{%s, %s})", op, l, r), nil
	case *feel.Not:
		return s.selector(n.E, !truth)
	case *feel.Bin:
		if !n.Op.IsComparison() {
			return "", errors.New("arithmetic is not part of a selector")
		}
		left, err := s.column(n.L)
		if err != nil {
			return "", err
		}
		right, err := s.column(n.R)
		if err != nil {
			return "", err
		}
		field, other, op := left, n.R, n.Op
		switch {
		case left != "" && right != "":
			return "", errors.New("a comparison needs exactly one row.<field>")
		case left == "" && right == "":
			return s.given(n, truth)
		case right != "":
			field, other, op = right, n.L, flippedOp(n.Op)
		}
		if !truth {
			op = negatedOp(op)
		}
		value, isLiteral := feelLiteral(other)
		_, isBool := value.(bool)
		if op.IsOrder() && isLiteral && (value == nil || isBool) {
			// FEEL orders numbers and texts alone, MongoDB orders null and booleans too.
			return "esdm.Given(false)", nil
		}
		code, err := s.operand(other)
		if err != nil {
			return "", err
		}
		return filterOn(s.stored(field), fmt.Sprintf("esdm.NewObject(%q, %s)", mongoOps[op], code)), nil
	case *feel.Call:
		if n.Func != "list contains" || len(n.Args) != 2 {
			return "", errNoSelector
		}
		if field, err := s.column(n.Args[1]); err != nil || field != "" {
			if err != nil {
				return "", err
			}
			code, err := s.param(n.Args[0])
			if !truth {
				return filterOn(s.stored(field), fmt.Sprintf("esdm.NewObject(\"$nin\", %s)", code)), err
			}
			return filterOn(s.stored(field), fmt.Sprintf("esdm.NewObject(\"$in\", %s)", code)), err
		}
		field, err := s.column(n.Args[0])
		if err != nil || field == "" {
			return "", errors.Join(err, errNoSelector)
		}
		code, err := s.param(n.Args[1])
		if !truth {
			return filterOn(s.stored(field), fmt.Sprintf("esdm.NewObject(\"$type\", \"array\", \"$ne\", %s)", code)), err
		}
		return filterOn(s.stored(field), code), err
	case *feel.Quant:
		field, err := s.column(n.Collection)
		if err != nil || field == "" || n.Every {
			return "", errors.Join(err, errNoSelector)
		}
		call, ok := n.Predicate.(*feel.Call)
		if !ok || call.Func != "list contains" || len(call.Args) != 2 {
			return "", errNoSelector
		}
		if id, ok := call.Args[1].(*feel.Id); !ok || id.Name != n.Variable {
			return "", errNoSelector
		}
		code, err := s.param(call.Args[0])
		if !truth {
			return filterOn(s.stored(field), fmt.Sprintf("esdm.NewObject(\"$type\", \"array\", \"$nin\", %s)", code)), err
		}
		return filterOn(s.stored(field), fmt.Sprintf("esdm.NewObject(\"$in\", %s)", code)), err
	}
	return "", errNoSelector
}

// given is a comparison of a parameter with a literal: it leaves every row or none.
func (s *selectorCompiler) given(n *feel.Bin, truth bool) (string, error) {
	_, leftLiteral := feelLiteral(n.L)
	_, rightLiteral := feelLiteral(n.R)
	if leftLiteral == rightLiteral {
		return "", errors.New("a comparison needs one row.<field>, or a parameter and a literal")
	}
	l, err := s.operand(n.L)
	if err != nil {
		return "", err
	}
	r, err := s.operand(n.R)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("esdm.Given(esdm.FeelHolds(%q, %s, %s) == %t)", n.Op.String(), l, r, truth), nil
}

// constraintsOf compiles the FEEL constraints of a query (0008 section 2); a one-row query without any looks up the
// row its first parameter names, as before 0008.
func constraintsOf(q *model.Query, rm *model.ReadModel) ([]compiled, error) {
	var out []compiled
	for _, rule := range q.Constraints {
		if !rule.Feel {
			continue
		}
		node, err := feel.Parse(rule.Rule)
		if err != nil {
			return nil, fmt.Errorf("query %s constraint %s: %w", q.Name, rule.Name, err)
		}
		c := compiled{name: rule.Name}
		s := selectorCompiler{q: q, rm: rm, c: &c}
		if c.filter, err = s.selector(node, true); err != nil {
			return nil, fmt.Errorf("query %s constraint %s: %w", q.Name, rule.Name, err)
		}
		out = append(out, c)
	}
	if len(out) == 0 && !q.IsList {
		for _, f := range q.Parameters.Fields {
			if !slices.Contains(query.Reserved, f.Name) {
				out = append(out, compiled{name: "key lookup by " + f.Name, params: []string{f.Name},
					filter: fmt.Sprintf("esdm.NewObject(\"_id\", p.At(%q))", f.Name)})
				break
			}
		}
	}
	return out, nil
}

// sortValues are the values of the `sort` enum of a query in model order, each with its keys.
func sortValues(q *model.Query, rm *model.ReadModel) ([]string, map[string][]query.SortKey) {
	plan, err := query.Compile(q, rm)
	if err != nil || plan == nil {
		return nil, nil
	}
	var values []string
	if sort := q.Parameters.Field("sort"); sort != nil {
		enum, _ := sort.Schema.At("enum").([]any)
		for _, raw := range enum {
			if value, ok := raw.(string); ok && !slices.Contains(values, value) {
				values = append(values, value)
			}
		}
	}
	return values, plan.Orders
}

// sortedText are the text fields some query of the context sorts a read model by: the projector keeps their sort copy.
func (c *contextPlan) sortedText(rm *model.ReadModel) []string {
	var out []string
	for i := range c.context.Queries {
		q := &c.context.Queries[i]
		if q.ReadModel != rm.Name {
			continue
		}
		_, orders := sortValues(q, rm)
		for _, keys := range orders {
			for _, k := range keys {
				if k.Kind == query.ByField && k.Text && !slices.Contains(out, key(k.Field)) {
					out = append(out, key(k.Field))
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

// searchSpec is the search index of a read model, nil for a plain one.
func searchSpec(rm *model.ReadModel) *query.Spec {
	spec, err := query.ParseSpec(rm)
	if err != nil {
		return nil
	}
	return spec
}

// indexed are the stored fields the FEEL constraints over a read model filter on, and the word lists of a search index;
// the row key is the `_id` and has its index already.
func (c *contextPlan) indexed(rm *model.ReadModel) []string {
	var out []string
	add := func(field string) {
		if !slices.Contains(out, field) {
			out = append(out, field)
		}
	}
	for i := range c.context.Queries {
		q := &c.context.Queries[i]
		if q.ReadModel != rm.Name || !q.IsFeel() {
			continue
		}
		found, _ := constraintsOf(q, rm)
		for _, cc := range found {
			for _, field := range cc.fields {
				if field != rm.Key() {
					add(key(field))
				}
			}
		}
	}
	if spec := searchSpec(rm); spec != nil {
		for _, path := range spec.WordPaths() {
			add(path)
		}
	}
	return out
}

// derivedSource is the Derived value of a read model with sort copies or a search index, "" for one without.
func (c *contextPlan) derivedSource(rp *readModelPlan, name string) string {
	rm := rp.readModel
	sorted := c.sortedText(rm)
	spec := searchSpec(rm)
	if len(sorted) == 0 && spec == nil {
		return ""
	}
	var b lines
	b.add("// %s are the fields the queries of %s sort or search by.", name, rm.Name)
	b.add("var %s = &esdm.Derived{", name)
	b.add("\tModel: %s,", rp.name)
	if len(sorted) > 0 {
		b.add("\tSorted: %s,", stringList(sorted))
	}
	if spec != nil {
		b.add("\tSearch: &esdm.SearchSpec{")
		var fields []string
		for _, f := range spec.Fields {
			fields = append(fields, fmt.Sprintf("{Field: %q, Weight: %s}", key(f.Field), strconv.FormatFloat(f.Weight, 'f', -1, 64)))
		}
		b.add("\t\tFields: []esdm.Weighted{%s},", strings.Join(fields, ", "))
		if spec.Prefix > 0 {
			b.add("\t\tPrefix: %d,", spec.Prefix)
		}
		if spec.Typos[0] > 0 {
			b.add("\t\tTypos: [2]int{%d, %d},", spec.Typos[0], spec.Typos[1])
		}
		if spec.SecondSpelling {
			b.add("\t\tSecondSpelling: true,")
		}
		if len(spec.Synonyms) > 0 {
			var lines []string
			for _, line := range spec.Synonyms {
				lines = append(lines, fmt.Sprintf("{Word: %q, Others: %s}", line[0][0], stringList(line[1])))
			}
			b.add("\t\tSynonyms: []esdm.Synonym{%s},", strings.Join(lines, ", "))
		}
		if spec.Stemming {
			b.add("\t\tStemming: true,")
		}
		if spec.BranchFields != nil {
			var branches []string
			for _, f := range spec.BranchFields {
				branches = append(branches, key(f))
			}
			b.add("\t\tBranchFields: %s,", stringList(branches))
		}
		if spec.Geo[0] != "" {
			b.add("\t\tGeo: [2]string{%q, %q},", key(spec.Geo[0]), key(spec.Geo[1]))
		}
		b.add("\t},")
	}
	b.add("}")
	b.blank()
	b.add("func init() {")
	b.add("\t%s.Upgrade = %s.Upgrade", rp.name, name)
	b.add("}")
	b.blank()
	return b.String()
}

// derivedVersion is raised when the sort copy, the word rule or the stemmer gives other values for the same text.
const derivedVersion = 1

// definition is what the derived fields of a row follow; rows with another definition are upgraded at boot.
func (c *contextPlan) definition(rm *model.ReadModel) string {
	parts := []string{fmt.Sprintf("v%d", derivedVersion)}
	if sorted := c.sortedText(rm); len(sorted) > 0 {
		parts = append(parts, "sort "+strings.Join(sorted, ","))
	}
	if spec := searchSpec(rm); spec != nil {
		var fields []string
		for _, f := range spec.Fields {
			fields = append(fields, key(f.Field))
		}
		parts = append(parts, "words "+strings.Join(fields, ","))
		if spec.SecondSpelling {
			parts = append(parts, "second")
		}
		if spec.Stemming {
			parts = append(parts, "stem")
		}
	}
	return strings.Join(parts, " ")
}

func stringList(items []string) string {
	quoted := make([]string, len(items))
	for i, item := range items {
		quoted[i] = strconv.Quote(item)
	}
	return "[]string{" + strings.Join(quoted, ", ") + "}"
}

// usesQueryRuntime tells an app that carries the runtime of 0008 and 0009: a FEEL query, a sort or a search index.
func (a *app) usesQueryRuntime() bool {
	for i := range a.model.BoundedContexts {
		context := &a.model.BoundedContexts[i]
		for j := range context.ReadModels {
			if searchSpec(&context.ReadModels[j]) != nil {
				return true
			}
		}
		for j := range context.Queries {
			q := &context.Queries[j]
			if q.IsFeel() && len(q.Constraints) > 0 || q.Parameters.Has("sort") {
				return true
			}
		}
	}
	return false
}

// queryRuntime are the runtime files of 0008 and 0009, for an app that uses them.
func (a *app) queryRuntime() (map[string]string, error) {
	if !a.usesQueryRuntime() {
		return nil, nil
	}
	return runtime.Search(a.module)
}

// sortKeys is a sort value of a search as Go code: the keys of the runtime.
func sortKeys(keys []query.SortKey) string {
	var parts []string
	for _, k := range keys {
		switch k.Kind {
		case query.ByRelevance:
			parts = append(parts, "{Kind: esdm.ByRelevance}")
		case query.ByDistance:
			parts = append(parts, "{Kind: esdm.ByDistance}")
		default:
			fields := []string{fmt.Sprintf("Field: %q", key(k.Field))}
			if k.Descending {
				fields = append(fields, "Descending: true")
			}
			if k.Text {
				fields = append(fields, "Text: true")
			}
			parts = append(parts, "{"+strings.Join(fields, ", ")+"}")
		}
	}
	return "[]esdm.SortKey{" + strings.Join(parts, ", ") + "}"
}

// sortOrder is a sort value of a list as Go code: the sort document, a text by its copy first.
func sortOrder(keys []query.SortKey) string {
	var parts []string
	for _, k := range keys {
		direction := 1
		if k.Descending {
			direction = -1
		}
		if k.Text {
			parts = append(parts, fmt.Sprintf("esdm.SortField{Field: %q, Direction: %d}", "_sort."+key(k.Field), direction))
		}
		parts = append(parts, fmt.Sprintf("esdm.SortField{Field: %q, Direction: %d}", key(k.Field), direction))
	}
	return "esdm.Order(" + strings.Join(parts, ", ") + ")"
}

// facetsOf are the facets a query of a search index counts.
func facetsOf(q *model.Query) []string {
	text, _ := q.Annotation("esdm-extensions.io/facets")
	var out []string
	for _, part := range strings.Split(text, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, key(part))
		}
	}
	return out
}
