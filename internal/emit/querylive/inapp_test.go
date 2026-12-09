package querylive_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// The tests that need the search runtime from inside: testdata/search_app_test.go.txt goes into the generated search
// app with the seams of testdata/hooks.go.txt, and runs there on the test MongoDB.

var inAppBuild struct {
	sync.Mutex
	binary string
}

// inApp runs one test of testdata/search_app_test.go.txt in the generated app of examples/search.
func inApp(t *testing.T, name string) {
	t.Helper()
	readStores(t)
	inAppBuild.Lock()
	if inAppBuild.binary == "" {
		dir := readGenerated(t, "inapp", "search")
		for from, to := range map[string]string{"hooks.go.txt": "esdm/zz_hooks.go", "search_app_test.go.txt": "listing/search_app_test.go"} {
			text, err := os.ReadFile(filepath.Join("testdata", from))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, to), text, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		binary := filepath.Join(dir, "..", "..", "..", "listing.test")
		build := exec.Command("nice", "-n", "19", "go", "test", "-c", "-o", binary, "./listing")
		build.Dir = dir
		if text, err := build.CombinedOutput(); err != nil {
			inAppBuild.Unlock()
			t.Fatalf("build of the in-app tests: %v\n%s", err, text)
		}
		inAppBuild.binary = binary
	}
	binary := inAppBuild.binary
	inAppBuild.Unlock()
	run := exec.Command(binary, "-test.run", "^"+name+"$", "-test.count=1", "-test.v", "-test.timeout=10m")
	text, err := run.CombinedOutput()
	if err != nil || !strings.Contains(string(text), "--- PASS: "+name) {
		t.Fatalf("%s in the app: %v\n%s", name, err, text)
	}
}

// blueprint-test: S3-query.vocabulary-equals-the-words-of-the-rows
func TestVocabularyEqualsTheWordsOfTheRows(t *testing.T) {
	inApp(t, "TestVocabularyEqualsTheWordsOfTheRows")
}

// blueprint-test: S3-query.vocabulary-is-read-once-per-version
func TestVocabularyIsReadOncePerVersion(t *testing.T) { inApp(t, "TestVocabularyIsReadOncePerVersion") }

// blueprint-test: S3-query.refused-row-write-changes-no-words
func TestRefusedRowWriteChangesNoWords(t *testing.T) { inApp(t, "TestRefusedRowWriteChangesNoWords") }

// blueprint-test: S3-query.failed-vocabulary-write-is-repeated
func TestFailedVocabularyWriteIsRepeated(t *testing.T) {
	inApp(t, "TestFailedVocabularyWriteIsRepeated")
}

// blueprint-test: S3-query.distance-without-near-reads-nothing
func TestDistanceWithoutNearReadsNothing(t *testing.T) {
	inApp(t, "TestDistanceWithoutNearReadsNothing")
}

// blueprint-test: S3-query.nearest-page-is-right-on-ties
func TestNearestPageIsRightOnTies(t *testing.T) { inApp(t, "TestNearestPageIsRightOnTies") }

// blueprint-test: R12-1.row-without-a-point-comes-last
func TestRowWithoutAPointComesLast(t *testing.T) { inApp(t, "TestRowWithoutAPointComesLast") }

// blueprint-test: R7-5.row-that-stops-matching-leaves-the-page
func TestRowThatStopsMatchingLeavesThePage(t *testing.T) {
	inApp(t, "TestRowThatStopsMatchingLeavesThePage")
}

// blueprint-test: R7-5.row-that-left-the-filter-leaves-the-page
func TestRowThatLeftTheFilterLeavesThePage(t *testing.T) {
	inApp(t, "TestRowThatLeftTheFilterLeavesThePage")
}

// blueprint-test: R7-5.removed-row-leaves-the-page
func TestRemovedRowLeavesThePage(t *testing.T) { inApp(t, "TestRemovedRowLeavesThePage") }

// blueprint-test: R8-13.deep-near-page-answers
func TestDeepNearPageAnswers(t *testing.T) { inApp(t, "TestDeepNearPageAnswers") }

// blueprint-test: S3-rows.row-without-position-takes-the-next-event
func TestRowWithoutPositionTakesTheNextEvent(t *testing.T) {
	inApp(t, "TestRowWithoutPositionTakesTheNextEvent")
}

// blueprint-test: S3-rows.page-and-total-are-one-read
func TestPageAndTotalAreOneRead(t *testing.T) { inApp(t, "TestPageAndTotalAreOneRead") }

// blueprint-test: S3-query.vocabulary-holds-under-parallel-renames
func TestVocabularyHoldsUnderParallelRenames(t *testing.T) {
	inApp(t, "TestVocabularyHoldsUnderParallelRenames")
}
