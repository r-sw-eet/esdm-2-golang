package feel

import (
	"fmt"
	"strings"
)

// Mapping is a FEEL context literal, `{ requestId: id, name: customerName }`, as proposal 0005 uses
// it to say what a reaction's command carries. Entries keep the author's order.
type Mapping struct{ Entries []Entry }

// Get returns the expression assigned to key.
func (m *Mapping) Get(key string) (Node, bool) {
	for _, e := range m.Entries {
		if e.Key == key {
			return e.Value, true
		}
	}
	return nil, false
}

func mappingError(format string, args ...any) *Error {
	return newError(ClassMappingSyntax, format, args...)
}

// ParseMapping splits the context literal into entries; each value is an ordinary FEEL expression.
// Every failure, an inner FEEL one too, has the class MAPPING_SYNTAX.
func ParseMapping(source string) (*Mapping, error) {
	body := strings.TrimSpace(source)
	if !strings.HasPrefix(body, "{") || !strings.HasSuffix(body, "}") {
		return nil, mappingError("A mapping must be a FEEL context literal: { key: expression, ... }")
	}
	inner := ""
	if len(body) >= 2 {
		inner = body[1 : len(body)-1]
	}
	m := &Mapping{}
	for _, entry := range splitTopLevel(inner) {
		if strings.TrimSpace(entry) == "" {
			continue
		}
		colon := colonAt(entry)
		if colon < 0 {
			return nil, mappingError("Mapping entry is not \"key: expression\": %q", strings.TrimSpace(entry))
		}
		key := strings.TrimSpace(entry[:colon])
		if !isFieldName(key) {
			return nil, mappingError("Mapping key is not a field name: %q", key)
		}
		if _, dup := m.Get(key); dup {
			return nil, mappingError("Mapping assigns %q twice", key)
		}
		value, err := Parse(entry[colon+1:])
		if err != nil {
			return nil, mappingError("%s", err.Error())
		}
		if HasContext(value) {
			return nil, mappingError("%s", contextError().Message)
		}
		m.Entries = append(m.Entries, Entry{Key: key, Value: value})
	}
	if len(m.Entries) == 0 {
		return nil, mappingError("A mapping must assign at least one field")
	}
	return m, nil
}

// CheckMapping gives the errors of every value, prefixed with its key; target has the types of the fields.
func CheckMapping(m *Mapping, names, target *Names) []*Error {
	var errors []*Error
	for _, e := range m.Entries {
		wanted := WantValue
		if t, ok := target.Get(e.Key); ok {
			wanted = WantField(t)
		}
		for _, err := range Check(e.Value, names, wanted) {
			err.Message = fmt.Sprintf("%s: %s", e.Key, err.Message)
			errors = append(errors, err)
		}
	}
	return errors
}

// EvalMapping runs every entry of a checked mapping, in the author's order.
func EvalMapping(m *Mapping, lookup Lookup) ([]Value, error) {
	values := make([]Value, len(m.Entries))
	for i, e := range m.Entries {
		v, err := Eval(e.Value, lookup)
		if err != nil {
			return nil, err
		}
		values[i] = v
	}
	return values, nil
}

func isFieldName(key string) bool {
	if key == "" {
		return false
	}
	for i, c := range []byte(key) {
		if !(isAlpha(rune(c)) || c == '_' || i > 0 && isDigit(rune(c))) {
			return false
		}
	}
	return true
}

// scan walks the delimiters a context literal nests and calls atTop for each top-level byte outside
// strings; atTop returning true stops it.
func scan(text string, atTop func(i int, c byte) bool) {
	depth, inString := 0, false
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case c == '"':
			inString = !inString
		case !inString && (c == '(' || c == '[' || c == '{'):
			depth++
		case !inString && (c == ')' || c == ']' || c == '}'):
			depth--
		case !inString && depth == 0 && atTop(i, c):
			return
		}
	}
}

func splitTopLevel(body string) []string {
	var parts []string
	start := 0
	scan(body, func(i int, c byte) bool {
		if c == ',' {
			parts = append(parts, body[start:i])
			start = i + 1
		}
		return false
	})
	return append(parts, body[start:])
}

func colonAt(entry string) int {
	found := -1
	scan(entry, func(i int, c byte) bool {
		if c == ':' {
			found = i
			return true
		}
		return false
	})
	return found
}
