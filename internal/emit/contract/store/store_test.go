package store_test

import "testing"

// blueprint-test: R14-1.answer-without-its-end-is-cut-off
func TestAnswerWithoutItsEndIsCutOff(t *testing.T) {
	inApp(t, "library", "esdm", "TestAnswerWithoutItsEndIsCutOff", esdb)
}

// blueprint-test: R14-1.dropped-write-is-sent-once
func TestDroppedWriteIsSentOnce(t *testing.T) {
	inApp(t, "library", "esdm", "TestDroppedWriteIsSentOnce", esdb)
}

// blueprint-test: R14-1.write-ends-in-time-with-heartbeats
func TestWriteEndsInTimeWithHeartbeats(t *testing.T) {
	inApp(t, "library", "esdm", "TestWriteEndsInTimeWithHeartbeats", esdb)
}

// blueprint-test: R3-1.other-store-errors-stay-errors
func TestOtherStoreErrorsStayErrors(t *testing.T) {
	inApp(t, "library", "esdm", "TestOtherStoreErrorsStayErrors", esdb)
}

// blueprint-test: R3-9.answers-are-classified-by-status-and-body
func TestAnswersAreClassifiedByStatusAndBody(t *testing.T) {
	inApp(t, "library", "esdm", "TestAnswersAreClassifiedByStatusAndBody", esdb)
}

// blueprint-test: R3-9.probe-knows-the-store-by-its-token-answer
func TestProbeKnowsTheStoreByItsTokenAnswer(t *testing.T) {
	inApp(t, "library", "esdm", "TestProbeKnowsTheStoreByItsTokenAnswer", esdb)
}

// blueprint-test: R3-9.probe-passes-on-the-real-store
func TestProbePassesOnTheRealStore(t *testing.T) {
	inApp(t, "library", "esdm", "TestProbePassesOnTheRealStore", esdb)
}

// blueprint-test: R6-7.feed-protocol-violation-counts
func TestFeedProtocolViolationCounts(t *testing.T) {
	inApp(t, "library", "esdm", "TestFeedProtocolViolationCounts", esdb)
}

// blueprint-test: R6-7.feed-transport-failure-is-transient
func TestFeedTransportFailureIsTransient(t *testing.T) {
	inApp(t, "library", "esdm", "TestFeedTransportFailureIsTransient", both...)
}

// blueprint-test: R6-7.tls-peer-close-is-transient
func TestTlsPeerCloseIsTransient(t *testing.T) {
	inApp(t, "library", "esdm", "TestTlsPeerCloseIsTransient", both...)
}

// blueprint-test: R4-1.insufficient-privilege-is-misconfigured
func TestInsufficientPrivilegeIsMisconfigured(t *testing.T) {
	inApp(t, "library", "esdm", "TestInsufficientPrivilegeIsMisconfigured", postgres)
}

// blueprint-test: R4-1.lost-privilege-halts-the-feed-at-three
func TestLostPrivilegeHaltsTheFeedAtThree(t *testing.T) {
	inApp(t, "library", "esdm", "TestLostPrivilegeHaltsTheFeedAtThree", postgres)
}

// blueprint-test: S3-store.real-store-errors-are-classified
func TestRealStoreErrorsAreClassified(t *testing.T) {
	inApp(t, "library", "esdm", "TestRealStoreErrorsAreClassified", postgres)
}

// blueprint-test: S3-store.appends-share-transactions
func TestAppendsShareTransactions(t *testing.T) {
	inApp(t, "library", "esdm", "TestAppendsShareTransactions", postgres)
}

// blueprint-test: S3-store.appends-hold-under-load
func TestAppendsHoldUnderLoad(t *testing.T) {
	inApp(t, "library", "esdm", "TestAppendsHoldUnderLoad", postgres)
}

// blueprint-test: S3-store.lost-answer-is-not-sent-again
func TestLostAnswerIsNotSentAgain(t *testing.T) {
	inApp(t, "library", "esdm", "TestLostAnswerIsNotSentAgain", postgres)
}

// blueprint-test: S3-store.answer-after-a-broken-one-is-whole
func TestAnswerAfterABrokenOneIsWhole(t *testing.T) {
	inApp(t, "library", "esdm", "TestAnswerAfterABrokenOneIsWhole", postgres)
}

// blueprint-test: R3-4.live-index-conflict-is-misconfigured
func TestLiveIndexConflictIsMisconfigured(t *testing.T) {
	inApp(t, "library", "esdm", "TestLiveIndexConflictIsMisconfigured", both...)
}

// blueprint-test: R3-4.index-conflict-code-68-is-misconfigured
func TestIndexConflictCode68IsMisconfigured(t *testing.T) {
	inApp(t, "library", "esdm", "TestIndexConflictCode68IsMisconfigured", both...)
}

// blueprint-test: R5-2.mongo-bounds-are-set
func TestMongoBoundsAreSet(t *testing.T) {
	inApp(t, "library", "esdm", "TestMongoBoundsAreSet", both...)
}

// blueprint-test: R6-7.unreadable-cause-is-fatal
func TestUnreadableCauseIsFatal(t *testing.T) {
	inApp(t, "library", "esdm", "TestUnreadableCauseIsFatal", both...)
}

// blueprint-test: S2-errors.unexpected-error-is-the-fixed-500
func TestUnexpectedErrorIsTheFixed500(t *testing.T) {
	inApp(t, "library", "esdm", "TestUnexpectedErrorIsTheFixed500", both...)
}

// blueprint-test: R3-3.fresh-cursor-has-no-position
func TestFreshCursorHasNoPosition(t *testing.T) {
	inApp(t, "library", "esdm", "TestFreshCursorHasNoPosition", both...)
}

// blueprint-test: S3-cursor.renamed-subscription-keeps-its-cursor
func TestRenamedSubscriptionKeepsItsCursor(t *testing.T) {
	inApp(t, "library", "esdm", "TestRenamedSubscriptionKeepsItsCursor", both...)
}

// blueprint-test: S3-app.read-store-probe-needs-the-login
func TestReadStoreProbeNeedsTheLogin(t *testing.T) {
	inApp(t, "library", "esdm", "TestReadStoreProbeNeedsTheLogin", both...)
}

// blueprint-test: R3-8.reaction-create-keeps-uuidv5
func TestReactionCreateKeepsUuidv5(t *testing.T) {
	inApp(t, "library", "policies", "TestReactionCreateKeepsUuidv5", both...)
}

// blueprint-test: R4-6.reaction-command-carries-its-own-id
// blueprint-test: S3-reaction.events-store-their-causation
func TestReactionCommandCarriesItsOwnId(t *testing.T) {
	inApp(t, "library", "policies", "TestReactionCommandCarriesItsOwnId", both...)
}

// blueprint-test: S3-reaction.repeated-reaction-has-one-effect
func TestRepeatedReactionHasOneEffect(t *testing.T) {
	inApp(t, "library", "policies", "TestRepeatedReactionHasOneEffect", both...)
}

// blueprint-test: R3-1.reaction-to-a-malformed-id-is-final
func TestReactionToAMalformedIdIsFinal(t *testing.T) {
	inApp(t, "library", "policies", "TestReactionToAMalformedIdIsFinal", both...)
}

// blueprint-test: S3-rows.list-is-filtered-and-cut-in-the-store
func TestListIsFilteredAndCutInTheStore(t *testing.T) {
	inApp(t, "directory", "listing", "TestListIsFilteredAndCutInTheStore", both...)
}

// blueprint-test: S3-rows.list-answers-like-a-scan-for-every-combination
func TestListAnswersLikeAScanForEveryCombination(t *testing.T) {
	inApp(t, "directory", "listing", "TestListAnswersLikeAScanForEveryCombination", both...)
}
