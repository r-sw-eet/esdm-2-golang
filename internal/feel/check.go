package feel

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// Wanted is what the place of an expression asks of its result.
type Wanted struct {
	kind  int
	field Type
}

var (
	WantValue     = Wanted{kind: 0}
	WantPredicate = Wanted{kind: 1}
)

// WantField asks for a value that fills a field of this type.
func WantField(t Type) Wanted { return Wanted{kind: 2, field: t} }

// told is the text of a name or a path, else what the expression is.
func told(n Node) string {
	switch n := n.(type) {
	case *Id:
		return strconv.Quote(n.Name)
	case *Path:
		if target, ok := strings.CutSuffix(told(n.Target), `"`); ok {
			return target + "." + n.Property + `"`
		}
		return strconv.Quote(n.Property)
	case *Str:
		return fmt.Sprintf("the text %q", n.Value)
	case *Num:
		return strconv.FormatFloat(n.Value, 'f', -1, 64)
	case *Bool:
		return strconv.FormatBool(n.Value)
	case *Call:
		return n.Func + "()"
	}
	return "the expression"
}

func isName(n Node) bool {
	switch n.(type) {
	case *Id, *Path:
		return true
	}
	return false
}

type checker struct{ errors []*Error }

func (c *checker) fail(class Class, format string, args ...any) Type {
	c.errors = append(c.errors, newError(class, format, args...))
	return AnyType
}

// Check gives the errors of an expression in its place, in the order found. It also marks the
// comparisons of dates and tells each filter the properties of its items, so it runs before Eval.
func Check(node Node, names *Names, wanted Wanted) []*Error {
	c := &checker{}
	ty := c.ty(node, names)
	if len(c.errors) > 0 {
		return c.errors
	}
	switch wanted.kind {
	case 1:
		if ty.Kind != TBoolean && ty.Kind != TAny {
			gives := ty.article()
			if ty.Kind == TNull {
				gives = "null"
			}
			e := newError(ClassType, "the rule gives %s, not a boolean", gives)
			e.Code = "E4"
			return []*Error{e}
		}
	case 0:
		if ty.Kind == TDuration {
			return []*Error{newError(ClassType, "a duration alone is no value")}
		}
	case 2:
		c.fits(ty, wanted.field, node)
		return c.errors
	}
	return nil
}

// Read parses and checks in one step; a context literal is no expression.
func Read(source string, names *Names, wanted Wanted) (Node, []*Error) {
	node, err := Parse(source)
	if err != nil {
		return nil, []*Error{err.(*Error)}
	}
	if HasContext(node) {
		return nil, []*Error{contextError()}
	}
	return node, Check(node, names, wanted)
}

func (c *checker) ty(node Node, names *Names) Type {
	switch n := node.(type) {
	case *Str:
		return Type{Kind: TText, Known: literalKnown(n.Value)}
	case *Num:
		whole := WholeNo
		if n.Value == math.Trunc(n.Value) {
			whole = WholeYes
		}
		return Type{Kind: TNumber, Whole: whole, Known: literalKnown(NumValue(n.Value))}
	case *Bool:
		return BooleanType
	case *Null:
		return NullType
	case *Id:
		if t, ok := names.Get(n.Name); ok {
			return t
		}
		if t, ok := names.Get("*"); ok {
			return t
		}
		return c.fail(ClassUnknownField, "unknown field %q", n.Name)
	case *Path:
		return c.path(n, names)
	case *Or:
		return c.both(n.L, n.R, "or", names)
	case *And:
		return c.both(n.L, n.R, "and", names)
	case *Not:
		c.boolean(n.E, names, "the argument of not()")
		return BooleanType
	case *Neg:
		if whole, ok := c.number(n.E, names); ok {
			return NumberType(whole)
		}
		return AnyType
	case *Cond:
		c.boolean(n.C, names, `the condition of "if"`)
		a := c.ty(n.A, names)
		b := c.ty(n.B, names)
		return merged(a, b)
	case *Quant:
		what := `"some"`
		if n.Every {
			what = `"every"`
		}
		item := c.list(n.Collection, names, what)
		c.boolean(n.Predicate, names.With(n.Variable, item), `the condition after "satisfies"`)
		return BooleanType
	case *Filter:
		item := c.list(n.List, names, "a filter")
		inner := names.Clone()
		own := []string{}
		if item.Kind == TObject && item.Props != nil {
			item.Props.Each(func(name string, ty Type) {
				own = append(own, name)
				inner.Set(name, ty)
			})
		}
		n.Names, n.Checked = own, true
		c.boolean(n.Predicate, inner.With("item", item), "the condition of a filter")
		return ListType(item)
	case *In:
		value := c.ty(n.E, names)
		items := make([]Type, len(n.List))
		for i, item := range n.List {
			items[i] = c.ty(item, names)
		}
		for i, item := range n.List {
			c.equal(n.E, value, item, items[i], OpEq)
		}
		for _, t := range items {
			n.Time = n.Time || t.isTime()
		}
		n.Time = n.Time || value.isTime()
		return BooleanType
	case *Context:
		props := &Names{}
		for _, e := range n.Entries {
			props.Set(e.Key, c.ty(e.Value, names))
		}
		return ObjectType(props)
	case *Call:
		return c.call(n, names)
	case *Bin:
		return c.binary(n, names)
	}
	return AnyType
}

func (c *checker) both(l, r Node, word string, names *Names) Type {
	side := fmt.Sprintf("a side of %q", word)
	c.boolean(l, names, side)
	c.boolean(r, names, side)
	return BooleanType
}

func (c *checker) boolean(node Node, names *Names, what string) {
	ty := c.ty(node, names)
	if !ty.isOpen() && ty.Kind != TBoolean {
		c.fail(ClassType, "%s is %s, not a boolean", what, ty.article())
	}
}

func (c *checker) path(n *Path, names *Names) Type {
	whole := told(n)
	ty := c.ty(n.Target, names)
	switch {
	case ty.isOpen():
		return AnyType
	case ty.Kind == TObject && ty.Props == nil:
		return AnyType
	case ty.Kind == TObject:
		if t, ok := ty.Props.Get(n.Property); ok {
			return t
		}
		return c.fail(ClassUnknownField, "unknown field %q in %s", n.Property, whole)
	}
	return c.fail(ClassUnknownField, "unknown field %q: %s is %s, not an object", n.Property, told(n.Target), ty.article())
}

// list gives the item type of a list; what is no list is an error.
func (c *checker) list(node Node, names *Names, what string) Type {
	ty := c.ty(node, names)
	switch {
	case ty.Kind == TList:
		return *ty.Item
	case ty.isOpen():
		return AnyType
	}
	return c.fail(ClassType, "%s needs a list, %s is %s", what, told(node), ty.article())
}

// number checks an operand of arithmetic and tells whether it is whole; false after an error.
func (c *checker) number(node Node, names *Names) (Whole, bool) {
	before := len(c.errors)
	ty := c.ty(node, names)
	if ty.Kind == TNumber {
		return ty.Whole, true
	}
	if ty.isOpen() {
		return WholeUnknown, len(c.errors) == before
	}
	word := ty.word()
	if isName(node) {
		c.fail(ClassArithmeticType, "arithmetic on the %s field %s", word, told(node))
	} else {
		thing := "value"
		switch node.(type) {
		case *Str, *Bool:
			thing = "literal"
		}
		c.fail(ClassArithmeticType, "arithmetic on a %s %s", word, thing)
	}
	return WholeUnknown, false
}

func isZero(n Node) bool {
	num, ok := n.(*Num)
	return ok && num.Value == 0
}

func noOrder(t Type) bool { return t.Kind == TBoolean || t.Kind == TList || t.Kind == TObject }

func (c *checker) binary(n *Bin, names *Names) Type {
	if n.Op.IsComparison() {
		l := c.ty(n.L, names)
		r := c.ty(n.R, names)
		n.Time = n.Time || l.isTime() || r.isTime()
		if !c.equal(n.L, l, n.R, r, n.Op) {
			return AnyType
		}
		if n.Op.IsOrder() && (noOrder(l) || noOrder(r)) {
			c.fail(ClassType, "%q has no order between a %s and a %s", n.Op.String(), l.word(), r.word())
		}
		return BooleanType
	}
	if call, ok := n.R.(*Call); ok && call.Func == "duration" {
		value := c.ty(n.L, names)
		c.ty(n.R, names)
		if n.Op != OpAdd && n.Op != OpSub {
			return c.fail(ClassArithmeticType, "arithmetic on a duration: only a date plus or minus a duration is known")
		}
		if !value.isOpen() && !value.isTime() && !value.isLiteralDate() {
			return c.fail(ClassArithmeticType, "arithmetic on a date: %s is %s without the format date or date-time", told(n.L), value.article())
		}
		time := TimeNone
		if value.Kind == TText {
			time = value.Time
		}
		return TextType(time)
	}
	l, lok := c.number(n.L, names)
	r, rok := c.number(n.R, names)
	if n.Op == OpDiv && isZero(n.R) {
		return c.fail(ClassZeroDivisor, "division by a literal zero")
	}
	if !lok || !rok {
		return AnyType
	}
	whole := WholeUnknown
	if n.Op == OpDiv || l == WholeNo || r == WholeNo {
		whole = WholeNo
	} else if l == WholeYes && r == WholeYes {
		whole = WholeYes
	}
	return NumberType(whole)
}

// equal tells whether two values can be equal at all: the same type, a declared value, a date with a date.
func (c *checker) equal(left Node, l Type, right Node, r Type, op Op) bool {
	if l.isOpen() || r.isOpen() {
		return true
	}
	if l.Kind == TDuration || l.Kind != r.Kind {
		c.fail(ClassType, "%s is %s and %s is %s, they do not compare", told(left), l.article(), told(right), r.article())
		return false
	}
	type side struct {
		a  Node
		at Type
		b  Node
		bt Type
	}
	sides := []side{{left, l, right, r}, {right, r, left, l}}
	for _, s := range sides {
		if s.at.isTime() && !isName(s.a) && !s.bt.isTime() && !s.bt.isLiteralDate() && !s.bt.isLiteralMoment() {
			c.fail(ClassType, "%s is compared with a date, but has not the format date or date-time", told(s.b))
			return false
		}
	}
	if op.IsOrder() {
		return true
	}
	for _, s := range sides {
		declared, ok1 := s.at.known()
		given, ok2 := s.bt.known()
		if !ok1 || !ok2 {
			break
		}
		if !declared.HasValues || !given.HasValues {
			continue
		}
		if !declared.Literal && given.Literal && !containsValue(declared.Values, given.Values[0]) {
			c.fail(ClassType, "%s is none of the declared values (%s)", told(s.b), listed(declared.Values))
			return false
		}
	}
	return true
}

func containsValue(values []Value, v Value) bool {
	for _, d := range values {
		if Equal(d, v) {
			return true
		}
	}
	return false
}

func (c *checker) call(n *Call, names *Names) Type {
	expected, ok := Arity(n.Func)
	if !ok {
		return c.fail(ClassSyntax, "unknown function %q", n.Func)
	}
	var types []Type
	if n.Func != "count" && n.Func != "sum" {
		for _, a := range n.Args {
			types = append(types, c.ty(a, names))
		}
	}
	if expected != len(n.Args) {
		e := arityError(n.Func, expected, len(n.Args))
		c.errors = append(c.errors, e)
		return AnyType
	}
	text := func(i int) {
		if !types[i].isOpen() && types[i].Kind != TText {
			c.fail(ClassType, "%s() needs a text, %s is %s", n.Func, told(n.Args[i]), types[i].article())
		}
	}
	switch n.Func {
	case "today":
		return TextType(TimeDate)
	case "now":
		return TextType(TimeDateTime)
	case "date":
		text(0)
		if day, ok := n.Args[0].(*Str); ok && Date(day.Value) == nil {
			c.fail(ClassDate, "date(%q) is no existing day", day.Value)
		}
		return TextType(TimeDate)
	case "duration":
		if _, err := DurationDays(n.Args[0]); err != nil {
			c.errors = append(c.errors, err)
		}
		return DurationType
	case "count":
		c.list(n.Args[0], names, "count()")
		return NumberType(WholeYes)
	case "sum":
		item := c.list(n.Args[0], names, "sum()")
		whole := WholeUnknown
		switch {
		case item.Kind == TNumber:
			whole = item.Whole
		case item.isOpen():
		default:
			c.fail(ClassType, "sum() needs a list of numbers, %s is a list of %s items", told(n.Args[0]), item.word())
		}
		return NumberType(whole)
	case "list contains":
		switch {
		case types[0].Kind == TList:
			item := *types[0].Item
			c.equal(n.Args[0], item, n.Args[1], types[1], OpEq)
			n.Time = n.Time || item.isTime() || types[1].isTime()
		case types[0].isOpen():
		default:
			c.fail(ClassType, "list contains() needs a list, %s is %s", told(n.Args[0]), types[0].article())
		}
		return BooleanType
	}
	text(0)
	text(1)
	return BooleanType
}

func (c *checker) fits(ty, wanted Type, node Node) {
	if ty.isOpen() || wanted.isOpen() {
		return
	}
	if ty.Kind != wanted.Kind {
		c.fail(ClassType, "%s is %s, the field is %s", told(node), ty.article(), wanted.article())
		return
	}
	if inner := Mismatch(ty, wanted); inner != "" {
		c.fail(ClassType, "%s %s, as the field is", told(node), inner)
	}
	if ty.Kind == TNumber && ty.Whole == WholeNo && wanted.Whole == WholeYes {
		c.fail(ClassType, "a division or a fraction cannot fill an integer field")
	}
	declared, ok1 := wanted.known()
	given, ok2 := ty.known()
	if ok1 && ok2 && declared.HasValues && given.HasValues {
		for _, v := range given.Values {
			if !containsValue(declared.Values, v) {
				c.fail(ClassType, "%q is none of the declared values (%s)", plain(v), listed(declared.Values))
				break
			}
		}
	}
}

// DurationDays is the day count of a duration literal; weeks are days, months and years are not.
func DurationDays(n Node) (int64, *Error) {
	s, ok := n.(*Str)
	if !ok {
		return 0, durationError()
	}
	body, ok := strings.CutPrefix(s.Value, "P")
	if !ok || len(body) < 2 {
		return 0, durationError()
	}
	amount, unit := body[:len(body)-1], body[len(body)-1:]
	for _, b := range []byte(amount) {
		if b < '0' || b > '9' {
			return 0, durationError()
		}
	}
	days, err := strconv.ParseInt(amount, 10, 64)
	if err != nil {
		return 0, durationError()
	}
	switch unit {
	case "D":
		return days, nil
	case "W":
		if days > math.MaxInt64/7 {
			return 0, durationError()
		}
		return days * 7, nil
	}
	return 0, durationError()
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func jsonText(v Value) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}
