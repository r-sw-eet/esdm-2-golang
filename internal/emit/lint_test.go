package emit_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The test needs the upstream CLI: scripts/fetch-esdm.sh puts it at tools/esdm.
func needEsdm(t *testing.T) {
	t.Helper()
	if os.Getenv("ESDM_BIN") != "" {
		return
	}
	if _, err := os.Stat(filepath.Join("..", "..", "tools", "esdm")); err != nil {
		t.Skip("needs the esdm CLI: scripts/fetch-esdm.sh")
	}
}

// blueprint-test: S3-generator.external-lint-refusal-writes-nothing
func TestExternalLintRefusalWritesNothing(t *testing.T) {
	needEsdm(t)
	dir := todoCopy(t, "kind: bounded-context\n", "kind: bounded-contexts\n")
	for _, target := range []string{"golang-eventsourcingdb", "golang-postgres"} {
		run := generate(t, dir, target)
		said := strings.Join(run.lines, "\n")
		if run.code != 1 || run.written {
			t.Fatalf("%s: exit %d, written %t\n%s", target, run.code, run.written, said)
		}
		if !strings.Contains(said, "value must be one of") || !strings.Contains(said, "todo.esdm.yaml") {
			t.Fatalf("%s: not the text of the lint:\n%s", target, said)
		}
	}
	if run := generate(t, dir, "golang-eventsourcingdb", "--skip-lint"); strings.Contains(strings.Join(run.lines, "\n"), "Linting model in") {
		t.Fatalf("--skip-lint still linted:\n%s", strings.Join(run.lines, "\n"))
	}
}

// The examples pass the lint, so a generate without --skip-lint writes them.
func TestExternalLintPassesTheTodoExample(t *testing.T) {
	needEsdm(t)
	run := generate(t, todoCopy(t, "kind: domain\n", "kind: domain\n"), "golang-eventsourcingdb")
	said := strings.Join(run.lines, "\n")
	if run.code != 0 || !run.written || !strings.Contains(said, "Linting model in") {
		t.Fatalf("exit %d, written %t\n%s", run.code, run.written, said)
	}
}
