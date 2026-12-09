package emit

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// compact is a JSON value on one line, keys in their order.
func compact(value any) string {
	var b strings.Builder
	writeJSON(&b, value, "", false)
	return b.String()
}

// pretty is a JSON value as the family writes its files: two spaces, empty lists and objects as `[]` and `{}`, and a
// final newline.
func pretty(value any) string {
	var b strings.Builder
	writeJSON(&b, value, "\n", true)
	b.WriteByte('\n')
	return b.String()
}

func writeJSON(b *strings.Builder, value any, indent string, multiline bool) {
	inner := indent + "  "
	open := func(text string) {
		b.WriteString(text)
		if multiline {
			b.WriteString(inner)
		}
	}
	separate := func() {
		b.WriteByte(',')
		if multiline {
			b.WriteString(inner)
		}
	}
	end := func(text string) {
		if multiline {
			b.WriteString(indent)
		}
		b.WriteString(text)
	}
	switch v := value.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		fmt.Fprint(b, v)
	case string:
		writeString(b, v)
	case json.Number:
		b.WriteString(v.String())
	case []string:
		list := make([]any, len(v))
		for i, s := range v {
			list[i] = s
		}
		writeJSON(b, list, indent, multiline)
	case []any:
		if len(v) == 0 {
			b.WriteString("[]")
			return
		}
		open("[")
		for i, item := range v {
			if i > 0 {
				separate()
			}
			writeJSON(b, item, inner, multiline)
		}
		end("]")
	case *pure.Object:
		if v.Len() == 0 {
			b.WriteString("{}")
			return
		}
		open("{")
		for i, k := range v.Keys() {
			if i > 0 {
				separate()
			}
			writeString(b, k)
			b.WriteByte(':')
			if multiline {
				b.WriteByte(' ')
			}
			writeJSON(b, v.At(k), inner, multiline)
		}
		end("}")
	default:
		b.WriteString(pure.Number(value).String())
	}
}

// writeString escapes what JSON requires and nothing more.
func writeString(b *strings.Builder, text string) {
	b.WriteByte('"')
	for _, r := range text {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		default:
			if r < 0x20 {
				fmt.Fprintf(b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
}
