package ops_test

import "testing"

// Bodies, ids and correlation headers of requests to the api of the external-systems app.

// blueprint-test: R11-20.body-above-the-limit-is-413
func TestBodyAboveTheLimitIs413(t *testing.T) {
	inApp(t, "external-systems", "TestBodyAboveTheLimitIs413")
}

// blueprint-test: R11-36.body-that-is-no-utf-8-is-400
func TestBodyThatIsNoUtf8Is400(t *testing.T) {
	inApp(t, "external-systems", "TestBodyThatIsNoUtf8Is400")
}

// blueprint-test: R11-36.marked-or-encoded-body-is-400
func TestMarkedOrEncodedBodyIs400(t *testing.T) {
	inApp(t, "external-systems", "TestMarkedOrEncodedBodyIs400")
}

// blueprint-test: R11-34.id-has-a-maximum
func TestIdHasAMaximum(t *testing.T) { inApp(t, "external-systems", "TestIdHasAMaximum") }

// blueprint-test: R11-37.correlation-header-counts-when-it-is-plain
func TestCorrelationHeaderCountsWhenItIsPlain(t *testing.T) {
	inApp(t, "external-systems", "TestCorrelationHeaderCountsWhenItIsPlain")
}

// blueprint-test: R11-20.event-above-the-limit-of-the-store-is-413
func TestEventAboveTheLimitOfTheStoreIs413(t *testing.T) {
	inApp(t, "external-systems", "TestEventAboveTheLimitOfTheStoreIs413", "eventsourcingdb")
	inApp(t, "courses", "TestEventAboveTheLimitOfTheStoreIs413", "eventsourcingdb")
}
