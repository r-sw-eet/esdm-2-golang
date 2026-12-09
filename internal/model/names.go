package model

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Naming helpers. ESDM names are kebab-case; emitted code needs other forms, and these define wire strings.

// Studly is `order-item` to `OrderItem`; it splits on runs of `-`, `_` and space.
func Studly(value string) string {
	var b strings.Builder
	for _, part := range strings.FieldsFunc(value, func(r rune) bool { return r == '-' || r == '_' || r == ' ' }) {
		b.WriteString(upperFirst(part))
	}
	return b.String()
}

// Camel is `order-item` to `orderItem`.
func Camel(value string) string { return lowerFirst(Studly(value)) }

// Snake is `order-item` and `orderItem` to `order_item`.
func Snake(value string) string {
	var b strings.Builder
	var previous rune
	for i, c := range strings.ReplaceAll(value, "-", "_") {
		if c >= 'A' && c <= 'Z' && i > 0 && (previous >= 'a' && previous <= 'z' || previous >= '0' && previous <= '9') {
			b.WriteByte('_')
		}
		b.WriteRune(c)
		previous = c
	}
	return strings.ToLower(b.String())
}

func upperFirst(part string) string {
	first, size := utf8.DecodeRuneInString(part)
	if size == 0 {
		return ""
	}
	return string(unicode.ToUpper(first)) + part[size:]
}

func lowerFirst(part string) string {
	first, size := utf8.DecodeRuneInString(part)
	if size == 0 {
		return ""
	}
	return string(unicode.ToLower(first)) + part[size:]
}
