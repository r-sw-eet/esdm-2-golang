package machine_test

import (
	"errors"
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/gates"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/machine"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/modeltest"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"
)

func aggregate(m *model.Model, name string) *model.Aggregate {
	for _, a := range m.Aggregates() {
		if a.Name == name {
			return a
		}
	}
	return nil
}

// blueprint-test: V.state-machine
func TestVStateMachine(t *testing.T) {
	suite := vectors.Load(t, "state-machine", []string{"model", "aggregate", "history", "command"}, []string{"error", "message"})
	models := map[string]*model.Model{}
	of := func(name string) *model.Model {
		if m, ok := models[name]; ok {
			return m
		}
		spec := pure.NewObject()
		if found, ok := suite.Data.At("models").(*pure.Object).At(name).(*pure.Object); ok {
			spec = found
		}
		edits, _ := spec.At("edits").([]any)
		dir := modeltest.Copy(t, vectors.Text(t, spec, "example"), edits)
		report := gates.Inspect(dir, gates.Request{Model: vectors.Text(t, spec, "folder")})
		if report.Refused {
			t.Fatalf("the model %s is refused: %v", name, report.Lines)
		}
		models[name] = report.Model
		return report.Model
	}
	// library-open takes the events and commands of library.
	data := func(part, name string) *pure.Object {
		byModel := suite.Data.At(part).(*pure.Object)
		if own, ok := byModel.At(name).(*pure.Object); ok {
			return own
		}
		return byModel.At("library").(*pure.Object)
	}
	vectors.Check(t, "state-machine", suite.Cases, func(c vectors.Case) any {
		name := vectors.Text(t, c.Input, "model")
		m := of(name)
		a := aggregate(m, vectors.Text(t, c.Input, "aggregate"))
		if a == nil {
			return pure.NewObject("error", "no such aggregate")
		}
		w := machine.New(m, a)
		events := data("events", name)
		var history []machine.Event
		for _, step := range c.Input.At("history").([]any) {
			stored := events.At(step.(string)).(*pure.Object)
			history = append(history, machine.Event{Type: vectors.Text(t, stored, "type"), Data: stored.At("data").(*pure.Object)})
		}
		state, err := w.Fold("i1", history)
		if err != nil {
			t.Fatal(err)
		}
		command := vectors.Text(t, c.Input, "command")
		decided, err := w.Decide(state, command, data("commands", name).At(command).(*pure.Object).At("data").(*pure.Object))
		var refusal *pure.APIError
		if errors.As(err, &refusal) {
			return pure.NewObject("error", refusal.Code(), "message", refusal.Message)
		}
		if err != nil {
			t.Fatalf("%s: %v", c.ID, err)
		}
		after, err := w.Fold("i1", append(history, decided...))
		if err != nil {
			t.Fatal(err)
		}
		var status any
		if after.Status != nil && a.StateMachine != nil {
			status = *after.Status
		}
		return vectors.Value(pure.NewObject("event", decided[0].Type, "state", status))
	})
}
