package feel

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// Value is a FEEL value in its JSON shape: nil, bool, float64, string, []any or map[string]any.
// Dates are ISO-8601 texts and numbers are binary64.
type Value = any

// nowMillis is the clock today() and now() read; tests stop it.
var nowMillis = func() int64 { return time.Now().UnixMilli() }

const (
	dayMillis = 86_400_000
	maxExact  = 9_007_199_254_740_992.0
)

// NumValue turns a binary64 result into a value; a non-finite one is FEEL's null.
func NumValue(x float64) Value {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return nil
	}
	return x
}

func asNumber(v Value) (float64, bool) {
	x, ok := v.(float64)
	return x, ok
}

// Truthy is the answer of a predicate site: null, or anything but true, fails.
func Truthy(v Value) bool {
	b, ok := v.(bool)
	return ok && b
}

func isFalse(v Value) bool {
	b, ok := v.(bool)
	return ok && !b
}

// And3 is three-valued `and`; r runs only when l is not false.
func And3(l Value, r func() Value) Value {
	if isFalse(l) {
		return false
	}
	right := r()
	switch {
	case isFalse(right):
		return false
	case Truthy(l) && Truthy(right):
		return true
	}
	return nil
}

// Or3 is three-valued `or`; r runs only when l is not true.
func Or3(l Value, r func() Value) Value {
	if Truthy(l) {
		return true
	}
	right := r()
	switch {
	case Truthy(right):
		return true
	case isFalse(l) && isFalse(right):
		return false
	}
	return nil
}

func Not3(v Value) Value {
	if b, ok := v.(bool); ok {
		return !b
	}
	return nil
}

type valueKind int

const (
	kindNull valueKind = iota
	kindBool
	kindNumber
	kindText
	kindList
	kindObject
	kindOther
)

func kindOf(v Value) valueKind {
	switch v.(type) {
	case nil:
		return kindNull
	case bool:
		return kindBool
	case float64:
		return kindNumber
	case string:
		return kindText
	case []any:
		return kindList
	case map[string]any:
		return kindObject
	}
	return kindOther
}

// Equal is FEEL equality of two values: lists by their items in order, objects by keys whatever their order.
func Equal(l, r Value) bool {
	switch a := l.(type) {
	case nil:
		return r == nil
	case bool:
		b, ok := r.(bool)
		return ok && a == b
	case float64:
		b, ok := r.(float64)
		return ok && a == b
	case string:
		b, ok := r.(string)
		return ok && a == b
	case []any:
		b, ok := r.([]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for i := range a {
			if !Equal(a[i], b[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		b, ok := r.(map[string]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for k, x := range a {
			y, has := b[k]
			if !has || !Equal(x, y) {
				return false
			}
		}
		return true
	}
	return false
}

// Eq: null equals null and nothing else; between two types the answer is null.
func Eq(l, r Value) Value {
	if l == nil || r == nil {
		return l == nil && r == nil
	}
	if kindOf(l) != kindOf(r) {
		return nil
	}
	return Equal(l, r)
}

func Ne(l, r Value) Value { return Not3(Eq(l, r)) }

// ordered compares numbers by value and texts by code point (ISO dates order that way); nothing else has an order.
func ordered(l, r Value, test func(int) bool) Value {
	if a, ok := l.(float64); ok {
		if b, ok := r.(float64); ok {
			switch {
			case a < b:
				return test(-1)
			case a > b:
				return test(1)
			}
			return test(0)
		}
	}
	if a, ok := l.(string); ok {
		if b, ok := r.(string); ok {
			return test(strings.Compare(a, b))
		}
	}
	return nil
}

func Lt(l, r Value) Value { return ordered(l, r, func(o int) bool { return o < 0 }) }
func Le(l, r Value) Value { return ordered(l, r, func(o int) bool { return o <= 0 }) }
func Gt(l, r Value) Value { return ordered(l, r, func(o int) bool { return o > 0 }) }
func Ge(l, r Value) Value { return ordered(l, r, func(o int) bool { return o >= 0 }) }

// instants reads two texts as moments in milliseconds; a date is its midnight in UTC.
func instants(l, r Value) (Value, Value, bool) {
	a, aok := l.(string)
	b, bok := r.(string)
	if !aok || !bok {
		return nil, nil, false
	}
	x, _, xok := moment(a)
	y, _, yok := moment(b)
	if !xok || !yok {
		return nil, nil, false
	}
	return float64(x), float64(y), true
}

// EqTime: a text that is no date equals the same text only.
func EqTime(l, r Value) Value {
	if a, b, ok := instants(l, r); ok {
		return Eq(a, b)
	}
	return Eq(l, r)
}

func NeTime(l, r Value) Value { return Not3(EqTime(l, r)) }

func orderedTime(l, r Value, f func(Value, Value) Value) Value {
	if a, b, ok := instants(l, r); ok {
		return f(a, b)
	}
	return nil
}

func LtTime(l, r Value) Value { return orderedTime(l, r, Lt) }
func LeTime(l, r Value) Value { return orderedTime(l, r, Le) }
func GtTime(l, r Value) Value { return orderedTime(l, r, Gt) }
func GeTime(l, r Value) Value { return orderedTime(l, r, Ge) }

func arithmetic(l, r Value, f func(a, b float64) float64) Value {
	a, aok := asNumber(l)
	b, bok := asNumber(r)
	if !aok || !bok {
		return nil
	}
	return NumValue(f(a, b))
}

// Add and the other arithmetic are always real-valued: 7 / 2 is 3.5, never integer division.
func Add(l, r Value) Value { return arithmetic(l, r, func(a, b float64) float64 { return a + b }) }
func Sub(l, r Value) Value { return arithmetic(l, r, func(a, b float64) float64 { return a - b }) }
func Mul(l, r Value) Value { return arithmetic(l, r, func(a, b float64) float64 { return a * b }) }

// Div: a zero divisor yields null, so every order comparison against the quotient is null.
func Div(l, r Value) Value {
	if b, ok := asNumber(r); ok && b == 0 {
		return nil
	}
	return arithmetic(l, r, func(a, b float64) float64 { return a / b })
}

func Negate(v Value) Value {
	if x, ok := asNumber(v); ok {
		return NumValue(-x)
	}
	return nil
}

// IsIn is `x in [p, q]`: true or false, never null; a null matches a null item only.
func IsIn(v Value, list []Value) Value {
	for _, item := range list {
		if Truthy(Eq(v, item)) {
			return true
		}
	}
	return false
}

func IsInTime(v Value, list []Value) Value {
	for _, item := range list {
		if Truthy(EqTime(v, item)) {
			return true
		}
	}
	return false
}

// Property is `a.b`: null through null, a non-object or a missing key.
func Property(v Value, name string) Value {
	if o, ok := v.(map[string]any); ok {
		return o[name]
	}
	return nil
}

// Every is true when the predicate holds for every item, false when it is false for one, else null.
func Every(collection Value, predicate func(Value) Value) Value {
	items, ok := collection.([]any)
	if !ok {
		return nil
	}
	var all Value = true
	for _, item := range items {
		all = And3(all, func() Value { return predicate(item) })
	}
	return all
}

func Some(collection Value, predicate func(Value) Value) Value {
	items, ok := collection.([]any)
	if !ok {
		return nil
	}
	var found Value = false
	for _, item := range items {
		found = Or3(found, func() Value { return predicate(item) })
	}
	return found
}

// FilterList keeps the items for which predicate holds; null for a non-list.
func FilterList(collection Value, predicate func(Value) bool) Value {
	items, ok := collection.([]any)
	if !ok {
		return nil
	}
	kept := []any{}
	for _, item := range items {
		if predicate(item) {
			kept = append(kept, item)
		}
	}
	return kept
}

// ListContains is `list contains(list, element)`: null when list is not a list.
func ListContains(collection, element Value) Value {
	if items, ok := collection.([]any); ok {
		return IsIn(element, items)
	}
	return nil
}

func ListContainsTime(collection, element Value) Value {
	if items, ok := collection.([]any); ok {
		return IsInTime(element, items)
	}
	return nil
}

func Count(v Value) Value {
	if items, ok := v.([]any); ok {
		return float64(len(items))
	}
	return nil
}

// Sum adds in list order as binary64; the sum of nothing is 0, an item that is no number makes it null.
func Sum(v Value) Value {
	items, ok := v.([]any)
	if !ok {
		return nil
	}
	total := 0.0
	for _, item := range items {
		x, ok := asNumber(item)
		if !ok {
			return nil
		}
		total += x
	}
	if total == 0 {
		total = 0 // a sum of -0 items is 0
	}
	return NumValue(total)
}

func stringTest(l, r Value, f func(a, b string) bool) Value {
	a, aok := l.(string)
	b, bok := r.(string)
	if !aok || !bok {
		return nil
	}
	return f(a, b)
}

func StartsWith(l, r Value) Value { return stringTest(l, r, strings.HasPrefix) }
func EndsWith(l, r Value) Value   { return stringTest(l, r, strings.HasSuffix) }
func Contains(l, r Value) Value   { return stringTest(l, r, strings.Contains) }

func floorDiv(a, b int64) int64 {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}

func floorMod(a, b int64) int64 { return a - floorDiv(a, b)*b }

func daysFromCivil(y, m, d int64) int64 {
	if m <= 2 {
		y--
	}
	era := floorDiv(y, 400)
	yoe := y - era*400
	doy := (153*((m+9)%12)+2)/5 + d - 1
	doe := yoe*365 + yoe/4 - yoe/100 + doy
	return era*146_097 + doe - 719_468
}

func civilFromDays(z int64) (int64, int64, int64) {
	z += 719_468
	era := floorDiv(z, 146_097)
	doe := z - era*146_097
	yoe := (doe - doe/1460 + doe/36_524 - doe/146_096) / 365
	doy := doe - (365*yoe + yoe/4 - yoe/100)
	mp := (5*doy + 2) / 153
	d := doy - (153*mp+2)/5 + 1
	m := mp - 9
	if mp < 10 {
		m = mp + 3
	}
	y := yoe + era*400
	if m <= 2 {
		y++
	}
	return y, m, d
}

// two reads the two digits at `at` when they are digits and at most max.
func two(b string, at int, max int64) (int64, bool) {
	if at+2 > len(b) || !isDigit(rune(b[at])) || !isDigit(rune(b[at+1])) {
		return 0, false
	}
	n := int64(b[at]-'0')*10 + int64(b[at+1]-'0')
	return n, n <= max
}

// inRange is the years 0001 to 9999: what every language of the family can hold.
func inRange(millis int64) bool {
	return millis >= -62_135_596_800_000 && millis <= 253_402_300_799_999
}

// moment is the instant of a date or date-time text in milliseconds, and whether it has a time of day.
func moment(s string) (int64, bool, bool) {
	century, ok1 := two(s, 0, 99)
	yy, ok2 := two(s, 2, 99)
	month, ok3 := two(s, 5, 12)
	day, ok4 := two(s, 8, 31)
	if !ok1 || !ok2 || !ok3 || month == 0 || !ok4 || s[4] != '-' || s[7] != '-' {
		return 0, false, false
	}
	year := century*100 + yy
	days := daysFromCivil(year, month, day)
	if y, m, d := civilFromDays(days); y != year || m != month || d != day {
		return 0, false, false
	}
	if len(s) == 10 {
		at := days * dayMillis
		return at, false, inRange(at)
	}
	hour, ok1 := two(s, 11, 23)
	minute, ok2 := two(s, 14, 59)
	if !ok1 || !ok2 || s[10] != 'T' || s[13] != ':' {
		return 0, false, false
	}
	at := 16
	millis := (hour*60 + minute) * 60_000
	if at < len(s) && s[at] == ':' {
		second, ok := two(s, at+1, 59)
		if !ok {
			return 0, false, false
		}
		millis += second * 1000
		at += 3
		if at < len(s) && s[at] == '.' {
			digits := 0
			for at+1+digits < len(s) && isDigit(rune(s[at+1+digits])) {
				digits++
			}
			if digits == 0 {
				return 0, false, false
			}
			var fraction int64
			for i := 0; i < 3; i++ {
				fraction *= 10
				if i < digits {
					fraction += int64(s[at+1+i] - '0')
				}
			}
			millis += fraction
			at += 1 + digits
		}
	}
	var offset int64
	switch {
	case at == len(s):
	case s[at] == 'Z' && len(s) == at+1:
	case (s[at] == '+' || s[at] == '-') && len(s) == at+6 && s[at+3] == ':':
		h, ok1 := two(s, at+1, 23)
		m, ok2 := two(s, at+4, 59)
		if !ok1 || !ok2 {
			return 0, false, false
		}
		offset = h*60 + m
		if s[at] == '-' {
			offset = -offset
		}
	default:
		return 0, false, false
	}
	instant := days*dayMillis + millis - offset*60_000
	return instant, true, inRange(instant)
}

func formatDate(days int64) string {
	y, m, d := civilFromDays(days)
	return fmt.Sprintf("%04d-%02d-%02d", y, m, d)
}

func formatMoment(ms int64) string {
	ofDay := floorMod(ms, dayMillis)
	return fmt.Sprintf("%sT%02d:%02d:%02d.%03dZ", formatDate(floorDiv(ms, dayMillis)),
		ofDay/3_600_000, ofDay/60_000%60, ofDay/1000%60, ofDay%1000)
}

// Date is `date(x)`: the day of a date or date-time text in UTC, null when it is none.
func Date(v Value) Value {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	ms, _, ok := moment(s)
	if !ok {
		return nil
	}
	return formatDate(floorDiv(ms, dayMillis))
}

// DatePlusDays keeps a date a date; a date-time keeps its time of day, in UTC with milliseconds.
func DatePlusDays(v Value, days int64) Value {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	ms, timed, ok := moment(s)
	if !ok || days > math.MaxInt64/dayMillis || days < math.MinInt64/dayMillis {
		return nil
	}
	shift := days * dayMillis
	if ms > 0 && shift > math.MaxInt64-ms || ms < 0 && shift < math.MinInt64-ms {
		return nil
	}
	shifted := shift + ms
	if !inRange(shifted) {
		return nil
	}
	if timed {
		return formatMoment(shifted)
	}
	return formatDate(floorDiv(shifted, dayMillis))
}

// Today is the UTC date as YYYY-MM-DD.
func Today() Value { return formatDate(floorDiv(nowMillis(), dayMillis)) }

// Now is a UTC ISO timestamp with milliseconds, YYYY-MM-DDTHH:MM:SS.mmmZ.
func Now() Value { return formatMoment(nowMillis()) }

// AsInteger lets only an integral number fill an integer field; 93.5 does not silently become 93.
func AsInteger(v Value) (int64, bool) {
	x, ok := asNumber(v)
	if !ok || x != math.Trunc(x) || math.Abs(x) >= maxExact {
		return 0, false
	}
	return int64(x), true
}
