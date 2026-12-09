package ops_test

import "testing"

// Reactions, the worker and the repair CLI inside the library app, on both event stores.

// blueprint-test: P1002-6.infrastructure-failure-reaches-the-rule
func TestInfrastructureFailureReachesTheRule(t *testing.T) {
	inApp(t, "library", "TestInfrastructureFailureReachesTheRule")
}

// blueprint-test: P1002-9.policy-lane-is-the-target
func TestPolicyLaneIsTheTarget(t *testing.T) { inApp(t, "library", "TestPolicyLaneIsTheTarget") }

// blueprint-test: P1002-9.minting-policy-lane-is-the-source
func TestMintingPolicyLaneIsTheSource(t *testing.T) {
	inApp(t, "library", "TestMintingPolicyLaneIsTheSource")
}

// blueprint-test: P1002-5.three-lost-races-answer-conflict
func TestThreeLostRacesAnswerConflict(t *testing.T) {
	inApp(t, "library", "TestThreeLostRacesAnswerConflict")
}

// blueprint-test: R11-34.longer-id-of-before-still-works
func TestLongerIdOfBeforeStillWorks(t *testing.T) {
	inApp(t, "library", "TestLongerIdOfBeforeStillWorks")
}

// blueprint-test: P1002-13.alive-reads-the-heartbeat
func TestAliveReadsTheHeartbeat(t *testing.T) { inApp(t, "library", "TestAliveReadsTheHeartbeat") }

// blueprint-test: P1002-3.unreadable-status-is-error
func TestUnreadableStatusIsError(t *testing.T) { inApp(t, "library", "TestUnreadableStatusIsError") }

// blueprint-test: P1002-7.unhandled-event-moves-the-cursor
func TestUnhandledEventMovesTheCursor(t *testing.T) {
	inApp(t, "library", "TestUnhandledEventMovesTheCursor")
}

// blueprint-test: P1002-10.three-real-read-failures-halt
func TestThreeRealReadFailuresHalt(t *testing.T) {
	inApp(t, "library", "TestThreeRealReadFailuresHalt")
}

// blueprint-test: R11-14.two-workers-take-effect-once
func TestTwoWorkersTakeEffectOnce(t *testing.T) { inApp(t, "library", "TestTwoWorkersTakeEffectOnce") }

// blueprint-test: R11-29.worker-that-stands-still-ends-itself
func TestWorkerThatStandsStillEndsItself(t *testing.T) {
	inApp(t, "library", "TestWorkerThatStandsStillEndsItself")
}
