// Package tasks is the bounded context tasks: the aggregate task and its commands.
package tasks

import (
	"context"
	"net/http"

	"todo/esdm"
)

// TaskEvent is an event of the aggregate task.
type TaskEvent interface {
	esdm.Event
	isTaskEvent()
}

// TaskAdded is todo.task.task-added.
type TaskAdded struct {
	Id    *string
	Title *string
}

// TaskRenamed is todo.task.task-renamed.
type TaskRenamed struct {
	Id    *string
	Title *string
}

// TaskCompletionChanged is todo.task.task-completion-changed.
type TaskCompletionChanged struct {
	Id        *string
	Completed *bool
}

// TaskDeleted is todo.task.task-deleted.
type TaskDeleted struct {
	Id    *string
	Title *string
}

func (TaskAdded) isTaskEvent()             {}
func (TaskRenamed) isTaskEvent()           {}
func (TaskCompletionChanged) isTaskEvent() {}
func (TaskDeleted) isTaskEvent()           {}

// payload holds the fields that are there, in the order of the model.
func payload(pairs ...any) *esdm.Object {
	o := esdm.NewObject()
	for i := 0; i+1 < len(pairs); i += 2 {
		switch v := pairs[i+1].(type) {
		case *string:
			if v != nil {
				o.Set(pairs[i].(string), *v)
			}
		case *bool:
			if v != nil {
				o.Set(pairs[i].(string), *v)
			}
		}
	}
	return o
}

// Wire is the stored form of the event.
func (e TaskAdded) Wire() esdm.Written {
	return esdm.Written{Type: "todo.task.task-added", Payload: payload("id", e.Id, "title", e.Title)}
}

// Wire is the stored form of the event.
func (e TaskRenamed) Wire() esdm.Written {
	return esdm.Written{Type: "todo.task.task-renamed", Payload: payload("id", e.Id, "title", e.Title)}
}

// Wire is the stored form of the event.
func (e TaskCompletionChanged) Wire() esdm.Written {
	return esdm.Written{Type: "todo.task.task-completion-changed", Payload: payload("id", e.Id, "completed", e.Completed)}
}

// Wire is the stored form of the event.
func (e TaskDeleted) Wire() esdm.Written {
	return esdm.Written{Type: "todo.task.task-deleted", Payload: payload("id", e.Id, "title", e.Title)}
}

// EventSchemas is the JSON schema of every event type the aggregate emits.
var EventSchemas = map[string]string{
	"todo.task.task-added":              `{"type":"object","properties":{"id":{"type":"string"},"title":{"type":"string"}},"required":["id","title"]}`,
	"todo.task.task-renamed":            `{"type":"object","properties":{"id":{"type":"string"},"title":{"type":"string"}},"required":["id","title"]}`,
	"todo.task.task-completion-changed": `{"type":"object","properties":{"id":{"type":"string"},"completed":{"type":"boolean"}},"required":["id","completed"]}`,
	"todo.task.task-deleted":            `{"type":"object","properties":{"id":{"type":"string"},"title":{"type":"string"}},"required":["id","title"]}`,
}

// stated is an optional field that is there; what does not fit its type is not stated.
func stated[T any](o *esdm.Object, name string) *T {
	value, there := o.Get(name)
	if typed, ok := value.(T); ok {
		return &typed
	}
	// A field without a type admits null, and a null that is there clears it.
	if open, ok := any(new(T)).(*any); ok && there && value == nil {
		return any(open).(*T)
	}
	return nil
}

// DecodeTask reads a stored event of the aggregate; an unknown type or a payload that is no object is skipped.
func DecodeTask(ty string, data any) (TaskEvent, bool) {
	o, ok := data.(*esdm.Object)
	if !ok {
		return nil, false
	}
	switch ty {
	case "todo.task.task-added":
		return TaskAdded{Id: stated[string](o, "id"), Title: stated[string](o, "title")}, true
	case "todo.task.task-renamed":
		return TaskRenamed{Id: stated[string](o, "id"), Title: stated[string](o, "title")}, true
	case "todo.task.task-completion-changed":
		return TaskCompletionChanged{Id: stated[string](o, "id"), Completed: stated[bool](o, "completed")}, true
	case "todo.task.task-deleted":
		return TaskDeleted{Id: stated[string](o, "id"), Title: stated[string](o, "title")}, true
	}
	return nil, false
}

// TaskState is the write model; Status is the 0001 state machine position, "" before the first event.
type TaskState struct {
	Id        string
	Title     *string
	Completed *bool
	Status    string
}

// Evolve is M3 `evolve`: one event applied to the state.
func (s *TaskState) Evolve(event TaskEvent) {
	switch e := event.(type) {
	case TaskAdded:
		s.Title = e.Title
		s.Completed = new(false)
		s.Status = "open"
	case TaskRenamed:
		if e.Title != nil {
			s.Title = e.Title
		}
	case TaskCompletionChanged:
		if e.Completed != nil {
			s.Completed = e.Completed
		}
	case TaskDeleted:
		s.Status = "deleted"
	}
}

// Fold is M3 `fold`: the state of an instance after its events.
func Fold(id string, events []TaskEvent) TaskState {
	state := TaskState{Id: id}
	for _, event := range events {
		state.Evolve(event)
	}
	return state
}

// Admit is M3 `admit`: the command is allowed in the state the subject is in, else ILLEGAL_TRANSITION.
func (s TaskState) Admit(command string, from ...string) error {
	for _, allowed := range from {
		if s.Status == allowed {
			return nil
		}
	}
	return esdm.IllegalTransitionOf(command, s.Status)
}

// Subject is M3 `subject`: the subject of one instance; a policy names its lane with it.
func Subject(id string) string {
	return "/task/" + id
}

// AddTask is the command add-task.
type AddTask struct {
	Title string
}

// DecideAddTask is M3 `decide_add_task`.
func DecideAddTask(state TaskState, command AddTask) ([]TaskEvent, error) {
	return []TaskEvent{TaskAdded{Id: new(state.Id), Title: new(command.Title)}}, nil
}

// RenameTask is the command rename-task.
type RenameTask struct {
	Id    any
	Title string
}

// DecideRenameTask is M3 `decide_rename_task`.
func DecideRenameTask(state TaskState, command RenameTask) ([]TaskEvent, error) {
	if err := state.Admit("rename-task", "open"); err != nil {
		return nil, err
	}
	return []TaskEvent{TaskRenamed{Id: new(state.Id), Title: new(command.Title)}}, nil
}

// SetCompletion is the command set-completion.
type SetCompletion struct {
	Id        any
	Completed bool
}

// DecideSetCompletion is M3 `decide_set_completion`.
func DecideSetCompletion(state TaskState, command SetCompletion) ([]TaskEvent, error) {
	if err := state.Admit("set-completion", "open"); err != nil {
		return nil, err
	}
	return []TaskEvent{TaskCompletionChanged{Id: new(state.Id), Completed: new(command.Completed)}}, nil
}

// DeleteTask is the command delete-task.
type DeleteTask struct {
	Id any
}

// DecideDeleteTask is M3 `decide_delete_task`.
func DecideDeleteTask(state TaskState, _ DeleteTask) ([]TaskEvent, error) {
	if err := state.Admit("delete-task", "open"); err != nil {
		return nil, err
	}
	title := ""
	if state.Title != nil {
		title = *state.Title
	}
	return []TaskEvent{TaskDeleted{Id: new(state.Id), Title: new(title)}}, nil
}

func schema(text string) any {
	parsed, err := esdm.ParseJSON([]byte(text))
	if err != nil {
		panic("a schema of the model: " + err.Error())
	}
	return parsed
}

var (
	addTaskSchema       = schema(`{"type":"object","properties":{"title":{"type":"string"}},"required":["title"]}`)
	renameTaskSchema    = schema(`{"type":"object","properties":{"id":{},"title":{"type":"string"}},"required":["id","title"]}`)
	setCompletionSchema = schema(`{"type":"object","properties":{"id":{},"completed":{"type":"boolean"}},"required":["id","completed"]}`)
	deleteTaskSchema    = schema(`{"type":"object","properties":{"id":{}},"required":["id"]}`)
)

func text(o *esdm.Object, name string) string {
	value, _ := o.At(name).(string)
	return value
}

func answered(id string) any {
	return esdm.NewObject("id", id)
}

// mutate runs a mutate on the subject of id; an id no subject can hold names none, so no store is asked for it.
func mutate(ctx context.Context, store *esdm.Store, id, name, correlationID string, causation *string, decide func(TaskState, []TaskEvent) ([]TaskEvent, error)) (any, *esdm.APIError) {
	if id == "" {
		return nil, esdm.IllegalTransitionOf(name, "").API()
	}
	decided := func(events []TaskEvent) ([]TaskEvent, error) { return decide(Fold(id, events), events) }
	if refused := esdm.Mutate(ctx, store, Subject(id), name, correlationID, causation, DecodeTask, decided); refused != nil {
		return nil, refused
	}
	return answered(id), nil
}

func executeAddTask(ctx context.Context, store *esdm.Store, data *esdm.Object, correlationID string, causation *string) (any, *esdm.APIError) {
	command := AddTask{Title: text(data, "title")}
	id := esdm.MintedId(causation)
	decide := func() ([]TaskEvent, error) { return DecideAddTask(Fold(id, nil), command) }
	if refused := esdm.Create(ctx, store, Subject(id), correlationID, causation, decide); refused != nil {
		return nil, refused
	}
	return answered(id), nil
}

func executeRenameTask(ctx context.Context, store *esdm.Store, data *esdm.Object, correlationID string, causation *string) (any, *esdm.APIError) {
	command := RenameTask{Id: data.At("id"), Title: text(data, "title")}
	decide := func(state TaskState, _ []TaskEvent) ([]TaskEvent, error) { return DecideRenameTask(state, command) }
	return mutate(ctx, store, esdm.SubjectId(command.Id), "rename-task", correlationID, causation, decide)
}

func executeSetCompletion(ctx context.Context, store *esdm.Store, data *esdm.Object, correlationID string, causation *string) (any, *esdm.APIError) {
	completed, _ := data.At("completed").(bool)
	command := SetCompletion{Id: data.At("id"), Completed: completed}
	decide := func(state TaskState, _ []TaskEvent) ([]TaskEvent, error) { return DecideSetCompletion(state, command) }
	return mutate(ctx, store, esdm.SubjectId(command.Id), "set-completion", correlationID, causation, decide)
}

func executeDeleteTask(ctx context.Context, store *esdm.Store, data *esdm.Object, correlationID string, causation *string) (any, *esdm.APIError) {
	command := DeleteTask{Id: data.At("id")}
	decide := func(state TaskState, _ []TaskEvent) ([]TaskEvent, error) { return DecideDeleteTask(state, command) }
	return mutate(ctx, store, esdm.SubjectId(command.Id), "delete-task", correlationID, causation, decide)
}

type execute func(ctx context.Context, store *esdm.Store, data *esdm.Object, correlationID string, causation *string) (any, *esdm.APIError)

// accepted routes a command as a caller or a webhook sends it.
func accepted(run execute, message string, schema any, identity string, creates bool) func(context.Context, *esdm.Store, any, string, *string) (any, *esdm.APIError) {
	return func(ctx context.Context, store *esdm.Store, data any, correlationID string, causation *string) (any, *esdm.APIError) {
		return esdm.Routed(ctx, "commandRouter", message, correlationID, func(ctx context.Context) (any, *esdm.APIError) {
			command, refused := esdm.Accept(data, schema, identity, creates)
			if refused != nil {
				return nil, refused
			}
			return run(ctx, store, command, correlationID, causation)
		})
	}
}

// reacted routes a command as a policy or a process manager sends it; its causation makes a replay a no-op.
func reacted(run execute, message string, schema any) func(context.Context, *esdm.Store, any, string, *string) (any, *esdm.APIError) {
	return func(ctx context.Context, store *esdm.Store, data any, correlationID string, causation *string) (any, *esdm.APIError) {
		return esdm.Routed(ctx, "commandRouter", message, correlationID, func(ctx context.Context) (any, *esdm.APIError) {
			command, refused := esdm.Decode(data, schema)
			if refused != nil {
				return nil, refused
			}
			return run(ctx, store, command, correlationID, causation)
		})
	}
}

// The commands as a caller sends them (M3 `accept_<command>`) and as a reaction sends them (M3 `run_<command>`).
var (
	AcceptAddTask       = accepted(executeAddTask, "todo.task.add-task", addTaskSchema, "", true)
	RunAddTask          = reacted(executeAddTask, "todo.task.add-task", addTaskSchema)
	AcceptRenameTask    = accepted(executeRenameTask, "todo.task.rename-task", renameTaskSchema, "id", false)
	RunRenameTask       = reacted(executeRenameTask, "todo.task.rename-task", renameTaskSchema)
	AcceptSetCompletion = accepted(executeSetCompletion, "todo.task.set-completion", setCompletionSchema, "id", false)
	RunSetCompletion    = reacted(executeSetCompletion, "todo.task.set-completion", setCompletionSchema)
	AcceptDeleteTask    = accepted(executeDeleteTask, "todo.task.delete-task", deleteTaskSchema, "id", false)
	RunDeleteTask       = reacted(executeDeleteTask, "todo.task.delete-task", deleteTaskSchema)
)

// Routes are the routes of the context; its queries come with the read side.
func Routes(mux *http.ServeMux, store *esdm.Store) {
	post := func(path string, accept func(context.Context, *esdm.Store, any, string, *string) (any, *esdm.APIError)) {
		mux.Handle("POST "+path, esdm.Command(func(r *http.Request, body any) (any, *esdm.APIError) {
			return accept(r.Context(), store, body, esdm.CorrelationId(r), nil)
		}))
	}
	post("/tasks/add-task", AcceptAddTask)
	post("/tasks/rename-task", AcceptRenameTask)
	post("/tasks/set-completion", AcceptSetCompletion)
	post("/tasks/delete-task", AcceptDeleteTask)
}
