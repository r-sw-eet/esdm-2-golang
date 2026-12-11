package emit

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/gates"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// Target is one generation target: a model in, an app on one event store out.
type Target struct {
	Name, Description string
	// Slug is the output folder below `generated/`, so several targets can share it.
	Slug string
	// Store is the folder of the store's runtime files and the event store modules.json names.
	Store, EventStore string
}

// Targets are every target of the generator.
var Targets = []Target{
	{
		Name: "golang-eventsourcingdb", Slug: "golang-esdb", Store: "eventsourcingdb", EventStore: "eventsourcingdb",
		Description: "Go app: net/http, EventSourcingDB event store (own v2 client), MongoDB read models",
	},
	{
		Name: "golang-postgres", Slug: "golang-postgres", Store: "postgres", EventStore: "postgresql",
		Description: "Go app: net/http, PostgreSQL event store (eventstore table via pgx), MongoDB read models",
	},
}

// FindTarget is the target of this name or slug.
func FindTarget(name string) (Target, error) {
	var known []string
	for _, t := range Targets {
		if t.Name == name || t.Slug == name {
			return t, nil
		}
		known = append(known, t.Name)
	}
	return Target{}, fmt.Errorf("Unknown target %q. Known targets: %s", name, strings.Join(known, ", "))
}

const usage = `usage: esdmgen generate [APP_DIR] [--target T] [--model DIR] [--out DIR] [--wiring DIR] [--skip-lint] [--strict]
       esdmgen targets [--json]`

// Main is the command line: `generate` and `targets`. It gives the exit code.
func Main(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, usage)
		return 2
	}
	switch args[0] {
	case "generate":
		request, err := parseGenerate(args[1:])
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "%v\n%s\n", err, usage)
			return 2
		}
		if err := Generate(request, stdout); err != nil {
			_, _ = fmt.Fprintf(stderr, "\n[ERROR] %v\n", err)
			return 1
		}
		return 0
	case "targets":
		if len(args) > 2 || len(args) == 2 && args[1] != "--json" {
			_, _ = fmt.Fprintln(stderr, usage)
			return 2
		}
		listTargets(len(args) == 2, stdout)
		return 0
	}
	_, _ = fmt.Fprintln(stderr, usage)
	return 2
}

func listTargets(asJSON bool, out io.Writer) {
	if asJSON {
		var list []any
		for _, t := range Targets {
			list = append(list, pure.NewObject("name", t.Name, "description", t.Description, "slug", t.Slug))
		}
		_, _ = fmt.Fprintln(out, pure.Text(list))
		return
	}
	_, _ = fmt.Fprintln(out)
	for _, t := range Targets {
		_, _ = fmt.Fprintf(out, "  %s\n      %s\n      output subdirectory: %s/\n\n", t.Name, t.Description, t.Slug)
	}
}

// Request is a `generate` as the command line asks it; folders are relative to the app folder.
type Request struct {
	AppDir                     string
	Target, Model, Out, Wiring string
	SkipLint, Strict           bool
}

func parseGenerate(args []string) (Request, error) {
	r := Request{AppDir: "."}
	positional := 0
	for i := 0; i < len(args); i++ {
		arg := args[i]
		name, value, inline := strings.Cut(arg, "=")
		text := func() (string, error) {
			if inline {
				return value, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("%s needs a value", name)
			}
			i++
			return args[i], nil
		}
		var err error
		switch name {
		case "--target", "-t":
			r.Target, err = text()
		case "--model", "-m":
			r.Model, err = text()
		case "--out", "-o":
			r.Out, err = text()
		case "--wiring", "-w":
			r.Wiring, err = text()
		case "--skip-lint":
			r.SkipLint = true
		case "--strict":
			r.Strict = true
		default:
			if strings.HasPrefix(arg, "-") || positional > 0 {
				return r, fmt.Errorf("unknown argument %q", arg)
			}
			r.AppDir = arg
			positional++
		}
		if err != nil {
			return r, err
		}
	}
	return r, nil
}

// Generate runs every check, and when none refuses, writes the app of the target. A refusal writes nothing.
func Generate(r Request, out io.Writer) error {
	// --skip-lint skips only the external esdm lint; the generator's own gates below always run.
	if !r.SkipLint {
		config, _ := model.ReadConfig(r.AppDir)
		if err := lint(filepath.Join(r.AppDir, first(r.Model, config.Model, "model")), r.Strict || config.StrictLint, out); err != nil {
			return err
		}
	}
	report := gates.Inspect(r.AppDir, gates.Request{Model: r.Model, Wiring: r.Wiring, Strict: r.Strict})
	for _, line := range report.Lines {
		_, _ = fmt.Fprintf(out, "  %s\n", line)
	}
	if report.Refused {
		return fmt.Errorf("The model breaks a rule - aborting before generation.")
	}
	name := first(r.Target, report.Config.Target)
	if name == "" {
		return fmt.Errorf("No target adapter given (set `target:` in esdmgen.yaml or pass --target).")
	}
	target, err := FindTarget(name)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "\nGenerating %q from %s\n\n", target.Name, report.ModelDir)
	options := Options{Config: report.Config.Options, BpmnSource: model.BpmnSource(r.AppDir), Wiring: report.Wiring}
	project, notes, err := Emit(report.Model, target, options)
	if err != nil {
		return err
	}
	for _, note := range notes {
		_, _ = fmt.Fprintf(out, "  note %s\n", note)
	}
	dir := filepath.Join(r.AppDir, first(r.Out, report.Config.Out, "generated"), target.Slug)
	if err := project.WriteTo(dir); err != nil {
		return fmt.Errorf("cannot write %s: %w", dir, err)
	}
	for _, path := range project.Paths() {
		_, _ = fmt.Fprintf(out, " * %s\n", path)
	}
	_, _ = fmt.Fprintf(out, "\n[OK] Wrote %d files to %s\n", len(project.Files), dir)
	return nil
}

func first(texts ...string) string {
	for _, t := range texts {
		if t != "" {
			return t
		}
	}
	return ""
}
