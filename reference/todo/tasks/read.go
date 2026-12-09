package tasks

import (
	"context"
	"net/http"

	"go.mongodb.org/mongo-driver/v2/mongo"

	"todo/esdm"
)

// Tasks is the read model tasks.
var Tasks = &esdm.ReadModel{
	Collection:   "rm_tasks",
	Subscription: "tasks_1",
	Columns:      []string{"id", "title", "completed"},
	Deletes:      true,
}

// ProjectTasks is the projection of tasks.
func ProjectTasks(ctx context.Context, db *mongo.Database, event esdm.StoredEvent) error {
	p := event.PayloadObject()
	position := esdm.RowPosition(event)
	switch event.Type {
	case "todo.task.task-added":
		row := esdm.NewObject("id", p.At("id"), "title", p.At("title"), "completed", false)
		return esdm.Upsert(ctx, db, Tasks, esdm.ToBSON(p.At("id")), row, position)
	case "todo.task.task-renamed":
		return esdm.Update(ctx, db, Tasks, esdm.ToBSON(p.At("id")), esdm.Stated(p, "title"), position)
	case "todo.task.task-completion-changed":
		return esdm.Update(ctx, db, Tasks, esdm.ToBSON(p.At("id")), esdm.Stated(p, "completed"), position)
	case "todo.task.task-deleted":
		return esdm.Delete(ctx, db, Tasks, esdm.ToBSON(p.At("id")), position)
	}
	return nil
}

// KeyTasks is the row an event of tasks writes, nil for an event it does not take.
func KeyTasks(event esdm.StoredEvent) *string {
	switch event.Type {
	case "todo.task.task-added", "todo.task.task-renamed", "todo.task.task-completion-changed", "todo.task.task-deleted":
		return esdm.RowKey(event.PayloadObject().At("id"))
	}
	return nil
}

// DeletedTasks is the read model deleted-tasks.
var DeletedTasks = &esdm.ReadModel{
	Collection:   "rm_deleted_tasks",
	Subscription: "deleted_tasks_1",
	Columns:      []string{"id", "title"},
}

// ProjectDeletedTasks is the projection of deleted-tasks.
func ProjectDeletedTasks(ctx context.Context, db *mongo.Database, event esdm.StoredEvent) error {
	p := event.PayloadObject()
	if event.Type == "todo.task.task-deleted" {
		row := esdm.NewObject("id", p.At("id"), "title", p.At("title"))
		return esdm.Upsert(ctx, db, DeletedTasks, esdm.ToBSON(p.At("id")), row, esdm.RowPosition(event))
	}
	return nil
}

// KeyDeletedTasks is the row an event of deleted-tasks writes, nil for an event it does not take.
func KeyDeletedTasks(event esdm.StoredEvent) *string {
	if event.Type == "todo.task.task-deleted" {
		return esdm.RowKey(event.PayloadObject().At("id"))
	}
	return nil
}

var (
	listDeletedTasksParams = schema(`{"properties":{"page":{"type":"integer","minimum":1,"default":1},"pageSize":{"type":"integer","minimum":1,"maximum":200,"default":50}},"required":[]}`)
	listTasksParams        = schema(`{"properties":{"page":{"type":"integer","minimum":1,"default":1},"pageSize":{"type":"integer","minimum":1,"maximum":200,"default":50}},"required":[]}`)
	getTaskParams          = schema(`{"properties":{"id":{"type":"string"}},"required":["id"]}`)
)

// QueryListDeletedTasks is the query list-deleted-tasks.
func QueryListDeletedTasks(ctx context.Context, db *mongo.Database, raw string) (*esdm.Object, *esdm.APIError) {
	p, refused := esdm.ParseParams("list-deleted-tasks", listDeletedTasksParams, raw)
	if refused != nil {
		return nil, refused
	}
	var filters []esdm.Filter
	return esdm.RunList(esdm.QueryModel(ctx, db, DeletedTasks), DeletedTasks.Columns, filters, esdm.Order(), p)
}

// QueryListTasks is the query list-tasks.
func QueryListTasks(ctx context.Context, db *mongo.Database, raw string) (*esdm.Object, *esdm.APIError) {
	p, refused := esdm.ParseParams("list-tasks", listTasksParams, raw)
	if refused != nil {
		return nil, refused
	}
	var filters []esdm.Filter
	return esdm.RunList(esdm.QueryModel(ctx, db, Tasks), Tasks.Columns, filters, esdm.Order(), p)
}

// QueryGetTask is the query get-task, a lookup by key.
func QueryGetTask(ctx context.Context, db *mongo.Database, raw string) (*esdm.Object, *esdm.APIError) {
	p, refused := esdm.ParseParams("get-task", getTaskParams, raw)
	if refused != nil {
		return nil, refused
	}
	var filters []esdm.Filter
	if esdm.Present(p, "id") {
		filters = append(filters, esdm.Filter{Filter: esdm.NewObject("_id", p.At("id"))})
	}
	return esdm.One(esdm.QueryModel(ctx, db, Tasks), Tasks.Columns, filters)
}

// ReadRoutes are the queries of the context.
func ReadRoutes(mux *http.ServeMux, db *mongo.Database) {
	get := func(path, message string, query func(context.Context, *mongo.Database, string) (*esdm.Object, *esdm.APIError)) {
		mux.Handle("GET "+path, esdm.QueryRoute(message, func(ctx context.Context, raw string) (*esdm.Object, *esdm.APIError) {
			return query(ctx, db, raw)
		}))
	}
	get("/tasks/list-deleted-tasks", "todo.tasks.list-deleted-tasks", QueryListDeletedTasks)
	get("/tasks/list-tasks", "todo.tasks.list-tasks", QueryListTasks)
	get("/tasks/get-task", "todo.tasks.get-task", QueryGetTask)
}
