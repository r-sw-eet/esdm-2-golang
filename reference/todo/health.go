package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"todo/esdm"
)

// healthDeadline holds no health route past a store that takes the connection but never answers.
const healthDeadline = 2 * time.Second

func healthRoutes(mux *http.ServeMux, a *app) {
	mux.HandleFunc("GET /health", a.Health)
	mux.HandleFunc("GET /health/subscriptions", a.HealthSubscriptions)
	mux.HandleFunc("GET /health/ready", a.healthReady)
}

func within[T any](ctx context.Context, read func(context.Context) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, healthDeadline)
	defer cancel()
	type answer struct {
		value T
		err   error
	}
	done := make(chan answer, 1)
	go func() {
		value, err := read(ctx)
		done <- answer{value, err}
	}()
	select {
	case got := <-done:
		return got.value, got.err
	case <-ctx.Done():
		var none T
		return none, fmt.Errorf("no answer within %d s", healthDeadline/time.Second)
	}
}

// chronoTime is a time as the family's health and console answers write it: RFC 3339 with +00:00.
func chronoTime(t time.Time) string {
	t = t.UTC()
	fraction := ""
	switch nanos := t.Nanosecond(); {
	case nanos == 0:
	case nanos%1_000_000 == 0:
		fraction = fmt.Sprintf(".%03d", nanos/1_000_000)
	case nanos%1_000 == 0:
		fraction = fmt.Sprintf(".%06d", nanos/1_000)
	default:
		fraction = fmt.Sprintf(".%09d", nanos)
	}
	return t.Format("2006-01-02T15:04:05") + fraction + "+00:00"
}

// report is the stores and every subscription and process instance that needs an operator. Every read runs at once
// under the deadline, so a hung store answers ERROR instead of holding the route.
func (a *app) report(ctx context.Context) *esdm.Object {
	ok := func(err error) string {
		if err != nil {
			return "ERROR"
		}
		return "OK"
	}
	var (
		wait                                   sync.WaitGroup
		eventStore, readStore, allErr, procErr error
		workerErr                              error
		rows                                   []esdm.SubscriptionRow
		processes                              []any
		silent                                 *esdm.Object
	)
	wait.Go(func() {
		_, eventStore = within(ctx, func(ctx context.Context) (struct{}, error) {
			if failure := a.store.Check(ctx); failure != nil {
				return struct{}{}, failure
			}
			return struct{}{}, nil
		})
	})
	wait.Go(func() {
		_, readStore = within(ctx, func(ctx context.Context) (struct{}, error) { return struct{}{}, a.read.Check(ctx) })
	})
	wait.Go(func() { rows, allErr = within(ctx, a.registry.All) })
	wait.Go(func() {
		processes, procErr = within(ctx, func(ctx context.Context) ([]any, error) { return a.registry.HaltedProcesses(ctx, esdm.HaltedListCap) })
	})
	wait.Go(func() { silent, workerErr = within(ctx, a.registry.SilentWorker) })
	wait.Wait()
	if allErr != nil {
		rows = nil
	}
	halted, degraded := esdm.Halted(rows), esdm.Degraded(rows, time.Now())
	subscriptionState := "OK"
	switch {
	case allErr != nil:
		subscriptionState = "ERROR"
	case len(halted) > 0:
		subscriptionState = "HALTED"
	case len(degraded) > 0:
		subscriptionState = "DEGRADED"
	}
	workerState := ok(workerErr)
	if workerErr == nil && silent != nil {
		workerState = "DEGRADED"
		degraded = append([]any{silent}, degraded...)
	}
	processState := ok(procErr)
	if procErr == nil && len(processes) > 0 {
		processState = "HALTED"
	}
	if procErr != nil || processes == nil {
		processes = []any{}
	}
	return esdm.NewObject(
		"timestamp", chronoTime(time.Now()),
		"status", esdm.NewObject(
			"httpApi", "OK",
			"eventStore", ok(eventStore),
			"readStore", ok(readStore),
			"subscriptions", subscriptionState,
			"processes", processState,
			"worker", workerState,
		),
		"subscriptions", esdm.Statuses(rows),
		"haltedSubscriptions", halted,
		"haltedProcesses", processes,
		"degraded", degraded,
	)
}

// Health is M16 `health`.
func (a *app) Health(w http.ResponseWriter, r *http.Request) {
	esdm.WriteJSON(w, a.report(r.Context()))
}

// healthReady answers 200 once the app takes commands and queries.
func (a *app) healthReady(w http.ResponseWriter, r *http.Request) {
	ready, err := a.ready(r.Context(), true)
	switch {
	case err != nil:
		esdm.ReadModelError(err).WriteHTTP(w)
	case !ready:
		esdm.Starting().WriteHTTP(w)
	default:
		esdm.WriteJSON(w, esdm.NewObject("ready", true))
	}
}

// HealthSubscriptions is M16 `health_subscriptions`: every subscription with its state; 503 when the read store gave none.
func (a *app) HealthSubscriptions(w http.ResponseWriter, r *http.Request) {
	rows, err := within(r.Context(), a.registry.All)
	if err != nil {
		slog.Error("the read store gave no subscription states", "error", err, "hosts", strings.Join(a.read.Hosts, ","))
		esdm.Unavailable(err.Error(), true).WriteHTTP(w)
		return
	}
	esdm.WriteJSON(w, esdm.NewObject("subscriptions", esdm.Statuses(rows)))
}
