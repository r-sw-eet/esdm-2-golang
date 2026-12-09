package ops_test

import "testing"

// What only EventSourcingDB does: its streams, its limit of the size of an event and its schemas.

func onEventSourcingDB(t *testing.T, test string) { inApp(t, "library", test, "eventsourcingdb") }

// blueprint-test: P1002-10.broken-stream-hands-over-what-came-before
func TestBrokenStreamHandsOverWhatCameBefore(t *testing.T) {
	onEventSourcingDB(t, "TestBrokenStreamHandsOverWhatCameBefore")
}

// blueprint-test: R11-10.stream-that-opens-and-fails-goes-on-counting
func TestStreamThatOpensAndFailsGoesOnCounting(t *testing.T) {
	onEventSourcingDB(t, "TestStreamThatOpensAndFailsGoesOnCounting")
}

// blueprint-test: R11-20.too-large-event-of-a-reaction-counts
func TestTooLargeEventOfAReactionCounts(t *testing.T) {
	onEventSourcingDB(t, "TestTooLargeEventOfAReactionCounts")
}

// blueprint-test: P1002-14.schema-conflict-of-a-reaction-counts
func TestSchemaConflictOfAReactionCounts(t *testing.T) {
	onEventSourcingDB(t, "TestSchemaConflictOfAReactionCounts")
}

// blueprint-test: P1002-14.schema-conflict-is-not-a-lost-race
func TestSchemaConflictIsNotALostRace(t *testing.T) {
	onEventSourcingDB(t, "TestSchemaConflictIsNotALostRace")
}
