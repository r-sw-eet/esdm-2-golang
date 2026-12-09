// Package esdm is the runtime of the app: the event store, the write side, errors, failures and the HTTP door.
package esdm

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
)

// Object is a JSON object that keeps the order of its keys, as schemas of the model are read in their order.
type Object struct {
	keys   []string
	values map[string]any
}

// NewObject makes an object of key and value pairs in their order.
func NewObject(pairs ...any) *Object {
	o := &Object{values: map[string]any{}}
	for i := 0; i+1 < len(pairs); i += 2 {
		o.Set(pairs[i].(string), pairs[i+1])
	}
	return o
}

// Keys are the keys in their order.
func (o *Object) Keys() []string {
	if o == nil {
		return nil
	}
	return o.keys
}

// Len is the number of keys.
func (o *Object) Len() int {
	if o == nil {
		return 0
	}
	return len(o.keys)
}

// Get is the value of a key and whether the object has it.
func (o *Object) Get(key string) (any, bool) {
	if o == nil {
		return nil, false
	}
	v, ok := o.values[key]
	return v, ok
}

// At is the value of a key, nil when there is none.
func (o *Object) At(key string) any {
	v, _ := o.Get(key)
	return v
}

// Has tells whether the object has the key.
func (o *Object) Has(key string) bool {
	_, ok := o.Get(key)
	return ok
}

// Set puts a value under a key; a new key goes last.
func (o *Object) Set(key string, value any) {
	if o.values == nil {
		o.values = map[string]any{}
	}
	if _, ok := o.values[key]; !ok {
		o.keys = append(o.keys, key)
	}
	o.values[key] = value
}

// Delete removes a key.
func (o *Object) Delete(key string) {
	if _, ok := o.values[key]; !ok {
		return
	}
	delete(o.values, key)
	for i, k := range o.keys {
		if k == key {
			o.keys = append(o.keys[:i:i], o.keys[i+1:]...)
			return
		}
	}
}

// MarshalJSON writes the keys in their order.
func (o *Object) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, key := range o.Keys() {
		if i > 0 {
			b.WriteByte(',')
		}
		name, err := json.Marshal(key)
		if err != nil {
			return nil, err
		}
		b.Write(name)
		b.WriteByte(':')
		inner, err := json.Marshal(o.values[key])
		if err != nil {
			return nil, err
		}
		b.Write(inner)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// UnmarshalJSON reads an object and keeps the order of its keys.
func (o *Object) UnmarshalJSON(data []byte) error {
	v, err := ParseJSON(data)
	if err != nil {
		return err
	}
	read, ok := v.(*Object)
	if !ok {
		return errors.New("not a JSON object")
	}
	*o = *read
	return nil
}

// ParseJSON reads one JSON value: objects as *Object, numbers as json.Number with their text, lists as []any.
func ParseJSON(data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	v, err := next(decoder)
	if err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errors.New("more than one JSON value")
	}
	return v, nil
}

func next(decoder *json.Decoder) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	switch t := token.(type) {
	case json.Delim:
		switch t {
		case '{':
			o := NewObject()
			for decoder.More() {
				key, err := decoder.Token()
				if err != nil {
					return nil, err
				}
				inner, err := next(decoder)
				if err != nil {
					return nil, err
				}
				o.Set(key.(string), inner)
			}
			_, err := decoder.Token()
			return o, err
		case '[':
			list := []any{}
			for decoder.More() {
				inner, err := next(decoder)
				if err != nil {
					return nil, err
				}
				list = append(list, inner)
			}
			_, err := decoder.Token()
			return list, err
		}
		return nil, fmt.Errorf("unexpected %v", t)
	default:
		return t, nil
	}
}

// Number makes a JSON number of a Go number.
func Number(n any) json.Number {
	switch x := n.(type) {
	case int:
		return json.Number(strconv.Itoa(x))
	case int64:
		return json.Number(strconv.FormatInt(x, 10))
	case float64:
		return json.Number(strconv.FormatFloat(x, 'g', -1, 64))
	}
	panic(fmt.Sprintf("no number: %T", n))
}

// isWhole tells a number written without a fraction or an exponent, as JSON readers keep those as integers.
func isWhole(n json.Number) bool {
	return !strings.ContainsAny(string(n), ".eE")
}

func float(n json.Number) float64 {
	f, err := strconv.ParseFloat(string(n), 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return math.NaN()
	}
	return f
}

// Same tells whether two JSON values are equal: 1 and 1.0 are one number, the order of the keys does not count.
func Same(a, b any) bool {
	switch x := a.(type) {
	case json.Number:
		y, ok := b.(json.Number)
		if !ok {
			return false
		}
		if isWhole(x) && isWhole(y) {
			p, okp := new(big.Int).SetString(string(x), 10)
			q, okq := new(big.Int).SetString(string(y), 10)
			return okp && okq && p.Cmp(q) == 0
		}
		return float(x) == float(y)
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !Same(x[i], y[i]) {
				return false
			}
		}
		return true
	case *Object:
		y, ok := b.(*Object)
		if !ok || x.Len() != y.Len() {
			return false
		}
		for _, key := range x.Keys() {
			other, found := y.Get(key)
			if !found || !Same(x.At(key), other) {
				return false
			}
		}
		return true
	default:
		return a == b
	}
}

// canonical is one text per value under Same, so a long list is checked for repeats without comparing every pair.
func canonical(value any) string {
	switch x := value.(type) {
	case json.Number:
		if isWhole(x) {
			if n, ok := new(big.Int).SetString(string(x), 10); ok {
				return n.String()
			}
		}
		f := float(x)
		if f == math.Trunc(f) && math.Abs(f) < 9007199254740992 {
			return strconv.FormatInt(int64(f), 10)
		}
		return strconv.FormatFloat(f, 'g', -1, 64)
	case []any:
		parts := make([]string, len(x))
		for i, item := range x {
			parts[i] = canonical(item)
		}
		return "[" + strings.Join(parts, ",") + "]"
	case *Object:
		parts := make([]string, 0, x.Len())
		for _, key := range x.Keys() {
			name, _ := json.Marshal(key)
			parts = append(parts, string(name)+":"+canonical(x.At(key)))
		}
		sort.Strings(parts)
		return "{" + strings.Join(parts, ",") + "}"
	default:
		text, _ := json.Marshal(x)
		return string(text)
	}
}

// Text is the JSON text of a value.
func Text(value any) string {
	text, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprintf("%v", value)
	}
	return string(text)
}

// Clone is a deep copy of a JSON value.
func Clone(value any) any {
	switch x := value.(type) {
	case []any:
		list := make([]any, len(x))
		for i, item := range x {
			list[i] = Clone(item)
		}
		return list
	case *Object:
		o := NewObject()
		for _, key := range x.Keys() {
			o.Set(key, Clone(x.At(key)))
		}
		return o
	default:
		return value
	}
}
