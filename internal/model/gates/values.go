package gates

import (
	"fmt"
	"math"
	"slices"

	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

var jsonTypes = []string{"string", "integer", "number", "boolean", "array", "object", "null"}

// unchecked are the words that narrow a value and that no generator checks.
var unchecked = []string{
	"pattern", "allOf", "anyOf", "oneOf", "not", "if", "then", "else", "$ref", "$dynamicRef", "contains", "minContains", "maxContains", "prefixItems",
	"additionalItems", "unevaluatedItems", "additionalProperties", "unevaluatedProperties", "patternProperties", "propertyNames", "minProperties",
	"maxProperties", "dependencies", "dependentRequired", "dependentSchemas",
}

// admits tells whether a checked word may have this value; known is false for a word that is not checked.
func admits(word string, value any) (right, known bool) {
	isType := func(t any) bool { s, ok := t.(string); return ok && slices.Contains(jsonTypes, s) }
	number, isNumber := model.Float(value)
	switch word {
	case "type":
		if types, ok := value.([]any); ok {
			return len(types) > 0 && !slices.ContainsFunc(types, func(t any) bool { return !isType(t) }), true
		}
		return isType(value), true
	case "enum":
		known, ok := value.([]any)
		return ok && len(known) > 0, true
	case "const", "items":
		return true, true
	case "minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum":
		return isNumber, true
	case "multipleOf":
		return isNumber && number > 0, true
	case "minLength", "maxLength", "minItems", "maxItems":
		return isNumber && number >= 0 && number == math.Trunc(number), true
	case "format":
		_, ok := value.(string)
		return ok, true
	case "uniqueItems":
		_, ok := value.(bool)
		return ok, true
	case "required":
		names, ok := value.([]any)
		return ok && !slices.ContainsFunc(names, func(n any) bool { _, s := n.(string); return !s }), true
	case "properties":
		_, ok := value.(*pure.Object)
		return ok, true
	}
	return false, false
}

func admitsAll(schema any) bool {
	if schema == true {
		return true
	}
	o, ok := schema.(*pure.Object)
	return ok && o.Len() == 0
}

// words gives one finding per word that is not checked or has a value it cannot have.
func words(schema any, at string, found *model.Findings) {
	if admitsAll(schema) {
		return
	}
	object, ok := schema.(*pure.Object)
	if !ok {
		found.Errors = append(found.Errors, fmt.Sprintf("%s has the schema %s, which is none a value can have", at, model.JSONText(schema)))
		return
	}
	for _, word := range object.Keys() {
		value := object.At(word)
		format, isText := value.(string)
		otherFormat := word == "format" && !(isText && (format == "date" || format == "date-time"))
		right, known := admits(word, value)
		switch {
		case slices.Contains(unchecked, word) && !admitsAll(value):
			found.Warnings = append(found.Warnings, fmt.Sprintf(`%s has "%s", which is not checked`, at, word))
		case otherFormat:
			shown := format
			if !isText {
				shown = model.JSONText(value)
			}
			found.Warnings = append(found.Warnings, fmt.Sprintf(`%s has the format "%s", which is not checked`, at, shown))
		case known && !right:
			found.Errors = append(found.Errors, fmt.Sprintf(`%s has "%s" with the value %s`, at, word, model.JSONText(value)))
		case word == "items":
			words(value, "an item of "+at, found)
		case word == "properties":
			properties := model.Record(value)
			for _, name := range properties.Keys() {
				words(properties.At(name), fmt.Sprintf(`"%s" of %s`, name, at), found)
			}
		}
	}
}

func ofCommand(aggregate *model.Aggregate, command *model.Command) model.Findings {
	var found model.Findings
	isUnchecked := func(word string, value any) bool { return slices.Contains(unchecked, word) && !admitsAll(value) }
	for _, word := range command.Data.Raw.Keys() {
		if word == "type" || word == "properties" || word == "required" {
			continue
		}
		value := command.Data.Raw.At(word)
		if _, known := admits(word, value); known || isUnchecked(word, value) {
			found.Warnings = append(found.Warnings, fmt.Sprintf(`its data has "%s", which is not checked`, word))
		}
	}
	for i := range command.Data.Fields {
		field := &command.Data.Fields[i]
		// The identity is judged by its own rule (1002), so the words of its schema are not asked.
		if !aggregate.Free && field.Name == aggregate.IdentityField {
			for _, word := range field.Schema.Keys() {
				if _, known := admits(word, field.Schema.At(word)); word != "type" && (known || slices.Contains(unchecked, word)) {
					found.Warnings = append(found.Warnings, fmt.Sprintf(`the identity "%s" has "%s", which is not checked`, field.Name, word))
				}
			}
			continue
		}
		before := len(found.Errors)
		words(field.Schema, quote(field.Name), &found)
		if !field.HasDefault || len(found.Errors) > before {
			continue
		}
		value := pure.Clone(field.Default)
		if issues := pure.Judge(&value, field.Schema); len(issues) > 0 {
			found.Errors = append(found.Errors, fmt.Sprintf(`the default %s of "%s" %s`, model.JSONText(field.Default), field.Name, issues[0].Message))
		}
	}
	prefix := func(texts []string) []string {
		out := make([]string, len(texts))
		for i, t := range texts {
			out[i] = fmt.Sprintf(`core: command "%s": %s`, command.Name, t)
		}
		return out
	}
	return model.Findings{Errors: prefix(found.Errors), Warnings: prefix(found.Warnings)}
}

// values are the value words of the commands' JSON Schemas: which are checked when a command comes from outside.
func values(m *model.Model) model.Findings {
	var found model.Findings
	for _, p := range commands(m) {
		found.Extend(ofCommand(p.aggregate, p.command))
	}
	return found
}
