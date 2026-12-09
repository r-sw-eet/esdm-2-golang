// Command app is the generated app todo: one binary in the roles api, worker and all, and the repair CLI ops.
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"

	"todo/esdm"
	"todo/tasks"
)

const appName = "todo"

// settings are the stores the app works on, as the environment names them.
type settings struct {
	eventStore storeSettings
	source     string
	mongoURL   string
	mongoDB    string
}

func env(name, fallback string) string {
	if value, ok := os.LookupEnv(name); ok {
		return value
	}
	return fallback
}

func settingsFromEnv() settings {
	return settings{
		eventStore: storeSettingsFromEnv(),
		source:     env("EVENT_SOURCE", "https://esdm-extensions.io/"+appName),
		mongoURL:   env("MONGO_URL", "mongodb://localhost:27017"),
		mongoDB:    env("MONGO_DB", "app"),
	}
}

// subscription is one subscription of the app (1001 section 4): its id, the id its cursor had before, where it starts.
type subscription struct {
	id     string
	legacy string
	start  esdm.Start
}

var subscriptions = []subscription{
	{"tasks_1", "tasks.tasks", esdm.Beginning},
	{"deleted_tasks_1", "tasks.deleted-tasks", esdm.Beginning},
}

// processes are the process managers, by model name.
var processes = []string{}

// readModels are every read model the worker keeps.
var readModels = []*esdm.ReadModel{tasks.Tasks, tasks.DeletedTasks}

// app is what every request and every task of a process shares.
type app struct {
	store    *esdm.Store
	read     *esdm.ReadStore
	registry *esdm.Registry
	gate     gate
}

func (a *app) db() *mongo.Database {
	return a.read.DB
}

func init() {
	for ty, schema := range tasks.EventSchemas {
		esdm.RegisterEventSchema(ty, schema)
	}
}

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	os.Exit(start(os.Args))
}

// start is M16 `main`: `app health` is the compose healthcheck, `ops` the repair CLI; otherwise the process runs the
// role APP_ROLE names, after every store answered with the app's settings.
func start(args []string) int {
	if len(args) > 1 && args[1] == "health" {
		return healthProbe(env("HTTP_PORT", "8080"))
	}
	switch {
	case filepath.Base(args[0]) == "ops":
		return opsMain(args[1:])
	case len(args) > 1 && args[1] == "ops":
		return opsMain(args[2:])
	}
	role, err := roleFromEnv()
	if err != nil {
		slog.Error(err.Error())
		return exitUsage
	}
	if cpus, err := strconv.Atoi(os.Getenv("APP_CPUS")); err == nil && cpus > 0 {
		runtime.GOMAXPROCS(cpus)
	}
	if role.runsWorker() {
		clearHeartbeat(heartbeatFile())
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	telemetry := esdm.TelemetryFromEnv(appName)
	defer telemetry.Shutdown()
	refused := run(ctx, role, settingsFromEnv())
	switch {
	case refused == nil:
		return 0
	case refused.exit == exitMisconfigured:
		slog.Error("configuration error: " + refused.message)
	default:
		slog.Error("the app stopped", "critical", true, "error", refused.message)
	}
	return refused.exit
}

// newRegistry is the registry of the app's subscriptions on a read store.
func newRegistry(db *mongo.Database) *esdm.Registry {
	ids := make([]string, len(subscriptions))
	for i, s := range subscriptions {
		ids[i] = s.id
	}
	return esdm.NewRegistry(db, ids, processes)
}

// stores are the event store and the read store; nothing is called yet, the boot probe does that.
func stores(s settings) (*app, *refusal) {
	store, err := openEventStore(s)
	if err != nil {
		return nil, misconfigured("eventStore: " + err.Error())
	}
	read, err := esdm.OpenReadStore(s.mongoURL, s.mongoDB)
	if err != nil {
		return nil, misconfigured(err.Error())
	}
	return &app{store: store, read: read, registry: newRegistry(read.DB)}, nil
}

func run(ctx context.Context, role role, s settings) *refusal {
	a, refused := stores(s)
	if refused != nil {
		return refused
	}
	defer a.read.Close()
	work, refused := boot(ctx, role, a)
	if refused != nil {
		if ctx.Err() != nil {
			return nil
		}
		return refused
	}
	defer work.beats.stop()
	stopping := a.registry.Stopping()
	parts := make(chan *refusal, 2)
	running := 1
	if role.servesHTTP() {
		running++
		go func() { parts <- serve(stopping, router(a), "0.0.0.0:"+env("HTTP_PORT", "8080")) }()
	}
	go func() { parts <- worked(work.tasks, stopping) }()
	select {
	case ended := <-parts:
		running--
		if ended != nil {
			stopping.End()
			return ended
		}
	case <-ctx.Done():
	}
	slog.Info("told to stop")
	stopping.End()
	// A moment more for the last save of the cursors.
	deadline := time.After(esdm.StopDeadline + time.Second)
	for ; running > 0; running-- {
		select {
		case ended := <-parts:
			if ended != nil {
				return ended
			}
		case <-deadline:
			slog.Warn("what still runs is given up")
			return nil
		}
	}
	return nil
}

// booted is what a booted process runs beside its routes.
type booted struct {
	tasks []func()
	beats *beats
}

// boot is every store answering with the app's settings, the indexes in place and, in a worker, its tasks ready.
func boot(ctx context.Context, role role, a *app) (booted, *refusal) {
	if refused := ProbeStores(ctx, a); refused != nil {
		return booted{}, refused
	}
	var work booted
	if role.runsWorker() {
		work.beats = startBeats(a.db(), heartbeatFile(), a.registry.Turn)
	}
	// An index the store refuses (a stale one of the same name) is a setting to fix.
	if refused := untilUp(ctx, "readStore", func() *esdm.Failure { return failed(indexes(ctx, a)) }); refused != nil {
		work.beats.stop()
		return booted{}, refused
	}
	if role.runsWorker() {
		tasks, refused := worker(ctx, a)
		if refused != nil {
			work.beats.stop()
			return booted{}, refused
		}
		work.tasks = tasks
	}
	return work, nil
}

func failed(err error) *esdm.Failure {
	if err == nil {
		return nil
	}
	return esdm.Classify(err)
}

// indexes are the read store's indexes; both roles create them before they start.
func indexes(ctx context.Context, a *app) error {
	for _, model := range readModels {
		if err := esdm.EnsureIndexes(ctx, a.db(), model); err != nil {
			return err
		}
	}
	return nil
}

// ProbeStores is M16 `probe_stores`: an authenticated call to every store, so a wrong token ends the boot with exit 78
// instead of an app that answers and does nothing.
func ProbeStores(ctx context.Context, a *app) *refusal {
	if refused := untilUp(ctx, "eventStore", func() *esdm.Failure { return a.store.Probe(ctx) }); refused != nil {
		return refused
	}
	return untilUp(ctx, "readStore", func() *esdm.Failure { return a.read.Probe(ctx) })
}

// prepare is what the worker does to the read store before it reads its feeds.
func prepare(ctx context.Context, a *app) *refusal {
	for _, model := range readModels {
		if model.Upgrade == nil {
			continue
		}
		if refused := untilUp(ctx, "rows", func() *esdm.Failure { return failed(model.Upgrade(ctx, a.db())) }); refused != nil {
			return refused
		}
	}
	// The worker alone stores the start positions; the api takes no command before they are there.
	for _, s := range subscriptions {
		ensured := func() *esdm.Failure { return failed(esdm.Ensure(ctx, a.db(), a.store, s.id, s.legacy, s.start)) }
		if refused := untilUp(ctx, "subscriptions", ensured); refused != nil {
			return refused
		}
		checked := func() *esdm.Failure { return failed(esdm.CheckStore(ctx, a.db(), a.store, s.id)) }
		if refused := untilUp(ctx, "subscriptions", checked); refused != nil {
			return refused
		}
	}
	return nil
}

// worker is what the worker runs: one task for each subscription, after every one has its start position.
func worker(ctx context.Context, a *app) ([]func(), *refusal) {
	if refused := prepare(ctx, a); refused != nil {
		return nil, refused
	}
	db := a.db()
	projected := func(project func(context.Context, *mongo.Database, esdm.StoredEvent) error) func(esdm.StoredEvent) error {
		return func(event esdm.StoredEvent) error { return project(context.Background(), db, event) }
	}
	return []func(){
		func() {
			esdm.RunProjection(a.registry, a.store, "tasks_1", projected(tasks.ProjectTasks), tasks.KeyTasks)
		},
		func() {
			esdm.RunProjection(a.registry, a.store, "deleted_tasks_1", projected(tasks.ProjectDeletedTasks), tasks.KeyDeletedTasks)
		},
		func() { esdm.Forgetting(db, readModels, a.registry.Stopping()) },
	}, nil
}

// router is every route of the app, as each request passes it.
func router(a *app) http.Handler {
	mux := http.NewServeMux()
	tasks.Routes(mux, a.store)
	tasks.ReadRoutes(mux, a.db())
	healthRoutes(mux, a)
	if devConsole() {
		devRoutes(mux, a)
	}
	mux.HandleFunc("/", esdm.NothingHere)
	handler := esdm.Correlated(esdm.Traced(esdm.Recovered(started(a, mux))))
	if devConsole() {
		return esdm.Cors(handler)
	}
	return handler
}
