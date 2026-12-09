package emit

import (
	"fmt"
	"slices"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/runtime"
)

// reactionPlan is what the app reacts with: its policies (0005) and process managers (0006), and the packages that
// hold them.
type reactionPlan struct {
	policies              []*policyPlan
	processes             []*processPlan
	policyPkg, processPkg string
	// policyFile and processFile are the paths of the emitted packages' files.
	policyFile, processFile string
}

// mainPolicy is a policy's task in main.go.
type mainPolicy struct {
	ID, Handle, Key string
}

// mainProcess is a process manager's task in main.go.
type mainProcess struct {
	Name, Value string
}

// freePackage is a package name no context of the app has.
func (a *app) freePackage(name string) string {
	for taken := true; taken; {
		taken = slices.Contains([]string{"esdm", "feel", "process", "processes", "subscriptions", "main"}, name)
		for _, c := range a.contexts {
			taken = taken || c.pkg == name
		}
		if taken {
			name += "x"
		}
	}
	return name
}

// The runtime files an app with a process manager carries changed: the stubs of an app without one give way to the
// real lookups.
var processPatches = []struct{ file, from, to string }{
	{"esdm/registry.go", "// HaltedProcesses is M6 `halted_processes`: the halted instances in instance-id order, at most limit per manager (0 for\n" +
		"// all). The app has no process manager, so there are none.\n" +
		"func (r *Registry) HaltedProcesses(context.Context, int) ([]any, error) {\n\treturn []any{}, nil\n}\n",
		"// HaltedProcesses is M6 `halted_processes`: the halted instances in instance-id order, at most limit per manager (0 for\n" +
			"// all).\n" +
			"func (r *Registry) HaltedProcesses(ctx context.Context, limit int) ([]any, error) {\n\treturn r.haltedInstances(ctx, limit)\n}\n"},
	{"ops.go", "// OpsRetryInstance is M16 `ops_retry_instance`; the app has no process manager, so every name is unknown.\n" +
		"func OpsRetryInstance(_ context.Context, registry *esdm.Registry, pm, _ string) (*esdm.Object, error) {\n" +
		"\t_, err := registry.Process(pm)\n\treturn nil, err\n}\n",
		"// OpsRetryInstance is M16 `ops_retry_instance`.\n" +
			"func OpsRetryInstance(ctx context.Context, registry *esdm.Registry, pm, instance string) (*esdm.Object, error) {\n" +
			"\tname, err := registry.Process(pm)\n\tif err != nil {\n\t\treturn nil, err\n\t}\n" +
			"\treturn esdm.RetryInstance(ctx, registry.DB(), name, instance)\n}\n"},
	{"ops.go", "// OpsSkipInstance is M16 `ops_skip_instance`; the app has no process manager, so every name is unknown.\n" +
		"func OpsSkipInstance(_ context.Context, registry *esdm.Registry, pm, _, _ string) (*esdm.Object, error) {\n" +
		"\t_, err := registry.Process(pm)\n\treturn nil, err\n}\n",
		"// OpsSkipInstance is M16 `ops_skip_instance`.\n" +
			"func OpsSkipInstance(ctx context.Context, registry *esdm.Registry, pm, instance, command string) (*esdm.Object, error) {\n" +
			"\tname, err := registry.Process(pm)\n\tif err != nil {\n\t\treturn nil, err\n\t}\n" +
			"\treturn esdm.SkipInstance(ctx, registry.DB(), name, instance, command)\n}\n"},
}

// reactions plans and emits the reactions of the app into the project: their packages, the runtime they need, and the
// runtime files that change with a process manager.
func (a *app) reactions(project *Project) error {
	r := &reactionPlan{policies: a.policyPlans(), processes: a.processPlans()}
	a.reacting = r
	if len(r.policies) == 0 && len(r.processes) == 0 {
		return nil
	}
	files, err := runtime.Reaction(a.module, len(r.processes) > 0)
	if err != nil {
		return err
	}
	for path, text := range files {
		project.add(path, text)
	}
	if len(r.policies) > 0 {
		r.policyPkg = a.freePackage("policies")
		code, err := a.policiesFile(r.policyPkg, r.policies)
		if err != nil {
			return err
		}
		r.policyFile = r.policyPkg + "/policies.go"
		if code, err = gofmt(r.policyFile, code); err != nil {
			return err
		}
		project.add(r.policyFile, code)
	}
	if len(r.processes) == 0 {
		return nil
	}
	r.processPkg = a.freePackage("managers")
	code, err := a.processesFile(r.processPkg, r.processes)
	if err != nil {
		return err
	}
	r.processFile = r.processPkg + "/managers.go"
	if code, err = gofmt(r.processFile, code); err != nil {
		return err
	}
	project.add(r.processFile, code)
	for _, patch := range processPatches {
		text := project.Files[patch.file]
		if strings.Count(text, patch.from) != 1 {
			return fmt.Errorf("the runtime file %s no longer has the stub a process manager replaces", patch.file)
		}
		project.add(patch.file, strings.Replace(text, patch.from, patch.to, 1))
	}
	return nil
}

// reactionMain adds the policies and process managers to main.go: their subscriptions, their preparation and tasks.
func (a *app) reactionMain(view *mainView) {
	r := a.reacting
	if r == nil {
		return
	}
	if len(r.policies) > 0 {
		view.Imports = append(view.Imports, a.module+"/"+r.policyPkg)
	}
	for _, p := range r.policies {
		view.Subscriptions = append(view.Subscriptions, mainSubscription{ID: p.group(), Legacy: "policy." + p.policy.Name, Start: "End"})
		view.Policies = append(view.Policies, mainPolicy{ID: p.group(), Handle: r.policyPkg + "." + p.handler, Key: r.policyPkg + "." + p.key})
	}
	if len(r.processes) > 0 {
		view.Imports = append(view.Imports, a.module+"/process", a.module+"/"+r.processPkg)
	}
	for _, p := range r.processes {
		view.Subscriptions = append(view.Subscriptions, mainSubscription{ID: "pm_" + reactionSnake(p.pm.Name) + "_1", Legacy: "process." + p.pm.Name, Start: "End"})
		view.Processes = append(view.Processes, mainProcess{Name: p.pm.Name, Value: r.processPkg + "." + p.name + "{Store: a.store}"})
	}
}

// reactionModules are the parts of modules.json the reactions add: the model lists, the modules M10 and M11, the
// subscriptions and the instance collections.
func (a *app) reactionModules(modules *pure.Object) (policies, processes, subscriptions []any, instances, inbox *pure.Object) {
	policies, processes, subscriptions = []any{}, []any{}, []any{}
	instances, inbox = pure.NewObject(), pure.NewObject()
	r := a.reacting
	if r == nil {
		return
	}
	for _, p := range r.policies {
		bare := strings.ReplaceAll(p.policy.Name, "-", "_")
		policies = append(policies, p.policy.Name)
		modules.Set("policy."+p.policy.Name, module([]string{r.policyFile}, "key_"+bare, p.key, "on_"+bare, p.handler))
		subscriptions = append(subscriptions, pure.NewObject("id", p.group(), "kind", "policy", "item", p.policy.Name, "start", "end"))
	}
	if len(r.processes) == 0 {
		return
	}
	modules.Set("process", module([]string{"process/process.go", "process/process_engine.go", "esdm/process_instances.go", r.processFile},
		"key", "Key", "on_event", "OnEvent", "on_timer", "OnTimer", "outbox_id", "OutboxId", "handle", "Handle", "commit", "Commit",
		"dispatch", "Dispatch", "tick", "Tick", "park", "Park", "retry_instance", "RetryInstance", "skip_instance", "SkipInstance",
		"halted_instances", "HaltedInstances"))
	files := modules.At("process").(*pure.Object)
	files.Set("files", append(files.At("files").([]any), "esdm/reaction_policy.go"))
	for _, p := range r.processes {
		processes = append(processes, p.pm.Name)
		subscriptions = append(subscriptions, pure.NewObject("id", "pm_"+reactionSnake(p.pm.Name)+"_1", "kind", "process", "item", p.pm.Name, "start", "end"))
		instances.Set(p.pm.Name, "pm_"+reactionSnake(p.pm.Name))
		inbox.Set(p.pm.Name, "pm_"+reactionSnake(p.pm.Name)+"_inbox")
	}
	return
}
