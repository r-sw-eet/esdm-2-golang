package store_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/emit"
)

// blueprint-test: R6-5.modules-json-names-versions
func TestModulesJsonNamesVersions(t *testing.T) {
	var catalog struct{ Blueprint string }
	if text, err := os.ReadFile(filepath.Join(repo, "..", "esdm-extensions", "blueprint", "tests.json")); err == nil {
		if err := json.Unmarshal(text, &catalog); err != nil {
			t.Fatal(err)
		}
	}
	semver := regexp.MustCompile(`^\d+\.\d+\.\d+$`)
	minor := func(v string) string { return v[:strings.LastIndex(v, ".")] }
	for _, store := range both {
		var modules struct{ GeneratorVersion, Blueprint string }
		readJSON(t, filepath.Join(generated(t, "todo", store), "modules.json"), &modules)
		if modules.GeneratorVersion != emit.Version || modules.Blueprint != emit.Blueprint {
			t.Fatalf("%s: %+v", store, modules)
		}
		if !semver.MatchString(modules.GeneratorVersion) || !semver.MatchString(modules.Blueprint) ||
			minor(modules.GeneratorVersion) != minor(modules.Blueprint) || catalog.Blueprint != "" && minor(catalog.Blueprint) != minor(modules.Blueprint) {
			t.Fatalf("%s: %+v against the catalog %s", store, modules, catalog.Blueprint)
		}
	}
}

func readJSON(t *testing.T, file string, into any) {
	t.Helper()
	text, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(text, into); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
}
