package emit

import (
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// Version is the version of the generator; Blueprint the family blueprint it implements.
const (
	Version   = "0.3.2"
	Blueprint = "0.3.1"
)

// module is one module of 1001: its files and its functions, by the neutral name and the Go symbol.
func module(files []string, functions ...string) *pure.Object {
	symbols := pure.NewObject()
	for i := 0; i+1 < len(functions); i += 2 {
		symbols.Set(functions[i], functions[i+1])
	}
	return pure.NewObject("files", texts(files), "functions", symbols)
}

// modules is modules.json (1001 section 5.1): the app cut into the modules of the map, with the files and symbols of
// each, and the names an operator sees.
func (a *app) modules() (string, error) {
	storeFiles := []string{"esdm/store.go", "esdm/feed.go", "esdm/event.go"}
	if a.target.Store == "postgres" {
		storeFiles = []string{"esdm/store_postgres.go", "esdm/event.go"}
	}
	rows := []string{"upsert", "Upsert", "delete", "Delete", "find", "FindRow", "page", "Page", "distinct", "Distinct",
		"ensure_indexes", "EnsureIndexes"}
	if a.hasSearchIndex() {
		rows = append(rows, "candidates", "Candidates")
	}
	queryFiles := []string{"esdm/query.go", "esdm/params.go", "esdm/text.go"}
	if a.usesQueryRuntime() {
		queryFiles = append(queryFiles, "esdm/query_derived.go")
	}
	modules := pure.NewObject(
		"store", module(storeFiles, "load", "Load", "append", "Append", "observe", "Observe", "head", "Head", "probe", "Probe",
			"recent", "Recent", "classify", "Classify"),
		"write", module([]string{"esdm/write.go"}, "create", "Create", "mutate", "Mutate", "backoff", "Backoff",
			"assert_safe_id", "AssertSafeId", "minted_id", "MintedId", "replayed", "Replayed"),
		"errors", module([]string{"esdm/errors.go"}, "subject_not_pristine", "SubjectNotPristine", "concurrency_conflict",
			"ConcurrencyConflict", "illegal_transition", "IllegalTransition", "guard_violation", "GuardViolation", "invalid_id",
			"InvalidId", "invalid_input", "InvalidInput", "is_transient", "IsTransient", "is_refusal", "IsRefusal",
			"is_misconfigured", "IsMisconfigured", "to_http", "ToHttp"),
		"failure", module([]string{"esdm/failure.go", "esdm/rule.go"}, "classify", "Classify", "delay", "Delay",
			"handle_or_halt", "HandleOrHalt", "value_or_halt", "ValueOrHalt", "read_or_halt", "ReadOrHalt"),
		"registry", module([]string{"esdm/registry.go"}, "register", "Registry.Register", "retrying", "Registry.Retrying",
			"passed", "Registry.Passed", "failed", "Registry.Failed", "halt", "Registry.Halt", "halt_process", "HaltProcess", "retry", "Registry.Retry",
			"skip", "Registry.Skip", "statuses", "Statuses", "halted", "Halted", "halted_processes", "Registry.HaltedProcesses",
			"degraded", "Degraded"),
		"cursor", module([]string{"esdm/cursor.go"}, "load", "LoadCursor", "save", "SaveCursor", "ensure", "Ensure",
			"carry_over", "CarryOver"),
		"subscription", module([]string{"esdm/subscription.go", "esdm/projection.go"}, "run", "RunSubscription",
			"window.admit", "Window.Admit", "window.done", "Window.Done", "lanes.queue", "Lanes.Queue"),
		"reaction", module([]string{"esdm/reaction.go", "esdm/write.go"}, "causation_id", "CausationId", "minted_id", "MintedId"),
		"process", module(nil),
		"rows", module([]string{"esdm/rows.go", "esdm/mongo.go"}, rows...),
		"query", module(queryFiles, "parse_params", "ParseParams", "run", "RunList", "reindex", "Reindex", "words", "Words",
			"sort_copy", "SortCopy", "stem", "Stem", "osa_distance", "OSADistance", "distance_m", "DistanceM"),
		"boundary", module(nil),
		"app", module([]string{"main.go", "app.go", "health.go", "dev.go", "ops.go"}, "main", "main", "probe_stores", "ProbeStores",
			"health", "Health", "health_subscriptions", "HealthSubscriptions", "dev_catalog", "DevCatalog", "dev_bpmn", "DevBpmn",
			"dev_events", "DevEvents", "ops_status", "OpsStatus", "ops_retry", "OpsRetry", "ops_skip", "OpsSkip",
			"ops_retry_instance", "OpsRetryInstance", "ops_skip_instance", "OpsSkipInstance"),
	)
	boundaries := a.boundaryModules(modules)
	aggregates, readModels, subscriptions := []any{}, []any{}, []any{}
	collections := pure.NewObject()
	for _, c := range a.contexts {
		for _, p := range c.aggregates {
			var commands []string
			for _, command := range p.aggregate.Commands {
				commands = append(commands, command.Name)
			}
			aggregates = append(aggregates, pure.NewObject("name", p.aggregate.Name, "commands", texts(commands)))
			functions := []string{"evolve", "Evolve", "fold", p.fold, "admit", "Admit", "subject", p.subject}
			for _, cp := range p.commands {
				bare := model.Snake(cp.command.Name)
				functions = append(functions, "decide_"+bare, cp.decide, "run_"+bare, cp.run)
			}
			modules.Set("aggregate."+p.aggregate.Name, module([]string{c.pkg + "/" + p.file + ".go"}, functions...))
		}
		for _, rp := range c.readModels {
			rm := rp.readModel
			bare := strings.ReplaceAll(rm.Name, "-", "_")
			readModels = append(readModels, pure.NewObject("name", rm.Name, "search", rm.IsSearchIndex()))
			modules.Set("projection."+rm.Name, module([]string{c.pkg + "/read.go"}, "key_"+bare, rp.rows, "project_"+bare, rp.project))
			subscriptions = append(subscriptions, pure.NewObject("id", subscriptionID(rm), "kind", "projection", "item", rm.Name, "start", "beginning"))
			collections.Set(rm.Name, collection(rm))
		}
	}
	policies, processes, reacting, instances, inbox := a.reactionModules(modules)
	subscriptions = append(subscriptions, reacting...)
	handlers, systems, handling := a.externalModules(modules)
	subscriptions = append(subscriptions, handling...)
	names := pure.NewObject(
		"subscriptions", subscriptions,
		"collections", pure.NewObject("subscriptions", "subscriptions", "inboundCalls", "inbound_calls", "rows", collections,
			"processInstances", instances, "processInbox", inbox),
		"roles", texts([]string{"api", "worker", "all"}),
		"services", texts([]string{"eventstore", "readstore", "api", "worker"}),
		"ops", texts([]string{"status", "retry", "skip", "retry-instance", "skip-instance"}),
		"healthStatus", texts([]string{"httpApi", "eventStore", "readStore", "subscriptions", "processes", "worker"}),
	)
	if a.target.Store == "postgres" {
		names.Set("eventStore", pure.NewObject("table", "eventstore", "appendLock", pure.Number(4711), "notifyChannel", "eventstore"))
	}
	document := pure.NewObject(
		"format", "esdm-extensions.io/modules/v1",
		"generator", "esdm-2-golang",
		"generatorVersion", Version,
		"blueprint", Blueprint,
		"target", a.target.Slug,
		"language", "go",
		"eventStore", a.target.EventStore,
		"readStore", "mongodb",
		"app", a.name,
		"model", pure.NewObject("aggregates", aggregates, "readModels", readModels, "policies", policies, "processManagers", processes,
			"eventHandlers", handlers, "boundaries", boundaries, "externalSystems", systems),
		"modules", modules,
		"names", names,
	)
	return pretty(document), nil
}

// hasSearchIndex tells an app with a read model of paradigm search-index (0009).
func (a *app) hasSearchIndex() bool {
	for _, c := range a.contexts {
		for _, rp := range c.readModels {
			if rp.readModel.IsSearchIndex() {
				return true
			}
		}
	}
	return false
}
