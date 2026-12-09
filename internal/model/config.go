package model

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// Config is the `esdmgen.yaml` of an app folder; without the file everything has its default.
type Config struct {
	Target, Model, Out, Wiring string
	StrictLint                 bool
	Options                    *pure.Object
}

// knownKeys are every key the family knows, with the keys below it; an option of another generator is not unknown.
var knownKeys = []struct {
	path []string
	keys []string
}{
	{nil, []string{"target", "model", "out", "wiring", "lint", "options"}},
	{[]string{"lint"}, []string{"strict"}},
	{[]string{"options"}, []string{"appName", "source", "namespace", "basePackage", "rules", "reactions"}},
	{[]string{"options", "rules"}, []string{"lang"}},
}

// ReadConfig reads `esdmgen.yaml`; a file that is no mapping is an error, and a key nothing reads is a warning.
func ReadConfig(appDir string) (Config, Findings) {
	var findings Findings
	empty := Config{Options: pure.NewObject()}
	source, err := os.ReadFile(filepath.Join(appDir, "esdmgen.yaml"))
	if errors.Is(err, os.ErrNotExist) {
		return empty, findings
	}
	var raw *pure.Object
	if err == nil {
		var documents []*pure.Object
		if documents, err = ParseMappings(string(source), "esdmgen.yaml"); err == nil {
			raw = pure.NewObject()
			if len(documents) > 0 {
				raw = documents[0]
			}
		}
	} else {
		err = fmt.Errorf("esdmgen.yaml: %w", err)
	}
	if err != nil {
		findings.Errors = append(findings.Errors, "core: "+err.Error())
		return empty, findings
	}
	for _, entry := range knownKeys {
		var value any = raw
		for _, step := range entry.path {
			value = Record(value).At(step)
		}
		if value == nil {
			continue
		}
		path := strings.Join(entry.path, ".")
		object, ok := value.(*pure.Object)
		if !ok {
			findings.Errors = append(findings.Errors, fmt.Sprintf("core: esdmgen.yaml: `%s` is not a mapping", path))
			return empty, findings
		}
		for _, key := range object.Keys() {
			if contains(entry.keys, key) {
				continue
			}
			if path != "" {
				key = path + "." + key
			}
			findings.Warnings = append(findings.Warnings, fmt.Sprintf("core: esdmgen.yaml: nothing reads the key `%s`", key))
		}
	}
	text := func(key string) string {
		s, _ := raw.At(key).(string)
		return s
	}
	config := Config{Target: text("target"), Model: text("model"), Out: text("out"), Wiring: text("wiring"), Options: Record(raw.At("options"))}
	config.StrictLint = Record(raw.At("lint")).At("strict") == true
	return config, findings
}

// ModelOptions are the options that change how the documents are read.
func (c Config) ModelOptions() Options {
	return Options{Lang: Record(c.Options.At("rules")).At("lang"), Reactions: Record(c.Options.At("reactions"))}
}

// BpmnSource is the first `authoring/*.bpmn` by name, so a console's Author tab can load it.
func BpmnSource(appDir string) string {
	entries, err := os.ReadDir(filepath.Join(appDir, "authoring"))
	if err != nil {
		return ""
	}
	var files []string
	for _, e := range entries {
		if e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".bpmn") {
			files = append(files, e.Name())
		}
	}
	if len(files) == 0 {
		return ""
	}
	sort.Strings(files)
	text, err := os.ReadFile(filepath.Join(appDir, "authoring", files[0]))
	if err != nil {
		return ""
	}
	return string(text)
}
