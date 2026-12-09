package esdm

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

const (
	// Attempts is how often a mutate decides again after a lost race.
	Attempts = 3
	// BoundaryAttempts is how often a write on a consistency boundary tries again after a lost race.
	BoundaryAttempts = 16
	// MaxIDLength is the longest id a caller may give.
	MaxIDLength = 200
	// MaxBodyBytes is the largest request body.
	MaxBodyBytes = 1048576
	// MaxCauses is how many links of a cause chain are read, the error itself included.
	MaxCauses = 32
)

// APIError is the family's error answer: `{ error, message, details }`.
type APIError struct {
	Status  int
	Kind    string
	Message string
	Details *Object
	// Unreachable marks a store or read model that gave no answer, so a later try may pass.
	Unreachable bool
	// Misconfigured marks a store that refused the app's own settings: never transient, and fatal at boot.
	Misconfigured bool
	// Cause is the store's own error down to its root, for the halt record; never in the answer body.
	Cause string
}

func (e *APIError) Error() string {
	return e.HaltText()
}

// NewAPIError makes an answer with the details as key and value pairs.
func NewAPIError(status int, kind, message string, details ...string) *APIError {
	o := NewObject()
	for i := 0; i+1 < len(details); i += 2 {
		o.Set(details[i], details[i+1])
	}
	return &APIError{Status: status, Kind: kind, Message: message, Details: o}
}

func conflict(message string, details ...string) *APIError {
	return NewAPIError(http.StatusConflict, "CONFLICT", message, details...)
}

// NotFound answers 404.
func NotFound(message string, details ...string) *APIError {
	return NewAPIError(http.StatusNotFound, "NOT_FOUND", message, details...)
}

// InvalidBody is a command body that is not JSON.
func InvalidBody(message string) *APIError {
	return NewAPIError(http.StatusBadRequest, "INVALID_INPUT", message, "errorCode", "INVALID_BODY")
}

// InvalidInput is a body or value that does not fit the command.
func InvalidInput(message string) *APIError {
	return NewAPIError(http.StatusBadRequest, "INVALID_INPUT", message, "errorCode", "INVALID_INPUT")
}

// SchemaMismatch is an event the command would store that its own readers could not decode.
func SchemaMismatch(message string) *APIError {
	return NewAPIError(http.StatusBadRequest, "INVALID_INPUT", message, "errorCode", "SCHEMA_MISMATCH")
}

// InvalidId is an id that cannot name a subject.
func InvalidId() *APIError {
	return NewAPIError(http.StatusBadRequest, "INVALID_INPUT", "The id may only hold ASCII letters, digits, underscore and hyphen", "errorCode", "INVALID_ID")
}

// LongID is an id above the limit.
func LongID() *APIError {
	return NewAPIError(http.StatusBadRequest, "INVALID_INPUT", fmt.Sprintf("The id may have at most %d characters", MaxIDLength), "errorCode", "INVALID_ID")
}

// BodyTooLarge is a request body above the limit.
func BodyTooLarge() *APIError {
	return NewAPIError(http.StatusRequestEntityTooLarge, "BODY_TOO_LARGE", fmt.Sprintf("The request body has more than %d bytes", MaxBodyBytes), "errorCode", "BODY_TOO_LARGE")
}

// EventTooLarge is an event the event store does not take, with what the store said of it.
func EventTooLarge(cause string) *APIError {
	e := NewAPIError(http.StatusRequestEntityTooLarge, "BODY_TOO_LARGE", "An event of this command is larger than the event store accepts", "errorCode", "BODY_TOO_LARGE")
	e.Cause = cause
	return e
}

// IllegalTransition is a command its state machine does not allow in the state; nil is no state.
func IllegalTransition(command string, state *string) *APIError {
	named := "undefined"
	if state != nil {
		named = *state
	}
	return conflict(fmt.Sprintf("%s is not allowed while \"%s\"", command, named), "errorCode", "ILLEGAL_TRANSITION", "command", command)
}

// GuardViolation is a command whose guard does not hold.
func GuardViolation(command, guard string) *APIError {
	return conflict(fmt.Sprintf("%s requires: %s", command, guard), "errorCode", "GUARD_VIOLATION", "command", command)
}

// InvariantViolation is a broken invariant, of the boundary or else (empty boundary) of the aggregate.
func InvariantViolation(command, boundary, invariant string) *APIError {
	if boundary == "" {
		return conflict(fmt.Sprintf("%s breaks %s", command, invariant), "errorCode", "INVARIANT_VIOLATION", "command", command, "invariant", invariant)
	}
	return conflict(fmt.Sprintf("%s breaks %s of %s", command, invariant, boundary),
		"errorCode", "INVARIANT_VIOLATION", "command", command, "boundary", boundary, "invariant", invariant)
}

// Unauthorized is a webhook call without the token or the signature its route asks for.
func Unauthorized() *APIError {
	return NewAPIError(http.StatusUnauthorized, "UNAUTHORIZED", "bad or missing token", "errorCode", "UNAUTHORIZED")
}

// ConcurrentWrite is a boundary write that lost every try; the caller may send the command again.
func ConcurrentWrite(command, boundary string, tries int) *APIError {
	return conflict(fmt.Sprintf("%s lost %d concurrent writes on %s", command, tries, boundary),
		"errorCode", "CONCURRENT_WRITE", "command", command, "boundary", boundary)
}

// ConcurrencyConflict is a mutate that lost every attempt to concurrent writers.
func ConcurrencyConflict(command string) *APIError {
	return conflict(fmt.Sprintf("%s lost %d concurrent writes", command, Attempts), "errorCode", "CONCURRENCY_CONFLICT", "command", command)
}

// SubjectNotPristine is a create on a subject that already has events.
func SubjectNotPristine(subject string) *APIError {
	return conflict(fmt.Sprintf("Subject %s already has events", subject), "errorCode", "SUBJECT_NOT_PRISTINE")
}

// BadParameter is a request that does not fit a query's parameters.
func BadParameter(query, parameter, message, code string) *APIError {
	return NewAPIError(http.StatusBadRequest, "INVALID_INPUT", message, "errorCode", code, "query", query, "parameter", parameter)
}

// Internal is an error no route answers: the body is fixed, the message and the cause go to the log only.
func Internal(message string) *APIError {
	return NewAPIError(http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", message, "errorCode", "INTERNAL_SERVER_ERROR")
}

// Unavailable is a store or read model that did not answer; only one that gave no answer is worth another try.
func Unavailable(message string, unreachable bool) *APIError {
	if !unreachable {
		return Internal(message)
	}
	e := NewAPIError(http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "A store gave no answer in time", "errorCode", "STORE_UNAVAILABLE")
	e.Unreachable, e.Cause = true, message
	return e
}

// Starting is a request before the app can take one.
func Starting() *APIError {
	return NewAPIError(http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "The app is starting", "errorCode", "STARTING")
}

// Code is the errorCode of the details.
func (e *APIError) Code() string {
	code, _ := e.Details.At("errorCode").(string)
	return code
}

// IsTransient tells a failure a later try can get past: a lost race or an unreachable store.
func (e *APIError) IsTransient() bool {
	return e.Unreachable || e.Code() == "CONCURRENCY_CONFLICT" || e.Code() == "CONCURRENT_WRITE"
}

// IsRefusal tells a domain refusal, final after one send of a reaction's command.
func (e *APIError) IsRefusal() bool {
	switch e.Code() {
	case "ILLEGAL_TRANSITION", "GUARD_VIOLATION", "INVARIANT_VIOLATION", "SUBJECT_NOT_PRISTINE":
		return true
	}
	return false
}

// HaltText is what a halt records: the code and message, then the root cause behind it.
func (e *APIError) HaltText() string {
	head := e.Code() + ": " + e.Message
	if e.Code() == "" {
		head = e.Kind + ": " + e.Message
	}
	if e.Cause != "" {
		return head + ": " + e.Cause
	}
	return head
}

// CausedBy records the error behind this one with every error it wraps.
func (e *APIError) CausedBy(err error) *APIError {
	e.Cause = Chain(err)
	return e
}

// Chain is an error and each one it wraps, outer first; an inner text its wrapper already quotes is not repeated.
func Chain(err error) (text string) {
	defer func() {
		if recover() != nil {
			text = UnreadableError
		}
	}()
	text = err.Error()
	inner := unwrap(err)
	for i := 1; i < MaxCauses && inner != nil; i++ {
		if line := inner.Error(); !strings.Contains(text, line) {
			text += ": " + line
		}
		inner = unwrap(inner)
	}
	return text
}

func unwrap(err error) error {
	if one, ok := err.(interface{ Unwrap() error }); ok {
		return one.Unwrap()
	}
	if many, ok := err.(interface{ Unwrap() []error }); ok && len(many.Unwrap()) > 0 {
		return many.Unwrap()[0]
	}
	return nil
}

// InternalBody is the 500 body of the family: nothing of the cause reaches the caller.
func InternalBody() *Object {
	return NewObject("error", "INTERNAL_SERVER_ERROR", "message", "Internal server error", "details", NewObject("errorCode", "INTERNAL_SERVER_ERROR"))
}

// ToHttp is the status and the body this error answers with.
func (e *APIError) ToHttp() (int, *Object) {
	if e.Status == http.StatusInternalServerError {
		return e.Status, InternalBody()
	}
	return e.Status, NewObject("error", e.Kind, "message", e.Message, "details", Clone(e.Details))
}

// WriteHTTP answers with this error.
func (e *APIError) WriteHTTP(w http.ResponseWriter) {
	status, body := e.ToHttp()
	w.Header().Set("Content-Type", "application/json")
	if e.Code() == "STARTING" {
		w.Header().Set("Retry-After", "1")
	}
	text, _ := json.Marshal(body)
	w.WriteHeader(status)
	_, _ = w.Write(text)
}

// DomainError is a command refused by a domain rule; scenario tests assert this type, not which rule refused.
type DomainError struct {
	Kind      string
	Command   string
	State     string
	Guard     string
	Invariant string
}

// IllegalTransitionOf refuses a command in a state its state machine does not allow; "" is no state.
func IllegalTransitionOf(command, state string) *DomainError {
	if state == "" {
		state = "undefined"
	}
	return &DomainError{Kind: "ILLEGAL_TRANSITION", Command: command, State: state}
}

// GuardViolationOf refuses a command whose guard does not hold.
func GuardViolationOf(command, guard string) *DomainError {
	return &DomainError{Kind: "GUARD_VIOLATION", Command: command, Guard: guard}
}

// InvariantViolationOf refuses a command that would break an invariant of its aggregate.
func InvariantViolationOf(command, invariant string) *DomainError {
	return &DomainError{Kind: "INVARIANT_VIOLATION", Command: command, Invariant: invariant}
}

func (e *DomainError) Error() string {
	return e.API().HaltText()
}

// API is the answer of the refusal.
func (e *DomainError) API() *APIError {
	switch e.Kind {
	case "GUARD_VIOLATION":
		return GuardViolation(e.Command, e.Guard)
	case "INVARIANT_VIOLATION":
		return InvariantViolation(e.Command, "", e.Invariant)
	}
	return IllegalTransition(e.Command, &e.State)
}

// IsMisconfigured tells a store that refused the app's own settings: a token, credentials, a database or table name.
func (e *APIError) IsMisconfigured() bool {
	return e.Misconfigured
}
