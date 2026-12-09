// Package conformance holds the steps of the C4 runner that need no app: the captures of step 4, the normalization of
// step 6 and the comparison of step 7 (conformance/README.md). The golden files were recorded with exactly these rules.
package conformance

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// Captures are the ids a scenario captured, by name, in the order they were taken.
type Captures struct {
	names, values []string
}

// Set stores a value under a name, in place when the name is taken.
func (c *Captures) Set(name, value string) {
	if at := slices.Index(c.names, name); at >= 0 {
		c.values[at] = value
		return
	}
	c.names = append(c.names, name)
	c.values = append(c.values, value)
}

// Get is the value of a name.
func (c *Captures) Get(name string) (string, bool) {
	if at := slices.Index(c.names, name); at >= 0 {
		return c.values[at], true
	}
	return "", false
}

// Holds tells whether a value is captured under any name.
func (c *Captures) Holds(value string) bool { return slices.Contains(c.values, value) }

// Object is the captures as a JSON object.
func (c *Captures) Object() *pure.Object {
	out := pure.NewObject()
	for i, name := range c.names {
		out.Set(name, c.values[i])
	}
	return out
}

// Resolve puts the values into `$NAME` placeholders, the longest names first.
func (c *Captures) Resolve(text string) string {
	order := make([]int, len(c.names))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return len(c.names[b]) - len(c.names[a]) })
	for _, i := range order {
		text = strings.ReplaceAll(text, "$"+c.names[i], c.values[i])
	}
	return text
}

// placeholder is `«NAME»` of the value; the name taken last wins.
func (c *Captures) placeholder(value string) (string, bool) {
	for i := len(c.values) - 1; i >= 0; i-- {
		if c.values[i] == value {
			return "«" + c.names[i] + "»", true
		}
	}
	return "", false
}

// Mask replaces every captured value by its placeholder wherever it stands as a whole string.
func Mask(value any, captures *Captures) any {
	switch v := value.(type) {
	case string:
		if p, ok := captures.placeholder(v); ok {
			return p
		}
		return v
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = Mask(item, captures)
		}
		return out
	case *pure.Object:
		out := pure.NewObject()
		for _, key := range v.Keys() {
			out.Set(key, Mask(v.At(key), captures))
		}
		return out
	}
	return value
}

// Camelize turns `_x` into `X` where x is a lower-case letter or a digit; other underscores stay.
func Camelize(key string) string {
	var out strings.Builder
	for i := 0; i < len(key); i++ {
		c := key[i]
		if c == '_' && i+1 < len(key) {
			next := key[i+1]
			if 'a' <= next && next <= 'z' || '0' <= next && next <= '9' {
				out.WriteByte(strings.ToUpper(string(next))[0])
				i++
				continue
			}
		}
		out.WriteByte(c)
	}
	return out.String()
}

// CamelizeKeys camelizes the keys of every object, at every depth; values stay.
func CamelizeKeys(value any) any {
	switch v := value.(type) {
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = CamelizeKeys(item)
		}
		return out
	case *pure.Object:
		out := pure.NewObject()
		for _, key := range v.Keys() {
			out.Set(Camelize(key), CamelizeKeys(v.At(key)))
		}
		return out
	}
	return value
}

// Canonical is the JSON text with the keys of every object sorted; numbers keep their text.
func Canonical(value any) string {
	var out strings.Builder
	writeCanonical(&out, value)
	return out.String()
}

func writeCanonical(out *strings.Builder, value any) {
	switch v := value.(type) {
	case nil:
		out.WriteString("null")
	case bool:
		out.WriteString(strconv.FormatBool(v))
	case json.Number:
		out.WriteString(string(v))
	case string:
		quote(out, v)
	case []any:
		out.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				out.WriteByte(',')
			}
			writeCanonical(out, item)
		}
		out.WriteByte(']')
	case *pure.Object:
		keys := slices.Clone(v.Keys())
		slices.Sort(keys)
		out.WriteByte('{')
		for i, key := range keys {
			if i > 0 {
				out.WriteByte(',')
			}
			quote(out, key)
			out.WriteByte(':')
			writeCanonical(out, v.At(key))
		}
		out.WriteByte('}')
	default:
		out.WriteString(pure.Text(v))
	}
}

// quote writes a JSON string as the oracle does: only quotes, backslashes and control characters are escaped.
func quote(out *strings.Builder, text string) {
	out.WriteByte('"')
	for _, r := range text {
		switch r {
		case '"':
			out.WriteString(`\"`)
		case '\\':
			out.WriteString(`\\`)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		case '\b':
			out.WriteString(`\b`)
		case '\f':
			out.WriteString(`\f`)
		default:
			if r < 0x20 {
				out.WriteString(`\u00`)
				out.WriteString(strconv.FormatInt(int64(r)>>4, 16))
				out.WriteString(strconv.FormatInt(int64(r)&15, 16))
			} else {
				out.WriteRune(r)
			}
		}
	}
	out.WriteByte('"')
}

// SortIfList sorts a list by the canonical JSON of its items; anything else stays.
func SortIfList(value any) any {
	items, ok := value.([]any)
	if !ok {
		return value
	}
	keyed := make([]struct {
		key  string
		item any
	}, len(items))
	for i, item := range items {
		keyed[i].key, keyed[i].item = Canonical(item), item
	}
	slices.SortStableFunc(keyed, func(a, b struct {
		key  string
		item any
	}) int {
		return strings.Compare(a.key, b.key)
	})
	out := make([]any, len(items))
	for i := range keyed {
		out[i] = keyed[i].item
	}
	return out
}

// EventLabel is the last dot segment of an event type, underscores as dashes, lower case.
func EventLabel(event string) string {
	if at := strings.LastIndexByte(event, '.'); at >= 0 {
		event = event[at+1:]
	}
	return strings.ToLower(strings.ReplaceAll(event, "_", "-"))
}

// NormalizeEventRows is a read of the event tap: each row without its store id and time, the id masked.
func NormalizeEventRows(body any, captures *Captures) any {
	rows, _ := body.([]any)
	out := make([]any, 0, len(rows))
	for _, raw := range rows {
		row, _ := raw.(*pure.Object)
		text := func(key string) string { s, _ := row.At(key).(string); return s }
		out = append(out, pure.NewObject(
			"aggregate", strings.ToLower(text("aggregate")),
			"aggregateId", Mask(row.At("aggregate_id"), captures),
			"event", EventLabel(text("event")),
			"playhead", row.At("playhead"),
			"payload", CamelizeKeys(Mask(row.At("payload"), captures)),
		))
	}
	return out
}

// NormalizeBody is step 6 for one answer. events is a read of the event tap; ordered keeps the order of `items`,
// for a query that declares a sort.
func NormalizeBody(events bool, body any, captures *Captures, ordered bool) any {
	if events {
		return NormalizeEventRows(body, captures)
	}
	normal := SortIfList(CamelizeKeys(Mask(body, captures)))
	if o, ok := normal.(*pure.Object); ok && !ordered && o.Has("items") {
		o.Set("items", SortIfList(o.At("items")))
	}
	return normal
}

// QueryName is the query an endpoint asks: the last segment of its path.
func QueryName(endpoint string) string {
	if _, path, ok := strings.Cut(endpoint, " "); ok {
		endpoint = path
	}
	endpoint, _, _ = strings.Cut(endpoint, "?")
	return endpoint[strings.LastIndexByte(endpoint, '/')+1:]
}
