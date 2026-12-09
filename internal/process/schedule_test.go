package process_test

import (
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/r-sw-eet/esdm-2-golang/internal/process"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"
)

var (
	scheduleEvents = []string{"opened", "opened-due", "renewed", "renewed-due", "renewed-due", "held", "reminded", "overdue", "overdue", "returned"}
	scheduleFaults = []string{"none", "again", "older", "rival", "kill", "lost-send", "lost-answer", "halt"}
)

// faultStep is one step of the schedule of the fault tests (vectors/README.md, "The fault tests").
type faultStep struct {
	event, instance, fault string
	at                     int64
	after                  *uint64
	repair                 string
}

func (s faultStep) json() *pure.Object {
	out := pure.NewObject("event", s.event, "instance", s.instance, "at", pure.Number(s.at), "fault", s.fault)
	if s.after != nil {
		out.Set("after", pure.Number(int64(*s.after)))
	}
	if s.repair != "" {
		out.Set("repair", s.repair)
	}
	return out
}

func schedule(seed uint64) []faultStep {
	x := seed
	pick := func(n uint64) uint64 {
		x = x * 48271 % 2147483647
		return x % n
	}
	for range 10 {
		pick(1)
	}
	var steps []faultStep
	for at := int64(1); at <= 16; at++ {
		instance := []string{"i1", "i2"}[pick(2)]
		event, fault, k := scheduleEvents[pick(10)], scheduleFaults[pick(8)], pick(10)
		step := faultStep{event: event, instance: instance, at: at, fault: fault}
		switch fault {
		case "kill":
			after := k % 5
			step.after = &after
		case "halt":
			step.repair = map[bool]string{true: "retry", false: "skip"}[k%2 == 0]
		}
		steps = append(steps, step)
	}
	return steps
}

// pureRun is a schedule without its faults: after each event the due timers fire and the commands are sent.
func pureRun(t testing.TB, m process.Manager, events *pure.Object, steps []faultStep) *pure.Object {
	byKey := map[string]*process.Instance{}
	sent, skipped := []process.Outgoing{}, []any{}
	for _, step := range steps {
		current := advance(t, m, byKey[step.instance], sequenceEvent(t, events, step.event, step.instance, step.at), firing{})
		if current == nil {
			current = byKey[step.instance]
		}
		for current != nil {
			if len(current.Outbox) > 0 {
				command := current.Outbox[0]
				current.Outbox = current.Outbox[1:]
				if step.repair == "skip" {
					skipped = append(skipped, command.ID)
				} else {
					sent = append(sent, command)
				}
				continue
			}
			now := pure.ISO(time.Now())
			names := slices.Sorted(maps.Keys(current.Timers))
			due := slices.IndexFunc(names, func(name string) bool { return current.Timers[name].Due <= now })
			if due < 0 {
				break
			}
			name := names[due]
			current = advance(t, m, current, nil, firing{name, current.Timers[name].ArmingID})
		}
		if current != nil {
			byKey[step.instance] = current
		}
	}
	jsonSteps := make([]any, len(steps))
	for i, s := range steps {
		jsonSteps[i] = s.json()
	}
	return pure.NewObject("steps", jsonSteps, "records", orEmpty(records(byKey)), "sent", process.Commands(sent), "skipped", skipped)
}

// blueprint-test: V.pm-schedule
func TestVPmSchedule(t *testing.T) {
	suite := vectors.Load(t, "pm-schedule", []string{"seed"}, nil)
	m := managers(t)["loan-watch"]
	events := suite.Data.At("events").(*pure.Object)
	vectors.Check(t, "pm-schedule", suite.Cases, func(c vectors.Case) any {
		return vectors.Value(pureRun(t, m, events, schedule(uint64(vectors.Int(t, c.Input, "seed")))))
	})
}
