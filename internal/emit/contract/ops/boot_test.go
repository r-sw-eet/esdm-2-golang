package ops_test

import "testing"

// The worker and the api as processes of their own, from their start to their end.

// blueprint-test: R11-28.worker-beats-in-the-read-store
func TestWorkerBeatsInTheReadStore(t *testing.T) {
	inApp(t, "library", "TestWorkerBeatsInTheReadStore")
}

// blueprint-test: R11-27.outage-at-any-step-is-waited-out
func TestOutageAtAnyStepIsWaitedOut(t *testing.T) {
	inApp(t, "library", "TestOutageAtAnyStepIsWaitedOut")
}

// blueprint-test: R11-30.part-that-cannot-serve-ends-the-process
func TestPartThatCannotServeEndsTheProcess(t *testing.T) {
	inApp(t, "library", "TestPartThatCannotServeEndsTheProcess")
}
