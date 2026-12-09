package feel

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Scope gives emitted code the free names of an expression: a Go expression that is already a FEEL value.
type Scope func(name string) (string, bool)

// Emitter compiles a checked tree to Go code over the app's FEEL runtime package. Every operator goes through a
// runtime helper, never a bare Go operator, so the emitted code answers exactly as Eval does.
type Emitter struct {
	// Runtime is the name the emitted file imports the runtime under.
	Runtime string
}

// GoEmitter is the emitter of the generated apps: their runtime is the package `feel`.
var GoEmitter = Emitter{Runtime: "feel"}

// Value is a Go expression of type feel.Value.
func (e Emitter) Value(node Node, scope Scope) (string, error) {
	g := &goEmit{rt: e.Runtime, scope: scope}
	code := g.emit(node, nil)
	return code, g.err
}

// Predicate is a Go bool expression: true only when the value is true, so null fails a guard or an invariant.
func (e Emitter) Predicate(node Node, scope Scope) (string, error) {
	code, err := e.Value(node, scope)
	return e.Runtime + ".Truthy(" + code + ")", err
}

type goEmit struct {
	rt    string
	scope Scope
	err   error
	// depth numbers the variables of quantifiers and filters, so nested ones never clash.
	depth int
}

// bound is a name a quantifier or a filter binds, the innermost last, with its Go code.
type bound struct{ name, code string }

func (g *goEmit) fail(format string, args ...any) string {
	if g.err == nil {
		g.err = fmt.Errorf(format, args...)
	}
	return "nil"
}

func (g *goEmit) call(fn string, args ...string) string {
	return g.rt + "." + fn + "(" + strings.Join(args, ", ") + ")"
}

func (g *goEmit) lazy(code string) string {
	return "func() " + g.rt + ".Value { return " + code + " }"
}

func (g *goEmit) emit(node Node, inner []bound) string {
	sub := func(n Node) string { return g.emit(n, inner) }
	switch n := node.(type) {
	case *Or:
		return g.call("Or3", sub(n.L), g.lazy(sub(n.R)))
	case *And:
		return g.call("And3", sub(n.L), g.lazy(sub(n.R)))
	case *Not:
		return g.call("Not3", sub(n.E))
	case *Bin:
		if call, ok := n.R.(*Call); ok && call.Func == "duration" && (n.Op == OpAdd || n.Op == OpSub) {
			if len(call.Args) != 1 {
				return g.fail("%s", arityError(call.Func, 1, len(call.Args)).Message)
			}
			days, err := DurationDays(call.Args[0])
			if err != nil {
				return g.fail("%s", err.Message)
			}
			if n.Op == OpSub {
				days = -days
			}
			return g.call("DatePlusDays", sub(n.L), strconv.FormatInt(days, 10))
		}
		return g.call(binaryHelper(n.Op, n.Time), sub(n.L), sub(n.R))
	case *In:
		items := make([]string, len(n.List))
		for i, item := range n.List {
			items[i] = sub(item)
		}
		list := "[]" + g.rt + ".Value{" + strings.Join(items, ", ") + "}"
		if n.Time {
			return g.call("IsInTime", sub(n.E), list)
		}
		return g.call("IsIn", sub(n.E), list)
	case *Id:
		for i := len(inner) - 1; i >= 0; i-- {
			if inner[i].name == n.Name {
				return inner[i].code
			}
		}
		code, ok := g.scope(n.Name)
		if !ok {
			return g.fail("unknown field %q", n.Name)
		}
		return code
	case *Str:
		return strconv.Quote(n.Value)
	case *Num:
		return goNumber(g.rt, n.Value)
	case *Bool:
		return strconv.FormatBool(n.Value)
	case *Null:
		return "nil"
	case *Neg:
		return g.call("Negate", sub(n.E))
	case *Cond:
		return g.call("Cond", sub(n.C), g.lazy(sub(n.A)), g.lazy(sub(n.B)))
	case *Path:
		return g.call("Property", sub(n.Target), strconv.Quote(n.Property))
	case *Quant:
		variable := g.variable()
		predicate := g.emit(n.Predicate, append(append([]bound{}, inner...), bound{n.Variable, variable}))
		fn := "func(" + variable + " " + g.rt + ".Value) " + g.rt + ".Value { return " + predicate + " }"
		if n.Every {
			return g.call("Every", sub(n.Collection), fn)
		}
		return g.call("Some", sub(n.Collection), fn)
	case *Filter:
		if !n.Checked {
			return g.fail("a filter is checked before it is emitted")
		}
		item := g.variable()
		names := append([]bound{}, inner...)
		for _, name := range n.Names {
			names = append(names, bound{name, g.call("Property", item, strconv.Quote(name))})
		}
		predicate := g.emit(n.Predicate, append(names, bound{"item", item}))
		fn := "func(" + item + " " + g.rt + ".Value) bool { return " + g.rt + ".Truthy(" + predicate + ") }"
		return g.call("FilterList", sub(n.List), fn)
	case *Context:
		var pairs []string
		for _, entry := range n.Entries {
			pairs = append(pairs, strconv.Quote(entry.Key), sub(entry.Value))
		}
		return g.call("Context", pairs...)
	case *Call:
		return g.function(n, inner)
	}
	return g.fail("unknown node %T", node)
}

func (g *goEmit) variable() string {
	g.depth++
	return "v" + strconv.Itoa(g.depth)
}

func (g *goEmit) function(n *Call, inner []bound) string {
	expected, ok := Arity(n.Func)
	if !ok {
		return g.fail("unknown function %q", n.Func)
	}
	if expected != len(n.Args) {
		return g.fail("%s", arityError(n.Func, expected, len(n.Args)).Message)
	}
	arg := func(i int) string { return g.emit(n.Args[i], inner) }
	switch n.Func {
	case "today":
		return g.call("Today")
	case "now":
		return g.call("Now")
	case "duration":
		days, err := DurationDays(n.Args[0])
		if err != nil {
			return g.fail("%s", err.Message)
		}
		return "float64(" + strconv.FormatInt(days, 10) + ")"
	case "date":
		return g.call("Date", arg(0))
	case "count":
		return g.call("Count", arg(0))
	case "sum":
		return g.call("Sum", arg(0))
	case "list contains":
		if n.Time {
			return g.call("ListContainsTime", arg(0), arg(1))
		}
		return g.call("ListContains", arg(0), arg(1))
	case "starts with":
		return g.call("StartsWith", arg(0), arg(1))
	case "ends with":
		return g.call("EndsWith", arg(0), arg(1))
	}
	return g.call("Contains", arg(0), arg(1))
}

func binaryHelper(op Op, time bool) string {
	if time && op.IsComparison() {
		return [...]string{"EqTime", "NeTime", "LtTime", "LeTime", "GtTime", "GeTime"}[op]
	}
	return [...]string{"Eq", "Ne", "Lt", "Le", "Gt", "Ge", "Add", "Sub", "Mul", "Div"}[op]
}

// goNumber is a literal as a binary64 value; Go constants have no negative zero, so that one goes through Negate.
func goNumber(rt string, v float64) string {
	if v == 0 && math.Signbit(v) {
		return rt + ".Negate(float64(0))"
	}
	return "float64(" + strconv.FormatFloat(v, 'g', -1, 64) + ")"
}
