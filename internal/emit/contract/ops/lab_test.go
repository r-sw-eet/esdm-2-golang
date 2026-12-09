package ops_test

import "testing"

// Rows, races and reactions of small apps.

// blueprint-test: P1002-7.policy-without-read-models-has-a-cursor
func TestPolicyWithoutReadModelsHasACursor(t *testing.T) {
	inApp(t, "lab-policy", "TestPolicyWithoutReadModelsHasACursor")
}

// blueprint-test: P1001-2.row-key-is-the-declared-field
func TestRowKeyIsTheDeclaredField(t *testing.T) {
	inApp(t, "lab-invoices", "TestRowKeyIsTheDeclaredField")
}

// blueprint-test: P1001-2.row-keeps-its-newest-position
func TestRowKeepsItsNewestPosition(t *testing.T) {
	inApp(t, "directory", "TestRowKeepsItsNewestPosition")
}

// blueprint-test: P1002-5.lost-race-decides-again
func TestLostRaceDecidesAgain(t *testing.T) { inApp(t, "orders", "TestLostRaceDecidesAgain") }

// blueprint-test: P1002-5.appends-carry-their-precondition
func TestAppendsCarryTheirPrecondition(t *testing.T) {
	inApp(t, "library", "TestAppendsCarryTheirPrecondition")
}
