package processlive_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/emit"
)

// The tests of the engine from inside the app: the files of testdata go into the package process of the generated
// library app and run there on the test MongoDB, one process per test.

var inAppBuild struct {
	sync.Mutex
	binary, dir string
}

func TestMain(m *testing.M) {
	code := m.Run()
	if inAppBuild.dir != "" {
		_ = os.RemoveAll(inAppBuild.dir)
	}
	os.Exit(code)
}

// inApp runs one test of testdata in the generated app of examples/library.
func inApp(t *testing.T, name string) {
	t.Helper()
	if os.Getenv("ESDM_IT_MONGO_URL") == "" {
		t.Skip("ESDM_IT_MONGO_URL is not set: eval \"$(scripts/stores.sh up)\"")
	}
	inAppBuild.Lock()
	if inAppBuild.binary == "" {
		binary, err := build(t)
		if err != nil {
			inAppBuild.Unlock()
			t.Fatal(err)
		}
		inAppBuild.binary = binary
	}
	binary := inAppBuild.binary
	inAppBuild.Unlock()
	run := exec.Command(binary, "-test.run", "^"+name+"$", "-test.count=1", "-test.v", "-test.timeout=10m")
	run.Env = os.Environ()
	if os.Getenv("FAMILY_DIR") == "" {
		family, err := filepath.Abs(filepath.Join("..", "..", "..", "..", "esdm-extensions", "blueprint"))
		if err != nil {
			t.Fatal(err)
		}
		run.Env = append(run.Env, "FAMILY_DIR="+family)
	}
	text, err := run.CombinedOutput()
	if err != nil || !strings.Contains(string(text), "--- PASS: "+name) {
		t.Fatalf("%s in the app: %v\n%s", name, err, text)
	}
}

// build generates the library app into a folder of its own, puts the tests into its package process and builds them.
func build(t *testing.T) (string, error) {
	dir, err := os.MkdirTemp("", "esdm-golang-processlive-")
	if err != nil {
		return "", err
	}
	inAppBuild.dir = dir
	app := filepath.Join(dir, "app")
	if err := os.CopyFS(app, os.DirFS(filepath.Join("..", "..", "..", "examples", "library"))); err != nil {
		return "", err
	}
	_ = os.RemoveAll(filepath.Join(app, "generated"))
	var out bytes.Buffer
	if code := emit.Main([]string{"generate", app, "--target", "golang-eventsourcingdb"}, &out, &out); code != 0 {
		t.Fatalf("generate library: %s", out.String())
	}
	generated := filepath.Join(app, "generated", "golang-esdb")
	for _, name := range []string{"stage", "export", "steps", "faults", "sends", "repair", "feed"} {
		text, err := os.ReadFile(filepath.Join("testdata", name+"_test.go.txt"))
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(generated, "process", name+"_test.go"), text, 0o644); err != nil {
			return "", err
		}
	}
	binary := filepath.Join(dir, "process.test")
	compile := exec.Command("nice", "-n", "19", "go", "test", "-c", "-o", binary, "./process")
	compile.Dir = generated
	if text, err := compile.CombinedOutput(); err != nil {
		t.Fatalf("build of the in-app tests: %v\n%s", err, text)
	}
	return binary, nil
}

// blueprint-test: R3-2.failed-first-event-zero-is-applied-on-retry
func TestFailedFirstEventZeroIsAppliedOnRetry(t *testing.T) {
	inApp(t, "TestFailedFirstEventZeroIsAppliedOnRetry")
}

// blueprint-test: R3-2.halted-first-event-zero-keeps-no-position
func TestHaltedFirstEventZeroKeepsNoPosition(t *testing.T) {
	inApp(t, "TestHaltedFirstEventZeroKeepsNoPosition")
}

// blueprint-test: R3-2.missing-position-reads-as-minus-one
func TestMissingPositionReadsAsMinusOne(t *testing.T) { inApp(t, "TestMissingPositionReadsAsMinusOne") }

// blueprint-test: R3-12.another-step-starts-at-one
func TestAnotherStepStartsAtOne(t *testing.T) { inApp(t, "TestAnotherStepStartsAtOne") }

// blueprint-test: R6-1.stale-step-keeps-queued-command
func TestStaleStepKeepsQueuedCommand(t *testing.T) { inApp(t, "TestStaleStepKeepsQueuedCommand") }

// blueprint-test: R6-1.stale-step-resends-nothing
func TestStaleStepResendsNothing(t *testing.T) { inApp(t, "TestStaleStepResendsNothing") }

// blueprint-test: R6-1.applied-step-is-refused
func TestAppliedStepIsRefused(t *testing.T) { inApp(t, "TestAppliedStepIsRefused") }

// blueprint-test: R6-1.stale-timer-step-fires-nothing
func TestStaleTimerStepFiresNothing(t *testing.T) { inApp(t, "TestStaleTimerStepFiresNothing") }

// blueprint-test: R6-1.steps-are-guarded-on-the-real-store
func TestStepsAreGuardedOnTheRealStore(t *testing.T) { inApp(t, "TestStepsAreGuardedOnTheRealStore") }

// blueprint-test: R6-1.rival-first-step-is-kept
func TestRivalFirstStepIsKept(t *testing.T) { inApp(t, "TestRivalFirstStepIsKept") }

// blueprint-test: R6-2a.event-on-a-halted-instance-is-parked
func TestEventOnAHaltedInstanceIsParked(t *testing.T) { inApp(t, "TestEventOnAHaltedInstanceIsParked") }

// blueprint-test: R6-2a.timer-on-a-halted-instance-fires-nothing
func TestTimerOnAHaltedInstanceFiresNothing(t *testing.T) {
	inApp(t, "TestTimerOnAHaltedInstanceFiresNothing")
}

// blueprint-test: R6-2b.two-workers-fire-one-arming-once
func TestTwoWorkersFireOneArmingOnce(t *testing.T) { inApp(t, "TestTwoWorkersFireOneArmingOnce") }

// blueprint-test: R6-2c.lost-races-end-transient
func TestLostRacesEndTransient(t *testing.T) { inApp(t, "TestLostRacesEndTransient") }

// blueprint-test: R6-2d.new-record-has-halted-and-outbox
func TestNewRecordHasHaltedAndOutbox(t *testing.T) { inApp(t, "TestNewRecordHasHaltedAndOutbox") }

// blueprint-test: R6-2e.legacy-halted-false-stays-as-stored
func TestLegacyHaltedFalseStaysAsStored(t *testing.T) { inApp(t, "TestLegacyHaltedFalseStaysAsStored") }

// blueprint-test: R6-2e.revived-instance-keeps-unsent-commands
func TestRevivedInstanceKeepsUnsentCommands(t *testing.T) {
	inApp(t, "TestRevivedInstanceKeepsUnsentCommands")
}

// blueprint-test: R6-2f.timer-fires-on-record-without-position
func TestTimerFiresOnRecordWithoutPosition(t *testing.T) {
	inApp(t, "TestTimerFiresOnRecordWithoutPosition")
}

// blueprint-test: R6-3.step-forgives-only-its-own-count
func TestStepForgivesOnlyItsOwnCount(t *testing.T) { inApp(t, "TestStepForgivesOnlyItsOwnCount") }

// blueprint-test: R6-3.failed-step-keeps-a-queued-command
func TestFailedStepKeepsAQueuedCommand(t *testing.T) { inApp(t, "TestFailedStepKeepsAQueuedCommand") }

// blueprint-test: R5-3.step-count-survives-a-store-outage
func TestStepCountSurvivesAStoreOutage(t *testing.T) { inApp(t, "TestStepCountSurvivesAStoreOutage") }

// blueprint-test: R6-6.step-throw-counts-on-instance
func TestStepThrowCountsOnInstance(t *testing.T) { inApp(t, "TestStepThrowCountsOnInstance") }

// blueprint-test: R6-6.stop-in-a-step-is-not-counted
func TestStopInAStepIsNotCounted(t *testing.T) { inApp(t, "TestStopInAStepIsNotCounted") }

// blueprint-test: R6-6.unreadable-error-has-the-fixed-text
func TestUnreadableErrorHasTheFixedText(t *testing.T) { inApp(t, "TestUnreadableErrorHasTheFixedText") }

// blueprint-test: R6-6.refused-commit-counts-on-instance
func TestRefusedCommitCountsOnInstance(t *testing.T) { inApp(t, "TestRefusedCommitCountsOnInstance") }

// blueprint-test: R6-6.refused-count-goes-to-the-subscription
func TestRefusedCountGoesToTheSubscription(t *testing.T) {
	inApp(t, "TestRefusedCountGoesToTheSubscription")
}

// blueprint-test: R6-6.unreadable-record-holds-up-nobody
func TestUnreadableRecordHoldsUpNobody(t *testing.T) { inApp(t, "TestUnreadableRecordHoldsUpNobody") }

// blueprint-test: P0006-4.replayed-feed-changes-nothing
func TestReplayedFeedChangesNothing(t *testing.T) { inApp(t, "TestReplayedFeedChangesNothing") }

// blueprint-test: R7-16.null-date-cancels-the-arming
func TestNullDateCancelsTheArming(t *testing.T) { inApp(t, "TestNullDateCancelsTheArming") }

// blueprint-test: S7.tick-loads-only-due-instances
func TestTickLoadsOnlyDueInstances(t *testing.T) { inApp(t, "TestTickLoadsOnlyDueInstances") }

// blueprint-test: P1002-12.send-count-survives-a-restart
func TestSendCountSurvivesARestart(t *testing.T) { inApp(t, "TestSendCountSurvivesARestart") }

// blueprint-test: R7-9.waiting-instances-starve-nobody
func TestWaitingInstancesStarveNobody(t *testing.T) { inApp(t, "TestWaitingInstancesStarveNobody") }

// blueprint-test: R3-10.halted-false-is-live
func TestHaltedFalseIsLive(t *testing.T) { inApp(t, "TestHaltedFalseIsLive") }

// blueprint-test: P0006-5.faults-of-a-seed-change-nothing
func TestFaultsOfASeedChangeNothing(t *testing.T) { inApp(t, "TestFaultsOfASeedChangeNothing") }

// blueprint-test: P0006-5.faults-of-many-seeds-change-nothing
func TestFaultsOfManySeedsChangeNothing(t *testing.T) {
	if os.Getenv("ESDM_IT_FULL") == "" {
		t.Skip("full tier: ESDM_IT_FULL is not set")
	}
	inApp(t, "TestFaultsOfManySeedsChangeNothing")
}

// blueprint-test: V.pm-commit-guard
func TestVPmCommitGuardOnTheStore(t *testing.T) { inApp(t, "TestVPmCommitGuard") }

// blueprint-test: R5-1.sent-command-is-pulled-alone
func TestSentCommandIsPulledAlone(t *testing.T) { inApp(t, "TestSentCommandIsPulledAlone") }

// blueprint-test: R5-1.sent-command-clears-only-its-count
func TestSentCommandClearsOnlyItsCount(t *testing.T) { inApp(t, "TestSentCommandClearsOnlyItsCount") }

// blueprint-test: R5-3.send-count-survives-a-store-outage
func TestSendCountSurvivesAStoreOutage(t *testing.T) { inApp(t, "TestSendCountSurvivesAStoreOutage") }

// blueprint-test: R6-1.step-keeps-the-send-count
func TestStepKeepsTheSendCount(t *testing.T) { inApp(t, "TestStepKeepsTheSendCount") }

// blueprint-test: R6-3.failed-send-keeps-a-queued-command
func TestFailedSendKeepsAQueuedCommand(t *testing.T) { inApp(t, "TestFailedSendKeepsAQueuedCommand") }

// blueprint-test: R6-6.send-throw-counts-on-instance
func TestSendThrowCountsOnInstance(t *testing.T) { inApp(t, "TestSendThrowCountsOnInstance") }

// blueprint-test: P1002-2.third-failed-send-halts-the-instance
func TestThirdFailedSendHaltsTheInstance(t *testing.T) {
	inApp(t, "TestThirdFailedSendHaltsTheInstance")
}

// blueprint-test: P1002-6.wrong-command-counts
func TestWrongCommandCounts(t *testing.T) { inApp(t, "TestWrongCommandCounts") }

// blueprint-test: R10-4.taken-subject-is-final-for-a-process-manager
func TestTakenSubjectIsFinalForAProcessManager(t *testing.T) {
	inApp(t, "TestTakenSubjectIsFinalForAProcessManager")
}

// blueprint-test: P1002-6.lost-race-of-a-reaction-is-retried
func TestLostRaceOfAProcessIsRetried(t *testing.T) { inApp(t, "TestLostRaceOfAProcessIsRetried") }

// blueprint-test: P1002-6.waiting-command-holds-back-the-next
func TestWaitingCommandHoldsBackTheNext(t *testing.T) { inApp(t, "TestWaitingCommandHoldsBackTheNext") }

// blueprint-test: S3-process.resend-waits-its-delay
func TestResendWaitsItsDelay(t *testing.T) { inApp(t, "TestResendWaitsItsDelay") }

// blueprint-test: S3-process.send-and-step-counts-are-apart
func TestSendAndStepCountsAreApart(t *testing.T) { inApp(t, "TestSendAndStepCountsAreApart") }

// blueprint-test: S3-process.instances-step-side-by-side
func TestInstancesStepSideBySide(t *testing.T) { inApp(t, "TestInstancesStepSideBySide") }

// blueprint-test: S4.eight-instances-send-at-once
func TestEightInstancesSendAtOnce(t *testing.T) { inApp(t, "TestEightInstancesSendAtOnce") }

// blueprint-test: P0006-6.sent-command-is-not-repeated-after-a-crash
func TestSentCommandIsNotRepeatedAfterACrash(t *testing.T) {
	inApp(t, "TestSentCommandIsNotRepeatedAfterACrash")
}

// blueprint-test: S3-process.ticks-do-not-overlap
func TestTicksDoNotOverlap(t *testing.T) { inApp(t, "TestTicksDoNotOverlap") }

// blueprint-test: R8-4.far-timer-does-not-spin
func TestFarTimerDoesNotSpin(t *testing.T) { inApp(t, "TestFarTimerDoesNotSpin") }

// blueprint-test: R8-5.failed-background-read-is-survived
func TestFailedBackgroundReadIsSurvived(t *testing.T) { inApp(t, "TestFailedBackgroundReadIsSurvived") }

// blueprint-test: R3-10.older-halt-shapes-are-halts
func TestOlderHaltShapesAreHalts(t *testing.T) { inApp(t, "TestOlderHaltShapesAreHalts") }

// blueprint-test: R3-11.skip-of-a-timer-halt-drops-the-arming
func TestSkipOfATimerHaltDropsTheArming(t *testing.T) { inApp(t, "TestSkipOfATimerHaltDropsTheArming") }

// blueprint-test: R3-11.skip-keeps-a-newer-arming
func TestSkipKeepsANewerArming(t *testing.T) { inApp(t, "TestSkipKeepsANewerArming") }

// blueprint-test: R3-11.skip-of-an-event-halt-drops-the-parked-event
func TestSkipOfAnEventHaltDropsTheParkedEvent(t *testing.T) {
	inApp(t, "TestSkipOfAnEventHaltDropsTheParkedEvent")
}

// blueprint-test: R3-11.timer-step-halts-naming-its-arming
func TestTimerStepHaltsNamingItsArming(t *testing.T) { inApp(t, "TestTimerStepHaltsNamingItsArming") }

// blueprint-test: R6-3.park-and-repair-keep-each-other
func TestParkAndRepairKeepEachOther(t *testing.T) { inApp(t, "TestParkAndRepairKeepEachOther") }

// blueprint-test: R6-3.drain-keeps-a-late-park
func TestDrainKeepsALatePark(t *testing.T) { inApp(t, "TestDrainKeepsALatePark") }

// blueprint-test: R6-3.skip-keeps-a-late-park
func TestSkipKeepsALatePark(t *testing.T) { inApp(t, "TestSkipKeepsALatePark") }

// blueprint-test: R6-3.skip-removes-only-the-named-command
func TestSkipRemovesOnlyTheNamedCommand(t *testing.T) { inApp(t, "TestSkipRemovesOnlyTheNamedCommand") }

// blueprint-test: P1002-13.skip-instance-refuses-another-id
func TestSkipInstanceRefusesAnotherID(t *testing.T) { inApp(t, "TestSkipInstanceRefusesAnotherID") }

// blueprint-test: R6-3.no-lane-writes-the-whole-record
func TestNoLaneWritesTheWholeRecord(t *testing.T) { inApp(t, "TestNoLaneWritesTheWholeRecord") }

// blueprint-test: R6-3.no-lane-writes-the-whole-record
func TestOfTwoHaltsTheFirstStays(t *testing.T) { inApp(t, "TestOfTwoHaltsTheFirstStays") }

// blueprint-test: R11-1.stored-event-comes-before-a-due-timer
func TestStoredEventComesBeforeADueTimer(t *testing.T) {
	inApp(t, "TestStoredEventComesBeforeADueTimer")
}

// blueprint-test: R11-1.replay-fires-nothing-early
func TestReplayFiresNothingEarly(t *testing.T) { inApp(t, "TestReplayFiresNothingEarly") }

// blueprint-test: R11-1.repaired-instance-applies-its-inbox-first
func TestRepairedInstanceAppliesItsInboxFirst(t *testing.T) {
	inApp(t, "TestRepairedInstanceAppliesItsInboxFirst")
}

// blueprint-test: R11-3.random-arming-id-stays-valid
func TestRandomArmingIDStaysValid(t *testing.T) { inApp(t, "TestRandomArmingIDStaysValid") }

// blueprint-test: R11-3.older-read-store-repeats-no-firing
func TestOlderReadStoreRepeatsNoFiring(t *testing.T) { inApp(t, "TestOlderReadStoreRepeatsNoFiring") }

// blueprint-test: R11-9.event-without-the-correlation-field-is-passed-over
func TestEventWithoutTheCorrelationFieldIsPassedOver(t *testing.T) {
	inApp(t, "TestEventWithoutTheCorrelationFieldIsPassedOver")
}

// blueprint-test: R11-13.skipped-start-is-no-start
func TestSkippedStartIsNoStart(t *testing.T) { inApp(t, "TestSkippedStartIsNoStart") }

// blueprint-test: R11-13.null-position-is-an-older-record
func TestNullPositionIsAnOlderRecord(t *testing.T) { inApp(t, "TestNullPositionIsAnOlderRecord") }

// blueprint-test: R11-13.timer-keeps-a-missing-position
func TestTimerKeepsAMissingPosition(t *testing.T) { inApp(t, "TestTimerKeepsAMissingPosition") }

// blueprint-test: R11-1.timer-fires-under-steady-traffic
func TestTimerFiresUnderSteadyTraffic(t *testing.T) { inApp(t, "TestTimerFiresUnderSteadyTraffic") }

// blueprint-test: R11-1.halted-feed-fires-no-timer
func TestHaltedFeedFiresNoTimer(t *testing.T) { inApp(t, "TestHaltedFeedFiresNoTimer") }

// blueprint-test: R11-1.restored-event-store-fires-no-timer
func TestRestoredEventStoreFiresNoTimer(t *testing.T) { inApp(t, "TestRestoredEventStoreFiresNoTimer") }

// blueprint-test: R11-1.event-between-the-two-reads-is-no-restore
func TestEventBetweenTheTwoReadsIsNoRestore(t *testing.T) {
	inApp(t, "TestEventBetweenTheTwoReadsIsNoRestore")
}

// blueprint-test: R6-6.cause-chain-is-read-32-links-deep
func TestCauseChainIsRead32LinksDeep(t *testing.T) { inApp(t, "TestCauseChainIsRead32LinksDeep") }
