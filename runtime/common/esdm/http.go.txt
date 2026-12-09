package esdm

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"math/big"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// MaxBodyDepth is how deep objects and lists of a body may stand inside each other: below what every parser and store takes.
const MaxBodyDepth = 100

// MaxCorrelationLength is the longest correlation id a caller may give.
const MaxCorrelationLength = 200

var correlationHeaders = []string{"X-Correlation-Id", "X-Request-Id", "Request-Id"}

func notJSON() *APIError {
	return InvalidBody("The request body is not valid JSON")
}

// ReadBody is the body as it came, counted while it arrives; what Content-Length says changes nothing.
func ReadBody(r *http.Request) ([]byte, *APIError) {
	for _, encoding := range r.Header.Values("Content-Encoding") {
		if !strings.EqualFold(encoding, "identity") {
			return nil, notJSON()
		}
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, MaxBodyBytes+1))
	if err != nil {
		return nil, notJSON()
	}
	if len(body) > MaxBodyBytes {
		return nil, BodyTooLarge()
	}
	return body, nil
}

// nesting is how deep the objects and lists of a JSON text stand inside each other, and whether all are closed.
func nesting(text []byte) (int, bool) {
	var open []byte
	deepest, quoted, escaped := 0, false, false
	for _, b := range text {
		switch {
		case escaped:
			escaped = false
		case b == '\\' && quoted:
			escaped = true
		case b == '"':
			quoted = !quoted
		case (b == '[' || b == '{') && !quoted:
			open = append(open, b+2)
			deepest = max(deepest, len(open))
		case (b == ']' || b == '}') && !quoted:
			if len(open) == 0 || open[len(open)-1] != b {
				return deepest, false
			}
			open = open[:len(open)-1]
		}
	}
	return deepest, len(open) == 0 && !quoted
}

// holdsHalf tells whether a text escape of the body is half of a character: a lone surrogate.
func holdsHalf(text []byte) bool {
	half := func(at int) (uint64, bool) {
		if at+6 > len(text) || text[at] != '\\' || text[at+1] != 'u' {
			return 0, false
		}
		code, err := strconv.ParseUint(string(text[at+2:at+6]), 16, 32)
		return code, err == nil && code >= 0xd800 && code < 0xe000
	}
	for at := 0; at < len(text); {
		if text[at] != '\\' {
			at++
			continue
		}
		code, ok := half(at)
		switch {
		case !ok:
			at += 2
		case code < 0xdc00:
			if low, pair := half(at + 6); pair && low >= 0xdc00 {
				at += 12
				continue
			}
			return true
		default:
			return true
		}
	}
	return false
}

// ParseBody refuses a body that is no JSON, and one no store keeps: a NUL or half a character in a text, or too many levels.
func ParseBody(text []byte) (any, *APIError) {
	depth, closed := nesting(text)
	if depth > MaxBodyDepth {
		if closed {
			return nil, InvalidInput(fmt.Sprintf("The request body is nested deeper than %d levels", MaxBodyDepth))
		}
		return nil, notJSON()
	}
	if !utf8.Valid(text) {
		return nil, notJSON()
	}
	body, err := ParseJSON(text)
	if err != nil {
		return nil, notJSON()
	}
	if holdsHalf(text) {
		return nil, InvalidInput("A text of the request body holds half a character (a lone surrogate)")
	}
	if holdsNul(body) {
		return nil, InvalidInput("A text of the request body holds a NUL character")
	}
	return Whole(body), nil
}

func holdsNul(value any) bool {
	switch x := value.(type) {
	case string:
		return strings.ContainsRune(x, 0)
	case []any:
		for _, item := range x {
			if holdsNul(item) {
				return true
			}
		}
	case *Object:
		for _, key := range x.Keys() {
			if strings.ContainsRune(key, 0) || holdsNul(x.At(key)) {
				return true
			}
		}
	}
	return false
}

// Whole writes a whole number without a fraction, however its sender wrote it: 250.0 is 250 on both stores.
func Whole(value any) any {
	switch x := value.(type) {
	case json.Number:
		if isWhole(x) {
			return x
		}
		f := float(x)
		if f == math.Trunc(f) && math.Abs(f) < 9007199254740992 {
			return Number(int64(f))
		}
	case []any:
		for i := range x {
			x[i] = Whole(x[i])
		}
	case *Object:
		for _, key := range x.Keys() {
			x.Set(key, Whole(x.At(key)))
		}
	}
	return value
}

// Decode is the command schema check of a reaction: the types alone, since it sends on what is already stored.
func Decode(data any, schema any) (*Object, *APIError) {
	found := Shape(data, schema)
	for i := range found {
		found[i].Path = append([]any{"data"}, found[i].Path...)
	}
	return fitting(data, found)
}

// Accept is the same at the door, for a command of a caller or a webhook: every value word of the schema counts as
// well, its date-times are in UTC afterwards, and the id of a new aggregate has a limit.
func Accept(data any, schema any, identity string, creates bool) (*Object, *APIError) {
	given, _ := data.(*Object)
	fields := schemaOf(schemaOf(schema).At("properties"))
	for _, name := range fields.Keys() {
		if fallback, ok := schemaOf(fields.At(name)).Get("default"); ok && given != nil && !given.Has(name) {
			given.Set(name, Clone(fallback))
		}
	}
	found := JudgeCommand(&data, schema, identity)
	if len(found) == 0 && creates && identity != "" {
		if object, ok := data.(*Object); ok && object.Has(identity) {
			id, refused := AssertSafeId(object.At(identity))
			if refused != nil {
				return nil, refused
			}
			if len(id) > MaxIDLength {
				return nil, LongID()
			}
		}
	}
	return fitting(data, found)
}

// fitting refuses data that does not fit the command with INVALID_INPUT and every place it does not fit.
func fitting(data any, found []Issue) (*Object, *APIError) {
	if len(found) == 0 {
		if object, ok := data.(*Object); ok {
			return object, nil
		}
		return nil, InvalidInput("the command data is no object")
	}
	issues := make([]any, len(found))
	for i, issue := range found {
		issues[i] = NewObject("path", issue.Path, "message", issue.Message)
	}
	refusal := InvalidInput(Told(found))
	refusal.Details.Set("issues", issues)
	return nil, refusal
}

// NothingHere is a path or a method the app does not have. The answer does not repeat the path.
func NothingHere(w http.ResponseWriter, _ *http.Request) {
	NotFound("There is nothing at this path", "errorCode", "NOT_FOUND").WriteHTTP(w)
}

type correlationKey struct{}

// CorrelationId is the correlation id of the request: every event a command appends carries it.
func CorrelationId(r *http.Request) string {
	id, _ := r.Context().Value(correlationKey{}).(string)
	return id
}

func correlationOf(r *http.Request) string {
	for _, name := range correlationHeaders {
		value := r.Header.Get(name)
		plain := len(value) >= 1 && len(value) <= MaxCorrelationLength
		for i := 0; plain && i < len(value); i++ {
			plain = value[i] > ' ' && value[i] < 0x7f
		}
		if plain {
			return value
		}
	}
	return ulid()
}

// Correlated gives every request its correlation id, the first header with a plain text or a fresh ULID, and answers it.
func Correlated(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := correlationOf(r)
		w.Header().Set(correlationHeaders[0], id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), correlationKey{}, id)))
	})
}

// Recovered answers a handler that panics like any error no route answers.
func Recovered(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if cause := recover(); cause != nil {
				if cause == http.ErrAbortHandler {
					panic(cause)
				}
				slog.Error("a handler panicked", "critical", true, "cause", fmt.Sprint(cause), "stack", string(debug.Stack()))
				Internal("panicked").WriteHTTP(w)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// Cors lets a console on another origin call every route.
func Cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("Access-Control-Expose-Headers", "*")
		h.Add("Vary", "Origin")
		h.Add("Vary", "Access-Control-Request-Method")
		h.Add("Vary", "Access-Control-Request-Headers")
		if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
			h.Set("Access-Control-Allow-Methods", "GET,POST,OPTIONS")
			if asked := r.Header.Get("Access-Control-Request-Headers"); asked != "" {
				h.Set("Access-Control-Allow-Headers", asked)
			}
			w.WriteHeader(http.StatusOK)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// WriteJSON answers 200 with a JSON value.
func WriteJSON(w http.ResponseWriter, value any) {
	text, err := json.Marshal(value)
	if err != nil {
		Internal(err.Error()).WriteHTTP(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(text)
}

// Command is the door of one command: the body as JSON, then the handler's answer.
func Command(handle func(r *http.Request, body any) (any, *APIError)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		text, refused := ReadBody(r)
		var body any
		if refused == nil {
			body, refused = ParseBody(text)
		}
		var answer any
		if refused == nil {
			answer, refused = handle(r, body)
		}
		if refused != nil {
			if refused.Status == http.StatusInternalServerError {
				slog.Error("an error no route answers", "critical", true, "message", refused.Message, "cause", refused.Cause)
			}
			refused.WriteHTTP(w)
			return
		}
		WriteJSON(w, answer)
	}
}

// ulid is 48 bits of milliseconds and 80 random bits in Crockford's base 32.
func ulid() string {
	const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	var random [10]byte
	_, _ = rand.Read(random[:])
	bits := new(big.Int).Lsh(big.NewInt(time.Now().UnixMilli()), 80)
	bits.Or(bits, new(big.Int).SetBytes(random[:]))
	out := make([]byte, 26)
	five := big.NewInt(31)
	for i := 25; i >= 0; i-- {
		out[i] = alphabet[new(big.Int).And(bits, five).Int64()]
		bits.Rsh(bits, 5)
	}
	return string(out)
}
