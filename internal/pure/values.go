package pure

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Issue is one place where a value leaves its schema.
type Issue struct {
	Path    []any
	Message string
}

// decimal is a number as its digits and a power of ten, the way its shortest form writes it.
func decimal(n json.Number) (*big.Int, int, bool) {
	if isWhole(n) {
		whole, ok := new(big.Int).SetString(string(n), 10)
		if ok {
			return whole.Abs(whole), 0, true
		}
	}
	f := math.Abs(float(n))
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return nil, 0, false
	}
	digits, power, _ := strings.Cut(strconv.FormatFloat(f, 'e', -1, 64), "e")
	whole, fraction, _ := strings.Cut(digits, ".")
	exponent, err := strconv.Atoi(power)
	if err != nil {
		return nil, 0, false
	}
	value, ok := new(big.Int).SetString(whole+fraction, 10)
	return value, exponent - len(fraction), ok
}

// isMultiple compares as decimals: 0.3 is a multiple of 0.1, although its binary form is not.
func isMultiple(value, of json.Number) bool {
	a, x, okA := decimal(value)
	b, y, okB := decimal(of)
	if !okA || !okB {
		return false
	}
	if a.Sign() == 0 || b.Sign() == 0 {
		return a.Sign() == 0
	}
	ten := big.NewInt(10)
	if x >= y {
		rest := new(big.Int).Mod(a, b)
		for i := y; i < x; i++ {
			rest.Mul(rest, ten).Mod(rest, b)
		}
		return rest.Sign() == 0
	}
	scaled := new(big.Int).Set(b)
	for i := x; i < y; i++ {
		scaled.Mul(scaled, ten)
		if scaled.BitLen() > 128 {
			return false
		}
	}
	return new(big.Int).Mod(a, scaled).Sign() == 0
}

func digits(text string, length int) (int, bool) {
	if len(text) != length {
		return 0, false
	}
	n := 0
	for i := 0; i < len(text); i++ {
		if text[i] < '0' || text[i] > '9' {
			return 0, false
		}
		n = n*10 + int(text[i]-'0')
	}
	return n, true
}

func day(text string) (int, int, int, bool) {
	parts := strings.Split(text, "-")
	if len(parts) != 3 {
		return 0, 0, 0, false
	}
	year, okY := digits(parts[0], 4)
	month, okM := digits(parts[1], 2)
	d, okD := digits(parts[2], 2)
	if !okY || !okM || !okD || year == 0 || month < 1 || month > 12 || d < 1 || d > daysIn(year, month) {
		return 0, 0, 0, false
	}
	return year, month, d, true
}

func daysIn(year, month int) int {
	return time.Date(year, time.Month(month)+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// IsDay tells a day that exists, in the years 0001 to 9999.
func IsDay(text string) bool {
	_, _, _, ok := day(text)
	return ok
}

func minutes(text string) (int, int, bool) {
	h, m, found := strings.Cut(text, ":")
	if !found {
		return 0, 0, false
	}
	hour, okH := digits(h, 2)
	minute, okM := digits(m, 2)
	return hour, minute, okH && okM && hour < 24 && minute < 60
}

// InUTC is a date-time in UTC with milliseconds, the rest cut off; false when the text is none.
func InUTC(text string) (string, bool) {
	date, rest, found := strings.Cut(text, "T")
	if !found {
		return "", false
	}
	zoneAt := strings.IndexAny(rest, "Z+-")
	if zoneAt < 0 {
		return "", false
	}
	clockText, zone := rest[:zoneAt], rest[zoneAt:]
	fraction := ""
	if c, f, dotted := strings.Cut(clockText, "."); dotted {
		if f == "" || strings.Trim(f, "0123456789") != "" {
			return "", false
		}
		clockText, fraction = c, f
	}
	colon := strings.LastIndex(clockText, ":")
	if colon < 0 {
		return "", false
	}
	hour, minute, ok := minutes(clockText[:colon])
	second, okS := digits(clockText[colon+1:], 2)
	if !ok || !okS || second >= 60 {
		return "", false
	}
	offset := 0
	switch {
	case zone == "Z":
	case zone[0] == '+' || zone[0] == '-':
		h, m, ok := minutes(zone[1:])
		if !ok {
			return "", false
		}
		offset = h*60 + m
		if zone[0] == '-' {
			offset = -offset
		}
	default:
		return "", false
	}
	millis, _ := strconv.Atoi((fraction + "000")[:3])
	year, month, d, ok := day(date)
	if !ok {
		return "", false
	}
	utc := time.Date(year, time.Month(month), d, hour, minute, second, millis*int(time.Millisecond), time.UTC).Add(-time.Duration(offset) * time.Minute)
	if utc.Year() < 1 || utc.Year() > 9999 {
		return "", false
	}
	return ISO(utc), true
}

// ISO is an instant in UTC with milliseconds; Go cuts the rest off and never rounds.
func ISO(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

func kind(value any) string {
	switch value.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case json.Number:
		return "number"
	case string:
		return "string"
	case []any:
		return "array"
	case *Object:
		return "object"
	}
	return "unknown"
}

func schemaOf(schema any) *Object {
	o, _ := schema.(*Object)
	return o
}

// types are the types a schema admits; none where it names none.
func types(schema *Object) []string {
	switch t := schema.At("type").(type) {
	case string:
		return []string{t}
	case []any:
		var named []string
		for _, one := range t {
			if text, ok := one.(string); ok {
				named = append(named, text)
			}
		}
		return named
	}
	return nil
}

func isType(value any, ty string) bool {
	switch ty {
	case "integer":
		n, ok := value.(json.Number)
		if !ok {
			return false
		}
		if isWhole(n) {
			return true
		}
		f := float(n)
		return f == math.Trunc(f) && !math.IsInf(f, 0)
	case "string", "number", "boolean", "array", "object", "null":
		return kind(value) == ty
	}
	return true
}

func holds(word string, asked, value any) bool {
	limit := func(count int) (float64, float64, bool) {
		n, ok := asked.(json.Number)
		if !ok {
			return 0, 0, false
		}
		return float64(count), float(n), true
	}
	switch word {
	case "enum":
		known, ok := asked.([]any)
		if !ok {
			return true
		}
		for _, one := range known {
			if Same(one, value) {
				return true
			}
		}
		return false
	case "const":
		return Same(asked, value)
	case "minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum":
		n, okN := value.(json.Number)
		l, okL := asked.(json.Number)
		if !okN || !okL {
			return true
		}
		x, bound := float(n), float(l)
		switch word {
		case "minimum":
			return x >= bound
		case "maximum":
			return x <= bound
		case "exclusiveMinimum":
			return x > bound
		}
		return x < bound
	case "multipleOf":
		n, okN := value.(json.Number)
		of, okOf := asked.(json.Number)
		return !okN || !okOf || isMultiple(n, of)
	case "minLength", "maxLength":
		text, ok := value.(string)
		if !ok {
			return true
		}
		count, bound, ok := limit(utf8.RuneCountInString(text))
		if !ok {
			return true
		}
		if word == "minLength" {
			return count >= bound
		}
		return count <= bound
	case "format":
		text, ok := value.(string)
		if !ok {
			return true
		}
		switch asked {
		case "date":
			return IsDay(text)
		case "date-time":
			_, ok := InUTC(text)
			return ok
		}
		return true
	case "minItems", "maxItems":
		items, ok := value.([]any)
		if !ok {
			return true
		}
		count, bound, ok := limit(len(items))
		if !ok {
			return true
		}
		if word == "minItems" {
			return count >= bound
		}
		return count <= bound
	case "uniqueItems":
		items, ok := value.([]any)
		return !ok || asked != true || !twice(items)
	}
	return true
}

func twice(items []any) bool {
	seen := map[string]bool{}
	for _, item := range items {
		key := canonical(item)
		if seen[key] {
			return true
		}
		seen[key] = true
	}
	return false
}

var valueWords = []string{
	"enum", "const", "minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf", "minLength", "maxLength", "format", "minItems", "maxItems",
	"uniqueItems",
}

// Shape is every place where value leaves the types of its schema, in the order of the schema.
func Shape(value, schema any) []Issue {
	var found []Issue
	copied := Clone(value)
	walk(&copied, schemaOf(schema), false, nil, &found)
	return found
}

// Judge is the same for every value word, and the date-times of value are in UTC afterwards.
func Judge(value *any, schema any) []Issue {
	var found []Issue
	walk(value, schemaOf(schema), true, nil, &found)
	return found
}

// JudgeCommand checks the data of a command from outside by the value words of its fields, and that the stores keep
// every open value as it was sent. The paths start with "data"; an identity has a check of its own.
func JudgeCommand(data *any, schema any, identity string) []Issue {
	var found []Issue
	fields := schemaOf(schemaOf(schema).At("properties"))
	object, _ := (*data).(*Object)
	for _, name := range fields.Keys() {
		if name == identity || !isOpen(schemaOf(fields.At(name))) {
			continue
		}
		if value, ok := object.Get(name); ok {
			if message, broken := unkept(value); broken {
				found = append(found, Issue{Path: []any{name}, Message: message})
			}
		}
	}
	found = append(found, Judge(data, schema)...)
	for i := range found {
		found[i].Path = append([]any{"data"}, found[i].Path...)
	}
	return found
}

// isOpen tells a value the model leaves to its sender: an object, no type at all, or a list of those.
func isOpen(schema *Object) bool {
	ty, named := schema.At("type").(string)
	if named && ty == "array" {
		items, ok := schema.Get("items")
		return !ok || isOpen(schemaOf(items))
	}
	return !named || ty == "object"
}

// unkept says why an open value would not come back from every store as it was sent.
func unkept(value any) (string, bool) {
	switch x := value.(type) {
	case json.Number:
		if math.Abs(float(x)) > 9007199254740991 {
			return "a number beyond 2^53 is not kept", true
		}
	case []any:
		for _, item := range x {
			if message, broken := unkept(item); broken {
				return message, true
			}
		}
	case *Object:
		for _, key := range x.Keys() {
			if strings.HasPrefix(key, "$") || key == "__proto__" || key == "_bsontype" {
				return fmt.Sprintf("the key %q is not kept", key), true
			}
			if message, broken := unkept(x.At(key)); broken {
				return message, true
			}
		}
	}
	return "", false
}

// Told says where and why, such as `branchCodes[1]: expected string, received number`.
func Told(issues []Issue) string {
	lines := make([]string, len(issues))
	for i, issue := range issues {
		at := ""
		for _, step := range issue.Path {
			switch s := step.(type) {
			case string:
				if at == "" {
					at = s
				} else {
					at += "." + s
				}
			default:
				at += fmt.Sprintf("[%v]", s)
			}
		}
		lines[i] = at + ": " + issue.Message
	}
	return strings.Join(lines, "; ")
}

func place(path []any) []any {
	return append([]any{}, path...)
}

func extended(path []any, step any) []any {
	return append(place(path), step)
}

func walk(value *any, schema *Object, words bool, path []any, found *[]Issue) {
	if named := types(schema); len(named) > 0 {
		fits := false
		for _, ty := range named {
			fits = fits || isType(*value, ty)
		}
		if !fits {
			*found = append(*found, Issue{Path: place(path), Message: fmt.Sprintf("expected %s, received %s", strings.Join(named, " or "), kind(*value))})
			return
		}
	}
	if words {
		for _, word := range valueWords {
			asked, ok := schema.Get(word)
			if ok && !holds(word, asked, *value) {
				*found = append(*found, Issue{Path: place(path), Message: fmt.Sprintf("breaks %s: %s", word, Text(asked))})
				return
			}
		}
	}
	switch x := (*value).(type) {
	case string:
		if words && schema.At("format") == "date-time" {
			if utc, ok := InUTC(x); ok {
				*value = utc
			}
		}
	case []any:
		items, ok := schema.Get("items")
		if !ok {
			return
		}
		for i := range x {
			walk(&x[i], schemaOf(items), words, extended(path, Number(i)), found)
		}
	case *Object:
		var required []string
		if list, ok := schema.At("required").([]any); ok {
			for _, name := range list {
				if text, ok := name.(string); ok {
					required = append(required, text)
				}
			}
		}
		isRequired := func(name string) bool {
			for _, r := range required {
				if r == name {
					return true
				}
			}
			return false
		}
		missing := func(name string) Issue {
			return Issue{Path: extended(path, name), Message: "expected a value, received none"}
		}
		properties := schemaOf(schema.At("properties"))
		for _, name := range properties.Keys() {
			if inner, ok := x.Get(name); ok {
				walk(&inner, schemaOf(properties.At(name)), words, extended(path, name), found)
				x.Set(name, inner)
			} else if isRequired(name) {
				*found = append(*found, missing(name))
			}
		}
		if words {
			for _, name := range required {
				if !x.Has(name) && !properties.Has(name) {
					*found = append(*found, missing(name))
				}
			}
		}
	}
}
