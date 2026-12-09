package gates

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/r-sw-eet/esdm-2-golang/internal/feel"
	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

const (
	searchFields = "esdm-extensions.io/search-fields"
	geoPoint     = "esdm-extensions.io/geo-point"
	facetsKey    = "esdm-extensions.io/facets"
)

var searchSettings = []string{
	"esdm-extensions.io/search-prefix",
	"esdm-extensions.io/search-typos",
	"esdm-extensions.io/search-second-spelling",
	"esdm-extensions.io/search-synonyms",
	"esdm-extensions.io/search-stemming",
	"esdm-extensions.io/search-prefixes",
}

var paging = []string{"page", "pageSize", "sort"}

// about are the JSON Schema words that check nothing.
var about = []string{"type", "description", "title", "default", "examples", "$comment"}

type refused struct{ code, message string }

func limit(schema *pure.Object, word string) (float64, bool) { return model.Float(schema.At(word)) }

func isWhole(f float64) bool { return f-math.Trunc(f) == 0 }

func plainText(value any) string {
	if s, ok := value.(string); ok {
		return s
	}
	return model.JSONText(value)
}

// uncheckedWords: a generated parser checks the words of a parameter by its type (0008 E7).
func uncheckedWords(name string, schema *pure.Object, nested bool, errors *[]refused) {
	ty := "undefined"
	if t, ok := schema.Get("type"); ok {
		ty = plainText(t)
	}
	var words []string
	switch {
	case ty == "string":
		words = []string{"enum", "maxLength", "format"}
	case ty == "integer" || ty == "number":
		words = []string{"enum", "minimum", "maximum"}
	case ty == "boolean":
	case ty == "array" && !nested:
		words = []string{"items"}
	default:
		*errors = append(*errors, refused{"0008 E7", fmt.Sprintf(`%s has the type "%s", which no query string carries`, name, ty)})
		return
	}
	for _, w := range schema.Keys() {
		if !slices.Contains(about, w) && !slices.Contains(words, w) {
			*errors = append(*errors, refused{"0008 E7", fmt.Sprintf(`%s has "%s", which no target checks`, name, w)})
		}
	}
	if format, ok := schema.Get("format"); ok && format != "date" && format != "date-time" {
		*errors = append(*errors, refused{"0008 E7", fmt.Sprintf("%s has the format %s, which no target checks", name, model.JSONText(format))})
	}
}

func fits(value any, ty string, schema *pure.Object) bool {
	number, isNumber := model.Float(value)
	var typed bool
	switch ty {
	case "integer":
		typed = isNumber && isWhole(number)
	case "number":
		typed = isNumber
	case "boolean":
		_, typed = value.(bool)
	default:
		_, typed = value.(string)
	}
	text, _ := value.(string)
	if !typed {
		return false
	}
	if known, ok := schema.At("enum").([]any); ok && !slices.ContainsFunc(known, func(k any) bool { return pure.Same(k, value) }) {
		return false
	}
	if low, ok := limit(schema, "minimum"); ok && isNumber && number < low {
		return false
	}
	if high, ok := limit(schema, "maximum"); ok && isNumber && number > high {
		return false
	}
	if most, ok := limit(schema, "maxLength"); ok && float64(utf8.RuneCountInString(text)) > most {
		return false
	}
	switch schema.At("format") {
	case "date":
		return pure.IsDay(text)
	case "date-time":
		_, ok := pure.InUTC(text)
		return ok
	}
	return true
}

// parameter: no word of a parameter is left unchecked at run time, and a default fits its own schema (E7, E8).
func parameter(field *model.Field) []refused {
	var errors []refused
	uncheckedWords(fmt.Sprintf(`parameter "%s"`, field.Name), field.Schema, false, &errors)
	if field.Element != nil {
		uncheckedWords(fmt.Sprintf(`an item of "%s"`, field.Name), field.Element.Schema, true, &errors)
	}
	if len(errors) > 0 || !field.HasDefault {
		return errors
	}
	values, isList := field.Default.([]any)
	var right bool
	switch {
	case isList && field.Element != nil:
		right = !slices.ContainsFunc(values, func(v any) bool { return !fits(v, field.Element.JSONType, field.Element.Schema) })
	case isList:
		right = field.IsCollection() && !slices.ContainsFunc(values, func(v any) bool { _, s := v.(string); return !s })
	default:
		right = !field.IsCollection() && fits(field.Default, field.JSONType, field.Schema)
	}
	// A page size above its maximum has its own code.
	most, hasMost := limit(field.Schema, "maximum")
	given, isNumber := model.Float(field.Default)
	tooLarge := field.Name == "pageSize" && hasMost && isNumber && given > most
	if !right && !tooLarge {
		errors = append(errors, refused{"0008 E8", fmt.Sprintf(`the default %s of "%s" breaks its own schema`, model.JSONText(field.Default), field.Name)})
	}
	return errors
}

func isTexts(field *model.Field) bool {
	return field != nil && (field.JSONType == "string" || field.IsCollection() && field.Element != nil && field.Element.JSONType == "string")
}

func listed(text string) []string {
	var out []string
	for _, part := range strings.Split(text, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// index is what a query needs to know of the search index of its read model.
type index struct {
	fields int
	geo    bool
}

func wholeNumber(text string) (uint64, bool) {
	for _, b := range []byte(text) {
		if b < '0' || b > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseUint(text, 10, 64)
	return n, err == nil
}

func isLetterOrDigit(c rune) bool { return unicode.IsLetter(c) || unicode.Is(unicode.Nd, c) }

func isWord(word string) bool {
	return word != "" && !strings.ContainsFunc(word, func(c rune) bool { return !isLetterOrDigit(c) })
}

func searchIndex(rm *model.ReadModel, errors *[]string) *index {
	name := rm.Name
	fail := func(code, message string) {
		*errors = append(*errors, fmt.Sprintf(`0009 %s: read model "%s": %s`, code, name, message))
	}
	_, hasFields := rm.Annotation(searchFields)
	_, hasPoint := rm.Annotation(geoPoint)
	if !rm.IsSearchIndex() && (hasFields || hasPoint) {
		fail("E1", "search-fields or geo-point without the paradigm search-index")
		return nil
	}
	raw, ok := rm.Annotation(searchFields)
	if !ok {
		for _, key := range searchSettings {
			if _, given := rm.Annotation(key); given {
				fail("E9", fmt.Sprintf(`"%s" without search-fields`, key))
			}
		}
		return nil
	}
	fields := 0
	for _, part := range listed(raw) {
		field, weight, valid := part, 1.0, true
		if f, w, cut := strings.Cut(part, "^"); cut {
			field = f
			parsed, err := strconv.ParseFloat(strings.TrimSpace(w), 64)
			weight, valid = parsed, err == nil
		}
		switch {
		case !isTexts(rm.Columns.Field(field)):
			fail("E2", fmt.Sprintf(`search field "%s" is not a string or string array of "%s"`, field, name))
		case !valid || !(weight > 0 && isWhole(weight*2)):
			fail("E2", fmt.Sprintf(`weight of "%s" is not a positive multiple of 0.5`, field))
		default:
			fields++
		}
	}
	setting := func(i int) (string, bool) { return rm.Annotation(searchSettings[i]) }
	if text, ok := setting(0); ok && text != "off" {
		if _, whole := wholeNumber(text); strings.HasPrefix(text, "0") || !whole {
			fail("E9", fmt.Sprintf(`search-prefix "%s" is not a whole number or off`, text))
		}
	}
	if text, ok := setting(1); ok && text != "off" {
		a, b, cut := strings.Cut(text, ",")
		low, okA := wholeNumber(strings.TrimSpace(a))
		high, okB := wholeNumber(strings.TrimSpace(b))
		if !(cut && okA && okB && 1 <= low && low <= high) {
			fail("E9", fmt.Sprintf(`search-typos "%s" is not "a, b" with 1 <= a <= b, or off`, text))
		}
	}
	if text, ok := setting(2); ok && text != "on" && text != "off" {
		fail("E9", fmt.Sprintf(`search-second-spelling "%s"`, text))
	}
	if text, ok := setting(4); ok && text != "off" && text != "light" {
		fail("E9", fmt.Sprintf(`search-stemming "%s"`, text))
	}
	synonyms, _ := setting(3)
	for _, line := range strings.Split(synonyms, "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		word, others, cut := strings.Cut(line, "=")
		right := cut && isWord(strings.TrimSpace(word))
		for _, w := range strings.Split(others, ",") {
			right = right && isWord(strings.TrimSpace(w))
		}
		if !right {
			fail("E9", fmt.Sprintf(`search-synonyms entry "%s" is not "a = b, c" of words`, line))
		}
	}
	if text, ok := setting(5); ok && text != "" {
		var named string
		rest, branches := strings.CutPrefix(strings.TrimSpace(text), "branches")
		if branches {
			rest = strings.TrimLeftFunc(rest, unicode.IsSpace)
			if rest == "" {
				named = "branchTitles"
			} else if after, colon := strings.CutPrefix(rest, ":"); colon {
				named = strings.TrimSpace(after)
			}
		}
		switch {
		case named == "":
			fail("E9", fmt.Sprintf(`search-prefixes "%s" is not "branches" or "branches: <fields>"`, text))
		case !slices.ContainsFunc(listed(named), rm.Columns.Has):
			fail("E9", fmt.Sprintf(`search-prefixes names no field of "%s"`, name))
		}
	}
	point, hasPoint := rm.Annotation(geoPoint)
	var parts []string
	if hasPoint {
		for _, p := range strings.Split(point, ",") {
			parts = append(parts, strings.TrimSpace(p))
		}
	}
	for _, field := range parts {
		if c := rm.Columns.Field(field); c == nil || c.JSONType != "number" || !c.Required {
			fail("E7", fmt.Sprintf(`geo-point field "%s" is not a required number`, field))
		}
	}
	if hasPoint && len(parts) != 2 {
		fail("E7", fmt.Sprintf("geo-point names %d fields, not two", len(parts)))
	}
	return &index{fields: fields, geo: hasPoint && len(parts) == 2}
}

// readModel are the gates of 0009 that need no query, so a read model nothing reads is judged as well.
func readModel(rm *model.ReadModel) model.Findings {
	var found model.Findings
	searchIndex(rm, &found.Errors)
	if _, ok := rm.Annotation(searchFields); rm.IsSearchIndex() && !ok {
		found.Warnings = append(found.Warnings, fmt.Sprintf(`0009 W1: read model "%s": search-index without search-fields`, rm.Name))
	}
	return found
}

// selector reads a constraint as far as it is a selector of 0008 section 2.
type selector struct {
	query  *model.Query
	rm     *model.ReadModel
	params []string
}

func (s *selector) column(node feel.Node) (bool, *refused) {
	p, ok := node.(*feel.Path)
	if !ok {
		return false, nil
	}
	if root, ok := p.Target.(*feel.Id); !ok || root.Name != "row" {
		return false, nil
	}
	if !s.rm.Columns.Has(p.Property) {
		return false, &refused{"0008 E2", fmt.Sprintf(`"row.%s" is not a field of the read model`, p.Property)}
	}
	return true, nil
}

func (s *selector) param(node feel.Node) (bool, *refused) {
	id, ok := node.(*feel.Id)
	if !ok {
		return false, nil
	}
	if !s.query.Parameters.Has(id.Name) {
		return false, &refused{"0008 E2", fmt.Sprintf(`"%s" is neither row nor a parameter`, id.Name)}
	}
	s.params = append(s.params, id.Name)
	return true, nil
}

func (s *selector) operand(node feel.Node) (bool, *refused) {
	if isLiteral(node) {
		return true, nil
	}
	return s.param(node)
}

func isLiteral(node feel.Node) bool {
	switch node.(type) {
	case *feel.Str, *feel.Num, *feel.Bool, *feel.Null:
		return true
	}
	return false
}

func (s *selector) read(node feel.Node) *refused {
	right, err := s.shape(node)
	if err != nil {
		return err
	}
	if !right {
		return &refused{"0008 E1", "not a selector of 0008 section 2"}
	}
	return nil
}

// shape tells whether the node has the form of a selector; a refusal names what is wrong with it.
func (s *selector) shape(node feel.Node) (bool, *refused) {
	switch n := node.(type) {
	case *feel.And:
		return s.pair(n.L, n.R)
	case *feel.Or:
		return s.pair(n.L, n.R)
	case *feel.Not:
		return true, s.read(n.E)
	case *feel.Bin:
		if !n.Op.IsComparison() {
			return false, nil
		}
		if left, err := s.column(n.L); err != nil || left {
			if err != nil {
				return false, err
			}
			right, err := s.column(n.R)
			if err != nil || right {
				return false, err
			}
			return s.operand(n.R)
		}
		if right, err := s.column(n.R); err != nil || right {
			if err != nil {
				return false, err
			}
			return s.operand(n.L)
		}
		// A parameter beside a literal asks whether it was given.
		if ok, err := s.operand(n.L); err != nil || !ok {
			return false, err
		}
		if ok, err := s.operand(n.R); err != nil || !ok {
			return false, err
		}
		return isLiteral(n.L) != isLiteral(n.R), nil
	case *feel.Call:
		if n.Func != "list contains" || len(n.Args) != 2 {
			return false, nil
		}
		if column, err := s.column(n.Args[1]); err != nil || column {
			if err != nil {
				return false, err
			}
			return s.param(n.Args[0])
		}
		if column, err := s.column(n.Args[0]); err != nil || !column {
			return false, err
		}
		return s.param(n.Args[1])
	case *feel.Quant:
		if n.Every {
			return false, nil
		}
		column, err := s.column(n.Collection)
		if err != nil || !column {
			return false, err
		}
		call, ok := n.Predicate.(*feel.Call)
		if !ok || call.Func != "list contains" || len(call.Args) != 2 {
			return false, nil
		}
		if id, ok := call.Args[1].(*feel.Id); !ok || id.Name != n.Variable {
			return false, nil
		}
		return s.param(call.Args[0])
	}
	return false, nil
}

func (s *selector) pair(l, r feel.Node) (bool, *refused) {
	if err := s.read(l); err != nil {
		return false, err
	}
	return true, s.read(r)
}

// queries are the gates of a query: parameters and selectors (0008), the search index (0009).
func queries(query *model.Query, rm *model.ReadModel) model.Findings {
	var errors, warnings []string
	at := func(code, message string) string { return fmt.Sprintf(`%s: query "%s": %s`, code, query.Name, message) }
	for _, c := range query.Constraints {
		if !c.Feel {
			warnings = append(warnings, at("0008 W1", fmt.Sprintf(`constraint "%s" is prose, so it is not applied`, c.Name)))
		}
	}
	list := query.IsList
	idx := searchIndex(rm, new([]string))
	items := model.Record(model.Record(query.Result.At("properties")).At("items"))
	if !list && items.At("type") == "array" {
		warnings = append(warnings, at("0008 W3", `a one-row result has an array property "items"`))
	}
	declared := query.Parameters.Field
	searches := idx != nil && idx.fields > 0
	hasPoint := searches && idx.geo

	for i := range query.Parameters.Fields {
		field := &query.Parameters.Fields[i]
		name := field.Name
		fail := func(code, message string) { errors = append(errors, at(code, message)) }
		for _, r := range parameter(field) {
			fail(r.code, r.message)
		}
		if slices.Contains(paging, name) {
			if !list {
				fail("0008 E6", fmt.Sprintf(`a one-row query declares the reserved "%s"`, name))
			}
			ty := "integer"
			if name == "sort" {
				ty = "string"
			}
			if field.JSONType != ty {
				fail("0008 E6", fmt.Sprintf(`"%s" must be of type %s`, name, ty))
			}
		}
		if name == "pageSize" {
			most, ok := limit(field.Schema, "maximum")
			given, isNumber := model.Float(field.Default)
			switch {
			case !ok:
				fail("0008 E4", "pageSize is declared without maximum")
			case isNumber && given > most:
				fail("0008 E4", "the default of pageSize is above its maximum")
			}
		}
		if name == "q" {
			if !list {
				fail("0009 E8", "a one-row query declares q")
			}
			if !searches {
				fail("0009 E3", "q without search fields")
			}
			if _, ok := limit(field.Schema, "maxLength"); field.JSONType != "string" || !ok {
				fail("0009 E3", "q must be a string with a maxLength")
			}
		}
		if name == "near" {
			if !list {
				fail("0009 E8", "a one-row query declares near")
			}
			if field.JSONType != "string" {
				fail("0009 E6", "near must be a string")
			}
			if !hasPoint {
				fail("0009 E6", "near without a geo-point on the read model")
			}
		}
	}

	names := NamesOf(&query.Parameters).With("row", feel.ObjectType(NamesOf(&rm.Columns)))
	sel := &selector{query: query, rm: rm}
	compiled := 0
	for _, rule := range query.Constraints {
		if !rule.Feel {
			continue
		}
		of := func(code, message string) string {
			return at(code, fmt.Sprintf(`constraint "%s": %s`, rule.Name, message))
		}
		node, err := feel.Parse(rule.Rule)
		if err != nil {
			errors = append(errors, of("0008 E1", parseMessage(err)))
			continue
		}
		if r := sel.read(node); r != nil {
			errors = append(errors, of(r.code, r.message))
			continue
		}
		compiled++
		for _, e := range feel.Check(node, names, feel.WantPredicate) {
			errors = append(errors, of("0008 E2", e.Message))
		}
	}
	free := func(name string) bool { return !slices.Contains(paging, name) && name != "q" && name != "near" }
	if compiled > 0 {
		for _, f := range query.Parameters.Fields {
			if free(f.Name) && !slices.Contains(sel.params, f.Name) {
				errors = append(errors, at("0008 E5", fmt.Sprintf(`parameter "%s" is named by no constraint`, f.Name)))
			}
		}
	} else if !list && len(query.Parameters.Fields) > 1 {
		warnings = append(warnings, at("0008 W2", "only the first parameter looks up the key"))
	}

	if sort := declared("sort"); sort != nil {
		orders, ok := sort.Schema.At("enum").([]any)
		if !ok {
			errors = append(errors, at("0008 E6", `"sort" has no enum, so no order is defined`))
		}
		for _, raw := range orders {
			order := plainText(raw)
			for _, part := range strings.Split(order, ",") {
				name, descending := strings.CutPrefix(part, "-")
				if name == "relevance" || name == "distance" {
					code := "0009 E6"
					if name == "relevance" {
						code = "0009 E5"
					}
					if descending {
						errors = append(errors, at(code, fmt.Sprintf(`"-%s" is not allowed`, name)))
					}
					if name == "relevance" && declared("q") == nil {
						errors = append(errors, at(code, "relevance without q"))
					}
					if name == "distance" && (!hasPoint || declared("near") == nil) {
						errors = append(errors, at(code, "distance needs a geo-point and near"))
					}
					continue
				}
				c := rm.Columns.Field(name)
				switch {
				case c == nil || !c.Required:
					errors = append(errors, at("0008 E3", fmt.Sprintf(`sort "%s" names "%s", which is not a required field`, order, name)))
				case !slices.Contains([]string{"string", "number", "integer", "boolean"}, c.JSONType):
					errors = append(errors, at("0008 E3", fmt.Sprintf(`sort "%s" names "%s", whose type %s has no order`, order, name, c.JSONType)))
				}
			}
		}
	}

	if facets, ok := query.Annotation(facetsKey); ok {
		if !searches {
			errors = append(errors, at("0009 E4", fmt.Sprintf(`facets "%s" on "%s", which is no search index`, facets, rm.Name)))
		} else {
			if !list {
				errors = append(errors, at("0009 E8", "a one-row query carries facets"))
			}
			for _, facet := range listed(facets) {
				if !isTexts(rm.Columns.Field(facet)) {
					errors = append(errors, at("0009 E4", fmt.Sprintf(`facet "%s" is not a string or string array`, facet)))
				}
			}
		}
	}
	if searches && declared("q") == nil {
		for _, name := range []string{"search", "query", "text"} {
			if declared(name) != nil {
				warnings = append(warnings, at("0009 W2", fmt.Sprintf(`"%s" probably means q`, name)))
			}
		}
	}
	return model.Findings{Errors: unique(errors), Warnings: warnings}
}
