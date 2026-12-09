package esdm

import "log/slog"

// Outcome is how a step under the failure rule ended.
type Outcome int

const (
	// Passed is a step that passed.
	Passed Outcome = iota
	// Past is a step that failed for good while the stored cursor is past the event already.
	Past
	// Open is a step whose subscription halted, or ended before the next try: the event comes again after the cursor.
	Open
	// Lost is a subscription without a document, so nothing could hold the halt.
	Lost
)

// Tried is a step under the rule; Troubled when the event failed before, here or before a restart, so its status and
// counts are still to be cleared.
type Tried[T any] struct {
	Outcome  Outcome
	Value    T
	Troubled bool
}

// Panicked is a panic of a step: a bug, so it counts like any other failure that is not transient.
func Panicked(recovered any) (failure *Failure) {
	defer func() {
		if recover() != nil {
			failure = FatalFailure(UnreadableError)
		}
	}()
	switch x := recovered.(type) {
	case string:
		return FatalFailure("panicked: " + x)
	case error:
		return FatalFailure("panicked: " + x.Error())
	}
	return FatalFailure(UnreadableError)
}

// guarded runs a step and turns a panic into its failure.
func guarded[T any](step func() (T, error)) (value T, failure *Failure) {
	defer func() {
		if recovered := recover(); recovered != nil {
			failure = Panicked(recovered)
		}
	}()
	value, err := step()
	if err != nil {
		return value, Classify(err)
	}
	return value, nil
}

// ValueOrHalt is M5 `value_or_halt`: runs a step until it passes, halts on it or the feed has ended; a transient failure
// neither counts nor forgives. Without settle (not the last step of an event) stored counts stay until it is handled.
func ValueOrHalt[T any](registry *Registry, id string, slot Slot, ended *Ended, settle, troubled bool, step func() (T, error)) Tried[T] {
	failures := registry.FailuresOf(id, slot)
	for tries := 1; ; tries++ {
		value, failure := guarded(step)
		if failure == nil {
			troubled := troubled || tries > 1 || failures > 0 || registry.IsTroubled(id, slot)
			if settle && troubled {
				registry.Passed(id, slot)
			}
			return Tried[T]{Outcome: Passed, Value: value, Troubled: troubled}
		}
		if !failure.IsTransient() {
			failures++
			if failures >= DeterministicAttempts {
				switch registry.Halt(id, slot, failure.Message, failures) {
				case HaltStored:
					return Tried[T]{Outcome: Open}
				case HaltPast:
					registry.Passed(id, slot)
					return Tried[T]{Outcome: Past}
				default:
					return Tried[T]{Outcome: Lost}
				}
			}
			registry.Failed(id, slot, failure.Message, failures)
		} else if !ended.IsEnded() {
			registry.Retrying(id, slot, failure.Message, failures)
		}
		if ended.IsEnded() {
			return Tried[T]{Outcome: Open}
		}
		wait := Delay(tries)
		slog.Warn("retrying", "subscription", id, "event", slot.ID, "type", slot.Type, "transient", failure.IsTransient(),
			"failures", failures, "error", failure.Message, "wait", wait)
		paused := make(chan struct{})
		go func() {
			Pause(wait)
			close(paused)
		}()
		select {
		case <-paused:
		case <-ended.Done():
			return Tried[T]{Outcome: Open}
		}
	}
}

// ReadOrHalt is M5 `read_or_halt`: one read of the feed.
func ReadOrHalt[T any](registry *Registry, id string, after *int64, ended *Ended, step func() (T, error)) Tried[T] {
	return ValueOrHalt(registry, id, ReadSlot(after), ended, true, false, step)
}

// HandleOrHalt is M5 `handle_or_halt`: the last step of an event.
func HandleOrHalt(registry *Registry, id string, slot Slot, ended *Ended, troubled bool, step func() error) Tried[struct{}] {
	return ValueOrHalt(registry, id, slot, ended, true, troubled, func() (struct{}, error) { return struct{}{}, step() })
}
