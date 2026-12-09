package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// ParseDocuments reads a YAML stream into one value per document, in the shapes of pure.ParseJSON. Only the core
// schema types are resolved, so `on:` and `yes` stay texts and an unquoted date is a text.
func ParseDocuments(source string) ([]any, error) {
	decoder := yaml.NewDecoder(strings.NewReader(source))
	var documents []any
	for {
		var node yaml.Node
		err := decoder.Decode(&node)
		if errors.Is(err, io.EOF) {
			return documents, nil
		}
		if err != nil {
			return nil, err
		}
		documents = append(documents, toValue(&node))
	}
}

func toValue(node *yaml.Node) any {
	switch node.Kind {
	case yaml.DocumentNode:
		if len(node.Content) == 0 {
			return nil
		}
		return toValue(node.Content[0])
	case yaml.MappingNode:
		object := pure.NewObject()
		for i := 0; i+1 < len(node.Content); i += 2 {
			object.Set(node.Content[i].Value, toValue(node.Content[i+1]))
		}
		return object
	case yaml.SequenceNode:
		items := make([]any, 0, len(node.Content))
		for _, item := range node.Content {
			items = append(items, toValue(item))
		}
		return items
	case yaml.ScalarNode:
		return scalar(node)
	}
	return nil
}

func scalar(node *yaml.Node) any {
	switch node.ShortTag() {
	case "!!null":
		return nil
	case "!!bool":
		return strings.EqualFold(node.Value, "true")
	case "!!int":
		text := strings.ReplaceAll(node.Value, "_", "")
		if n, err := strconv.ParseInt(text, 0, 64); err == nil {
			return json.Number(strconv.FormatInt(n, 10))
		}
		if f, err := strconv.ParseFloat(text, 64); err == nil {
			return floatValue(f)
		}
		return node.Value
	case "!!float":
		return floatValue(parseFloat(node.Value))
	}
	return node.Value
}

func parseFloat(text string) float64 {
	switch strings.ToLower(strings.TrimLeft(text, "+")) {
	case ".nan":
		return math.NaN()
	case ".inf":
		return math.Inf(1)
	case "-.inf":
		return math.Inf(-1)
	}
	f, _ := strconv.ParseFloat(strings.ReplaceAll(text, "_", ""), 64)
	return f
}

// JSON cannot hold the non-finite floats, so they keep the spelling JavaScript's String() gives them.
func floatValue(f float64) any {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	}
	return json.Number(numberText(f))
}

// numberText writes a number as JavaScript's String() does for the usual range.
func numberText(f float64) string {
	if f == 0 {
		return "0"
	}
	if f == math.Trunc(f) && math.Abs(f) < 1e21 {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

// ParseMappings gives the mappings of a YAML stream, empty documents left out; what is none names its file.
func ParseMappings(source, file string) ([]*pure.Object, error) {
	fail := func(message string) error { return &YAMLError{Path: file, Message: message} }
	documents, err := ParseDocuments(source)
	if err != nil {
		first, _, _ := strings.Cut(err.Error(), "\n")
		return nil, fail(first)
	}
	for _, line := range strings.Split(source, "\n") {
		if isMergeKey(line) {
			return nil, fail(`a merge key "<<" is not YAML 1.2, write the keys out`)
		}
	}
	var mappings []*pure.Object
	for _, document := range documents {
		switch d := document.(type) {
		case nil:
		case *pure.Object:
			if d.Len() > 0 {
				mappings = append(mappings, d)
			}
		default:
			return nil, fail("a document is not a YAML mapping")
		}
	}
	return mappings, nil
}

func isMergeKey(line string) bool {
	rest := strings.TrimLeft(line, " \t")
	for strings.HasPrefix(rest, "- ") {
		rest = rest[2:]
	}
	rest, found := strings.CutPrefix(strings.TrimLeft(rest, " \t"), "<<")
	return found && strings.HasPrefix(strings.TrimLeft(rest, " \t"), ":")
}

// JSONText is the JSON of a value as the findings quote it.
func JSONText(value any) string {
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return pure.Text(value)
	}
	return strings.TrimSuffix(b.String(), "\n")
}
