package emit_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The process core of the apps is internal/process as it is, on the esdm package of the app instead of pure.
func TestProcessCoreOfTheAppsIsTheProvenOne(t *testing.T) {
	pure := regexp.MustCompile(`\bpure\.`)
	for from, to := range map[string]string{"process.go": "process.go.txt", "guard.go": "process_guard.go.txt"} {
		proven, err := os.ReadFile(filepath.Join("..", "process", from))
		if err != nil {
			t.Fatal(err)
		}
		copied, err := os.ReadFile(filepath.Join("..", "..", "runtime", "reaction", "process", to))
		if err != nil {
			t.Fatal(err)
		}
		want := strings.ReplaceAll(string(proven), `"github.com/r-sw-eet/esdm-2-golang/internal/pure"`, `"__MODULE__/esdm"`)
		want = strings.NewReplacer("pure.OutboxID", "esdm.OutboxId", "pure.MintedID", "esdm.MintedId").Replace(want)
		want = pure.ReplaceAllString(want, "esdm.")
		if want != string(copied) {
			t.Errorf("runtime/reaction/process/%s is no longer internal/process/%s on the app's esdm", to, from)
		}
	}
}
