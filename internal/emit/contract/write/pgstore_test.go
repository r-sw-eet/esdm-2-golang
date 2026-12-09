package write_test

import (
	"strings"
	"testing"
	"time"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// The PostgreSQL event store: its hash chain beside older releases, its schema beside other sessions, its append lock.

// inStore runs a test of testdata/pgstore_test.go.txt in package esdm of the todo app on PostgreSQL.
func inStore(t *testing.T, test string) {
	t.Helper()
	needStores(t)
	binary := built(t, "todo-pgstore", variant{example: "todo"}, pgTarget, "./esdm", map[string]string{"pgstore_test.go.txt": "esdm/zz_cw_pgstore_test.go"})
	inApp(t, binary, test, freshStores(t, pgTarget))
}

// blueprint-test: R7-14.parallel-appends-stay-intact
func TestParallelAppendsStayIntact(t *testing.T) { inStore(t, "TestParallelAppendsStayIntact") }

// blueprint-test: R7-14.older-store-boots-appends-and-verifies
func TestOlderStoreBootsAppendsAndVerifies(t *testing.T) {
	inStore(t, "TestOlderStoreBootsAppendsAndVerifies")
}

// blueprint-test: R8-3.older-release-keeps-the-chain
func TestOlderReleaseKeepsTheChain(t *testing.T) { inStore(t, "TestOlderReleaseKeepsTheChain") }

// blueprint-test: R8-6.complete-schema-is-left-alone
func TestCompleteSchemaIsLeftAlone(t *testing.T) { inStore(t, "TestCompleteSchemaIsLeftAlone") }

// blueprint-test: R8-6.schema-change-gives-way
func TestSchemaChangeGivesWay(t *testing.T) { inStore(t, "TestSchemaChangeGivesWay") }

// blueprint-test: R8-6.probe-changes-nothing
func TestProbeChangesNothing(t *testing.T) { inStore(t, "TestProbeChangesNothing") }

// blueprint-test: R8-6.conflict-is-found-before-any-change
func TestConflictIsFoundBeforeAnyChange(t *testing.T) {
	inStore(t, "TestConflictIsFoundBeforeAnyChange")
}

// blueprint-test: R8-6.verify-reads-in-pages
func TestVerifyReadsInPages(t *testing.T) { inStore(t, "TestVerifyReadsInPages") }

// blueprint-test: R8-14.idle-transaction-loses-the-append-lock
func TestIdleTransactionLosesTheAppendLock(t *testing.T) {
	inStore(t, "TestIdleTransactionLosesTheAppendLock")
}

// blueprint-test: R10-22.added-column-disturbs-no-running-app
func TestAddedColumnDisturbsNoRunningApp(t *testing.T) {
	inStore(t, "TestAddedColumnDisturbsNoRunningApp")
}

// blueprint-test: R7-14.verify-without-a-store-exits-3
func TestVerifyWithoutAStoreExits3(t *testing.T) {
	needStores(t)
	binary := appBinary(t, "todo", variant{example: "todo"}, pgTarget)
	silent := silentListener(t)
	for _, address := range []string{"127.0.0.1:1", silent} {
		from := time.Now()
		ended := run(t, binary, []string{"DATABASE_URL=postgres://app:app@" + address + "/app"}, 60*time.Second, "ops", "verify")
		parsed, _ := pure.ParseJSON([]byte(strings.TrimSpace(ended.out)))
		answer, _ := parsed.(*pure.Object)
		if ended.code != 3 || answer == nil || answer.At("error") != "STORE_UNAVAILABLE" || time.Since(from) > 45*time.Second {
			t.Errorf("%s: exit %d after %s: %s %s", address, ended.code, time.Since(from), ended.out, ended.err)
		}
	}
}
