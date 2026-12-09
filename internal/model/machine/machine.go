// Package machine folds the events of an aggregate and decides its commands straight from the model, as the emitted
// write side does (1001 M3): evolve, fold, admit, guard and the invariants.
package machine

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/r-sw-eet/esdm-2-golang/internal/feel"
	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/gates"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// Event is an event as the store keeps it: its wire type and its data.
type Event struct {
	Type string
	Data *pure.Object
}

// State is the write model of one instance. A field that no event set is missing; Status is nil before the first event.
type State struct {
	ID     string
	Fields map[string]any
	Status *string
}

// Machine runs the write side of one aggregate.
type Machine struct {
	model     *model.Model
	aggregate *model.Aggregate
}

// New is the write side of an aggregate of the model.
func New(m *model.Model, aggregate *model.Aggregate) *Machine {
	return &Machine{model: m, aggregate: aggregate}
}

// stateFields are the state's own fields; a state machine keeps `status` itself.
func (m *Machine) stateFields() []*model.Field {
	var out []*model.Field
	for _, f := range m.aggregate.NonIdentityState() {
		if m.aggregate.StateMachine == nil || f.Name != "status" {
			out = append(out, f)
		}
	}
	return out
}

// fits tells a value that the field's type takes; another one does not survive the round trip of the emitted code.
func fits(value any, field *model.Field) bool {
	switch field.JSONType {
	case "string":
		_, ok := value.(string)
		return ok
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "integer":
		n, ok := value.(json.Number)
		if !ok {
			return false
		}
		_, err := n.Int64()
		return err == nil
	case "number":
		_, ok := value.(json.Number)
		return ok
	case "array":
		_, ok := value.([]any)
		return ok
	case "object":
		_, ok := value.(*pure.Object)
		return ok
	}
	return true
}

// moved is a value of one field as one of another: nil when it is missing or does not fit.
func moved(value any, to *model.Field) any {
	if value == nil || !fits(value, to) {
		return nil
	}
	return pure.Clone(value)
}

// defaultOf is the default of a field, or the empty value of its type.
func defaultOf(field *model.Field) any {
	if field.HasDefault && field.Default != nil && fits(field.Default, field) {
		return pure.Clone(field.Default)
	}
	switch field.JSONType {
	case "string":
		return ""
	case "boolean":
		return false
	case "integer", "number":
		return json.Number("0")
	case "array":
		return []any{}
	case "object":
		return pure.NewObject()
	}
	if field.HasDefault {
		return pure.Clone(field.Default)
	}
	return nil
}

func (m *Machine) event(ty string) *model.Event {
	for i := range m.aggregate.Events {
		if m.aggregate.Events[i].Type == ty {
			return &m.aggregate.Events[i]
		}
	}
	return nil
}

// Evolve applies one event to the state.
func (m *Machine) Evolve(state *State, stored Event) error {
	event := m.event(stored.Type)
	if event == nil {
		return fmt.Errorf("%s is no event of %s", stored.Type, m.aggregate.Name)
	}
	value := func(name string) any { return stored.Data.At(name) }
	switch event.Lifecycle {
	case model.Create:
		for _, field := range m.stateFields() {
			source := event.Data.Field(field.Name)
			switch {
			case source != nil:
				v := moved(value(field.Name), field)
				if v == nil && source.HasDefault {
					v = moved(source.Default, field)
				} else if v == nil && field.HasDefault {
					v = defaultOf(field)
				}
				state.set(field.Name, v)
			case field.HasDefault:
				state.set(field.Name, defaultOf(field))
			}
		}
	case model.Mutate:
		for _, source := range event.Data.Fields {
			if source.Name == m.aggregate.IdentityField {
				continue
			}
			for _, field := range m.stateFields() {
				if field.Name == source.Name && value(source.Name) != nil {
					state.set(field.Name, moved(value(source.Name), field))
				}
			}
		}
	}
	if machine := m.aggregate.StateMachine; machine != nil {
		target, moves := machine.TransitionTarget(event.Name)
		if !moves && event.Lifecycle == model.Create {
			target, moves = machine.Initial, true
		}
		if moves {
			state.Status = &target
		}
	}
	return nil
}

func (s *State) set(name string, value any) {
	if value == nil {
		delete(s.Fields, name)
		return
	}
	s.Fields[name] = value
}

func (s *State) clone() *State {
	out := &State{ID: s.ID, Fields: map[string]any{}, Status: s.Status}
	for k, v := range s.Fields {
		out.Fields[k] = pure.Clone(v)
	}
	return out
}

// Fold is the state of an instance after its events.
func (m *Machine) Fold(id string, events []Event) (*State, error) {
	state := &State{ID: id, Fields: map[string]any{}}
	for _, e := range events {
		if err := m.Evolve(state, e); err != nil {
			return nil, err
		}
	}
	return state, nil
}

// lookup gives a rule the state: its fields, and `status` when the aggregate has a state machine.
func (m *Machine) lookup(state *State) feel.Lookup {
	return func(name string) (feel.Value, bool) {
		if name == "status" && m.aggregate.StateMachine != nil {
			if state.Status == nil {
				return nil, true
			}
			return *state.Status, true
		}
		if name == m.aggregate.IdentityField {
			return state.ID, true
		}
		if m.aggregate.State.Has(name) {
			return gates.Plain(state.Fields[name]), true
		}
		return nil, false
	}
}

func (m *Machine) holds(rule feel.Node, state *State) (bool, error) {
	return feel.Holds(rule, m.lookup(state))
}

// Decide runs a command on the state: the events it publishes, or the refusal of the runtime contract.
func (m *Machine) Decide(state *State, name string, data *pure.Object) ([]Event, error) {
	command := m.aggregate.Command(name)
	if command == nil {
		return nil, fmt.Errorf("%s is no command of %s", name, m.aggregate.Name)
	}
	if machine := m.aggregate.StateMachine; machine != nil && command.Lifecycle != model.Create {
		if state.Status == nil || !slices.Contains(machine.AdmittedIn(name), *state.Status) {
			return nil, pure.IllegalTransition(name, state.Status)
		}
		if admit := machine.AdmitFor(name); admit != nil && admit.When != "" {
			guard, wrong := feel.Read(admit.When, gates.StateNames(m.aggregate), feel.WantPredicate)
			if len(wrong) > 0 {
				return nil, fmt.Errorf("%s.when %q: %s", name, admit.When, wrong[0].Message)
			}
			holds, err := m.holds(guard, state)
			if err != nil {
				return nil, err
			}
			if !holds {
				return nil, pure.GuardViolation(name, admit.When)
			}
		}
	}
	var events []Event
	for _, published := range command.Publishes {
		event := m.aggregate.Event(published)
		if event == nil {
			continue
		}
		out := pure.NewObject()
		for i := range event.Data.Fields {
			field := &event.Data.Fields[i]
			if v := m.value(state, command, data, field); v != nil {
				out.Set(field.Name, v)
			}
		}
		events = append(events, Event{Type: event.Type, Data: out})
	}
	return events, m.keep(state, command, events)
}

// value is what gives an event field its value: the command, else the key of a bound command or the state of a
// change, else the default of the event. An optional field nothing gives is left out.
func (m *Machine) value(state *State, command *model.Command, data *pure.Object, field *model.Field) any {
	orDefault := func(v any) any {
		if v == nil && field.HasDefault {
			return defaultOf(field)
		}
		return v
	}
	given := func(input *model.Field) any {
		v := data.At(input.Name)
		if v == nil && input.HasDefault {
			v = input.Default
		}
		return orDefault(moved(v, field))
	}
	if !m.aggregate.Free && field.Name == m.aggregate.IdentityField {
		return moved(state.ID, field)
	}
	if input := command.Data.Field(field.Name); input != nil {
		return given(input)
	}
	if boundary := m.bound(command); boundary != nil {
		for _, key := range boundary.Keys {
			if key.Name != field.Name {
				continue
			}
			switch {
			case key.Source == "command-payload" && key.HasField && command.Data.Field(key.Field) != nil:
				return given(command.Data.Field(key.Field))
			case key.Source == "static":
				return moved(key.Value, field)
			}
			return moved(state.ID, field)
		}
	}
	if command.Lifecycle != model.Create {
		if m.aggregate.StateMachine != nil && field.Name == "status" && (m.aggregate.State.Has("status") || !field.HasDefault) {
			if state.Status == nil {
				return orDefault(nil)
			}
			return orDefault(moved(*state.Status, field))
		}
		for _, source := range m.stateFields() {
			if source.Name == field.Name {
				// Only a stream of an older model lacks what is required today; its commands still work.
				v := moved(state.Fields[source.Name], field)
				if v == nil && field.Required {
					return defaultOf(field)
				}
				return orDefault(v)
			}
		}
	}
	if field.HasDefault {
		return defaultOf(field)
	}
	return nil
}

func (m *Machine) bound(command *model.Command) *model.Boundary {
	if command.Boundary == "" {
		return nil
	}
	for i := range m.model.Boundaries {
		if gates.IsBound(command, &m.model.Boundaries[i]) {
			return &m.model.Boundaries[i]
		}
	}
	return nil
}

// keep: the first invariant the new events break refuses the command; an allowed one only if it held before them.
func (m *Machine) keep(state *State, command *model.Command, events []Event) error {
	for _, name := range command.Publishes {
		if e := m.aggregate.Event(name); e != nil && e.Lifecycle == model.Delete {
			return nil
		}
	}
	_, invariants := gates.Invariants(m.aggregate)
	if len(invariants) == 0 {
		return nil
	}
	after := state.clone()
	for _, e := range events {
		if err := m.Evolve(after, e); err != nil {
			return err
		}
	}
	for _, invariant := range invariants {
		holds, err := m.holds(invariant.Node, after)
		if err != nil {
			return err
		}
		if holds {
			continue
		}
		if command.Lifecycle != model.Create && slices.Contains(command.AllowedWhileBroken, invariant.Name) {
			before, err := m.holds(invariant.Node, state)
			if err != nil {
				return err
			}
			if !before {
				continue
			}
		}
		return pure.InvariantViolation(command.Name, "", invariant.Name)
	}
	return nil
}
