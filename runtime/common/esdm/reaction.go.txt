package esdm

import "fmt"

// CausationId is M9 `causation_id`: what a reaction to the index-th effect of an event records as its cause,
// `<subscription>:<event id>:<index>`; the write side finds it on a replay and writes nothing.
func CausationId(subscription, eventID string, index int) string {
	return fmt.Sprintf("%s:%s:%d", subscription, eventID, index)
}
