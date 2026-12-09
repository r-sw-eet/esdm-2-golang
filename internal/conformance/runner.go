package conformance

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// BasePort is the first host port of this generator's slice of the family's port budget (1816x).
const BasePort = 18160

// Generate writes the app of a target for a model (and its wiring folder, "" for none) and gives the app folder.
type Generate func(target, modelDir, wiringDir, outDir string) (string, error)

// Options steer one run.
type Options struct {
	// ExtensionsDir is the esdm-extensions checkout; its parent is the folder a scenario's `model:` is relative to.
	ExtensionsDir, WorkDir, Target string
	// AppDir is an app generated already; empty generates one with Generate.
	AppDir   string
	Generate Generate
	// BaseURL is an app running already; no stack is booted then.
	BaseURL string
	// Registry replaces conformance/registry.yaml when set.
	Registry                  string
	Port                      int
	Keep, Force, Record       bool
	BootTimeout, Converge     time.Duration
	PollTimeout, PollInterval time.Duration
}

// NewOptions are the defaults of the runner contract.
func NewOptions(extensionsDir, workDir, target string) Options {
	return Options{ExtensionsDir: extensionsDir, WorkDir: workDir, Target: target, Port: BasePort,
		BootTimeout: 300 * time.Second, Converge: 90 * time.Second, PollTimeout: 45 * time.Second, PollInterval: time.Second}
}

// Outcome is what a run of one scenario came to.
type Outcome struct {
	Skipped      string
	Observations string
	Report       *Report
}

// Passed is a skip, a recording, or a comparison without a failure.
func (o *Outcome) Passed() bool { return o.Report == nil || o.Report.Passed() }

// RunAll runs each scenario in turn, scenario N on port + N, and gives the exit code.
func RunAll(apps []string, opts Options) int {
	code := 0
	for i, app := range apps {
		one := opts
		one.Port = opts.Port + i
		outcome, err := RunApp(app, one)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[ERROR] %s [%s]: %v\n", app, opts.Target, err)
			code = 1
			continue
		}
		if !outcome.Passed() {
			code = 1
		}
	}
	return code
}

// RunApp is the runner contract of conformance/README.md for one scenario.
func RunApp(app string, opts Options) (*Outcome, error) {
	conformance := filepath.Join(opts.ExtensionsDir, "conformance")
	raw, err := LoadYAML(filepath.Join(conformance, "scenarios", app+".yaml"))
	if err != nil {
		return nil, fmt.Errorf("no scenario %s: %w", app, err)
	}
	scenario, _ := raw.(*pure.Object)
	targets, _ := scenario.At("targets").([]any)
	if !slices.Contains(targets, any(opts.Target)) {
		if !opts.Force {
			reason := fmt.Sprintf("scenario %q does not list target %q", app, opts.Target)
			fmt.Println("skip: " + reason)
			return &Outcome{Skipped: reason}, nil
		}
		fmt.Printf("note: scenario %q does not list target %q; running it anyway (--force)\n", app, opts.Target)
	}
	var golden Observations
	if !opts.Record {
		if golden, err = LoadObservations(filepath.Join(conformance, "golden", app+".observations.json")); err != nil {
			return nil, fmt.Errorf("no golden answers (use --record to just observe): %w", err)
		}
	}
	registryPath := opts.Registry
	if registryPath == "" {
		registryPath = filepath.Join(conformance, "registry.yaml")
	}
	registry, err := LoadRegistry(registryPath)
	if err != nil {
		return nil, err
	}

	runID := fmt.Sprintf("%d-%d", time.Now().Unix(), os.Getpid())
	runDir := filepath.Join(opts.WorkDir, app+"-"+runID)
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		return nil, err
	}
	extensions, err := filepath.Abs(opts.ExtensionsDir)
	if err != nil {
		return nil, err
	}
	workspace := filepath.Dir(extensions)
	modelPath, ok := scenario.At("model").(string)
	if !ok {
		return nil, errors.New("the scenario has no `model:`")
	}
	modelDir := filepath.Join(workspace, modelPath)
	if info, err := os.Stat(modelDir); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("canonical model not found: %s", modelDir)
	}
	wiringDir := ""
	if w, ok := scenario.At("wiring").(string); ok {
		wiringDir = filepath.Join(workspace, w)
	}

	var mock *Mock
	var env [][2]string
	if wiringDir != "" {
		wiring, err := LoadWiring(wiringDir)
		if err != nil {
			return nil, err
		}
		// The mock sits at the end of the target's port slice, clear of the apps of one run.
		port := opts.Port + 9
		if mock, err = StartMock(port, wiring); err != nil {
			return nil, err
		}
		defer mock.Close()
		fmt.Printf("  mock   outbound systems on port %d\n", port)
		env = wiring.Environment(fmt.Sprintf("http://host.docker.internal:%d", port))
	}

	fmt.Printf("\nC4 %s [%s] on port %d\n", app, opts.Target, opts.Port)
	base := opts.BaseURL
	if base == "" {
		stack, err := boot(app, runID, runDir, modelDir, wiringDir, env, opts)
		if stack != nil {
			defer stack.Down()
		}
		if err != nil {
			return nil, err
		}
		base = fmt.Sprintf("http://127.0.0.1:%d", opts.Port)
	}
	client := NewClient(base)
	if !waitReady(client, opts.BootTimeout) {
		return nil, fmt.Errorf("api did not take queries and commands within %s", opts.BootTimeout)
	}
	steps, _ := scenario.At("steps").([]any)
	fmt.Printf("  ready, running %d steps\n", len(steps))

	captures := &Captures{}
	stepRecords, err := runSteps(client, steps, captures, opts)
	if err != nil {
		return nil, err
	}
	points, _ := scenario.At("checkpoints").([]any)
	var checkpoints []Record
	misses := 0
	if slices.ContainsFunc(points, func(p any) bool { o, _ := p.(*pure.Object); return o.Has("post") }) {
		if checkpoints, misses, err = sequential(client, points, captures, opts, mock); err != nil {
			return nil, err
		}
	} else {
		var settled bool
		checkpoints, settled, err = converge(func() ([]Record, error) { return readCheckpoints(client, points, captures, mock) }, opts)
		if err != nil {
			return nil, err
		}
		if !settled {
			fmt.Printf("  WARN checkpoints did not stabilize within %s\n", opts.Converge)
		}
	}
	raw0 := Observations{Steps: stepRecords, Checkpoints: checkpoints}
	observations := raw0.Normalized(captures, SortedQueries(modelDir))
	dump := filepath.Join(runDir, "observations.json")
	if err := os.WriteFile(dump, []byte(observations.Pretty()), 0o644); err != nil {
		return nil, err
	}
	if opts.Record {
		fmt.Printf("[RECORDED] %s [%s]: %s\n", app, opts.Target, dump)
		return &Outcome{Observations: dump}, nil
	}
	report := &Report{Comparison: Compare(observations.Records(), golden.Records(), registry, opts.Target), Misses: misses}
	fmt.Print(report.Render())
	fmt.Println(report.Summary(app, opts.Target))
	fmt.Printf("  observations  %s\n", dump)
	return &Outcome{Observations: dump, Report: report}, nil
}

var unsafeName = regexp.MustCompile(`[^a-z0-9_-]`)

// boot generates the app when none is given and starts its compose stack with the runner's overlay.
func boot(app, runID, runDir, modelDir, wiringDir string, env [][2]string, opts Options) (*Stack, error) {
	appDir := opts.AppDir
	if appDir == "" {
		if opts.Generate == nil {
			return nil, errors.New("no app: pass an app folder or a generator")
		}
		fmt.Printf("  model  %s\n", modelDir)
		dir, err := opts.Generate(opts.Target, modelDir, wiringDir, filepath.Join(runDir, "app"))
		if err != nil {
			return nil, fmt.Errorf("generation failed: %w", err)
		}
		appDir = dir
	}
	appDir, err := filepath.Abs(appDir)
	if err != nil {
		return nil, err
	}
	files, override := ComposeFiles(appDir)
	if len(files) == 0 || override && len(files) == 1 {
		return nil, fmt.Errorf("no compose.yaml in %s", appDir)
	}
	compose, err := LoadYAML(files[0])
	if err != nil {
		return nil, err
	}
	text, err := OverrideYAML(compose, opts.Port, env, !override)
	if err != nil {
		return nil, err
	}
	overlay := filepath.Join(runDir, "compose.c4.yaml")
	if err := os.WriteFile(overlay, []byte(text), 0o644); err != nil {
		return nil, err
	}
	files = append(files, overlay)
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", opts.Port))
	if err != nil {
		return nil, fmt.Errorf("host port %d is taken; pass another --port", opts.Port)
	}
	_ = listener.Close()
	project := unsafeName.ReplaceAllString(strings.ToLower(fmt.Sprintf("c4-%s-%s-%s", opts.Target, app, runID)), "-")
	fmt.Printf("  app    %s\n  run    %s\n", appDir, runDir)
	stack := &Stack{Project: project, AppDir: appDir, Files: files, Log: filepath.Join(runDir, "compose.log"), Keep: opts.Keep}
	fmt.Printf("  booting compose project %s (build output in compose.log)\n", project)
	if err := stack.Up(); err != nil {
		return stack, err
	}
	return stack, nil
}

// SortedQueries are the queries of a model that declare a `sort` parameter (0008 section 7).
func SortedQueries(modelDir string) []string {
	var out []string
	_ = filepath.WalkDir(modelDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !(strings.HasSuffix(path, ".yaml") || strings.HasSuffix(path, ".yml")) {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		docs, _ := model.ParseDocuments(string(raw))
		for _, doc := range docs {
			o, _ := doc.(*pure.Object)
			if o.At("kind") != "query" {
				continue
			}
			parameters, _ := o.At("parameters").(*pure.Object)
			properties, _ := parameters.At("properties").(*pure.Object)
			if name, ok := o.At("name").(string); ok && properties.Has("sort") {
				out = append(out, name)
			}
		}
		return nil
	})
	return out
}

func waitReady(client *Client, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if reply, err := client.Get("health/ready"); err == nil && reply.Status == 200 {
			return true
		}
		time.Sleep(2 * time.Second)
	}
	return false
}

func text(node *pure.Object, key string) (string, bool) {
	s, ok := node.At(key).(string)
	return s, ok
}

// resolveValue puts the captures into every string of a value.
func resolveValue(value any, captures *Captures) any {
	switch v := value.(type) {
	case string:
		return captures.Resolve(v)
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = resolveValue(item, captures)
		}
		return out
	case *pure.Object:
		out := pure.NewObject()
		for _, key := range v.Keys() {
			out.Set(key, resolveValue(v.At(key), captures))
		}
		return out
	}
	return value
}

func runSteps(client *Client, steps []any, captures *Captures, opts Options) ([]Record, error) {
	var records []Record
	for _, raw := range steps {
		step, _ := raw.(*pure.Object)
		name, ok := text(step, "name")
		if !ok {
			return nil, errors.New("a step has no `name`")
		}
		var endpoint string
		var reply Reply
		var err error
		if path, ok := text(step, "post"); ok {
			var body any
			if b, ok := step.Get("body"); ok {
				body = resolveValue(b, captures)
			}
			endpoint = "POST " + path
			reply, err = client.Post(captures.Resolve(path), body)
		} else if path, ok := text(step, "get"); ok {
			endpoint = "GET " + path
			reply, err = getStep(client, step, captures.Resolve(path), opts)
		} else {
			return nil, fmt.Errorf("step %q has neither `post` nor `get`", name)
		}
		if err != nil {
			return nil, err
		}
		Capture(step, reply.Body, captures)
		records = append(records, Record{Kind: Step, Name: name, Endpoint: endpoint, Status: pure.Number(reply.Status), Body: reply.Body})
	}
	return records, nil
}

func number(node *pure.Object, key string) (int64, bool) {
	n, ok := node.At(key).(interface{ Int64() (int64, error) })
	if !ok {
		return 0, false
	}
	v, err := n.Int64()
	return v, err == nil
}

// getStep is a GET step; with `poll: true` it re-reads until the list has what the step waits for, or time runs out.
func getStep(client *Client, step *pure.Object, path string, opts Options) (Reply, error) {
	poll := step.At("poll") == true
	timeout := opts.PollTimeout
	if s, ok := number(step, "poll_timeout"); ok {
		timeout = time.Duration(s) * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		reply, err := client.Get(path)
		if err != nil || !poll || hasRows(step, reply.Body) || !time.Now().Before(deadline) {
			return reply, err
		}
		time.Sleep(opts.PollInterval)
	}
}

// rowList is the rows of a list body, or of the `items` of a `{ items, total }` answer (0008).
func rowList(body any) []any {
	if list, ok := body.([]any); ok {
		return list
	}
	if o, ok := body.(*pure.Object); ok {
		if list, ok := o.At("items").([]any); ok {
			return list
		}
	}
	return nil
}

// hasRows is `min_rows` rows, and one of them with all values of `row_has`.
func hasRows(step *pure.Object, body any) bool {
	list := rowList(body)
	least, ok := number(step, "min_rows")
	if !ok {
		least = 1
	}
	if int64(len(list)) < least {
		return false
	}
	wanted, ok := step.At("row_has").(*pure.Object)
	if !ok {
		return true
	}
	return slices.ContainsFunc(list, func(raw any) bool {
		row, _ := raw.(*pure.Object)
		for _, key := range wanted.Keys() {
			if Canonical(row.At(key)) != Canonical(wanted.At(key)) {
				return false
			}
		}
		return true
	})
}

// Equal reads end the wait; an empty list has to stay empty longer, since its row may still be on the way.
const (
	repeats           = 2
	repeatsWhileEmpty = 10
)

func isEmptyList(body any) bool {
	if list, ok := body.([]any); ok {
		return len(list) == 0
	}
	if o, ok := body.(*pure.Object); ok {
		if list, ok := o.At("items").([]any); ok {
			return len(list) == 0
		}
	}
	return false
}

// converge reads all checkpoints as one snapshot until they settle; false when the time ran out first.
func converge(read func() ([]Record, error), opts Options) ([]Record, bool, error) {
	deadline := time.Now().Add(opts.Converge)
	last, same := "", 0
	for {
		records, err := read()
		if err != nil {
			return nil, false, err
		}
		var b strings.Builder
		enough := repeats
		for _, r := range records {
			b.WriteString(Canonical(r.Status) + Canonical(r.Body) + "\n")
			if isEmptyList(r.Body) {
				enough = repeatsWhileEmpty
			}
		}
		if now := b.String(); now == last {
			same++
		} else {
			last, same = now, 0
		}
		if same >= enough || !time.Now().Before(deadline) {
			return records, same >= enough, nil
		}
		time.Sleep(opts.PollInterval)
	}
}

func readCheckpoints(client *Client, points []any, captures *Captures, mock *Mock) ([]Record, error) {
	var out []Record
	for _, raw := range points {
		cp, _ := raw.(*pure.Object)
		r, err := readCheckpoint(client, cp, captures, mock)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// readCheckpoint is one GET checkpoint; `mock/...` paths are answered by the harness's own mock.
func readCheckpoint(client *Client, cp *pure.Object, captures *Captures, mock *Mock) (Record, error) {
	name, ok := text(cp, "name")
	if !ok {
		return Record{}, errors.New("a checkpoint has no `name`")
	}
	path, ok := text(cp, "get")
	if !ok {
		return Record{}, fmt.Errorf("checkpoint %q has neither `get` nor `post`", name)
	}
	var reply Reply
	if mock != nil && strings.HasPrefix(path, "mock/") {
		reply = Reply{Status: 200, Body: mock.Read(path)}
	} else {
		var err error
		if reply, err = client.Get(captures.Resolve(path)); err != nil {
			return Record{}, err
		}
	}
	return Record{Kind: Checkpoint, Name: name, Endpoint: "GET " + path, Status: pure.Number(reply.Status), Body: reply.Body}, nil
}

// sequential runs checkpoints that write (a webhook `post`) once each, in order. A read waits until its own
// expectation holds, or else until two reads agree.
func sequential(client *Client, points []any, captures *Captures, opts Options, mock *Mock) ([]Record, int, error) {
	var records []Record
	misses := 0
	for _, raw := range points {
		cp, _ := raw.(*pure.Object)
		name, ok := text(cp, "name")
		if !ok {
			return nil, 0, errors.New("a checkpoint has no `name`")
		}
		var record Record
		if path, ok := text(cp, "post"); ok {
			body := resolveValue(cp.At("body"), captures)
			payload := ""
			if body != nil {
				payload = pure.Text(body)
			}
			headers := map[string]string{}
			if cp.At("signed") == true {
				var wiring *Wiring
				if mock != nil {
					wiring = mock.Wiring
				}
				headers[wiring.SignatureHeader(path)] = Sign([]byte(payload))
			}
			reply, err := client.PostRaw(captures.Resolve(path), payload, headers)
			if err != nil {
				return nil, 0, err
			}
			record = Record{Kind: Checkpoint, Name: name, Endpoint: "POST " + path, Status: pure.Number(reply.Status), Body: reply.Body}
		} else {
			first, err := readCheckpoint(client, cp, captures, mock)
			if err != nil {
				return nil, 0, err
			}
			if _, has := Expectation(cp, first); !has {
				settled, _, err := converge(func() ([]Record, error) {
					r, err := readCheckpoint(client, cp, captures, mock)
					return []Record{r}, err
				}, opts)
				if err != nil {
					return nil, 0, err
				}
				record = settled[0]
			} else {
				deadline := time.Now().Add(opts.Converge)
				for {
					if record, err = readCheckpoint(client, cp, captures, mock); err != nil {
						return nil, 0, err
					}
					if held, _ := Expectation(cp, record); held || !time.Now().Before(deadline) {
						break
					}
					time.Sleep(opts.PollInterval)
				}
			}
		}
		if held, has := Expectation(cp, record); has && !held {
			misses++
			fmt.Printf("  MISS checkpoint %s: the scenario expects %s\n", name, expectedText(cp))
		}
		records = append(records, record)
	}
	return records, misses, nil
}

func expectedText(cp *pure.Object) string {
	var parts []string
	for _, key := range []string{"expect", "contains", "count"} {
		if v, ok := cp.Get(key); ok {
			parts = append(parts, key+" "+pure.Text(v))
		}
	}
	return strings.Join(parts, ", ")
}

// Expectation is whether a checkpoint's record holds the scenario's own expectation (`expect`, `contains`, `count`),
// and whether there is one.
func Expectation(cp *pure.Object, record Record) (held, has bool) {
	if expect, ok := cp.Get("expect"); ok {
		switch e := expect.(type) {
		case *pure.Object:
			body, _ := record.Body.(*pure.Object)
			for _, key := range e.Keys() {
				value, present := body.Get(key)
				if !present || Canonical(value) != Canonical(e.At(key)) {
					return false, true
				}
			}
			return true, true
		case interface{ Int64() (int64, error) }:
			return Canonical(record.Status) == Canonical(expect), true
		default:
			return Canonical(record.Body) == Canonical(expect), true
		}
	}
	if needle, ok := cp.At("contains").(string); ok {
		return strings.Contains(Canonical(record.Body), needle), true
	}
	if count, ok := number(cp, "count"); ok {
		return int64(len(rowList(record.Body))) == count, true
	}
	return false, false
}
