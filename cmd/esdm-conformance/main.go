// Command esdm-conformance is the C4 runner of the Go targets: it boots a generated app, replays a scenario of
// ../esdm-extensions/conformance and compares the answers with the golden file and the registry.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/r-sw-eet/esdm-2-golang/internal/conformance"
	"github.com/r-sw-eet/esdm-2-golang/internal/emit"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stderr))
}

func run(args []string, stderr io.Writer) int {
	flags := flag.NewFlagSet("esdm-conformance", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "usage: esdm-conformance [flags] <scenario> [scenario ...]")
		flags.PrintDefaults()
	}
	appDir := flags.String("app-dir", "", "run against an app generated already (a folder holding compose.yaml); one scenario only")
	baseURL := flags.String("base-url", "", "run against an app running already, e.g. http://127.0.0.1:8080; one scenario only")
	extensions := flags.String("extensions", defaultExtensions(), "the esdm-extensions checkout")
	workDir := flags.String("work-dir", filepath.Join(os.TempDir(), "esdm-golang-c4"), "where run folders go")
	registry := flags.String("registry", "", "a registry file in place of conformance/registry.yaml")
	port := flags.Int("port", conformance.BasePort, "first host port for the api; scenario N gets port + N")
	target := flags.String("target", "golang-esdb", "the target name of the scenarios' `targets:` and the registry (golang-esdb, golang-postgres)")
	keep := flags.Bool("keep", false, "leave the stack running after the run")
	force := flags.Bool("force", false, "run even when the scenario's `targets:` does not list the target")
	record := flags.Bool("record", false, "only write the normalized observations to the run folder, do not compare")
	// Flags may follow the scenarios, as in the runner contract's `esdm-conformance <app> --app-dir DIR`.
	var apps []string
	for {
		if err := flags.Parse(args); err != nil {
			return 2
		}
		args = flags.Args()
		if len(args) == 0 {
			break
		}
		apps = append(apps, args[0])
		args = args[1:]
	}
	if len(apps) == 0 {
		flags.Usage()
		return 2
	}
	if (*appDir != "" || *baseURL != "") && len(apps) != 1 {
		_, _ = fmt.Fprintln(stderr, "[ERROR] --app-dir and --base-url hold one app, so name exactly one scenario")
		return 2
	}
	if _, err := emit.FindTarget(*target); err != nil {
		_, _ = fmt.Fprintf(stderr, "[ERROR] %v\n", err)
		return 2
	}
	opts := conformance.NewOptions(*extensions, *workDir, *target)
	opts.AppDir, opts.BaseURL, opts.Registry = *appDir, *baseURL, *registry
	opts.Port, opts.Keep, opts.Force, opts.Record = *port, *keep, *force, *record
	opts.Generate = generate
	return conformance.RunAll(apps, opts)
}

// generate writes the app of a target into outDir/<slug> with the generator of this repo.
func generate(target, modelDir, wiringDir, outDir string) (string, error) {
	t, err := emit.FindTarget(target)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", err
	}
	// The generator reads folders relative to the app folder; the model's parent holds its authoring diagram.
	appDir := filepath.Dir(modelDir)
	rel := func(path string) (string, error) { return filepath.Rel(appDir, path) }
	modelRel, err := rel(modelDir)
	if err != nil {
		return "", err
	}
	outRel, err := rel(outDir)
	if err != nil {
		return "", err
	}
	args := []string{"generate", appDir, "--target", t.Name, "--model", modelRel, "--out", outRel}
	if wiringDir != "" {
		wiringRel, err := rel(wiringDir)
		if err != nil {
			return "", err
		}
		args = append(args, "--wiring", wiringRel)
	}
	var log bytes.Buffer
	if code := emit.Main(args, &log, &log); code != 0 {
		return "", fmt.Errorf("esdmgen exited %d:\n%s", code, log.String())
	}
	if err := os.WriteFile(filepath.Join(outDir, "generate.log"), log.Bytes(), 0o644); err != nil {
		return "", err
	}
	return filepath.Join(outDir, t.Slug), nil
}

// repoRoot is this repository, as built.
func repoRoot() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return "."
	}
	return filepath.Dir(filepath.Dir(filepath.Dir(file)))
}

// defaultExtensions is $ESDM_EXTENSIONS, else the spec copy pinned by scripts/spec-pin.sh next to this repository.
func defaultExtensions() string {
	if dir := os.Getenv("ESDM_EXTENSIONS"); dir != "" {
		return dir
	}
	return filepath.Join(filepath.Dir(repoRoot()), "esdm-extensions-pin", "v0.3.1", "esdm-extensions")
}
