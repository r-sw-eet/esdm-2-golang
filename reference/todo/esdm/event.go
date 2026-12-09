package esdm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// The half of M1 both event stores share: the stored event, the loaded subject, the feed and the answer to a failure.

// ErrMalformedSubject is a subject the store refuses, so no event was written and none ever can be.
var ErrMalformedSubject = errors.New("the event store refused the subject as malformed")

// StoredEvent is an event as the store gives it back.
type StoredEvent struct {
	ID          string          `json:"id"`
	Time        string          `json:"time"`
	Source      string          `json:"source"`
	Subject     string          `json:"subject"`
	Type        string          `json:"type"`
	Data        json.RawMessage `json:"data"`
	Traceparent string          `json:"traceparent,omitempty"`
	Hash        string          `json:"hash,omitempty"`
	// Playhead is the version of the subject at this event, where the store keeps one.
	Playhead *int64 `json:"-"`
	// bytes is the size of the payload as the store counted it, 0 where it did not.
	bytes int
}

// Payload is the payload of the event's data, nil when it has none.
func (e StoredEvent) Payload() any {
	data, err := ParseJSON(e.Data)
	if err != nil {
		return nil
	}
	object, _ := data.(*Object)
	return object.At("payload")
}

// Causation is the reaction that wrote the event, "" for a request from outside.
func (e StoredEvent) Causation() string {
	data, err := ParseJSON(e.Data)
	if err != nil {
		return ""
	}
	object, _ := data.(*Object)
	meta, _ := object.At("nimbusMeta").(*Object)
	causation, _ := meta.At("causationid").(string)
	return causation
}

// PayloadBytes is the size of an event's payload as text.
func (e StoredEvent) PayloadBytes() int {
	if e.bytes > 0 {
		return e.bytes
	}
	payload := e.Payload()
	if payload == nil {
		return len("null")
	}
	text, err := json.Marshal(payload)
	if err != nil {
		return 0
	}
	return len(text)
}

// Loaded is the events of one subject, oldest first, plus the store's concurrency token.
type Loaded[E any] struct {
	Events []E
	Token  string
	// Causations are the reactions that wrote events of the subject.
	Causations []string
}

// CausedBy tells whether the reaction causation already wrote to the subject; its replay has nothing left to do.
func (l Loaded[E]) CausedBy(causation *string) bool {
	if causation == nil {
		return false
	}
	for _, known := range l.Causations {
		if known == *causation {
			return true
		}
	}
	return false
}

// Decoder reads an event of a type its aggregate knows; false skips it.
type Decoder[E any] func(ty string, payload any) (E, bool)

// Written is an event about to be stored: its type and its payload.
type Written struct {
	Type    string
	Payload any
}

// PreconditionFailed is a lost race; the text names the precondition that did not hold.
type PreconditionFailed struct {
	Description string
}

func (e *PreconditionFailed) Error() string {
	return "precondition failed: " + e.Description
}

// appendBegins is what a test does before each append reaches the store, such as the write of a rival.
var appendBegins func(subject string)

// StoreAPIError is the answer to a failed call of the event store: an event above its limit, else an outage (503) or
// an error no route answers (500).
func StoreAPIError(err error) *APIError {
	var api *APIError
	if errors.As(err, &api) {
		return api
	}
	if told, ok := storeTooLarge(err); ok {
		return EventTooLarge("event is too large: " + told)
	}
	failure := Classify(err)
	answer := Unavailable("event store unavailable", failure.IsTransient())
	answer.Misconfigured = failure.Misconfigured
	answer.Cause = Chain(err)
	return answer
}

var errFeedEnded = errors.New("the feed ended")

// feedItem is one event of a feed, or the failure that ended it.
type feedItem struct {
	event StoredEvent
	err   error
}

// Feed is an open observation of the store: every event after a position, then each new one as it is written.
type Feed struct {
	items  chan feedItem
	cancel context.CancelFunc
}

// Next is the next event; a failure ends the feed.
func (f *Feed) Next(ctx context.Context) (StoredEvent, error) {
	select {
	case item, open := <-f.items:
		if !open {
			return StoredEvent{}, TransientFailure(errFeedEnded.Error())
		}
		return item.event, item.err
	case <-ctx.Done():
		return StoredEvent{}, TransientFailure("the feed was closed")
	}
}

// Within is Next when it comes within wait; false when nothing came, and the next call gets it.
func (f *Feed) Within(ctx context.Context, wait time.Duration) (StoredEvent, bool, error) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case item, open := <-f.items:
		if !open {
			return StoredEvent{}, true, TransientFailure(errFeedEnded.Error())
		}
		return item.event, true, item.err
	case <-timer.C:
		return StoredEvent{}, false, nil
	case <-ctx.Done():
		return StoredEvent{}, true, TransientFailure("the feed was closed")
	}
}

// Close ends the feed and its request.
func (f *Feed) Close() {
	f.cancel()
}

// Position is the place of an event in the log, its id.
func Position(id string) (int64, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return 0, FatalFailure(fmt.Sprintf("the event store names an event %s, which is no position", id))
	}
	return n, nil
}
