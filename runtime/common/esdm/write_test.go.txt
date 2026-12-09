package esdm

import (
	"context"
	"encoding/json"
	"testing"
)

type probeEvent struct {
	ty    string
	value string
}

func (e probeEvent) Wire() Written {
	return Written{Type: e.ty, Payload: NewObject("value", e.value)}
}

func decodeProbe(ty string, payload any) (probeEvent, bool) {
	o, ok := payload.(*Object)
	if !ok {
		return probeEvent{}, false
	}
	value, _ := o.At("value").(string)
	return probeEvent{ty: ty, value: value}, true
}

func freshSubject() string {
	return "/probe/" + MintedId(nil)
}

func added(value string) func() ([]probeEvent, error) {
	return func() ([]probeEvent, error) { return []probeEvent{{ty: "test.probe.added", value: value}}, nil }
}

// rival writes an event of another writer the first times appends of subject begin.
func rival(t *testing.T, store *Store, times int) {
	left := times
	appendBegins = func(subject string) {
		if left == 0 {
			return
		}
		left--
		hook := appendBegins
		appendBegins = nil
		defer func() { appendBegins = hook }()
		if err := store.Append(context.Background(), subject, []Written{probeEvent{ty: "test.probe.moved", value: "rival"}.Wire()}, nil, "rival", nil); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { appendBegins = nil })
}

func body(t *testing.T, refused *APIError) string {
	t.Helper()
	if refused == nil {
		t.Fatal("no refusal")
	}
	_, answer := refused.ToHttp()
	text, _ := json.Marshal(answer)
	return string(text)
}

func storedTypes(t *testing.T, store *Store, subject string) []string {
	events, err := store.Events(context.Background(), subject, false)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, event := range events {
		found = append(found, event.Type)
	}
	return found
}

func TestCreateOnASubjectWithEventsIsNotPristine(t *testing.T) {
	store := liveStore(t)
	subject := freshSubject()
	if refused := Create(context.Background(), store, subject, "c1", nil, added("one")); refused != nil {
		t.Fatal(refused)
	}
	refused := Create(context.Background(), store, subject, "c2", nil, added("two"))
	want := `{"error":"CONFLICT","message":"Subject ` + subject + ` already has events","details":{"errorCode":"SUBJECT_NOT_PRISTINE"}}`
	if got := body(t, refused); got != want || refused.Status != 409 {
		t.Fatalf("got %d %s", refused.Status, got)
	}
	if got := storedTypes(t, store, subject); len(got) != 1 {
		t.Fatalf("stored %v", got)
	}
}

func TestMutateOnASubjectWithoutEventsIsIllegal(t *testing.T) {
	store := liveStore(t)
	subject := freshSubject()
	refused := Mutate(context.Background(), store, subject, "rename", "c1", nil, decodeProbe, func([]probeEvent) ([]probeEvent, error) {
		t.Fatal("decided without events")
		return nil, nil
	})
	want := `{"error":"CONFLICT","message":"rename is not allowed while \"undefined\"","details":{"errorCode":"ILLEGAL_TRANSITION","command":"rename"}}`
	if got := body(t, refused); got != want {
		t.Fatal(got)
	}
	if got := storedTypes(t, store, subject); len(got) != 0 {
		t.Fatalf("stored %v", got)
	}
}

func TestAMutateDecidesAgainAfterALostRace(t *testing.T) {
	store := liveStore(t)
	subject := freshSubject()
	if refused := Create(context.Background(), store, subject, "c1", nil, added("one")); refused != nil {
		t.Fatal(refused)
	}
	rival(t, store, 1)
	var seen []int
	refused := Mutate(context.Background(), store, subject, "rename", "c2", nil, decodeProbe, func(events []probeEvent) ([]probeEvent, error) {
		seen = append(seen, len(events))
		return []probeEvent{{ty: "test.probe.renamed", value: "two"}}, nil
	})
	if refused != nil {
		t.Fatal(refused)
	}
	if len(seen) != 2 || seen[0] != 1 || seen[1] != 2 {
		t.Fatalf("decided on %v events", seen)
	}
	got := storedTypes(t, store, subject)
	if len(got) != 3 || got[1] != "test.probe.moved" || got[2] != "test.probe.renamed" {
		t.Fatalf("stored %v", got)
	}
}

func TestAMutateThatLosesEveryRaceIsAConcurrencyConflict(t *testing.T) {
	store := liveStore(t)
	subject := freshSubject()
	if refused := Create(context.Background(), store, subject, "c1", nil, added("one")); refused != nil {
		t.Fatal(refused)
	}
	rival(t, store, Attempts)
	refused := Mutate(context.Background(), store, subject, "rename", "c2", nil, decodeProbe, func([]probeEvent) ([]probeEvent, error) {
		return []probeEvent{{ty: "test.probe.renamed", value: "two"}}, nil
	})
	want := `{"error":"CONFLICT","message":"rename lost 3 concurrent writes","details":{"errorCode":"CONCURRENCY_CONFLICT","command":"rename"}}`
	if got := body(t, refused); got != want {
		t.Fatal(got)
	}
	if got := storedTypes(t, store, subject); len(got) != 1+Attempts {
		t.Fatalf("stored %v", got)
	}
}

func TestTheDecisionAfterALostRaceMayRefuse(t *testing.T) {
	store := liveStore(t)
	subject := freshSubject()
	if refused := Create(context.Background(), store, subject, "c1", nil, added("one")); refused != nil {
		t.Fatal(refused)
	}
	rival(t, store, 1)
	refused := Mutate(context.Background(), store, subject, "rename", "c2", nil, decodeProbe, func(events []probeEvent) ([]probeEvent, error) {
		if events[len(events)-1].ty == "test.probe.moved" {
			return nil, IllegalTransitionOf("rename", "moved")
		}
		return []probeEvent{{ty: "test.probe.renamed", value: "two"}}, nil
	})
	if refused == nil || refused.Code() != "ILLEGAL_TRANSITION" {
		t.Fatalf("got %v", refused)
	}
}

func TestAReplayedCreateWritesNothing(t *testing.T) {
	store := liveStore(t)
	causation := "policy_1:7:0"
	subject := "/probe/" + MintedId(&causation) + MintedId(nil)[:8]
	for range 2 {
		if refused := Create(context.Background(), store, subject, "c1", &causation, added("one")); refused != nil {
			t.Fatal(refused)
		}
	}
	if got := storedTypes(t, store, subject); len(got) != 1 {
		t.Fatalf("stored %v", got)
	}
}

func TestTheEnvelopeOfAStoredEvent(t *testing.T) {
	store := liveStore(t)
	subject := freshSubject()
	causation := "policy_1:8:0"
	if refused := Create(context.Background(), store, subject, "corr-1", &causation, added("one")); refused != nil {
		t.Fatal(refused)
	}
	events, err := store.Events(context.Background(), subject, false)
	if err != nil || len(events) != 1 {
		t.Fatal(events, err)
	}
	event := events[0]
	want, _ := ParseJSON([]byte(`{"payload":{"value":"one"},"nimbusMeta":{"correlationid":"corr-1","causationid":"policy_1:8:0"}}`))
	data, _ := ParseJSON(event.Data)
	if event.Source != "https://it" || event.Subject != subject || event.Type != "test.probe.added" || !Same(data, want) {
		t.Fatalf("stored %+v %s", event, event.Data)
	}
}

func TestAMalformedSubjectLoadsAsAnUnknownOne(t *testing.T) {
	store := liveStore(t)
	loaded, err := Load(context.Background(), store, "not a subject", decodeProbe)
	if err != nil || loaded.Token != "" || len(loaded.Events) != 0 {
		t.Fatal(loaded, err)
	}
}

func TestAnEventThatBreaksItsSchemaIsNeverStored(t *testing.T) {
	store := liveStore(t)
	RegisterEventSchema("test.probe.strict", `{"type":"object","properties":{"value":{"type":"number"}},"required":["value"]}`)
	subject := freshSubject()
	refused := Create(context.Background(), store, subject, "c1", nil, func() ([]probeEvent, error) {
		return []probeEvent{{ty: "test.probe.strict", value: "text"}}, nil
	})
	if refused == nil || refused.Code() != "SCHEMA_MISMATCH" {
		t.Fatalf("got %v", refused)
	}
	if got := storedTypes(t, store, subject); len(got) != 0 {
		t.Fatalf("stored %v", got)
	}
}
