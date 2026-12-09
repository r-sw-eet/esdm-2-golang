package esdm

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"fmt"
	mathrand "math/rand/v2"
	"time"
)

// Event is a domain event as it is stored: its wire type and its payload.
type Event interface {
	Wire() Written
}

// Backoff is a jittered pause before a decision again, so racing writers do not collide again in lockstep.
func Backoff(attempt int) {
	time.Sleep(time.Duration(attempt*5+mathrand.IntN(10)) * time.Millisecond)
}

// namespaceURL is the URL namespace of RFC 9562.
var namespaceURL = [16]byte{0x6b, 0xa7, 0xb8, 0x11, 0x9d, 0xad, 0x11, 0xd1, 0x80, 0xb4, 0x00, 0xc0, 0x4f, 0xd4, 0x30, 0xc8}

func uuidText(u [16]byte) string {
	return fmt.Sprintf("%x-%x-%x-%x-%x", u[0:4], u[4:6], u[6:8], u[8:10], u[10:16])
}

func uuidV5(name string) string {
	hash := sha1.New()
	hash.Write(namespaceURL[:])
	hash.Write([]byte(name))
	var u [16]byte
	copy(u[:], hash.Sum(nil))
	u[6] = u[6]&0x0f | 0x50
	u[8] = u[8]&0x3f | 0x80
	return uuidText(u)
}

func uuidV7() string {
	var u [16]byte
	_, _ = rand.Read(u[:])
	binary.BigEndian.PutUint64(u[0:8], uint64(time.Now().UnixMilli())<<16|binary.BigEndian.Uint64(u[0:8])&0xffff)
	u[6] = u[6]&0x0f | 0x70
	u[8] = u[8]&0x3f | 0x80
	return uuidText(u)
}

// MintedId is M2 `minted_id`: the id a create mints. A reaction's is UUIDv5 of its causation, so a replay names the same
// subject and finds its own events there instead of a second aggregate.
func MintedId(causation *string) string {
	if causation == nil {
		return uuidV7()
	}
	return uuidV5(*causation)
}

func isSafe(id string) bool {
	if id == "" {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// AssertSafeId is M2 `assert_safe_id`: the id a caller gives a create, as the JSON value it sent, is one subject segment
// both stores take.
func AssertSafeId(id any) (string, *APIError) {
	text, ok := id.(string)
	if !ok || !isSafe(text) {
		return "", InvalidId()
	}
	return text, nil
}

// SubjectId is the id a mutate reads its subject by: an unsafe one is empty, and the empty subject has no events.
func SubjectId(id any) string {
	text, _ := AssertSafeId(id)
	return text
}

// Replayed tells whether the reaction causation already wrote to subject; a request from outside has none.
func Replayed(ctx context.Context, store *Store, subject string, causation *string) (bool, error) {
	if causation == nil {
		return false, nil
	}
	loaded, err := Load[struct{}](ctx, store, subject, nil)
	if err != nil {
		return false, err
	}
	return loaded.CausedBy(causation), nil
}

func wire[E Event](events []E) []Written {
	written := make([]Written, len(events))
	for i, event := range events {
		written[i] = event.Wire()
	}
	return written
}

// refused is the answer to a failed append; a lost precondition answers what onPrecondition says.
func refused(err error, onPrecondition func() *APIError) *APIError {
	var lost *PreconditionFailed
	var api *APIError
	switch {
	case errors.As(err, &lost):
		return onPrecondition()
	case errors.Is(err, ErrMalformedSubject):
		return InvalidInput("the id cannot name an event-store subject")
	case errors.As(err, &api):
		return api
	}
	return StoreAPIError(err)
}

func domain(err error) *APIError {
	var refusal *DomainError
	if errors.As(err, &refusal) {
		return refusal.API()
	}
	var api *APIError
	if errors.As(err, &api) {
		return api
	}
	return Internal(Chain(err))
}

// Create is M2 `create`: it decides a create and appends its events to a subject without events. A reaction replayed
// after a crash finds its own events there before anything is judged: it answers like its first run and writes nothing.
func Create[E Event](ctx context.Context, store *Store, subject, correlationID string, causation *string, decide func() ([]E, error)) *APIError {
	if replayed, err := Replayed(ctx, store, subject, causation); err != nil {
		return StoreAPIError(err)
	} else if replayed {
		return nil
	}
	events, err := decide()
	if err != nil {
		return domain(err)
	}
	err = store.Append(ctx, subject, wire(events), []Precondition{UnchangedSince(subject, "")}, correlationID, causation)
	var lost *PreconditionFailed
	switch {
	case err == nil:
		return nil
	case errors.As(err, &lost):
		if replayed, err := Replayed(ctx, store, subject, causation); err != nil {
			return StoreAPIError(err)
		} else if replayed {
			return nil
		}
		return SubjectNotPristine(subject)
	}
	return refused(err, func() *APIError { return SubjectNotPristine(subject) })
}

// Mutate is M2 `mutate`: load, decide, append on the version read; a lost race reads and decides again, up to Attempts
// times. A reaction replayed after a crash finds its causation among the subject's events and writes nothing.
func Mutate[E Event](ctx context.Context, store *Store, subject, name, correlationID string, causation *string, decode Decoder[E], decide func([]E) ([]E, error)) *APIError {
	for attempt := 1; attempt <= Attempts; attempt++ {
		if attempt > 1 {
			Backoff(attempt - 1)
		}
		loaded, err := Load(ctx, store, subject, decode)
		if err != nil {
			return StoreAPIError(err)
		}
		// Before deciding: the family answers an unknown subject 409 "undefined", with or without a state machine.
		if loaded.Token == "" {
			return IllegalTransitionOf(name, "").API()
		}
		if loaded.CausedBy(causation) {
			return nil
		}
		events, err := decide(loaded.Events)
		if err != nil {
			return domain(err)
		}
		err = store.Append(ctx, subject, wire(events), []Precondition{UnchangedSince(subject, loaded.Token)}, correlationID, causation)
		var lost *PreconditionFailed
		if err == nil {
			return nil
		} else if !errors.As(err, &lost) {
			return refused(err, func() *APIError { return ConcurrencyConflict(name) })
		}
	}
	return ConcurrencyConflict(name)
}

// eventSchemas is the JSON schema of every event type an aggregate of the app emits.
var eventSchemas = map[string]any{}

// RegisterEventSchema names the schema of an event type; the app registers them all before it serves.
func RegisterEventSchema(ty, schema string) {
	parsed, err := ParseJSON([]byte(schema))
	if err != nil {
		panic("a schema of the model: " + err.Error())
	}
	eventSchemas[ty] = parsed
}

// PayloadIssues are the places where an event's payload leaves the schema of its type; a type no aggregate here emits
// has none.
func PayloadIssues(ty string, payload any) []Issue {
	schema, ok := eventSchemas[ty]
	if !ok {
		return nil
	}
	return Shape(payload, schema)
}

// CheckPayload is M2 `check_payload`: an event its own readers could not decode is never stored.
func CheckPayload(ty string, payload any) *APIError {
	if found := PayloadIssues(ty, payload); len(found) > 0 {
		return SchemaMismatch(fmt.Sprintf("%s does not fit its schema: %s", ty, Told(found)))
	}
	return nil
}

// Readable tells whether a stored event can be read: one that breaks its schema is a failed attempt, never a row or a
// command.
func Readable(id, ty string, payload any) error {
	if found := PayloadIssues(ty, payload); len(found) > 0 {
		return fmt.Errorf("event %s (%s) breaks its schema: %s", id, ty, Told(found))
	}
	return nil
}
