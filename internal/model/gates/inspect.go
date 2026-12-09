package gates

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/r-sw-eet/esdm-2-golang/internal/model"
)

// Report is what generate says before it writes anything: one line per finding, `error <code>: ...` or
// `warning <code>: ...`, and whether it stops.
type Report struct {
	Lines   []string
	Refused bool
	Config  model.Config
	Model   *model.Model
	Wiring  *Wiring
	// ModelDir and WiringDir are the folders that were read; WiringDir is "" without wiring files.
	ModelDir, WiringDir string
}

// report adds every finding; with strict a warning is an error. It tells whether the run stops.
func (r *Report) report(found model.Findings, strict bool) bool {
	warnings, errors := found.Warnings, found.Errors
	if strict {
		warnings, errors = nil, append(append([]string{}, found.Errors...), found.Warnings...)
	}
	for _, w := range warnings {
		r.Lines = append(r.Lines, "warning "+w)
	}
	for _, e := range errors {
		r.Lines = append(r.Lines, "error "+e)
	}
	r.Refused = len(errors) > 0
	return r.Refused
}

// Request is what the command line adds to the config: folders relative to the app folder, and --strict.
type Request struct {
	Model, Wiring string
	Strict        bool
}

// Inspect runs every check of generate on an app folder: its config, the model and its wiring, and the gates.
func Inspect(appDir string, request Request) *Report {
	r := &Report{}
	config, found := model.ReadConfig(appDir)
	r.Config = config
	strict := request.Strict || config.StrictLint
	if r.report(found, strict) {
		return r
	}
	modelPath := first(request.Model, config.Model, "model")
	r.ModelDir = filepath.Join(appDir, modelPath)
	if wiring := first(request.Wiring, config.Wiring); wiring != "" {
		r.WiringDir = filepath.Join(appDir, wiring)
	} else {
		r.WiringDir = WiringDir(r.ModelDir)
	}
	if err := r.read(config); err != nil {
		r.report(model.Findings{Errors: []string{"core: " + err.Error()}}, strict)
		r.Refused = true
		return r
	}
	r.report(Check(r.Model, r.Wiring), strict)
	return r
}

func (r *Report) read(config model.Config) error {
	documents, err := model.LoadDirectory(r.ModelDir)
	if err != nil {
		return err
	}
	if r.Model, err = model.CreateModel(documents, config.ModelOptions()); err != nil {
		return err
	}
	if r.WiringDir != "" {
		if info, err := os.Stat(r.WiringDir); err != nil || !info.IsDir() {
			return fmt.Errorf(`the wiring folder "%s" does not exist`, r.WiringDir)
		}
	}
	r.Wiring, err = LoadWiring(r.WiringDir)
	return err
}

func first(texts ...string) string {
	for _, t := range texts {
		if t != "" {
			return t
		}
	}
	return ""
}
