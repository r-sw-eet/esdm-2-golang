package gates

import (
	"fmt"
	"slices"

	"github.com/r-sw-eet/esdm-2-golang/internal/model"
)

func repeated(names []string) []string {
	var out []string
	for i, n := range names {
		if slices.Contains(names[:i], n) {
			out = append(out, n)
		}
	}
	return unique(out)
}

// machines are the rules of 0001 over a resolved aggregate; the checks of the document itself sit in the factory.
func machines(aggregate *model.Aggregate, machine *model.StateMachine) model.Findings {
	var found model.Findings
	at := func(code, message string) string {
		return fmt.Sprintf(`0001 %s: state machine "%s": %s`, code, machine.Name, message)
	}
	fail := func(code, message string) { found.Errors = append(found.Errors, at(code, message)) }
	states := machine.StateNames()
	var moves []string
	for _, t := range machine.Transitions {
		moves = append(moves, t.Event)
	}
	neutral := machine.Neutral

	for _, event := range append(slices.Clone(moves), neutral...) {
		if aggregate.Event(event) == nil {
			fail("E2", fmt.Sprintf(`"%s" is not an event of "%s"`, event, aggregate.Name))
		}
	}
	for _, admit := range machine.Admits {
		if aggregate.Command(admit.Command) == nil {
			fail("E3", fmt.Sprintf(`"%s" is not a command of "%s"`, admit.Command, aggregate.Name))
		}
	}
	if !slices.Contains(states, machine.Initial) {
		fail("E4", fmt.Sprintf(`the initial state "%s" is not declared`, machine.Initial))
	}
	for _, t := range machine.Transitions {
		if !slices.Contains(states, t.To) {
			fail("E4", fmt.Sprintf(`the transition on "%s" leads to the undeclared state "%s"`, t.Event, t.To))
		}
	}
	for _, admit := range machine.Admits {
		// A create starts from no state, so its `from` is not read.
		command := aggregate.Command(admit.Command)
		creates := command != nil && command.Lifecycle == model.Create
		for _, from := range admit.From {
			if !slices.Contains(states, from) {
				fail("E4", fmt.Sprintf(`"%s" starts from the undeclared state "%s"`, admit.Command, from))
			}
			if !creates && slices.ContainsFunc(machine.States, func(s model.State) bool { return s.Final && s.Name == from }) {
				fail("E5", fmt.Sprintf(`"%s" starts from the final state "%s"`, admit.Command, from))
			}
		}
	}
	for _, state := range states {
		reached := slices.ContainsFunc(machine.Transitions, func(t model.Transition) bool { return t.To == state })
		if machine.Initial != state && !reached {
			fail("E6", fmt.Sprintf(`no transition leads to the state "%s"`, state))
		}
	}
	for _, event := range repeated(moves) {
		fail("E8", fmt.Sprintf(`"%s" has more than one transition`, event))
	}
	var both []string
	for _, e := range neutral {
		if slices.Contains(moves, e) {
			both = append(both, e)
		}
	}
	for _, event := range unique(both) {
		fail("E8", fmt.Sprintf(`"%s" is neutral and has a transition`, event))
	}
	var admitted []string
	for _, a := range machine.Admits {
		admitted = append(admitted, a.Command)
	}
	for _, command := range repeated(admitted) {
		fail("E9", fmt.Sprintf(`"%s" stands under admits more than once`, command))
	}
	for _, state := range repeated(states) {
		fail("E9", fmt.Sprintf(`the state "%s" is declared more than once`, state))
	}
	// A creating event without a transition leads to the initial state.
	for _, event := range aggregate.Events {
		if event.Lifecycle != model.Create && !slices.Contains(moves, event.Name) && !slices.Contains(neutral, event.Name) {
			found.Warnings = append(found.Warnings, at("W1", fmt.Sprintf(`"%s" has no transition and is not neutral`, event.Name)))
		}
	}
	return found
}
