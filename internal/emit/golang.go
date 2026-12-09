package emit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/format"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// exported is the exported Go name of a model name; a name that starts with a digit gets a letter first.
func exported(name string) string {
	out := model.Studly(name)
	if out == "" || !unicode.IsLetter([]rune(out)[0]) {
		out = "X" + out
	}
	return out
}

// predeclared are the names a local variable must not shadow, beside the keywords.
var predeclared = []string{
	"any", "append", "bool", "cap", "clear", "close", "copy", "delete", "error", "false", "float64", "int64", "len",
	"make", "max", "min", "new", "nil", "panic", "print", "println", "recover", "string", "true",
}

// local is a Go name for a local variable of a model name, never one of the names taken in its function.
func local(name string, taken ...string) string {
	out := model.Camel(name)
	if out == "" || !unicode.IsLetter([]rune(out)[0]) {
		out = "x" + out
	}
	for token.IsKeyword(out) || slices.Contains(predeclared, out) || slices.Contains(taken, out) {
		out += "Value"
	}
	return out
}

// key is the JSON key of a field: camelCase of its model name.
func key(name string) string { return model.Camel(name) }

// packageName is the Go package of a bounded context: its name in lower case letters and digits.
func packageName(context string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(context) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' && b.Len() > 0 {
			b.WriteRune(r)
		}
	}
	out := b.String()
	switch {
	case out == "":
		out = "context"
	case token.IsKeyword(out) || slices.Contains([]string{"esdm", "main", "context", "http", "mongo", "json", "errors", "testing"}, out):
	default:
		return out
	}
	return out + "domain"
}

// goType is the Go type of a field's value: the JSON types the parser gives, any for the rest.
func goType(f *model.Field) string {
	switch f.JSONType {
	case "string":
		return "string"
	case "boolean":
		return "bool"
	case "integer", "number":
		return "json.Number"
	}
	return "any"
}

// jsonDefault is a field's model default, else the empty value of its type, never null for a typed field.
func jsonDefault(f *model.Field) any {
	if f.HasDefault {
		return f.Default
	}
	return emptyOf(f)
}

func emptyOf(f *model.Field) any {
	switch f.JSONType {
	case "string":
		return ""
	case "boolean":
		return false
	case "integer", "number":
		return json.Number("0")
	case "array":
		return []any{}
	case "object":
		return pure.NewObject()
	}
	return nil
}

// rowDefault is what a read-model row gets for a column no event fills: its default, else null unless required.
func rowDefault(f *model.Field) any {
	if !f.HasDefault && !f.Required {
		return nil
	}
	return jsonDefault(f)
}

// literal is a JSON value as a Go expression of the runtime's JSON types.
func literal(value any) string {
	switch v := value.(type) {
	case nil:
		return "nil"
	case bool:
		return strconv.FormatBool(v)
	case string:
		return strconv.Quote(v)
	case json.Number:
		return fmt.Sprintf("json.Number(%q)", v.String())
	case []any:
		items := make([]string, len(v))
		for i, item := range v {
			items[i] = literal(item)
		}
		return "[]any{" + strings.Join(items, ", ") + "}"
	case *pure.Object:
		pairs := make([]string, 0, 2*v.Len())
		for _, k := range v.Keys() {
			pairs = append(pairs, strconv.Quote(k), literal(v.At(k)))
		}
		return "esdm.NewObject(" + strings.Join(pairs, ", ") + ")"
	}
	return literal(pure.Number(value))
}

// typedLiteral is a JSON value as a Go value of the field's type.
func typedLiteral(f *model.Field, value any) string {
	text := literal(value)
	if goType(f) == "any" && value != nil {
		return "any(" + text + ")"
	}
	return text
}

// rawString is a Go string literal of a text, a raw one where the text allows it.
func rawString(text string) string {
	if strings.Contains(text, "`") || strings.Contains(text, "\r") {
		return strconv.Quote(text)
	}
	return "`" + text + "`"
}

// lines builds source text line by line.
type lines struct{ bytes.Buffer }

func (l *lines) add(format string, args ...any) {
	fmt.Fprintf(&l.Buffer, format, args...)
	l.WriteByte('\n')
}

func (l *lines) blank() { l.WriteByte('\n') }

// imports is the import block of a Go file for the packages its code uses, standard ones first.
func imports(module, code string, more ...string) string {
	type pkg struct{ path, use string }
	standard := []pkg{
		{"context", "context."}, {"encoding/json", "json."}, {"errors", "errors."}, {"net/http", "http."}, {"testing", "testing."},
	}
	var groups [3][]string
	for _, p := range standard {
		if strings.Contains(code, p.use) {
			groups[0] = append(groups[0], p.path)
		}
	}
	if strings.Contains(code, "mongo.") {
		groups[1] = append(groups[1], "go.mongodb.org/mongo-driver/v2/mongo")
	}
	if strings.Contains(code, "esdm.") {
		groups[2] = append(groups[2], module+"/esdm")
	}
	groups[2] = append(groups[2], more...)
	var parts []string
	for _, group := range groups {
		if len(group) == 0 {
			continue
		}
		quoted := make([]string, len(group))
		for i, path := range group {
			quoted[i] = "\t" + strconv.Quote(path)
		}
		parts = append(parts, strings.Join(quoted, "\n"))
	}
	if len(parts) == 0 {
		return ""
	}
	return "import (\n" + strings.Join(parts, "\n\n") + "\n)\n\n"
}

// gofmt formats an emitted Go file; a file that does not parse is a fault of the generator.
func gofmt(path, source string) (string, error) {
	formatted, err := format.Source([]byte(source))
	if err != nil {
		return "", fmt.Errorf("the emitted %s does not parse: %w\n%s", path, err, numbered(source))
	}
	return string(formatted), nil
}

func numbered(source string) string {
	var b strings.Builder
	for i, line := range strings.Split(source, "\n") {
		fmt.Fprintf(&b, "%4d %s\n", i+1, line)
	}
	return b.String()
}
