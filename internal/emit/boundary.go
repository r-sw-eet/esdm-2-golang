package emit

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/feel"
	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/gates"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/runtime"
)

// Consistency boundaries (0007): the runtime package `dcb` of an app with a boundary whose strings are FEEL, its
// `boundaries.go` with the model's boundaries, and what a command brings to the boundaries its write touches.

// activeBoundaries are the boundaries whose strings are FEEL; prose ones are skipped (section 7).
func (a *app) activeBoundaries() []*model.Boundary {
	var out []*model.Boundary
	for i := range a.model.Boundaries {
		if a.model.Boundaries[i].Feel {
			out = append(out, &a.model.Boundaries[i])
		}
	}
	return out
}

// boundOf is the boundary of FEEL a command is bound to (section 8), nil for none.
func (a *app) boundOf(command *model.Command) *model.Boundary {
	for _, b := range a.activeBoundaries() {
		if gates.IsBound(command, b) {
			return b
		}
	}
	return nil
}

// isChecked tells whether a write of the command is checked: it is bound to a boundary, or it publishes an event that
// one consults.
func (a *app) isChecked(aggregate *model.Aggregate, command *model.Command) bool {
	if a.boundOf(command) != nil {
		return true
	}
	for _, b := range a.activeBoundaries() {
		for _, c := range b.Consults {
			if c.Event.BoundedContext == aggregate.BoundedContext && c.Event.Aggregate == aggregate.Name && slices.Contains(command.Publishes, c.Event.Event) {
				return true
			}
		}
	}
	return false
}

// boundaryKeyValue is what fills an event field of a bound command from the key of that name: the command's field of a
// `command-payload` key, the text of a `static` one, the minted id of a `generated` one.
func (p *aggregatePlan) boundaryKeyValue(command *model.Command, f *model.Field) (string, bool) {
	b := p.ctx.app.boundOf(command)
	if b == nil {
		return "", false
	}
	i := slices.IndexFunc(b.Keys, func(k model.BoundaryKey) bool { return k.Name == f.Name })
	if i < 0 {
		return "", false
	}
	ty := goType(f)
	switch k := b.Keys[i]; k.Source {
	case "command-payload":
		input := command.Data.Field(k.Field)
		switch {
		case input == nil:
			return "", false
		case isOptionalInput(input) && goType(input) == ty:
			return "command." + exported(input.Name), true
		case goType(input) == ty:
			return "new(command." + exported(input.Name) + ")", true
		case ty == "any":
			return "new(any(command." + exported(input.Name) + "))", true
		}
		return "", false
	case "static":
		return "new(" + typedLiteral(f, k.Value) + ")", true
	}
	switch ty {
	case "string":
		return "new(state." + exported(p.aggregate.IdentityField) + ")", true
	case "any":
		return "new(any(state." + exported(p.aggregate.IdentityField) + "))", true
	}
	return "", false
}

// boundaryRules is the dcb.Rules of a checked command as a Go expression, with `id` the minted id of its stream.
func (a *app) boundaryRules(command *model.Command) string {
	var parts []string
	if b := a.boundOf(command); b != nil {
		var pairs []string
		for _, k := range b.Keys {
			var value string
			switch k.Source {
			case "command-payload":
				value = "command." + exported(k.Field)
				if f := command.Data.Field(k.Field); f != nil && isOptionalInput(f) {
					value = "esdm.Clone(command." + exported(k.Field) + ")"
				}
			case "static":
				value = literal(k.Value)
			default:
				value = "id"
			}
			pairs = append(pairs, strconv.Quote(k.Name), value)
		}
		parts = append(parts, fmt.Sprintf("Bound: &dcb.Bound{Boundary: %q, Keys: esdm.NewObject(%s)}", b.Name, strings.Join(pairs, ", ")))
	}
	if len(command.AllowedWhileBroken) > 0 {
		var names []string
		for _, name := range command.AllowedWhileBroken {
			names = append(names, strconv.Quote(name))
		}
		parts = append(parts, "Allowed: []string{"+strings.Join(names, ", ")+"}")
	}
	return "dcb.Rules{" + strings.Join(parts, ", ") + "}"
}

// boundaryFiles adds the runtime of the boundaries and their package to an app that has one.
func (a *app) boundaryFiles(project *Project) error {
	active := a.activeBoundaries()
	if len(active) == 0 {
		return nil
	}
	files, err := runtime.Boundary(a.target.Store, a.module)
	if err != nil {
		return err
	}
	for path, text := range files {
		project.add(path, text)
	}
	code, err := a.boundariesSource(active)
	if err != nil {
		return err
	}
	if code, err = gofmt("dcb/boundaries.go", code); err != nil {
		return err
	}
	project.add("dcb/boundaries.go", code)
	return nil
}

// wanted is what an event field must equal in one way of a criteria: a key, or a value of the model.
type wanted struct {
	field, key string
	value      any
}

func criteriaLiteral(node feel.Node) (any, error) {
	switch n := node.(type) {
	case *feel.Str:
		return n.Value, nil
	case *feel.Num:
		return pure.Number(n.Value), nil
	case *feel.Bool:
		return n.Value, nil
	}
	return nil, fmt.Errorf("compare with a key or a literal, not %T", node)
}

func eventField(node feel.Node) (string, bool) {
	if p, ok := node.(*feel.Path); ok {
		if root, ok := p.Target.(*feel.Id); ok && root.Name == "event" {
			return p.Property, true
		}
	}
	return "", false
}

// criteriaSides is the event field of a comparison and what it is compared with.
func criteriaSides(node feel.Node) (string, feel.Node, error) {
	n, ok := node.(*feel.Bin)
	if !ok || n.Op != feel.OpEq {
		return "", nil, fmt.Errorf("only = is a selector")
	}
	if field, ok := eventField(n.L); ok {
		return field, n.R, nil
	}
	if field, ok := eventField(n.R); ok {
		return field, n.L, nil
	}
	return "", nil, fmt.Errorf("a comparison needs one event.<field>")
}

// criteriaWays is the criteria in disjunctive form: `event.a = k or event.b = k` gives two instances.
func criteriaWays(node feel.Node, keys []string) ([][]wanted, error) {
	switch n := node.(type) {
	case *feel.Or:
		l, err := criteriaWays(n.L, keys)
		if err != nil {
			return nil, err
		}
		r, err := criteriaWays(n.R, keys)
		return append(l, r...), err
	case *feel.And:
		l, err := criteriaWays(n.L, keys)
		if err != nil {
			return nil, err
		}
		r, err := criteriaWays(n.R, keys)
		var out [][]wanted
		for _, a := range l {
			for _, b := range r {
				out = append(out, append(slices.Clone(a), b...))
			}
		}
		return out, err
	}
	field, other, err := criteriaSides(node)
	if err != nil {
		return nil, err
	}
	if id, ok := other.(*feel.Id); ok {
		if !slices.Contains(keys, id.Name) {
			return nil, fmt.Errorf("%s is no key of identifiedBy", id.Name)
		}
		return [][]wanted{{{field: field, key: id.Name}}}, nil
	}
	value, err := criteriaLiteral(other)
	return [][]wanted{{{field: field, value: value}}}, err
}

// criteriaFilter is the criteria as a Filter over `keys`; a key's value stays data in every store.
func criteriaFilter(node feel.Node) (string, error) {
	switch n := node.(type) {
	case *feel.Or, *feel.And:
		var l, r feel.Node
		word := "Any"
		if or, ok := n.(*feel.Or); ok {
			l, r = or.L, or.R
		} else {
			and := n.(*feel.And)
			l, r, word = and.L, and.R, "All"
		}
		left, err := criteriaFilter(l)
		if err != nil {
			return "", err
		}
		right, err := criteriaFilter(r)
		return fmt.Sprintf("Filter{%s: []Filter{%s, %s}}", word, left, right), err
	}
	field, other, err := criteriaSides(node)
	if err != nil {
		return "", err
	}
	if id, ok := other.(*feel.Id); ok {
		return fmt.Sprintf("Eq(%q, keys.At(%q))", key(field), id.Name), nil
	}
	value, err := criteriaLiteral(other)
	return fmt.Sprintf("Eq(%q, %s)", key(field), literal(value)), err
}

// way is the dcb.Way that finds the instance of one way of a criteria, "" when it leaves a key open. A static key has
// its text whoever writes.
func way(b *model.Boundary, one []wanted) string {
	static := func(name string) (any, bool) {
		i := slices.IndexFunc(b.Keys, func(k model.BoundaryKey) bool { return k.Name == name })
		if i < 0 || b.Keys[i].Source != "static" {
			return nil, false
		}
		return b.Keys[i].Value, true
	}
	var asked, given, fixed []string
	for _, w := range one {
		switch value, isStatic := static(w.key); {
		case w.key == "":
			asked = append(asked, fmt.Sprintf("{Name: %q, Value: %s}", key(w.field), literal(w.value)))
		case isStatic:
			asked = append(asked, fmt.Sprintf("{Name: %q, Value: %s}", key(w.field), literal(value)))
		default:
			given = append(given, fmt.Sprintf("{Key: %q, Field: %q}", w.key, key(w.field)))
		}
	}
	for _, k := range b.Keys {
		if k.Source == "static" {
			fixed = append(fixed, fmt.Sprintf("{Name: %q, Value: %s}", k.Name, literal(k.Value)))
			continue
		}
		if !slices.ContainsFunc(one, func(w wanted) bool { return w.key == k.Name }) {
			return ""
		}
	}
	var parts []string
	if len(asked) > 0 {
		parts = append(parts, "Asked: []Pair{"+strings.Join(asked, ", ")+"}")
	}
	if len(given) > 0 {
		parts = append(parts, "Given: []Given{"+strings.Join(given, ", ")+"}")
	}
	if len(fixed) > 0 {
		parts = append(parts, "Fixed: []Pair{"+strings.Join(fixed, ", ")+"}")
	}
	return "Way{" + strings.Join(parts, ", ") + "}"
}

// boundariesSource is dcb/boundaries.go: every boundary of FEEL as the runtime reads it.
func (a *app) boundariesSource(active []*model.Boundary) (string, error) {
	var b lines
	b.add("var Boundaries = []*Boundary{")
	for _, boundary := range active {
		plan := gates.PlanBoundary(boundary, a.model)
		if len(plan.Findings.Errors) > 0 {
			return "", fmt.Errorf("boundary %q: %s", boundary.Name, plan.Findings.Errors[0])
		}
		var keys []string
		names := feel.NewNames()
		for _, k := range boundary.Keys {
			keys = append(keys, k.Name)
			names.Set(k.Name, feel.AnyType)
		}
		keyScope := func(name string) (string, bool) {
			if slices.Contains(keys, name) {
				return fmt.Sprintf("feel.Val(keys.At(%q))", name), true
			}
			return "", false
		}
		var touched, clauses, members lines
		for _, c := range boundary.Consults {
			event := a.model.Event(c.Event)
			node, wrong := feel.Read(c.Criteria, names.Clone().With("event", feel.ObjectType(gates.NamesOf(&event.Data))), feel.WantPredicate)
			if len(wrong) > 0 {
				return "", fmt.Errorf("boundary %q, criteria of %q: %s", boundary.Name, event.Name, wrong[0].Message)
			}
			ways, err := criteriaWays(node, keys)
			if err != nil {
				return "", fmt.Errorf("boundary %q, criteria of %q: %w", boundary.Name, event.Name, err)
			}
			var found []string
			for _, one := range ways {
				if w := way(boundary, one); w != "" {
					found = append(found, w)
				}
			}
			if len(found) > 0 {
				touched.add("\t\tcase %q:", event.Type)
				touched.add("\t\t\treturn Touching(data, %s)", strings.Join(found, ", "))
			}
			filter, err := criteriaFilter(node)
			if err != nil {
				return "", err
			}
			clauses.add("\t\t\t\t{Type: %q, Filter: %s},", event.Type, filter)
			test, err := feel.GoEmitter.Predicate(node, func(name string) (string, bool) {
				if name == "event" {
					return "feel.Val(data)", true
				}
				return keyScope(name)
			})
			if err != nil {
				return "", fmt.Errorf("boundary %q, criteria of %q: %w", boundary.Name, event.Name, err)
			}
			members.add("\t\tcase %q:", event.Type)
			members.add("\t\t\treturn %q, %s", event.Name, test)
		}
		b.add("\t{")
		b.add("\t\tName: %q,", boundary.Name)
		b.add("\t\tTouched: func(ty string, data *esdm.Object) []*esdm.Object {")
		if touched.Len() > 0 {
			b.add("\t\tswitch ty {")
			b.WriteString(touched.String())
			b.add("\t\t}")
		}
		b.add("\t\t\treturn nil")
		b.add("\t\t},")
		b.add("\t\tSelector: func(keys *esdm.Object) []Clause {")
		b.add("\t\t\treturn []Clause{")
		b.WriteString(clauses.String())
		b.add("\t\t\t}")
		b.add("\t\t},")
		b.add("\t\tMember: func(keys *esdm.Object, ty string, data *esdm.Object) (string, bool) {")
		b.add("\t\tswitch ty {")
		b.WriteString(members.String())
		b.add("\t\t}")
		b.add("\t\t\treturn \"\", false")
		b.add("\t\t},")
		b.add("\t\tInvariants: []Invariant{")
		for _, invariant := range plan.Invariants {
			test, err := feel.GoEmitter.Predicate(invariant.Node, func(name string) (string, bool) {
				if name == "events" {
					return "feel.Val(events)", true
				}
				return keyScope(name)
			})
			if err != nil {
				return "", fmt.Errorf("boundary %q, invariant %q: %w", boundary.Name, invariant.Name, err)
			}
			b.add("\t\t\t{Name: %q, Holds: func(keys *esdm.Object, events []any) bool { return %s }},", invariant.Name, test)
		}
		b.add("\t\t},")
		b.add("\t},")
	}
	b.add("}")
	body := b.String()
	var head lines
	head.add("package dcb")
	head.blank()
	head.add("import (")
	if strings.Contains(body, "json.") {
		head.add("\t\"encoding/json\"")
		head.blank()
	}
	head.add("\t%q", a.module+"/esdm")
	head.add("\t%q", a.module+"/feel")
	head.add(")")
	head.blank()
	head.add("// Boundaries are the consistency boundaries of the model; every write that touches one is checked against it.")
	return head.String() + body, nil
}

// boundaryModules adds the functions and files of the boundaries to the modules of 1001 in an app that has one, and
// names its boundaries.
func (a *app) boundaryModules(modules *pure.Object) []any {
	names := []any{}
	for _, b := range a.model.Boundaries {
		names = append(names, b.Name)
	}
	if len(a.activeBoundaries()) == 0 {
		return names
	}
	extend := func(name string, files []string, functions ...string) {
		m := modules.At(name).(*pure.Object)
		listed := m.At("files").([]any)
		for _, f := range files {
			listed = append(listed, f)
		}
		m.Set("files", listed)
		symbols := m.At("functions").(*pure.Object)
		for i := 0; i+1 < len(functions); i += 2 {
			symbols.Set(functions[i], functions[i+1])
		}
	}
	extend("store", []string{"esdm/dcb_query.go"}, "query", "Query")
	extend("write", []string{"esdm/dcb_write.go"}, "mutate_checked", "MutateChecked")
	extend("errors", nil, "concurrent_write", "ConcurrentWrite", "invariant_violation", "InvariantViolation")
	modules.Set("boundary", module([]string{"dcb/boundary.go", "dcb/dcb.go", "dcb/dcb_" + a.target.Store + ".go", "dcb/boundaries.go"},
		"plan", "Plan", "check", "Check", "guard", "Guard", "refuse", "Refuse"))
	return names
}
