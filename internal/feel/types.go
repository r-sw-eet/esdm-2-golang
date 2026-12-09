package feel

import (
	"fmt"
	"strings"
)

// TypeKind is what a FEEL expression gives, as far as the schemas of the model tell.
type TypeKind int

const (
	TAny TypeKind = iota
	TNull
	TBoolean
	TNumber
	TText
	TList
	TObject
	TDuration
)

// Whole tells whether a number is integral: a quotient or a literal fraction is not, a field may be unknown.
type Whole int8

const (
	WholeUnknown Whole = iota
	WholeYes
	WholeNo
)

// Time is the date format of a text.
type Time int8

const (
	TimeNone Time = iota
	TimeDate
	TimeDateTime
)

// Known holds the values a schema declares (enum or const), or the one of a literal.
type Known struct {
	Values    []Value
	HasValues bool
	Literal   bool
}

func literalKnown(v Value) Known { return Known{Values: []Value{v}, HasValues: true, Literal: true} }

func (k Known) with(o Known) Known {
	if !k.HasValues || !o.HasValues {
		return Known{}
	}
	return Known{Values: append(append([]Value{}, k.Values...), o.Values...), HasValues: true}
}

// Type is the static type of an expression. Item is the item of a list; Props are the declared
// properties of an object, nil for an object that declares none.
type Type struct {
	Kind  TypeKind
	Whole Whole
	Time  Time
	Known Known
	Item  *Type
	Props *Names
}

var (
	AnyType      = Type{Kind: TAny}
	NullType     = Type{Kind: TNull}
	BooleanType  = Type{Kind: TBoolean}
	DurationType = Type{Kind: TDuration}
)

func NumberType(whole Whole) Type { return Type{Kind: TNumber, Whole: whole} }
func TextType(time Time) Type     { return Type{Kind: TText, Time: time} }
func ListType(item Type) Type     { return Type{Kind: TList, Item: &item} }
func ObjectType(props *Names) Type {
	return Type{Kind: TObject, Props: props}
}

func (t Type) word() string {
	return [...]string{"any", "null", "boolean", "number", "string", "list", "object", "duration"}[t.Kind]
}

func (t Type) article() string {
	if t.Kind == TObject {
		return "an " + t.word()
	}
	return "a " + t.word()
}

func (t Type) isOpen() bool { return t.Kind == TAny || t.Kind == TNull }

func (t Type) known() (Known, bool) {
	if t.Kind == TNumber || t.Kind == TText {
		return t.Known, true
	}
	return Known{}, false
}

func (t Type) isTime() bool { return t.Kind == TText && t.Time != TimeNone }

func (t Type) literalText() (string, bool) {
	if t.Kind != TText || !t.Known.HasValues || !t.Known.Literal || len(t.Known.Values) == 0 {
		return "", false
	}
	s, ok := t.Known.Values[0].(string)
	return s, ok
}

// isLiteralDate is a literal that is a day or a moment, so it may stand beside a date.
func (t Type) isLiteralDate() bool {
	s, ok := t.literalText()
	return ok && Date(s) != nil
}

func (t Type) isLiteralMoment() bool {
	s, ok := t.literalText()
	if !ok || len(s) <= 10 {
		return false
	}
	for i := 0; i < 11; i++ {
		b := s[i]
		switch i {
		case 4, 7:
			if b != '-' {
				return false
			}
		case 10:
			if b != 'T' {
				return false
			}
		default:
			if b < '0' || b > '9' {
				return false
			}
		}
	}
	return true
}

// Names are the names an expression may use, with their types, in order; `*` stands for every
// other name where no schema is known.
type Names struct{ entries []namedType }

type namedType struct {
	name string
	ty   Type
}

// NewNames is an empty scope; Set fills it.
func NewNames() *Names { return &Names{} }

func (n *Names) Get(name string) (Type, bool) {
	if n == nil {
		return Type{}, false
	}
	for _, e := range n.entries {
		if e.name == name {
			return e.ty, true
		}
	}
	return Type{}, false
}

// Set adds or replaces a name in place.
func (n *Names) Set(name string, ty Type) {
	for i := range n.entries {
		if n.entries[i].name == name {
			n.entries[i].ty = ty
			return
		}
	}
	n.entries = append(n.entries, namedType{name, ty})
}

// With is a copy with this name added or replaced.
func (n *Names) With(name string, ty Type) *Names {
	c := n.Clone()
	c.Set(name, ty)
	return c
}

func (n *Names) Clone() *Names {
	if n == nil {
		return &Names{}
	}
	return &Names{entries: append([]namedType{}, n.entries...)}
}

// Each calls f with every name in order.
func (n *Names) Each(f func(name string, ty Type)) {
	if n == nil {
		return
	}
	for _, e := range n.entries {
		f(e.name, e.ty)
	}
}

func (n *Names) Len() int {
	if n == nil {
		return 0
	}
	return len(n.entries)
}

// CommonNames gives the common type of each name in several scopes; a name one of them lacks is left out.
func CommonNames(scopes []*Names) *Names {
	out := &Names{}
	if len(scopes) == 0 {
		return out
	}
	for _, e := range scopes[0].entries {
		ty, all := e.ty, true
		for _, other := range scopes[1:] {
			o, ok := other.Get(e.name)
			if !ok {
				all = false
				break
			}
			ty = merged(ty, o)
		}
		if all {
			out.entries = append(out.entries, namedType{e.name, ty})
		}
	}
	return out
}

// UnionNames gives every name of several scopes, with the common type where two of them have it.
func UnionNames(scopes []*Names) *Names {
	out := &Names{}
	for _, s := range scopes {
		s.Each(func(name string, ty Type) {
			if old, ok := out.Get(name); ok {
				ty = merged(old, ty)
			}
			out.Set(name, ty)
		})
	}
	return out
}

// SchemaType is the type a JSON Schema declares; what it leaves open is TAny.
func SchemaType(schema map[string]any) Type {
	var words []string
	switch t := schema["type"].(type) {
	case []any:
		for _, w := range t {
			if s, ok := w.(string); ok && s != "null" {
				words = append(words, s)
			}
		}
	case string:
		words = []string{t}
	}
	if len(words) != 1 {
		return AnyType
	}
	var known Known
	if values, ok := schema["enum"].([]any); ok {
		known = Known{Values: values, HasValues: true}
	} else if c, ok := schema["const"]; ok {
		known = Known{Values: []Value{c}, HasValues: true}
	}
	inner := func(raw any) Type {
		if s, ok := raw.(map[string]any); ok {
			return SchemaType(s)
		}
		return AnyType
	}
	switch words[0] {
	case "string":
		time := TimeNone
		switch schema["format"] {
		case "date":
			time = TimeDate
		case "date-time":
			time = TimeDateTime
		}
		return Type{Kind: TText, Time: time, Known: known}
	case "integer":
		return Type{Kind: TNumber, Whole: WholeYes, Known: known}
	case "number":
		return Type{Kind: TNumber, Known: known}
	case "boolean":
		return BooleanType
	case "array":
		return ListType(inner(schema["items"]))
	case "object":
		raw, has := schema["properties"]
		if !has {
			return ObjectType(nil)
		}
		props := &Names{}
		if p, ok := raw.(map[string]any); ok {
			for _, name := range sortedKeys(p) {
				props.Set(name, inner(p[name]))
			}
		}
		return ObjectType(props)
	}
	return AnyType
}

func merged(a, b Type) Type {
	switch {
	case a.Kind == TNull:
		return b
	case b.Kind == TNull:
		return a
	case a.Kind == TNumber && b.Kind == TNumber:
		whole := WholeUnknown
		if a.Whole == WholeNo || b.Whole == WholeNo {
			whole = WholeNo
		} else if a.Whole == WholeYes && b.Whole == WholeYes {
			whole = WholeYes
		}
		return Type{Kind: TNumber, Whole: whole, Known: a.Known.with(b.Known)}
	case a.Kind == TText && b.Kind == TText:
		time := a.Time
		if a.Time != b.Time {
			time = TimeNone
			if a.Time != TimeNone && b.Time != TimeNone {
				time = TimeDateTime
			}
		}
		return Type{Kind: TText, Time: time, Known: a.Known.with(b.Known)}
	case a.Kind == TBoolean && b.Kind == TBoolean:
		return BooleanType
	case a.Kind == TList && b.Kind == TList:
		return ListType(merged(*a.Item, *b.Item))
	case a.Kind == TObject && b.Kind == TObject:
		if a.Props == nil || b.Props == nil {
			return ObjectType(nil)
		}
		return ObjectType(CommonNames([]*Names{a.Props, b.Props}))
	}
	return AnyType
}

// Mismatch tells why a value of one type can never be one of the other, at any depth; "" when it can.
func Mismatch(from, to Type) string {
	if from.isOpen() || to.isOpen() {
		return ""
	}
	if from.Kind != to.Kind {
		return fmt.Sprintf("is %s, not %s", from.article(), to.article())
	}
	switch {
	case from.Kind == TList:
		if m := Mismatch(*from.Item, *to.Item); m != "" {
			return "has items of which each " + m
		}
	case from.Kind == TObject && from.Props != nil && to.Props != nil:
		for _, e := range to.Props.entries {
			if own, ok := from.Props.Get(e.name); ok {
				if m := Mismatch(own, e.ty); m != "" {
					return fmt.Sprintf("has a %q that %s", e.name, m)
				}
			}
		}
	}
	return ""
}

func plain(v Value) string {
	if s, ok := v.(string); ok {
		return s
	}
	return jsonText(v)
}

func listed(values []Value) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = plain(v)
	}
	return strings.Join(parts, ", ")
}
