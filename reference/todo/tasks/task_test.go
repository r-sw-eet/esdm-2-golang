package tasks

import (
	"errors"
	"testing"

	"todo/esdm"
)

const id = "11111111-1111-1111-1111-111111111111"

func given(t *testing.T, events ...string) []TaskEvent {
	var folded []TaskEvent
	for _, text := range events {
		parsed, err := esdm.ParseJSON([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		o := parsed.(*esdm.Object)
		event, ok := DecodeTask(o.At("type").(string), o.At("payload"))
		if !ok {
			t.Fatalf("a given event that does not fit its schema: %s", text)
		}
		folded = append(folded, event)
	}
	return folded
}

// assertEvent checks the wire type and the fields a scenario declares.
func assertEvent(t *testing.T, events []TaskEvent, ty, payload string) {
	t.Helper()
	if len(events) != 1 {
		t.Fatalf("%d events", len(events))
	}
	written := events[0].Wire()
	want, _ := esdm.ParseJSON([]byte(payload))
	if written.Type != ty || !esdm.Same(written.Payload, want) {
		t.Fatalf("got %s %s", written.Type, esdm.Text(written.Payload))
	}
}

const addedEvent = `{"type":"todo.task.task-added","payload":{"id":"` + id + `","title":"Buy milk"}}`

func TestAddATask(t *testing.T) {
	events, err := DecideAddTask(Fold(id, nil), AddTask{Title: "Buy milk"})
	if err != nil {
		t.Fatal(err)
	}
	assertEvent(t, events, "todo.task.task-added", `{"id":"`+id+`","title":"Buy milk"}`)
}

func TestRenameAnExistingTask(t *testing.T) {
	events, err := DecideRenameTask(Fold(id, given(t, addedEvent)), RenameTask{Id: id, Title: "Buy oat milk"})
	if err != nil {
		t.Fatal(err)
	}
	assertEvent(t, events, "todo.task.task-renamed", `{"id":"`+id+`","title":"Buy oat milk"}`)
}

func TestCompleteATask(t *testing.T) {
	events, err := DecideSetCompletion(Fold(id, given(t, addedEvent)), SetCompletion{Id: id, Completed: true})
	if err != nil {
		t.Fatal(err)
	}
	assertEvent(t, events, "todo.task.task-completion-changed", `{"id":"`+id+`","completed":true}`)
}

func TestDeleteATask(t *testing.T) {
	events, err := DecideDeleteTask(Fold(id, given(t, addedEvent)), DeleteTask{Id: id})
	if err != nil {
		t.Fatal(err)
	}
	assertEvent(t, events, "todo.task.task-deleted", `{"id":"`+id+`","title":"Buy milk"}`)
}

// a-deleted-task-cannot-be-renamed
func TestRejectRenamingADeletedTask(t *testing.T) {
	deleted := `{"type":"todo.task.task-deleted","payload":{"id":"` + id + `","title":"Buy milk"}}`
	_, err := DecideRenameTask(Fold(id, given(t, addedEvent, deleted)), RenameTask{Id: id, Title: "Hacked"})
	var refusal *esdm.DomainError
	if !errors.As(err, &refusal) || refusal.Kind != "ILLEGAL_TRANSITION" || refusal.State != "deleted" {
		t.Fatalf("got %v", err)
	}
}

func TestAFieldThatDoesNotFitIsNotStated(t *testing.T) {
	events := given(t, `{"type":"todo.task.task-added","payload":{"id":"`+id+`","title":5}}`)
	if state := Fold(id, events); state.Title != nil || state.Status != "open" {
		t.Fatalf("got %+v", state)
	}
}
