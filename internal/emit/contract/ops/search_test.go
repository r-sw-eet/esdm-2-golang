package ops_test

import "testing"

// Large rows and words, a silent or held worker, a failed boot and a lost read store, in the search app.

// blueprint-test: R11-25.page-of-large-rows-answers
func TestPageOfLargeRowsAnswers(t *testing.T) { inApp(t, "search", "TestPageOfLargeRowsAnswers") }

// blueprint-test: R11-26.vocabulary-above-16-mb-starts
func TestVocabularyAbove16MBStarts(t *testing.T) { inApp(t, "search", "TestVocabularyAbove16MBStarts") }

// blueprint-test: R11-27.third-failure-at-boot-ends-the-process
func TestThirdFailureAtBootEndsTheProcess(t *testing.T) {
	inApp(t, "search", "TestThirdFailureAtBootEndsTheProcess")
}

// blueprint-test: R11-28.silent-worker-is-degraded
func TestSilentWorkerIsDegraded(t *testing.T) { inApp(t, "search", "TestSilentWorkerIsDegraded") }

// blueprint-test: R11-28.worker-beats-during-the-upgrade
func TestWorkerBeatsDuringTheUpgrade(t *testing.T) {
	inApp(t, "search", "TestWorkerBeatsDuringTheUpgrade")
}

// blueprint-test: R11-31.lost-read-store-answers-503-in-5-s
func TestLostReadStoreAnswers503In5s(t *testing.T) {
	inApp(t, "search", "TestLostReadStoreAnswers503In5s")
}

// blueprint-test: R11-33.answers-name-no-host
func TestAnswersNameNoHost(t *testing.T) { inApp(t, "search", "TestAnswersNameNoHost") }

// blueprint-test: R11-32.span-has-no-query
func TestSpanHasNoQuery(t *testing.T) { inApp(t, "search", "TestSpanHasNoQuery") }
