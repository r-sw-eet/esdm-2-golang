package ops_test

import "testing"

// The connections to PostgreSQL and the pages and the order of its feed.

func onPostgres(t *testing.T, test string) { inApp(t, "library", test, "postgres") }

// blueprint-test: P1001-2.postgres-feed-waits-for-open-transactions
func TestPostgresFeedWaitsForOpenTransactions(t *testing.T) {
	onPostgres(t, "TestPostgresFeedWaitsForOpenTransactions")
}

// blueprint-test: R11-21.feed-page-ends-at-its-size
func TestFeedPageEndsAtItsSize(t *testing.T) { onPostgres(t, "TestFeedPageEndsAtItsSize") }

// blueprint-test: R11-8.other-isolation-default-of-the-database
func TestOtherIsolationDefaultOfTheDatabase(t *testing.T) {
	onPostgres(t, "TestOtherIsolationDefaultOfTheDatabase")
}

// blueprint-test: R11-5.silent-connections-are-replaced
func TestSilentConnectionsAreReplaced(t *testing.T) {
	onPostgres(t, "TestSilentConnectionsAreReplaced")
}

// blueprint-test: R11-5.read-only-server-is-left
func TestReadOnlyServerIsLeft(t *testing.T) { onPostgres(t, "TestReadOnlyServerIsLeft") }

// blueprint-test: R11-5.server-ends-what-was-given-up
func TestServerEndsWhatWasGivenUp(t *testing.T) { onPostgres(t, "TestServerEndsWhatWasGivenUp") }

// blueprint-test: R11-5.replaced-connections-do-not-pile-up
func TestReplacedConnectionsDoNotPileUp(t *testing.T) {
	onPostgres(t, "TestReplacedConnectionsDoNotPileUp")
}

// blueprint-test: R11-5.long-schema-change-is-completed
func TestLongSchemaChangeIsCompleted(t *testing.T) { onPostgres(t, "TestLongSchemaChangeIsCompleted") }
