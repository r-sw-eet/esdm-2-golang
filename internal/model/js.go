package model

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// The conversions of the TypeScript sibling over raw YAML values, so every generator derives the same strings.

// jsString is `String(value)`; a missing value is "undefined".
func jsString(value any, present bool) string {
	if !present {
		return "undefined"
	}
	return valueString(value)
}

// StringOr is `String(value ?? fallback)`: a missing or null value falls back.
func StringOr(value any, fallback string) string {
	if value == nil {
		return fallback
	}
	return valueString(value)
}

// StringOrNone is `value != null ? String(value) : null`.
func StringOrNone(value any) (string, bool) {
	if value == nil {
		return "", false
	}
	return valueString(value), true
}

// Record is the value as an object, an empty one for anything else.
func Record(value any) *pure.Object {
	if o, ok := value.(*pure.Object); ok && o != nil {
		return o
	}
	return pure.NewObject()
}

// List is the value as a list: a list as it is, null as empty, anything else as one item.
func List(value any) []any {
	switch v := value.(type) {
	case []any:
		return v
	case nil:
		return nil
	}
	return []any{value}
}

func valueString(value any) string {
	switch v := value.(type) {
	case nil:
		return "null"
	case bool:
		return strconv.FormatBool(v)
	case json.Number:
		return numberString(v)
	case string:
		return v
	case []any:
		parts := make([]string, len(v))
		for i, item := range v {
			if item != nil {
				parts[i] = valueString(item)
			}
		}
		return strings.Join(parts, ",")
	case *pure.Object:
		return "[object Object]"
	}
	return pure.Text(value)
}

func numberString(n json.Number) string {
	if _, err := strconv.ParseInt(string(n), 10, 64); err == nil {
		return string(n)
	}
	f, err := n.Float64()
	if err != nil {
		return string(n)
	}
	return numberText(f)
}

func texts(value any) []string {
	items := List(value)
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = jsString(item, true)
	}
	return out
}

// Float is a JSON number as a float.
func Float(value any) (float64, bool) {
	n, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	f, err := n.Float64()
	return f, err == nil
}

// WholeNumber is a JSON number that is whole and fits 64 bits.
func WholeNumber(value any) (int64, bool) {
	n, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	if i, err := n.Int64(); err == nil {
		return i, true
	}
	return 0, false
}
