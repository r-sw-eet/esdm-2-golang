package write_test

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/r-sw-eet/esdm-2-golang/internal/emit"
)

// The generator and what it writes beside the code: the compose files, `targets --json`, the list of written files.

type composeFile struct {
	Services map[string]struct {
		Build       any            `yaml:"build"`
		Command     []string       `yaml:"command"`
		Volumes     []string       `yaml:"volumes"`
		Environment map[string]any `yaml:"environment"`
		Healthcheck struct {
			Test []string `yaml:"test"`
		} `yaml:"healthcheck"`
		DependsOn map[string]struct {
			Condition string `yaml:"condition"`
		} `yaml:"depends_on"`
	} `yaml:"services"`
	Volumes map[string]any `yaml:"volumes"`
}

// composeOf is the compose.yaml of the todo app on a target.
func composeOf(t *testing.T, tg target) composeFile {
	t.Helper()
	text, err := os.ReadFile(filepath.Join(generate(t, variant{example: "todo"}, tg), "compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var file composeFile
	if err := yaml.Unmarshal(text, &file); err != nil {
		t.Fatal(err)
	}
	return file
}

// storesOf are the services that are no build of the app.
func storesOf(file composeFile) []string {
	var out []string
	for name, service := range file.Services {
		if service.Build == nil {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// blueprint-test: R7-12.app-starts-after-healthy-stores
func TestAppStartsAfterHealthyStores(t *testing.T) {
	for _, tg := range bothStores {
		file := composeOf(t, tg)
		if got := storesOf(file); !slices.Equal(got, []string{"eventstore", "readstore"}) {
			t.Fatalf("%s: stores %v", tg.slug, got)
		}
		for _, store := range storesOf(file) {
			if len(file.Services[store].Healthcheck.Test) < 2 {
				t.Errorf("%s: %s has no healthcheck", tg.slug, store)
			}
		}
		for _, role := range []string{"api", "worker"} {
			waits := file.Services[role].DependsOn
			if len(waits) != 2 {
				t.Errorf("%s %s waits for %v", tg.slug, role, waits)
			}
			for _, store := range storesOf(file) {
				if waits[store].Condition != "service_healthy" {
					t.Errorf("%s %s: %s %q", tg.slug, role, store, waits[store].Condition)
				}
			}
		}
	}
}

// blueprint-test: R7-12.store-data-is-on-named-volumes
func TestStoreDataIsOnNamedVolumes(t *testing.T) {
	for _, tg := range bothStores {
		file := composeOf(t, tg)
		esdb := tg.store == "eventsourcingdb"
		data := map[string]string{"eventstore": "/var/lib/postgresql/data", "readstore": "/data/db"}
		if esdb {
			data["eventstore"] = "/var/lib/esdb"
		}
		for store, path := range data {
			var named []string
			for _, v := range file.Services[store].Volumes {
				if name, ok := strings.CutSuffix(v, ":"+path); ok {
					named = append(named, name)
				}
			}
			if len(named) != 1 {
				t.Fatalf("%s %s: volumes %v", tg.slug, store, file.Services[store].Volumes)
			}
			if _, ok := file.Volumes[named[0]]; !ok {
				t.Errorf("%s %s: %s is not named at the top", tg.slug, store, named[0])
			}
		}
		if esdb {
			command := file.Services["eventstore"].Command
			if !slices.Contains(command, "--data-directory=/var/lib/esdb") || slices.ContainsFunc(command, func(c string) bool { return strings.Contains(c, "temporary") }) {
				t.Errorf("command %v", command)
			}
		}
	}
}

// blueprint-test: R7-12.postgresql-is-healthy-on-tcp
func TestPostgresqlIsHealthyOnTcp(t *testing.T) {
	check := strings.Join(composeOf(t, pgTarget).Services["eventstore"].Healthcheck.Test, " ")
	if !strings.Contains(check, "pg_isready ") || !strings.Contains(check, " -h 127.0.0.1") {
		t.Errorf("healthcheck %s", check)
	}
}

// blueprint-test: R7-12.one-token-for-store-app-and-healthcheck
func TestOneTokenForStoreAppAndHealthcheck(t *testing.T) {
	if testing.Short() || exec.Command("docker", "compose", "version").Run() != nil {
		t.Skip("needs docker compose")
	}
	dir := generate(t, variant{example: "library"}, esdbTarget)
	cmd := exec.Command("docker", "compose", "config", "--format", "json")
	cmd.Dir = dir
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "ESDB_API_TOKEN=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("compose config: %v", err)
	}
	var merged struct {
		Services map[string]struct {
			Command     []string          `json:"command"`
			Environment map[string]string `json:"environment"`
			Healthcheck struct {
				Test []string `json:"test"`
			} `json:"healthcheck"`
		} `json:"services"`
	}
	if err := json.Unmarshal(out, &merged); err != nil {
		t.Fatal(err)
	}
	var tokens []string
	for _, c := range merged.Services["eventstore"].Command {
		if token, ok := strings.CutPrefix(c, "--api-token="); ok {
			tokens = append(tokens, token)
		}
	}
	check := merged.Services["eventstore"].Healthcheck.Test
	if at := slices.Index(check, "--api-token"); at >= 0 && at+1 < len(check) {
		tokens = append(tokens, check[at+1])
	}
	tokens = append(tokens, merged.Services["api"].Environment["ESDB_API_TOKEN"], merged.Services["worker"].Environment["ESDB_API_TOKEN"])
	if len(tokens) != 4 || len(tokens[0]) < 32 || slices.ContainsFunc(tokens, func(t string) bool { return t != tokens[0] }) {
		t.Errorf("tokens %q", tokens)
	}
}

// blueprint-test: R7-13.targets-json-has-three-keys
func TestTargetsJsonHasThreeKeys(t *testing.T) {
	var out, errs bytes.Buffer
	if code := emit.Main([]string{"targets", "--json"}, &out, &errs); code != 0 {
		t.Fatalf("exit %d: %s", code, errs.String())
	}
	var targets []map[string]any
	if err := json.Unmarshal(out.Bytes(), &targets); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	if len(targets) != len(bothStores) {
		t.Fatalf("%d targets", len(targets))
	}
	for _, entry := range targets {
		keys := make([]string, 0, len(entry))
		for key, value := range entry {
			keys = append(keys, key)
			if text, ok := value.(string); !ok || strings.TrimSpace(text) == "" {
				t.Errorf("%s of %v is no text", key, entry)
			}
		}
		slices.Sort(keys)
		if !slices.Equal(keys, []string{"description", "name", "slug"}) {
			t.Errorf("keys %v", keys)
		}
		generate(t, variant{example: "todo"}, target{name: entry["name"].(string), slug: entry["slug"].(string)})
	}
}

// blueprint-test: R7-19.slug-names-the-store
func TestSlugNamesTheStore(t *testing.T) {
	var out, errs bytes.Buffer
	if code := emit.Main([]string{"targets", "--json"}, &out, &errs); code != 0 {
		t.Fatalf("exit %d: %s", code, errs.String())
	}
	var listed []struct{ Name, Slug string }
	if err := json.Unmarshal(out.Bytes(), &listed); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	short := map[string]string{"eventsourcingdb": "esdb", "postgresql": "postgres"}
	seen := map[string]bool{}
	for _, entry := range listed {
		found, err := emit.FindTarget(entry.Name)
		if err != nil {
			t.Fatal(err)
		}
		if want := "golang-" + short[found.EventStore]; entry.Slug != want {
			t.Errorf("%s: slug %q, want %q", entry.Name, entry.Slug, want)
		}
		if seen[entry.Slug] {
			t.Errorf("slug %q is shared", entry.Slug)
		}
		seen[entry.Slug] = true
		app := filepath.Join(t.TempDir(), "todo")
		if err := os.CopyFS(app, os.DirFS(filepath.Join("..", "..", "..", "..", "examples", "todo"))); err != nil {
			t.Fatal(err)
		}
		_ = os.RemoveAll(filepath.Join(app, "generated"))
		var said bytes.Buffer
		if code := emit.Main([]string{"generate", app, "--skip-lint", "--target", entry.Slug}, &said, &said); code != 0 {
			t.Fatalf("generate --target %s: %s", entry.Slug, said.String())
		}
		folders, err := os.ReadDir(filepath.Join(app, "generated"))
		if err != nil || len(folders) != 1 || folders[0].Name() != entry.Slug {
			t.Errorf("generate --target %s wrote %v (%v), want generated/%s", entry.Slug, folders, err, entry.Slug)
		}
	}
	if len(seen) != len(bothStores) {
		t.Errorf("%d slugs", len(seen))
	}
}

// blueprint-test: R10-19.files-of-the-last-generation-go
func TestFilesOfTheLastGenerationGo(t *testing.T) {
	for _, tg := range bothStores {
		dir := filepath.Join(t.TempDir(), "courses")
		if err := os.CopyFS(filepath.Join(dir, "model"), os.DirFS(filepath.Join("..", "..", "..", "..", "examples", "courses", "model"))); err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(dir, "app")
		app := filepath.Join(out, tg.slug)
		list := filepath.Join(app, ".generated-files")
		written := func() []string {
			var said bytes.Buffer
			if code := emit.Main([]string{"generate", dir, "--skip-lint", "--target", tg.name, "--out", "app"}, &said, &said); code != 0 {
				t.Fatalf("generate: %s", said.String())
			}
			text, err := os.ReadFile(list)
			if err != nil {
				t.Fatal(err)
			}
			return strings.Fields(string(text))
		}
		first := written()
		mine, outside := filepath.Join(app, "esdm", "mine.go"), filepath.Join(out, "keep")
		for _, file := range []string{mine, outside} {
			if err := os.WriteFile(file, []byte("package esdm\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(list, []byte(strings.Join(first, "\n")+"\n../keep\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		model := filepath.Join(dir, "model", "courses.esdm.yaml")
		text, err := os.ReadFile(model)
		if err != nil {
			t.Fatal(err)
		}
		var without []string
		for _, document := range strings.Split(string(text), "\n---\n") {
			if !strings.Contains(document, "kind: policy") {
				without = append(without, document)
			}
		}
		if err := os.WriteFile(model, []byte(strings.Join(without, "\n---\n")), 0o644); err != nil {
			t.Fatal(err)
		}
		second := written()
		var gone []string
		for _, f := range first {
			if !slices.Contains(second, f) {
				gone = append(gone, f)
				if _, err := os.Stat(filepath.Join(app, f)); err == nil {
					t.Errorf("%s: %s is still there", tg.slug, f)
				}
			}
		}
		if len(gone) == 0 || slices.ContainsFunc(gone, func(f string) bool { return !strings.Contains(f, "polic") }) {
			t.Errorf("%s: gone %v", tg.slug, gone)
		}
		for _, file := range []string{mine, outside} {
			if _, err := os.Stat(file); err != nil {
				t.Errorf("%s: a file of the user is gone: %s", tg.slug, file)
			}
		}
		var there []string
		_ = filepath.WalkDir(app, func(path string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				rel, _ := filepath.Rel(app, path)
				if rel != ".generated-files" && path != mine {
					there = append(there, filepath.ToSlash(rel))
				}
			}
			return nil
		})
		slices.Sort(there)
		if !slices.Equal(there, second) {
			t.Errorf("%s: the folder holds %v, the list %v", tg.slug, there, second)
		}
	}
}

// blueprint-test: R7-14.verify-is-a-usage-error-on-eventsourcingdb
func TestVerifyIsAUsageErrorOnEventsourcingdb(t *testing.T) {
	binary := appBinary(t, "todo", variant{example: "todo"}, esdbTarget)
	ended := run(t, binary, []string{"ESDB_URL=http://127.0.0.1:9", "MONGO_URL=mongodb://127.0.0.1:9"}, 30*time.Second, "ops", "verify")
	if ended.code != 64 || ended.out != "" {
		t.Errorf("exit %d, stdout %q", ended.code, ended.out)
	}
	if !strings.HasPrefix(ended.err, "usage: ops status") || strings.Contains(ended.err, "verify") {
		t.Errorf("stderr %q", ended.err)
	}
}
