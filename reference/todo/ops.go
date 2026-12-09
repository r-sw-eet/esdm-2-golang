package main

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"todo/esdm"
)

// aliveWithin is how old a heartbeat may be while the worker still runs its feeds.
const aliveWithin = 30 * time.Second

const usage = `usage: ops status [--alive]
       ops retry <subscription>
       ops skip <subscription> <eventId>
       ops retry-instance <pm> <instance>
       ops skip-instance <pm> <instance> <commandId>`

// opsMain is the repair CLI `ops` (1002 section 13): the same commands, JSON and exit codes in every generator. It works
// on the stores only; the running worker picks a lifted halt up itself. It prints exactly one JSON document.
func opsMain(args []string) int {
	if slices.Equal(args, []string{"status", "--alive"}) {
		return opsAlive()
	}
	if verify != nil && slices.Equal(args, []string{"verify"}) {
		return OpsVerify()
	}
	known := len(args) > 0 && map[string]int{"status": 1, "retry": 2, "skip": 3, "retry-instance": 3, "skip-instance": 4}[args[0]] == len(args)
	if !known {
		if verify != nil {
			fmt.Fprintln(os.Stderr, usage+"\n       ops verify")
		} else {
			fmt.Fprintln(os.Stderr, usage)
		}
		return exitUsage
	}
	read, err := esdm.OpenReadStore(settingsFromEnv().mongoURL, settingsFromEnv().mongoDB)
	if err != nil {
		return opsAnswer(nil, esdm.StoreRefused(err.Error()))
	}
	defer read.Close()
	registry := newRegistry(read.DB)
	ctx := context.Background()
	switch args[0] {
	case "status":
		return OpsStatus(ctx, registry)
	case "retry":
		return opsAnswer(OpsRetry(ctx, registry, args[1]))
	case "skip":
		return opsAnswer(OpsSkip(ctx, registry, args[1], args[2]))
	case "retry-instance":
		return opsAnswer(OpsRetryInstance(ctx, registry, args[1], args[2]))
	default:
		return opsAnswer(OpsSkipInstance(ctx, registry, args[1], args[2], args[3]))
	}
}

func printed(value any) {
	fmt.Println(esdm.Text(value))
}

func opsAnswer(body *esdm.Object, err error) int {
	if err == nil {
		printed(body)
		return 0
	}
	refused := esdm.RefusedOf(err)
	printed(refused.Body())
	return refused.Exit()
}

// opsAlive is `ops status --alive`: it reads the heartbeat only, so a store outage never restarts the worker.
func opsAlive() int {
	var beat any
	alive := false
	if text, err := os.ReadFile(heartbeatFile()); err == nil {
		if at, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(text))); err == nil {
			beat = chronoTime(at)
			alive = time.Since(at) < aliveWithin
		}
	}
	printed(esdm.NewObject("alive", alive, "beat", beat))
	if alive {
		return 0
	}
	return 1
}

// OpsVerify is M16 `ops_verify`: the event log's hash chain, exit 1 when it is broken, 3 on a store error.
func OpsVerify() int {
	chain, err := verify()
	exit := opsAnswer(chain, err)
	if err == nil && chain.At("intact") != true {
		return max(exit, 1)
	}
	return exit
}

// OpsStatus is M16 `ops_status`: exit 0 when nothing is halted or degraded, 1 otherwise, 3 on a store error.
func OpsStatus(ctx context.Context, registry *esdm.Registry) int {
	rows, err := registry.All(ctx)
	if err != nil {
		return opsAnswer(nil, err)
	}
	processes, err := registry.HaltedProcesses(ctx, 0)
	if err != nil {
		return opsAnswer(nil, err)
	}
	silent, err := registry.SilentWorker(ctx)
	if err != nil {
		return opsAnswer(nil, err)
	}
	halted, degraded := esdm.Halted(rows), esdm.Degraded(rows, time.Now())
	state := "OK"
	switch {
	case len(halted) > 0:
		state = "HALTED"
	case len(degraded) > 0:
		state = "DEGRADED"
	}
	worker := "OK"
	if silent != nil {
		worker = "DEGRADED"
		degraded = append([]any{silent}, degraded...)
	}
	processState := "OK"
	if len(processes) > 0 {
		processState = "HALTED"
	}
	printed(esdm.NewObject(
		"status", esdm.NewObject("subscriptions", state, "processes", processState, "worker", worker),
		"subscriptions", esdm.Statuses(rows),
		"haltedSubscriptions", halted,
		"haltedProcesses", processes,
		"degraded", degraded,
	))
	if len(halted) == 0 && len(processes) == 0 && len(degraded) == 0 {
		return 0
	}
	return 1
}

// OpsRetry is M16 `ops_retry`.
func OpsRetry(ctx context.Context, registry *esdm.Registry, subscription string) (*esdm.Object, error) {
	return registry.Retry(ctx, subscription)
}

// OpsSkip is M16 `ops_skip`.
func OpsSkip(ctx context.Context, registry *esdm.Registry, subscription, event string) (*esdm.Object, error) {
	return registry.Skip(ctx, subscription, event)
}

// OpsRetryInstance is M16 `ops_retry_instance`; the app has no process manager, so every name is unknown.
func OpsRetryInstance(_ context.Context, registry *esdm.Registry, pm, _ string) (*esdm.Object, error) {
	_, err := registry.Process(pm)
	return nil, err
}

// OpsSkipInstance is M16 `ops_skip_instance`; the app has no process manager, so every name is unknown.
func OpsSkipInstance(_ context.Context, registry *esdm.Registry, pm, _, _ string) (*esdm.Object, error) {
	_, err := registry.Process(pm)
	return nil, err
}
