package write_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Rows of the read models, run inside the apps: which events write and remove a row, the memory of deletes, and fields
// an event leaves out.

// mainTests is the test binary of package main of a variant, with the in-app kit and these test files of testdata.
func mainTests(t *testing.T, key string, v variant, tg target, tests ...string) string {
	t.Helper()
	files := map[string]string{"kit_main_test.go.txt": "zz_cw_kit_test.go", "monitor_main_test.go.txt": "zz_cw_monitor_test.go",
		"store_" + tg.store + "_main_test.go.txt": "zz_cw_store_test.go"}
	for _, test := range tests {
		if hook, ok := strings.CutPrefix(test, "esdm_"); ok {
			files[test] = "esdm/zz_cw_" + strings.TrimSuffix(hook, ".txt")
			continue
		}
		files[test] = "zz_cw_" + strings.TrimSuffix(test, ".txt")
	}
	return built(t, key, v, tg, ".", files)
}

// inMain runs a test of testdata/<file> in package main of the variant's app on both targets, each on stores of its own.
func inMain(t *testing.T, key string, v variant, file, test string, extra ...string) {
	t.Helper()
	needStores(t)
	for _, tg := range bothStores {
		t.Run(tg.store, func(t *testing.T) {
			binary := mainTests(t, key, v, tg, file)
			inApp(t, binary, test, freshStores(t, tg), extra...)
		})
	}
}

func testdata(t *testing.T, name string) string {
	t.Helper()
	text, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

var users = variant{example: "users"}

// blueprint-test: R7-6.deleted-row-stays-deleted
func TestDeletedRowStaysDeleted(t *testing.T) {
	inMain(t, "users", users, "users_test.go.txt", "TestDeletedRowStaysDeleted")
}

// blueprint-test: R7-6.newer-insert-writes-again
func TestNewerInsertWritesAgain(t *testing.T) {
	inMain(t, "users", users, "users_test.go.txt", "TestNewerInsertWritesAgain")
}

// blueprint-test: R7-6.racing-delete-wins
func TestRacingDeleteWins(t *testing.T) {
	inMain(t, "users", users, "users_test.go.txt", "TestRacingDeleteWins")
}

// blueprint-test: R8-10.redelivered-insert-removes-a-leftover-row
func TestRedeliveredInsertRemovesALeftoverRow(t *testing.T) {
	inMain(t, "users", users, "users_test.go.txt", "TestRedeliveredInsertRemovesALeftoverRow")
}

// blueprint-test: R8-10.old-deletes-are-forgotten
func TestOldDeletesAreForgotten(t *testing.T) {
	inMain(t, "users", users, "users_test.go.txt", "TestOldDeletesAreForgotten")
}

// blueprint-test: R7-1.rows-follow-anchor-and-delete
func TestRowsFollowAnchorAndDelete(t *testing.T) {
	v := variant{example: "users", changes: []change{{file: "anchors.esdm.yaml", to: testdata(t, "anchors.esdm.yaml")}}}
	inMain(t, "users-anchors", v, "anchors_test.go.txt", "TestRowsFollowAnchorAndDelete")
}

// blueprint-test: R10-4.taken-subject-is-final-for-a-policy
func TestTakenSubjectIsFinalForAPolicy(t *testing.T) {
	inMain(t, "pair", variant{own: "pair.esdm.yaml"}, "pair_test.go.txt", "TestTakenSubjectIsFinalForAPolicy")
}

// blueprint-test: R8-9.absent-optional-field-is-not-stated
func TestAbsentOptionalFieldIsNotStated(t *testing.T) {
	inMain(t, "items", variant{own: "items.esdm.yaml"}, "items_test.go.txt", "TestAbsentOptionalFieldIsNotStated")
}

// blueprint-test: R7-8.undeclared-subscription-is-not-listed
func TestUndeclaredSubscriptionIsNotListed(t *testing.T) {
	inMain(t, "users-worker", users, "worker_test.go.txt", "TestUndeclaredSubscriptionIsNotListed")
}

// blueprint-test: R7-8.halt-text-names-the-root-cause
func TestHaltTextNamesTheRootCause(t *testing.T) {
	inMain(t, "users-worker", users, "worker_test.go.txt", "TestHaltTextNamesTheRootCause")
}

// blueprint-test: R7-8.halted-read-is-retried-never-skipped
func TestHaltedReadIsRetriedNeverSkipped(t *testing.T) {
	inMain(t, "users-worker", users, "worker_test.go.txt", "TestHaltedReadIsRetriedNeverSkipped")
}

// inMoments runs a test of testdata/moments_test.go.txt in the todo app, with a clock of the standstill watch to move.
func inMoments(t *testing.T, test string) {
	t.Helper()
	needStores(t)
	for _, tg := range bothStores {
		t.Run(tg.store, func(t *testing.T) {
			binary := mainTests(t, "todo-moments", variant{example: "todo"}, tg, "moments_test.go.txt", "esdm_clock.go.txt")
			inApp(t, binary, test, freshStores(t, tg))
		})
	}
}

// blueprint-test: R8-15.event-without-an-answer-shows-as-retrying
func TestEventWithoutAnAnswerShowsAsRetrying(t *testing.T) {
	inMoments(t, "TestEventWithoutAnAnswerShowsAsRetrying")
}

// blueprint-test: R8-15.standstill-ends-in-the-real-failure
func TestStandstillEndsInTheRealFailure(t *testing.T) {
	inMoments(t, "TestStandstillEndsInTheRealFailure")
}

// blueprint-test: R12-3.worker-beside-a-busy-one-boots
func TestWorkerBesideABusyOneBoots(t *testing.T) {
	inMoments(t, "TestWorkerBesideABusyOneBoots")
}

// blueprint-test: R12-4.subscription-far-behind-loses-nothing
func TestSubscriptionFarBehindLosesNothing(t *testing.T) {
	inMoments(t, "TestSubscriptionFarBehindLosesNothing")
}

// blueprint-test: R12-4.restarted-subscription-takes-no-page-of-another
func TestRestartedSubscriptionTakesNoPageOfAnother(t *testing.T) {
	inMoments(t, "TestRestartedSubscriptionTakesNoPageOfAnother")
}

// blueprint-test: R8-16.more-work-than-connections-ends
func TestMoreWorkThanConnectionsEnds(t *testing.T) {
	inMain(t, "library-busy", variant{example: "library"}, "busy_test.go.txt", "TestMoreWorkThanConnectionsEnds")
}

// blueprint-test: R8-1.exhausted-pool-is-transient
func TestExhaustedPoolIsTransient(t *testing.T) {
	inMain(t, "search-pool", variant{example: "search"}, "pool_test.go.txt", "TestExhaustedPoolIsTransient")
}
