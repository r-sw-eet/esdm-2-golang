package store_test

import "testing"

// The runner of one subscription on a scripted feed (FEED3), in package esdm of the todo app on both stores.

// blueprint-test: R6-4.any-throw-halts-at-three
func TestAnyThrowHaltsAtThree(t *testing.T) {
	inApp(t, "library", "esdm", "TestAnyThrowHaltsAtThree", both...)
}

// blueprint-test: R6-4.escaped-failure-closes-its-event
func TestEscapedFailureClosesItsEvent(t *testing.T) {
	inApp(t, "library", "esdm", "TestEscapedFailureClosesItsEvent", both...)
}

// blueprint-test: R6-4.stray-interrupt-is-transient
func TestStrayInterruptIsTransient(t *testing.T) {
	inApp(t, "library", "esdm", "TestStrayInterruptIsTransient", both...)
}

// blueprint-test: R6-4.own-stop-ends-the-lane
func TestOwnStopEndsTheLane(t *testing.T) {
	inApp(t, "library", "esdm", "TestOwnStopEndsTheLane", both...)
}

// blueprint-test: S3-registry.halt-and-skip-log-critical
func TestHaltAndSkipLogCritical(t *testing.T) {
	inApp(t, "library", "esdm", "TestHaltAndSkipLogCritical", both...)
}

// blueprint-test: S3-registry.status-names-the-oldest-stuck-event
func TestStatusNamesTheOldestStuckEvent(t *testing.T) {
	inApp(t, "library", "esdm", "TestStatusNamesTheOldestStuckEvent", both...)
}

// blueprint-test: S3-registry.status-names-the-oldest-stuck-event
func TestFirstOfTwoHaltsStays(t *testing.T) {
	inApp(t, "library", "esdm", "TestFirstOfTwoHaltsStays", both...)
}

// blueprint-test: S3-registry.one-outage-writes-one-status
func TestOneOutageWritesOneStatus(t *testing.T) {
	inApp(t, "library", "esdm", "TestOneOutageWritesOneStatus", both...)
}

// blueprint-test: S3-registry.first-pass-clears-an-older-count
func TestFirstPassClearsAnOlderCount(t *testing.T) {
	inApp(t, "library", "esdm", "TestFirstPassClearsAnOlderCount", both...)
}

// blueprint-test: S3-registry.retry-clears-every-count
func TestRetryClearsEveryCount(t *testing.T) {
	inApp(t, "library", "esdm", "TestRetryClearsEveryCount", both...)
}

// blueprint-test: S3-registry.retrying-left-by-a-stopped-worker-ends
func TestRetryingLeftByAStoppedWorkerEnds(t *testing.T) {
	inApp(t, "library", "esdm", "TestRetryingLeftByAStoppedWorkerEnds", both...)
}

// blueprint-test: R5-3.subscription-count-survives-a-status-outage
func TestSubscriptionCountSurvivesAStatusOutage(t *testing.T) {
	inApp(t, "library", "esdm", "TestSubscriptionCountSurvivesAStatusOutage", both...)
}

// blueprint-test: S3-cursor.saved-while-running-and-again-after-a-failure
func TestSavedWhileRunningAndAgainAfterAFailure(t *testing.T) {
	inApp(t, "library", "esdm", "TestSavedWhileRunningAndAgainAfterAFailure", both...)
}

// blueprint-test: S3-cursor.save-never-moves-back
func TestSaveNeverMovesBack(t *testing.T) {
	inApp(t, "library", "esdm", "TestSaveNeverMovesBack", both...)
}
