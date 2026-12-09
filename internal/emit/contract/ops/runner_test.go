package ops_test

import "testing"

// The runner of M8 and the registry of M6 on a scripted feed: they read and write the read store only, the same code
// on both targets.

func inRunner(t *testing.T, test string) { inApp(t, "library", test, "eventsourcingdb") }

// blueprint-test: P1002-1.transient-is-retried-for-ever
func TestTransientIsRetriedForEver(t *testing.T) { inRunner(t, "TestTransientIsRetriedForEver") }

// blueprint-test: P1002-2.lane-key-runs-under-the-rule
func TestLaneKeyRunsUnderTheRule(t *testing.T) { inRunner(t, "TestLaneKeyRunsUnderTheRule") }

// blueprint-test: P1002-2.outages-between-neither-count-nor-clear
func TestOutagesBetweenNeitherCountNorClear(t *testing.T) {
	inRunner(t, "TestOutagesBetweenNeitherCountNorClear")
}

// blueprint-test: P1002-12.passed-earlier-step-keeps-the-count
func TestPassedEarlierStepKeepsTheCount(t *testing.T) {
	inRunner(t, "TestPassedEarlierStepKeepsTheCount")
}

// blueprint-test: P1002-9.keys-run-side-by-side-one-key-in-order
func TestKeysRunSideBySideOneKeyInOrder(t *testing.T) {
	inRunner(t, "TestKeysRunSideBySideOneKeyInOrder")
}

// blueprint-test: P1002-9.halt-stops-its-key
func TestHaltStopsItsKey(t *testing.T) { inRunner(t, "TestHaltStopsItsKey") }

// blueprint-test: P1002-9.older-events-of-other-keys-finish
func TestOlderEventsOfOtherKeysFinish(t *testing.T) { inRunner(t, "TestOlderEventsOfOtherKeysFinish") }

// blueprint-test: P1002-9.repair-while-another-lane-writes
func TestRepairWhileAnotherLaneWrites(t *testing.T) { inRunner(t, "TestRepairWhileAnotherLaneWrites") }

// blueprint-test: R11-2.skip-loses-no-older-event
func TestSkipLosesNoOlderEvent(t *testing.T) { inRunner(t, "TestSkipLosesNoOlderEvent") }

// blueprint-test: R11-2.skipped-event-survives-a-restart
func TestSkippedEventSurvivesARestart(t *testing.T) { inRunner(t, "TestSkippedEventSurvivesARestart") }

// blueprint-test: R11-2.halt-behind-the-cursor-of-another-worker
func TestHaltBehindTheCursorOfAnotherWorker(t *testing.T) {
	inRunner(t, "TestHaltBehindTheCursorOfAnotherWorker")
}

// blueprint-test: R11-2.halt-without-a-record-is-not-lost
func TestHaltWithoutARecordIsNotLost(t *testing.T) { inRunner(t, "TestHaltWithoutARecordIsNotLost") }

// blueprint-test: R11-15.one-blocked-key-does-not-stop-the-feed
func TestOneBlockedKeyDoesNotStopTheFeed(t *testing.T) {
	inRunner(t, "TestOneBlockedKeyDoesNotStopTheFeed")
}

// blueprint-test: P1002-3.halt-wins-over-a-retry
func TestHaltWinsOverARetry(t *testing.T) { inRunner(t, "TestHaltWinsOverARetry") }
