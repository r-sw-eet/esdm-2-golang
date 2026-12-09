package esdm

import (
	"context"
	"time"
)

// projection is one subscription of a generated handler (a projection, a policy, an outbound handler): the store's feed,
// the cursor of M7 and one handler function, with no state of its own.
type projection struct {
	store  *Store
	handle func(event StoredEvent) error
	key    func(event StoredEvent) *string
}

func (p *projection) SameStore(ctx context.Context, after *int64, last *Last) error {
	return SameStore(ctx, p.store, after, last)
}

func (p *projection) Settles() time.Duration {
	return Settles
}

func (p *projection) Feed(ctx context.Context, after *int64) (*Feed, error) {
	return p.store.Observe(ctx, after)
}

func (p *projection) Key(event StoredEvent) (*string, error) {
	// A payload that breaks its schema is a failed attempt, never a row or a command.
	return Fitting(event, p.key(event))
}

func (p *projection) Handle(event StoredEvent) error {
	return p.handle(event)
}

// RunProjection runs one subscription for as long as the worker runs: up to InFlight keys at once, the events of one key
// in log order; the cursor moves over the prefix handled without a gap.
func RunProjection(registry *Registry, store *Store, id string, handle func(StoredEvent) error, key func(StoredEvent) *string) {
	RunSubscription(registry, id, &Lanes{}, &projection{store: store, handle: handle, key: key})
}

// Fitting is the lane of an event the subscription takes; a payload that breaks its schema is a failed attempt.
func Fitting(event StoredEvent, key *string) (*string, error) {
	if key != nil {
		if err := Readable(event.ID, event.Type, event.Payload()); err != nil {
			return nil, FatalFailure(err.Error())
		}
	}
	return key, nil
}

// RowKey is a row's key as the lanes name it; a text key stays as it is.
func RowKey(value any) *string {
	if text, ok := value.(string); ok {
		return &text
	}
	key := Text(value)
	return &key
}

// PayloadObject is the payload of an event as an object, empty when it is none.
func (e StoredEvent) PayloadObject() *Object {
	if o, ok := e.Payload().(*Object); ok {
		return o
	}
	return NewObject()
}
