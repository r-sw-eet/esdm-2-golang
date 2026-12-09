package feel

import "fmt"

// Lookup resolves a free name of an expression to its value; false means the name is unknown here.
type Lookup func(name string) (Value, bool)

// EvalError is a tree that cannot be run: one Check has not seen, or a name the lookup lacks.
type EvalError struct{ Message string }

func (e *EvalError) Error() string { return e.Message }

// binding is a name a quantifier or a filter binds, the innermost last.
type binding struct {
	name  string
	value Value
}

// Eval runs a checked expression. It mirrors what the emitted code does, operator by operator.
func Eval(node Node, lookup Lookup) (Value, error) {
	e := &evaluator{lookup: lookup}
	v := e.eval(node, nil)
	if e.err != nil {
		return nil, e.err
	}
	return v, nil
}

// Holds is the answer of a predicate site (guard, invariant, condition): null counts as false.
func Holds(node Node, lookup Lookup) (bool, error) {
	v, err := Eval(node, lookup)
	return Truthy(v), err
}

type evaluator struct {
	lookup Lookup
	err    error
}

func (e *evaluator) fail(format string, args ...any) Value {
	if e.err == nil {
		e.err = &EvalError{Message: fmt.Sprintf(format, args...)}
	}
	return nil
}

func (e *evaluator) eval(node Node, inner []binding) Value {
	sub := func(n Node) Value { return e.eval(n, inner) }
	switch n := node.(type) {
	case *Or:
		return Or3(sub(n.L), func() Value { return sub(n.R) })
	case *And:
		return And3(sub(n.L), func() Value { return sub(n.R) })
	case *Not:
		return Not3(sub(n.E))
	case *Bin:
		if call, ok := n.R.(*Call); ok && call.Func == "duration" && (n.Op == OpAdd || n.Op == OpSub) {
			if len(call.Args) != 1 {
				return e.fail("%s", arityError(call.Func, 1, len(call.Args)).Message)
			}
			days, err := DurationDays(call.Args[0])
			if err != nil {
				return e.fail("%s", err.Message)
			}
			if n.Op == OpSub {
				days = -days
			}
			return DatePlusDays(sub(n.L), days)
		}
		return binary(n.Op, n.Time)(sub(n.L), sub(n.R))
	case *In:
		value := sub(n.E)
		items := make([]Value, len(n.List))
		for i, item := range n.List {
			items[i] = sub(item)
		}
		if n.Time {
			return IsInTime(value, items)
		}
		return IsIn(value, items)
	case *Id:
		for i := len(inner) - 1; i >= 0; i-- {
			if inner[i].name == n.Name {
				return inner[i].value
			}
		}
		v, ok := e.lookup(n.Name)
		if !ok {
			return e.fail("unknown field %q", n.Name)
		}
		return v
	case *Str:
		return n.Value
	case *Num:
		return NumValue(n.Value)
	case *Bool:
		return n.Value
	case *Null:
		return nil
	case *Neg:
		return Negate(sub(n.E))
	case *Cond:
		if Truthy(sub(n.C)) {
			return sub(n.A)
		}
		return sub(n.B)
	case *Path:
		return Property(sub(n.Target), n.Property)
	case *Quant:
		predicate := func(item Value) Value {
			return e.eval(n.Predicate, append(append([]binding{}, inner...), binding{n.Variable, item}))
		}
		if n.Every {
			return Every(sub(n.Collection), predicate)
		}
		return Some(sub(n.Collection), predicate)
	case *Filter:
		if !n.Checked {
			return e.fail("a filter is checked before it is run")
		}
		return FilterList(sub(n.List), func(item Value) bool {
			names := append([]binding{}, inner...)
			for _, name := range n.Names {
				names = append(names, binding{name, Property(item, name)})
			}
			return Truthy(e.eval(n.Predicate, append(names, binding{"item", item})))
		})
	case *Context:
		object := make(map[string]any, len(n.Entries))
		for _, entry := range n.Entries {
			object[entry.Key] = sub(entry.Value)
		}
		return object
	case *Call:
		return e.call(n, inner)
	}
	return e.fail("unknown node %T", node)
}

func (e *evaluator) call(n *Call, inner []binding) Value {
	expected, ok := Arity(n.Func)
	if !ok {
		return e.fail("unknown function %q", n.Func)
	}
	if expected != len(n.Args) {
		return e.fail("%s", arityError(n.Func, expected, len(n.Args)).Message)
	}
	arg := func(i int) Value { return e.eval(n.Args[i], inner) }
	switch n.Func {
	case "today":
		return Today()
	case "now":
		return Now()
	case "duration":
		days, err := DurationDays(n.Args[0])
		if err != nil {
			return e.fail("%s", err.Message)
		}
		return float64(days)
	case "date":
		return Date(arg(0))
	case "count":
		return Count(arg(0))
	case "sum":
		return Sum(arg(0))
	case "list contains":
		if n.Time {
			return ListContainsTime(arg(0), arg(1))
		}
		return ListContains(arg(0), arg(1))
	case "starts with":
		return StartsWith(arg(0), arg(1))
	case "ends with":
		return EndsWith(arg(0), arg(1))
	}
	return Contains(arg(0), arg(1))
}

func binary(op Op, time bool) func(l, r Value) Value {
	if time {
		switch op {
		case OpEq:
			return EqTime
		case OpNe:
			return NeTime
		case OpLt:
			return LtTime
		case OpLe:
			return LeTime
		case OpGt:
			return GtTime
		case OpGe:
			return GeTime
		}
	}
	return [...]func(l, r Value) Value{Eq, Ne, Lt, Le, Gt, Ge, Add, Sub, Mul, Div}[op]
}
