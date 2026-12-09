package ops_test

import "testing"

// The api of the todo app as a process of its own while PostgreSQL stands still.

// blueprint-test: R11-5.blocked-table-stays-within-the-bound
func TestBlockedTableStaysWithinTheBound(t *testing.T) {
	inApp(t, "todo", "TestBlockedTableStaysWithinTheBound", "postgres")
}

// blueprint-test: R11-11.wait-in-the-queue-counts
func TestWaitInTheQueueCounts(t *testing.T) { inApp(t, "todo", "TestWaitInTheQueueCounts", "postgres") }
