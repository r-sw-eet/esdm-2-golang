package esdm

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// safeInteger is the largest number every JSON reader holds exactly.
const safeInteger = 1<<53 - 1

type pair struct{ key, value string }

// formDecoded reads a query string the way a browser writes a form: `+` is a space, and a broken escape stays as it is.
func formDecoded(raw string) []pair {
	var pairs []pair
	for _, piece := range strings.Split(raw, "&") {
		if piece == "" {
			continue
		}
		key, value, _ := strings.Cut(piece, "=")
		pairs = append(pairs, pair{unescaped(key), unescaped(value)})
	}
	return pairs
}

func unescaped(text string) string {
	var out []byte
	for i := 0; i < len(text); i++ {
		switch c := text[i]; {
		case c == '+':
			out = append(out, ' ')
		case c == '%' && i+2 < len(text) && isHex(text[i+1]) && isHex(text[i+2]):
			n, _ := strconv.ParseUint(text[i+1:i+3], 16, 8)
			out = append(out, byte(n))
			i += 2
		default:
			out = append(out, c)
		}
	}
	return strings.ToValidUTF8(string(out), "�")
}

func isHex(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

func refuse(query, parameter, message string) *APIError {
	return BadParameter(query, parameter, message, "INVALID_PARAMETER")
}

// ParseParams types the parameters of a request by the query's schema (`{ properties, required }`) and fills in the
// defaults. An unknown key, a value of the wrong type or one that breaks the schema is a 400.
func ParseParams(query string, schema any, raw string) (*Object, *APIError) {
	properties := schemaOf(schemaOf(schema).At("properties"))
	given := formDecoded(raw)
	var unknown []string
	for _, p := range given {
		if !properties.Has(p.key) {
			unknown = append(unknown, p.key)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return nil, BadParameter(query, unknown[0], fmt.Sprintf("%s is not a parameter of %s", unknown[0], query), "UNKNOWN_PARAMETER")
	}
	required, _ := schemaOf(schema).At("required").([]any)
	out := NewObject()
	for _, key := range properties.Keys() {
		definition := schemaOf(properties.At(key))
		var values []string
		for _, p := range given {
			if p.key == key {
				values = append(values, p.value)
			}
		}
		if len(values) == 0 {
			if fallback, ok := definition.Get("default"); ok {
				checked, err := check(query, key, definition, Clone(fallback))
				if err != nil {
					return nil, err
				}
				out.Set(key, checked)
			} else if contains(required, key) {
				return nil, refuse(query, key, key+" is required")
			}
			continue
		}
		var value any
		if definition.At("type") == "array" {
			items := schemaOf(definition.At("items"))
			list := make([]any, 0, len(values))
			for _, text := range values {
				typed, err := convert(query, key, typeName(items), text)
				if err != nil {
					return nil, err
				}
				list = append(list, typed)
			}
			value = list
		} else if len(values) > 1 {
			return nil, refuse(query, key, key+" takes one value")
		} else {
			typed, err := convert(query, key, typeName(definition), values[0])
			if err != nil {
				return nil, err
			}
			value = typed
		}
		checked, err := check(query, key, definition, value)
		if err != nil {
			return nil, err
		}
		out.Set(key, checked)
	}
	return out, nil
}

func contains(list []any, name string) bool {
	for _, one := range list {
		if one == name {
			return true
		}
	}
	return false
}

func typeName(definition *Object) string {
	if ty, ok := definition.At("type").(string); ok {
		return ty
	}
	return "string"
}

func allDigits(text string) bool {
	return text != "" && strings.Trim(text, "0123456789") == ""
}

func isInteger(text string) bool {
	text = strings.TrimPrefix(text, "-")
	return allDigits(text) && (text == "0" || text[0] != '0')
}

func convert(query, key, ty, text string) (any, *APIError) {
	switch ty {
	case "integer":
		if !isInteger(text) {
			return nil, refuse(query, key, key+" must be an integer")
		}
		n, err := strconv.ParseInt(text, 10, 64)
		// Only a page has no upper limit: one beyond the last is empty.
		if key == "page" {
			if err != nil {
				n = math.MaxInt64
				if text[0] == '-' {
					n = math.MinInt64
				}
			}
			return Number(n), nil
		}
		if err != nil || n < -safeInteger || n > safeInteger {
			return nil, refuse(query, key, key+" must be an integer")
		}
		return Number(n), nil
	case "number":
		mantissa, exponent, found := strings.Cut(strings.ReplaceAll(text, "E", "e"), "e")
		if !found {
			exponent = "0"
		}
		whole, fraction, dotted := strings.Cut(mantissa, ".")
		if !dotted {
			fraction = "0"
		}
		if exponent != "" && (exponent[0] == '+' || exponent[0] == '-') {
			exponent = exponent[1:]
		}
		n, err := strconv.ParseFloat(text, 64)
		if err != nil || !isInteger(whole) || !allDigits(fraction) || !allDigits(exponent) || math.IsInf(n, 0) || math.IsNaN(n) {
			return nil, refuse(query, key, key+" must be a number")
		}
		// -0 reads as 0.
		return Number(n + 0), nil
	case "boolean":
		switch text {
		case "true":
			return true, nil
		case "false":
			return false, nil
		}
		return nil, refuse(query, key, key+" must be true or false")
	}
	return composed(text), nil
}

// check holds the value to the words of its schema and puts its date-times in UTC.
func check(query, key string, definition *Object, value any) (any, *APIError) {
	issues := Judge(&value, definition)
	if len(issues) == 0 {
		return value, nil
	}
	return nil, refuse(query, key, key+" "+toldParameter(issues[0], definition))
}

// toldParameter says what a parameter must be, by the word that its value breaks.
func toldParameter(issue Issue, definition *Object) string {
	words := definition
	for range issue.Path {
		words = schemaOf(words.At("items"))
	}
	broken := ""
	if rest, found := strings.CutPrefix(issue.Message, "breaks "); found {
		broken, _, _ = strings.Cut(rest, ":")
	}
	asked := words.At(broken)
	plain := func(value any) string {
		switch x := value.(type) {
		case string:
			return x
		case json.Number:
			if f := float(x); f == math.Trunc(f) && math.Abs(f) < 1e15 {
				return strconv.FormatInt(int64(f), 10)
			}
			return string(x)
		}
		return Text(value)
	}
	switch broken {
	case "minimum":
		return "must be at least " + plain(asked)
	case "maximum":
		return "must be at most " + plain(asked)
	case "maxLength":
		return "must be at most " + plain(asked) + " characters"
	case "enum":
		known, _ := asked.([]any)
		names := make([]string, len(known))
		for i, one := range known {
			names[i] = plain(one)
		}
		return "must be one of: " + strings.Join(names, " | ")
	case "format":
		return "must be a " + plain(asked)
	}
	return issue.Message
}

// composed is a text in Unicode normal form C.
func composed(text string) string {
	return norm.NFC.String(text)
}
