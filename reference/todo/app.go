package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"todo/esdm"
)

// Exit codes of 1001 M16.
const (
	exitUsage         = 64
	exitMisconfigured = 78
)

// stopDeadline is how long the requests a process has may finish once it is told to stop.
const stopDeadline = 8 * time.Second

type role string

// roleFromEnv is the role of APP_ROLE; an unset or unknown value is refused, never a silent all.
func roleFromEnv() (role, error) {
	value, ok := os.LookupEnv("APP_ROLE")
	switch {
	case !ok:
		return "", errors.New("APP_ROLE is not set: api, worker or all")
	case value == "api" || value == "worker" || value == "all":
		return role(value), nil
	}
	return "", fmt.Errorf("APP_ROLE=%s is no role: api, worker or all", value)
}

func (r role) servesHTTP() bool {
	return r == "api" || r == "all"
}

func (r role) runsWorker() bool {
	return r == "worker" || r == "all"
}

// refusal is why a process ends before it does its work, and the exit code that says so.
type refusal struct {
	exit    int
	message string
}

func misconfigured(message string) *refusal {
	return &refusal{exit: exitMisconfigured, message: message}
}

// untilUp runs a boot step until it passes: a configuration error ends the boot, and so does the third failure that is
// no outage; an outage is waited out with the M5 pace.
func untilUp(ctx context.Context, step string, probe func() *esdm.Failure) *refusal {
	failures := 0
	for attempt := 1; ; attempt++ {
		failure := probe()
		if failure == nil {
			return nil
		}
		message := step + ": " + failure.Message
		if failure.Misconfigured {
			return misconfigured(message)
		}
		if !failure.IsTransient() {
			failures++
		}
		if failures >= esdm.DeterministicAttempts {
			return &refusal{exit: 1, message: message}
		}
		wait := esdm.Delay(attempt)
		slog.Warn("store not up yet, probing again", "step", step, "error", failure.Message, "failures", failures, "wait", wait)
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return &refusal{exit: 0, message: "told to stop"}
		}
	}
}

// healthProbe is the api's compose healthcheck (`app health`): 0 when GET /health answers 200, else 1.
func healthProbe(port string) int {
	client := http.Client{Timeout: 5 * time.Second}
	response, err := client.Get("http://" + net.JoinHostPort("127.0.0.1", port) + "/health")
	if err != nil {
		return 1
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

// serve serves until the process stops: then it takes no new connection, and the requests it has may finish.
func serve(stopping *esdm.Ended, handler http.Handler, address string) *refusal {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return &refusal{exit: 1, message: fmt.Sprintf("%s: %v", address, err)}
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	slog.Info("listening", "address", address)
	select {
	case err := <-served:
		return &refusal{exit: 1, message: err.Error()}
	case <-stopping.Done():
	}
	deadline, cancel := context.WithTimeout(context.Background(), stopDeadline)
	defer cancel()
	if err := server.Shutdown(deadline); err != nil {
		slog.Warn("what still runs is given up", "error", err)
	}
	return nil
}

// worked waits for the worker's tasks: each runs until the worker stops, and one that ends before that ends the process.
func worked(tasks []func(), stopping *esdm.Ended) *refusal {
	ended := make(chan string, len(tasks))
	for _, task := range tasks {
		go func() {
			how := "it returned"
			defer func() {
				if cause := recover(); cause != nil {
					how = fmt.Sprintf("it panicked: %v", cause)
				}
				ended <- how
			}()
			task()
		}()
	}
	for left := len(tasks); left > 0; left-- {
		select {
		case how := <-ended:
			if !stopping.IsEnded() {
				return &refusal{exit: 1, message: "a feed task ended: " + how}
			}
		case <-stopping.Done():
			// The events in work finish and their cursors are saved before the process ends.
			for ; left > 0; left-- {
				<-ended
			}
			return nil
		}
	}
	<-stopping.Done()
	return nil
}

// gate is what the worker has prepared, as this process saw it last: both stay true once they are.
type gate struct {
	upgraded atomic.Bool
	placed   atomic.Bool
}

func (a *app) rowsUpgraded(ctx context.Context) (bool, error) {
	if !a.gate.upgraded.Load() {
		upgraded, err := esdm.Upgraded(ctx, a.db(), readModels)
		if err != nil {
			return false, err
		}
		a.gate.upgraded.Store(upgraded)
	}
	return a.gate.upgraded.Load(), nil
}

func (a *app) subscriptionsPlaced(ctx context.Context) (bool, error) {
	if !a.gate.placed.Load() {
		placed, err := a.registry.Placed(ctx)
		if err != nil {
			return false, err
		}
		a.gate.placed.Store(placed)
	}
	return a.gate.placed.Load(), nil
}

// ready tells whether the rows are upgraded and, for a command, the start positions are stored.
func (a *app) ready(ctx context.Context, command bool) (bool, error) {
	upgraded, err := a.rowsUpgraded(ctx)
	if err != nil || !upgraded || !command {
		return upgraded, err
	}
	return a.subscriptionsPlaced(ctx)
}

// started holds back what the app cannot take yet: before the rows are upgraded a query would leave some out, and a
// command taken before the subscriptions know where they start would be stored without its reactions.
func started(a *app, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health", "/health/subscriptions", "/health/ready":
			next.ServeHTTP(w, r)
			return
		}
		ready, err := a.ready(r.Context(), r.Method == http.MethodPost)
		switch {
		case err != nil:
			esdm.ReadModelError(err).WriteHTTP(w)
		case !ready:
			esdm.Starting().WriteHTTP(w)
		default:
			next.ServeHTTP(w, r)
		}
	})
}

const (
	// heartbeatDefault is where the worker writes its heartbeat, as `ops status --alive` reads it.
	heartbeatDefault = "/tmp/esdm-worker.alive"
	beatEvery        = 5 * time.Second
	// workerBeatEvery is how often the worker's beat lands in the read store, which /health of another process reads.
	workerBeatEvery = 10 * time.Second
	// standsStill is how long the worker's loop may make no turn before the worker ends itself.
	standsStill = 30 * time.Second
)

// heartbeatFile is $OPS_HEARTBEAT or the default.
func heartbeatFile() string {
	return env("OPS_HEARTBEAT", heartbeatDefault)
}

// clearHeartbeat removes a beat, also one an earlier run of the worker left, so it never vouches for this one.
func clearHeartbeat(file string) {
	if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("heartbeat not removed", "file", file, "error", err)
	}
}

// beats are the signs of life of a worker, from the boot probe on: the time in the heartbeat file and in the read store.
// Both end with stop, so `ops status --alive` fails at once when the worker does.
type beats struct {
	file string
	done chan struct{}
	once sync.Once
}

func startBeats(db *mongo.Database, file string, turn func()) *beats {
	b := &beats{file: file, done: make(chan struct{})}
	var turns atomic.Uint64
	go func() {
		for {
			// The scheduler preempts, so a turn passes what every feed passes: a feed that holds it for good stops the turns.
			turn()
			turns.Add(1)
			select {
			case <-b.done:
				return
			case <-time.After(500 * time.Millisecond):
			}
		}
	}()
	go b.watch(&turns)
	go b.every(beatEvery, func() {
		if err := os.WriteFile(file, []byte(chronoTime(time.Now())), 0o644); err != nil {
			slog.Warn("heartbeat not written", "file", file, "error", err)
		}
	})
	go b.every(workerBeatEvery, func() {
		ctx, cancel := esdm.Answered(context.Background())
		defer cancel()
		// By the clock of the read store, which all processes share.
		_, err := db.Collection(esdm.Heartbeats).UpdateOne(ctx, bson.D{{Key: "_id", Value: "worker"}},
			bson.D{{Key: "$currentDate", Value: bson.D{{Key: "at", Value: true}}}}, options.UpdateOne().SetUpsert(true))
		if err != nil {
			slog.Warn("heartbeat not stored", "error", err)
		}
	})
	return b
}

// every runs beat at once and then at each period, until the beats stop.
func (b *beats) every(period time.Duration, beat func()) {
	tick := time.NewTicker(period)
	defer tick.Stop()
	for {
		beat()
		select {
		case <-b.done:
			return
		case <-tick.C:
		}
	}
}

// watch ends a worker whose loop made no turn for standsStill. It counts its own turns, so a paused process is not
// ended for the pause.
func (b *beats) watch(turns *atomic.Uint64) {
	last, still := turns.Load(), time.Duration(0)
	for {
		select {
		case <-b.done:
			return
		case <-time.After(time.Second):
		}
		now := turns.Load()
		if now == last {
			still += time.Second
		} else {
			still = 0
		}
		last = now
		if still >= standsStill {
			slog.Error(fmt.Sprintf("the worker stood still for %d s and ends", still/time.Second), "critical", true)
			os.Exit(1)
		}
	}
}

func (b *beats) stop() {
	if b == nil {
		return
	}
	b.once.Do(func() {
		close(b.done)
		clearHeartbeat(b.file)
	})
}

func devConsole() bool {
	return os.Getenv("DEV_CONSOLE") == "true"
}
