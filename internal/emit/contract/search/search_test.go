package search_test

import "testing"

// blueprint-test: S3-query.narrowed-search-answers-like-a-scan
func TestNarrowedSearchAnswersLikeAScan(t *testing.T) { inApp(t, "TestNarrowedSearchAnswersLikeAScan") }

// blueprint-test: S3-query.vocabulary-holds-under-random-failures
func TestVocabularyHoldsUnderRandomFailures(t *testing.T) {
	inApp(t, "TestVocabularyHoldsUnderRandomFailures")
}
