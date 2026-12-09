package gates

import (
	"fmt"

	"github.com/r-sw-eet/esdm-2-golang/internal/feel"
	"github.com/r-sw-eet/esdm-2-golang/internal/model"
)

// StateNames are what a guard and an invariant of an aggregate can name: its state, and its machine's state as `status`.
func StateNames(aggregate *model.Aggregate) *feel.Names {
	names := NamesOf(&aggregate.State)
	if aggregate.StateMachine != nil {
		names.Set("status", oneOf(aggregate.StateMachine.StateNames()))
	}
	return names
}

// neverSet are the state fields a rule reads that nothing ever sets: such a rule would judge null for ever.
func neverSet(aggregate *model.Aggregate, rule string) []string {
	names := StateNames(aggregate)
	if _, wrong := feel.Read(rule, names, feel.WantPredicate); len(wrong) > 0 {
		return nil
	}
	set := func(name string) bool {
		for _, e := range aggregate.Events {
			if e.Lifecycle != model.Delete && e.Data.Has(name) {
				return true
			}
		}
		return false
	}
	var out []string
	for _, f := range aggregate.NonIdentityState() {
		unset := !f.HasDefault && !set(f.Name) && !(f.Name == "status" && aggregate.StateMachine != nil)
		if !unset {
			continue
		}
		if _, wrong := feel.Read(rule, without(names, f.Name), feel.WantPredicate); len(wrong) > 0 {
			out = append(out, f.Name)
		}
	}
	return out
}

// Invariants are the FEEL invariants of an aggregate, in the order of the model, with what is wrong about them.
func Invariants(aggregate *model.Aggregate) (model.Findings, []Compiled) {
	at := fmt.Sprintf(`aggregate "%s"`, aggregate.Name)
	found, compiled := rules(at, "invariant", aggregate.Invariants, []*feel.Names{StateNames(aggregate)})
	for _, invariant := range aggregate.Invariants {
		if !invariant.Feel {
			continue
		}
		for _, field := range neverSet(aggregate, invariant.Rule) {
			found.Errors = append(found.Errors, fmt.Sprintf(`0002 E7: %s: invariant "%s": no event sets "%s" and it has no default`, at, invariant.Name, field))
		}
	}
	for _, c := range compiled {
		if feel.ReadsClock(c.Node) {
			found.Warnings = append(found.Warnings, fmt.Sprintf(`0002 W4: %s: invariant "%s" reads the clock, so time alone can break it`, at, c.Name))
		}
	}
	return found, compiled
}

// guards of the state machine: `admits[].when` is always FEEL.
func guards(aggregate *model.Aggregate) model.Findings {
	var found model.Findings
	machine := aggregate.StateMachine
	if machine == nil {
		return found
	}
	for _, admit := range machine.Admits {
		if !admit.HasWhen {
			continue
		}
		at := fmt.Sprintf(`state machine "%s": when of "%s"`, machine.Name, admit.Command)
		node, wrong := feel.Read(admit.When, StateNames(aggregate), feel.WantPredicate)
		for _, e := range wrong {
			found.Errors = append(found.Errors, fmt.Sprintf("%s: %s: %s", feelCode(node, e), at, e.Message))
		}
		for _, field := range neverSet(aggregate, admit.When) {
			found.Errors = append(found.Errors, fmt.Sprintf(`0002 E7: %s: no event sets "%s" and it has no default`, at, field))
		}
	}
	return found
}

// setByCreate tells whether the state has a field from the first event on: by its default, or every create carries it.
func setByCreate(aggregate *model.Aggregate, name string) bool {
	field := aggregate.State.Field(name)
	if field == nil {
		return false
	}
	if field.HasDefault || name == "status" && aggregate.StateMachine != nil {
		return true
	}
	for _, e := range aggregate.Events {
		if e.Lifecycle != model.Create {
			continue
		}
		f := e.Data.Field(name)
		if f == nil || !f.Required && !f.HasDefault {
			return false
		}
	}
	return true
}

func differs(from, to *model.Field) string {
	return feel.Mismatch(SchemaType(from.Schema), SchemaType(to.Schema))
}

// events: a required event field takes a value of the command, of the state or its default, and every value has the
// type of the place that takes it.
func events(aggregate *model.Aggregate) model.Findings {
	var found model.Findings
	if aggregate.Free {
		return found
	}
	for _, command := range aggregate.Commands {
		creates := command.Lifecycle == model.Create
		for _, name := range command.Publishes {
			event := aggregate.Event(name)
			if event == nil {
				continue
			}
			for i := range event.Data.Fields {
				field := &event.Data.Fields[i]
				if field.Name == aggregate.IdentityField {
					continue
				}
				given := command.Data.Field(field.Name)
				source := given
				if source == nil && !creates {
					source = aggregate.State.Field(field.Name)
				}
				if source != nil {
					if other := differs(source, field); other != "" {
						found.Errors = append(found.Errors, fmt.Sprintf(`core: command "%s": "%s" %s, as "%s" has it`, command.Name, field.Name, other, event.Name))
					}
				}
				filled := !creates && setByCreate(aggregate, field.Name)
				if given != nil {
					filled = given.Required || given.HasDefault
				}
				if field.Required && !field.HasDefault && !filled {
					found.Errors = append(found.Errors, fmt.Sprintf(`core: command "%s": nothing fills the required "%s" of "%s"`, command.Name, field.Name, event.Name))
				}
			}
		}
	}
	for _, event := range aggregate.Events {
		for i := range event.Data.Fields {
			field := &event.Data.Fields[i]
			if field.Name == aggregate.IdentityField {
				continue
			}
			if target := aggregate.State.Field(field.Name); target != nil {
				if other := differs(field, target); other != "" {
					found.Errors = append(found.Errors, fmt.Sprintf(`core: event "%s": "%s" %s, as the state of "%s" has it`, event.Name, field.Name, other, aggregate.Name))
				}
			}
		}
	}
	return found
}
