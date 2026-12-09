package ops_test

import (
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

// What an api that is told to stop still does, and how long compose waits for it.

// blueprint-test: R11-22.stored-commands-are-answered-on-a-stop
func TestStoredCommandsAreAnsweredOnAStop(t *testing.T) {
	inApp(t, "external-systems", "TestStoredCommandsAreAnsweredOnAStop")
}

// blueprint-test: R11-22.stop-ends-at-its-deadline
func TestStopEndsAtItsDeadline(t *testing.T) {
	inApp(t, "external-systems", "TestStopEndsAtItsDeadline")
}

// blueprint-test: R11-22.compose-waits-for-the-stop
func TestComposeWaitsForTheStop(t *testing.T) {
	for _, store := range both {
		var compose struct {
			Services map[string]struct {
				StopGracePeriod string `yaml:"stop_grace_period"`
			}
		}
		text, err := os.ReadFile(filepath.Join(generated(t, "external-systems", store), "compose.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if err := yaml.Unmarshal(text, &compose); err != nil {
			t.Fatal(err)
		}
		for _, role := range []string{"api", "worker"} {
			if got := compose.Services[role].StopGracePeriod; got != "15s" {
				t.Fatalf("%s %s: stop_grace_period %q", store, role, got)
			}
		}
	}
}
