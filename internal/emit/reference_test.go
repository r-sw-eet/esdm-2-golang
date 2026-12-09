package emit_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The reference app is the proven app, so the generated todo is that app file by file. It carries both event stores
// under the build tag `postgres`; a generated app has the files of its own store only, without the tag. Every other
// difference is listed here with its reason, and anything else fails.

const reference = "../../reference/todo"

// referenceOnly are the reference's checks of itself, not parts of an app.
var referenceOnly = []string{"compare_test.go", "targets_test.go", "vectors_test.go", "mongovectors/"}

var buildTag = regexp.MustCompile(`\A//go:build (!?postgres)\n\n`)

// pgxClosure are the go.sum lines only the PostgreSQL driver and its tests need.
var pgxClosure = regexp.MustCompile(`^(github\.com/(jackc|stretchr|davecgh|pmezard)/|gopkg\.in/(check\.v1|yaml\.v3) )`)

// expected is the reference's text of a generated file of one target, and false where the target has no such file.
func expected(t *testing.T, store, path string) (string, bool) {
	t.Helper()
	source := path
	switch {
	case store == "postgres" && path == "compose.yaml":
		source = "compose.postgres.yaml"
	case store == "postgres" && path == "modules.json":
		source = "modules.postgres.json"
	case store == "postgres" && path == "compose.override.yaml":
		source = "compose.override.postgres.yaml"
	}
	raw, err := os.ReadFile(filepath.Join(reference, source))
	if err != nil {
		return "", false
	}
	text := string(raw)
	if tag := buildTag.FindStringSubmatch(text); tag != nil {
		if (tag[1] == "postgres") != (store == "postgres") {
			return "", false
		}
		text = text[len(tag[0]):]
	}
	replace := func(from, to string) {
		if !strings.Contains(text, from) {
			t.Fatalf("%s: the reference no longer has %q", source, from)
		}
		text = strings.ReplaceAll(text, from, to)
	}
	switch {
	case path == "Dockerfile":
		// One store per app: the build has no tags to choose from.
		replace("# The event store: empty for EventSourcingDB, postgres for PostgreSQL.\nARG TAGS=\n", "")
		replace(`go build -tags "${TAGS}" `, "go build ")
	case path == "compose.yaml" && store == "postgres":
		replace("    build:\n      context: .\n      args:\n        TAGS: postgres\n", "    build: .\n")
		replace("docker compose -f compose.postgres.yaml", "docker compose -f compose.yaml")
	case path == ".env.example" && store == "postgres":
		// The reference keeps the settings of EventSourcingDB only; the PostgreSQL app names its database instead.
		replace("ESDB_URL=http://eventstore:3000\nESDB_API_TOKEN=dev-insecure-token-do-not-use-in-production\n",
			"DATABASE_URL=postgres://app:app@eventstore:5432/app\n")
	case path == "go.mod" && store == "eventsourcingdb":
		var kept []string
		for _, line := range strings.SplitAfter(text, "\n") {
			if !strings.Contains(line, "github.com/jackc/") {
				kept = append(kept, line)
			}
		}
		text = strings.Join(kept, "")
	}
	return text, true
}

func TestGeneratedTodoIsTheReferenceApp(t *testing.T) {
	dir := todoCopy(t, "kind: domain\n", "kind: domain\n")
	for _, target := range []struct{ name, store string }{{"golang-eventsourcingdb", "eventsourcingdb"}, {"golang-postgres", "postgres"}} {
		t.Run(target.store, func(t *testing.T) {
			run := generate(t, dir, target.name)
			if run.code != 0 {
				t.Fatalf("%s", strings.Join(run.lines, "\n"))
			}
			var generated []string
			err := filepath.WalkDir(run.dir, func(path string, entry fs.DirEntry, err error) error {
				if err != nil || entry.IsDir() {
					return err
				}
				rel, _ := filepath.Rel(run.dir, path)
				generated = append(generated, filepath.ToSlash(rel))
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			equal := 0
			for _, path := range generated {
				if path == ".generated-files" {
					continue
				}
				want, ok := expected(t, target.store, path)
				if !ok {
					t.Errorf("%s: the reference app of this store has no such file", path)
					continue
				}
				got, err := os.ReadFile(filepath.Join(run.dir, path))
				if err != nil {
					t.Fatal(err)
				}
				if path == "go.sum" && target.store == "eventsourcingdb" {
					want = withoutPgx(t, want, string(got))
				}
				if string(got) != want {
					t.Errorf("%s differs from the reference:\n%s", path, firstDifference(want, string(got)))
					continue
				}
				equal++
			}
			// Every file of the reference for this store is generated.
			err = filepath.WalkDir(reference, func(path string, entry fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				rel, _ := filepath.Rel(reference, path)
				rel = filepath.ToSlash(rel)
				if entry.IsDir() {
					if slices.Contains(referenceOnly, rel+"/") {
						return filepath.SkipDir
					}
					return nil
				}
				if slices.Contains(referenceOnly, rel) {
					return nil
				}
				generatedAs := strings.Replace(rel, ".postgres.", ".", 1)
				if _, ok := expected(t, target.store, generatedAs); ok && !slices.Contains(generated, generatedAs) {
					t.Errorf("%s of the reference is not generated", rel)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%d files equal to the reference (after the listed differences)", equal)
		})
	}
}

// withoutPgx is the reference's go.sum without the lines the EventSourcingDB app does not need: those of the
// PostgreSQL driver and its tests, and nothing more.
func withoutPgx(t *testing.T, reference, generated string) string {
	t.Helper()
	have := strings.Split(generated, "\n")
	var kept []string
	for _, line := range strings.Split(reference, "\n") {
		switch {
		case slices.Contains(have, line):
			kept = append(kept, line)
		case !pgxClosure.MatchString(line):
			t.Errorf("go.sum: %q is missing, and it is no line of the PostgreSQL driver", line)
		}
	}
	return strings.Join(kept, "\n")
}

func firstDifference(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := range max(len(w), len(g)) {
		line := func(lines []string) string {
			if i < len(lines) {
				return lines[i]
			}
			return "<end>"
		}
		if line(w) != line(g) {
			return "  line " + strconv.Itoa(i+1) + "\n  reference: " + line(w) + "\n  generated: " + line(g)
		}
	}
	return "  (only line endings)"
}
