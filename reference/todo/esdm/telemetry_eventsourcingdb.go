//go:build !postgres

package esdm

import (
	"context"

	"go.opentelemetry.io/otel/propagation"
)

// storeSystem is the EventSourcingDB store's name in the telemetry.
const storeSystem = "eventsourcingdb"

// traced adds the W3C trace context of the current span to a written event.
func traced(ctx context.Context, candidate map[string]any) {
	carrier := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(ctx, carrier)
	if parent := carrier.Get("traceparent"); parent != "" {
		candidate["traceparent"] = parent
		if state := carrier.Get("tracestate"); state != "" {
			candidate["tracestate"] = state
		}
	}
}
