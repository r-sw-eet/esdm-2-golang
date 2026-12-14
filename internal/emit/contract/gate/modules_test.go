package gate_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/emit"
	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"
)

func repo(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("no source path")
	}
	return filepath.Join(filepath.Dir(file), "..", "..", "..", "..")
}

// blueprint-test: P1001-5.modules-json-passes-the-check
func TestModulesJsonPassesTheCheck(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3")
	}
	root := repo(t)
	checker := filepath.Join(vectors.Spec(t), "conformance", "modules.py")
	examples, err := os.ReadDir(filepath.Join(root, "examples"))
	if err != nil {
		t.Fatal(err)
	}
	for _, example := range examples {
		appDir := filepath.Join(root, "examples", example.Name())
		config, _ := model.ReadConfig(appDir)
		modelDir := filepath.Join(appDir, "model")
		if config.Model != "" {
			modelDir = filepath.Join(appDir, config.Model)
		}
		for _, target := range []string{"golang-eventsourcingdb", "golang-postgres"} {
			out := t.TempDir()
			rel, err := filepath.Rel(appDir, out)
			if err != nil {
				t.Fatal(err)
			}
			var log bytes.Buffer
			if code := emit.Main([]string{"generate", appDir, "--target", target, "--out", rel, "--skip-lint"}, &log, &log); code != 0 {
				t.Fatalf("%s %s: generate exited %d:\n%s", example.Name(), target, code, log.String())
			}
			found, _ := emit.FindTarget(target)
			check := exec.Command("python3", checker, "check", filepath.Join(out, found.Slug), "--mode", "enforce", "--model", modelDir)
			if said, err := check.CombinedOutput(); err != nil {
				t.Errorf("%s %s: %v\n%s", example.Name(), target, err, said)
			}
		}
	}
}
