// Package feel is the FEEL subset of ESDM: proposal 0002 (guards and rules) and 0005 (reaction
// payload mapping). Parse reads source, Check binds it against typed names, Eval runs a checked tree.
package feel

// Op is a binary operator: a comparison or arithmetic.
type Op int

const (
	OpEq Op = iota
	OpNe
	OpLt
	OpLe
	OpGt
	OpGe
	OpAdd
	OpSub
	OpMul
	OpDiv
)

var opSymbols = [...]string{"=", "!=", "<", "<=", ">", ">=", "+", "-", "*", "/"}

// ParseOp returns the operator of a symbol.
func ParseOp(symbol string) (Op, bool) {
	for i, s := range opSymbols {
		if s == symbol {
			return Op(i), true
		}
	}
	return 0, false
}

func (o Op) String() string { return opSymbols[o] }

// IsComparison tells the six comparisons from arithmetic.
func (o Op) IsComparison() bool { return o <= OpGe }

// IsOrder is a comparison that asks for an order.
func (o Op) IsOrder() bool { return o >= OpLt && o <= OpGe }

// IsArithmetic is the opposite of IsComparison.
func (o Op) IsArithmetic() bool { return !o.IsComparison() }

// Node is the FEEL syntax tree. `between` and `x in [a..b]` desugar into And of two comparisons.
type Node interface {
	// Parts are the expressions this one is made of.
	Parts() []Node
}

type (
	Or  struct{ L, R Node }
	And struct{ L, R Node }
	Not struct{ E Node }
	// Bin is a comparison or arithmetic; Time, set by Check, compares the sides as instants.
	Bin struct {
		Op   Op
		L, R Node
		Time bool
	}
	In struct {
		E    Node
		List []Node
		Time bool
	}
	Id   struct{ Name string }
	Str  struct{ Value string }
	Num  struct{ Value float64 }
	Bool struct{ Value bool }
	Null struct{}
	// Neg is unary minus of a non-literal; a negative literal folds into Num.
	Neg  struct{ E Node }
	Cond struct{ C, A, B Node }
	Path struct {
		Target   Node
		Property string
	}
	Quant struct {
		Every      bool
		Variable   string
		Collection Node
		Predicate  Node
	}
	// Call keeps the FEEL spelling of Func, so two-word names have their space: `starts with`.
	Call struct {
		Func string
		Args []Node
		Time bool
	}
	// Filter is `list[condition]`. Names are the item properties in scope, set by Check; nil is unchecked.
	Filter struct {
		List      Node
		Predicate Node
		Names     []string
		Checked   bool
	}
	// Context is a literal `{ a: 1, "b-c": x }` (proposals 0005, 0006); entries keep their order.
	Context struct{ Entries []Entry }
)

// Entry is one key of a context literal or a mapping.
type Entry struct {
	Key   string
	Value Node
}

func (n *Or) Parts() []Node   { return []Node{n.L, n.R} }
func (n *And) Parts() []Node  { return []Node{n.L, n.R} }
func (n *Not) Parts() []Node  { return []Node{n.E} }
func (n *Bin) Parts() []Node  { return []Node{n.L, n.R} }
func (n *In) Parts() []Node   { return append([]Node{n.E}, n.List...) }
func (n *Id) Parts() []Node   { return nil }
func (n *Str) Parts() []Node  { return nil }
func (n *Num) Parts() []Node  { return nil }
func (n *Bool) Parts() []Node { return nil }
func (n *Null) Parts() []Node { return nil }
func (n *Neg) Parts() []Node  { return []Node{n.E} }
func (n *Cond) Parts() []Node { return []Node{n.C, n.A, n.B} }
func (n *Path) Parts() []Node { return []Node{n.Target} }
func (n *Quant) Parts() []Node {
	return []Node{n.Collection, n.Predicate}
}
func (n *Call) Parts() []Node   { return n.Args }
func (n *Filter) Parts() []Node { return []Node{n.List, n.Predicate} }
func (n *Context) Parts() []Node {
	parts := make([]Node, len(n.Entries))
	for i, e := range n.Entries {
		parts[i] = e.Value
	}
	return parts
}

func bin(op Op, l, r Node) *Bin { return &Bin{Op: op, L: l, R: r} }

// HasContext tells whether a context literal stands in the expression. One stands only at the top of
// a mapping, a rule of a process manager or a payload, never inside an expression.
func HasContext(n Node) bool {
	if _, ok := n.(*Context); ok {
		return true
	}
	for _, p := range n.Parts() {
		if HasContext(p) {
			return true
		}
	}
	return false
}

// ReadsClock tells whether the expression reads the clock: what it says changes without any event.
func ReadsClock(n Node) bool {
	if c, ok := n.(*Call); ok && (c.Func == "today" || c.Func == "now") {
		return true
	}
	for _, p := range n.Parts() {
		if ReadsClock(p) {
			return true
		}
	}
	return false
}

// IsPredicate tells whether the expression is a test by its form: a site that asks a predicate turns its null into false.
func IsPredicate(n Node) bool {
	switch n := n.(type) {
	case *Or, *And, *Not, *In, *Quant:
		return true
	case *Bin:
		return n.Op.IsComparison()
	}
	return false
}

// Arity is the number of arguments of every function the parser can produce.
func Arity(fn string) (int, bool) {
	switch fn {
	case "today", "now":
		return 0, true
	case "date", "duration", "count", "sum":
		return 1, true
	case "starts with", "ends with", "contains", "list contains":
		return 2, true
	}
	return 0, false
}
