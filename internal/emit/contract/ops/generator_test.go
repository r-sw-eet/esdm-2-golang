package ops_test

import (
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// What the generator gives for every example model, on both targets.

func examples(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join("..", "..", "..", "..", "examples"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	return names
}

// generatedIn copies the example without its generated apps and generates it in a process of its own.
func generatedIn(t *testing.T, example, store string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), example)
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("..", "..", "..", "..", "examples", example))); err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(filepath.Join(dir, "generated"))
	run := exec.Command(os.Args[0])
	run.Env = append(os.Environ(), "ESDM_OPS_GENERATE="+dir+"|"+targets[store][0])
	if text, err := run.CombinedOutput(); err != nil {
		t.Fatalf("generate %s on %s: %v\n%s", example, store, err, text)
	}
	return filepath.Join(dir, "generated", targets[store][1])
}

func filesOf(t *testing.T, root string) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		text, err := os.ReadFile(path)
		files[strings.TrimPrefix(path, root)] = text
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// blueprint-test: P1001-5.generation-is-deterministic
func TestGenerationIsDeterministic(t *testing.T) {
	for _, example := range examples(t) {
		for _, store := range both {
			first, second := filesOf(t, generatedIn(t, example, store)), filesOf(t, generatedIn(t, example, store))
			if _, ok := first["/modules.json"]; !ok {
				t.Fatalf("%s on %s: no modules.json", example, store)
			}
			for name, text := range first {
				if !bytes.Equal(text, second[name]) {
					t.Fatalf("%s on %s: %s differs", example, store, name)
				}
			}
			if len(first) != len(second) {
				t.Fatalf("%s on %s: %d and %d files", example, store, len(first), len(second))
			}
		}
	}
}

// blueprint-test: P1001-5.model-scenarios-hold
func TestModelScenariosHold(t *testing.T) {
	for _, example := range examples(t) {
		features, _ := filepath.Glob(filepath.Join("..", "..", "..", "..", "examples", example, "model", "*.feature.esdm.yaml"))
		for _, store := range both {
			app := generatedIn(t, example, store)
			var packages []string
			for name := range filesOf(t, app) {
				if dir := filepath.Dir(name); strings.HasSuffix(name, "_test.go") && dir != "/esdm" && !slices.Contains(packages, "."+dir) {
					packages = append(packages, "."+dir)
				}
			}
			if len(packages) == 0 && len(features) > 0 {
				t.Fatalf("%s on %s: no emitted test of its %d features", example, store, len(features))
			}
			if len(packages) == 0 {
				continue
			}
			text, err := goCommand(app, append([]string{"test", "-count=1"}, packages...)...).CombinedOutput()
			if err != nil {
				t.Fatalf("%s on %s: %v\n%s", example, store, err, text)
			}
			t.Logf("%s on %s: %s", example, store, strings.Join(strings.Fields(string(text)), " "))
		}
	}
}
