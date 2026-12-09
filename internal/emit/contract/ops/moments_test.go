package ops_test

import "testing"

// A cursor and the event store it comes from, the size of the window and the memory a feed needs.

// blueprint-test: R11-4.event-store-of-another-moment-ends-the-boot
func TestEventStoreOfAnotherMomentEndsTheBoot(t *testing.T) {
	inApp(t, "library", "TestEventStoreOfAnotherMomentEndsTheBoot")
}

// blueprint-test: R11-4.cursor-of-an-older-release-goes-on
func TestCursorOfAnOlderReleaseGoesOn(t *testing.T) {
	inApp(t, "library", "TestCursorOfAnOlderReleaseGoesOn")
}

// blueprint-test: R11-4.restore-under-a-running-worker-halts
func TestRestoreUnderARunningWorkerHalts(t *testing.T) {
	inApp(t, "library", "TestRestoreUnderARunningWorkerHalts")
}

// blueprint-test: R11-16.window-ends-at-its-size
func TestWindowEndsAtItsSize(t *testing.T) { inApp(t, "library", "TestWindowEndsAtItsSize") }

// blueprint-test: R11-6.memory-does-not-grow-with-the-events
func TestMemoryDoesNotGrowWithTheEvents(t *testing.T) {
	inApp(t, "library", "TestMemoryDoesNotGrowWithTheEvents")
}
