package vectors_test

import (
	"os"
	"testing"
)

// full skips a suite of the full tier that runs on MongoDB unless ESDM_FULL is set.
func full(t *testing.T) {
	if os.Getenv("ESDM_FULL") == "" {
		t.Skip("the full tier on MongoDB: set ESDM_FULL=1")
	}
}

// The pure functions of the runtime, in the library app on EventSourcingDB.

// blueprint-test: V.safe-id
func TestVSafeID(t *testing.T) { inApp(t, library, "esdm", "TestVSafeID") }

// blueprint-test: V.minted-id-v5
func TestVMintedIDV5(t *testing.T) { inApp(t, library, "esdm", "TestVMintedIDV5") }

// blueprint-test: V.causation-id
func TestVCausationID(t *testing.T) { inApp(t, library, "esdm", "TestVCausationID") }

// blueprint-test: V.outbox-id
func TestVOutboxID(t *testing.T) { inApp(t, library, "esdm", "TestVOutboxID") }

// blueprint-test: V.arming-id
func TestVArmingID(t *testing.T) { inApp(t, library, "esdm", "TestVArmingID") }

// blueprint-test: V.delay
func TestVDelay(t *testing.T) { inApp(t, library, "esdm", "TestVDelay") }

// blueprint-test: V.timer-due
func TestVTimerDue(t *testing.T) { inApp(t, library, "esdm", "TestVTimerDue") }

// blueprint-test: V.window
func TestVWindow(t *testing.T) { inApp(t, library, "esdm", "TestVWindow") }

// blueprint-test: V.words
func TestVWords(t *testing.T) { inApp(t, library, "esdm", "TestVWords") }

// blueprint-test: V.sort-copy
func TestVSortCopy(t *testing.T) { inApp(t, library, "esdm", "TestVSortCopy") }

// blueprint-test: V.stem
func TestVStem(t *testing.T) { inApp(t, library, "esdm", "TestVStem") }

// blueprint-test: V.osa-distance
func TestVOSADistance(t *testing.T) { inApp(t, library, "esdm", "TestVOSADistance") }

// blueprint-test: V.distance-m
func TestVDistanceM(t *testing.T) { inApp(t, library, "esdm", "TestVDistanceM") }

// blueprint-test: V.parse-params
func TestVParseParams(t *testing.T) { inApp(t, library, "esdm", "TestVParseParams") }

// blueprint-test: V.signature
func TestVSignature(t *testing.T) { inApp(t, library, "esdm", "TestVSignature") }

// blueprint-test: V.check-payload
func TestVCheckPayload(t *testing.T) { inApp(t, library, "esdm", "TestVCheckPayload") }

// blueprint-test: V.open-value
func TestVOpenValue(t *testing.T) { inApp(t, library, "esdm", "TestVOpenValue") }

// blueprint-test: V.door-value
func TestVDoorValue(t *testing.T) { inApp(t, library, "esdm", "TestVDoorValue") }

// blueprint-test: V.error-envelope
func TestVErrorEnvelope(t *testing.T) { inApp(t, library, "esdm", "TestVErrorEnvelope") }

// The event stores of the app.

// blueprint-test: V.store-time
func TestVStoreTime(t *testing.T) {
	t.Run("eventsourcingdb", func(t *testing.T) { inApp(t, library, "esdm", "TestVStoreTime") })
	t.Run("postgresql", func(t *testing.T) { inApp(t, libraryPg, "esdm", "TestVStoreTime") })
}

// blueprint-test: V.classify
func TestVClassify(t *testing.T) {
	t.Run("eventsourcingdb", func(t *testing.T) { inApp(t, library, "esdm", "TestVClassify") })
	t.Run("postgresql", func(t *testing.T) { inApp(t, libraryPg, "esdm", "TestVClassify") })
}

// blueprint-test: V.hash-chain
func TestVHashChain(t *testing.T) { inApp(t, libraryPg, "esdm", "TestVHashChain") }

// The process engine with the emitted managers of library (loan-watch) and 0006 (trial-expiry).

// blueprint-test: V.pm-step
func TestVPmStep(t *testing.T) {
	inApp(t, library, "process", "TestVPmStep")
	inApp(t, trials, "process", "TestVPmStep")
}

// blueprint-test: V.pm-sequence
func TestVPmSequence(t *testing.T) {
	inApp(t, library, "process", "TestVPmSequence")
	inApp(t, trials, "process", "TestVPmSequence")
}

// blueprint-test: V.pm-sequence-sample
func TestVPmSequenceSample(t *testing.T) {
	inApp(t, library, "process", "TestVPmSequenceSample")
	inApp(t, trials, "process", "TestVPmSequenceSample")
}

// blueprint-test: V.pm-schedule
func TestVPmSchedule(t *testing.T) { inApp(t, library, "process", "TestVPmSchedule") }

// The emitted consistency boundaries of each model of the suites.

// blueprint-test: V.boundary-check
func TestVBoundaryCheck(t *testing.T) {
	for model, a := range map[string]app{"library": library, "users": users, "email-change": emailChange, "courses": courses} {
		t.Run(model, func(t *testing.T) { inApp(t, a, "dcb", "TestVBoundaryCheck", "VECTOR_MODEL="+model) })
	}
}

// blueprint-test: V.boundary-log
func TestVBoundaryLog(t *testing.T) {
	inApp(t, emailChange, "dcb", "TestVBoundaryLog", "VECTOR_MODEL=email-change")
}

// blueprint-test: V.boundary-log-sample
func TestVBoundaryLogSample(t *testing.T) {
	inApp(t, emailChange, "dcb", "TestVBoundaryLogSample", "VECTOR_MODEL=email-change")
}

// The emitted queries of 0008 and 0009 on MongoDB.

// blueprint-test: V.list
func TestVList(t *testing.T) { inApp(t, directory, "query", "TestVList") }

// blueprint-test: V.list-product-sample
func TestVListProductSample(t *testing.T) { inApp(t, product, "query", "TestVListProductSample") }

// blueprint-test: V.list-product
func TestVListProduct(t *testing.T) {
	full(t)
	inApp(t, product, "query", "TestVListProduct")
}

// blueprint-test: V.search-cases
func TestVSearchCases(t *testing.T) { inApp(t, search, "query", "TestVSearchCases") }

// blueprint-test: V.search-sample
func TestVSearchSample(t *testing.T) { inApp(t, search, "query", "TestVSearchSample") }

// blueprint-test: V.search
func TestVSearch(t *testing.T) {
	full(t)
	inApp(t, search, "query", "TestVSearch")
}
