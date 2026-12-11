package vectors_test

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode"

	"github.com/r-sw-eet/esdm-2-golang/internal/emit"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/modeltest"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"
)

// app is an example of the spec, edited as a vector says, generated for one target.
type app struct {
	key, example, target string
	// folder is the model's folder in the example, model when empty.
	folder string
	// edits names the vector file and model whose data.models entry holds the edits.
	edits [2]string
}

const esdb, postgres = "golang-eventsourcingdb", "golang-postgres"

var (
	library     = app{key: "library", example: "library", target: esdb}
	libraryPg   = app{key: "librarypg", example: "library", target: postgres}
	trials      = app{key: "trials", example: "0006-process-manager", target: esdb}
	users       = app{key: "users", example: "0007-dynamic-consistency-boundary", target: esdb}
	emailChange = app{key: "emailchange", example: "0007-dynamic-consistency-boundary", target: esdb, edits: [2]string{"boundary-check", "email-change"}}
	courses     = app{key: "courses", example: "courses", target: esdb}
	directory   = app{key: "directory", example: "0008-query-parameters", target: esdb}
	product     = app{key: "product", example: "0008-query-parameters", target: esdb, edits: [2]string{"list-product", "directory"}}
	search      = app{key: "search", example: "0009-search-index", target: esdb}
)

var built = struct {
	sync.Mutex
	root     string
	apps     map[string]string
	binaries map[string]string
}{apps: map[string]string{}, binaries: map[string]string{}}

func TestMain(m *testing.M) {
	code := m.Run()
	if built.root != "" {
		_ = os.RemoveAll(built.root)
	}
	os.Exit(code)
}

// edits are the edits of a model of a vector file's data.models.
func edits(t *testing.T, of [2]string) []any {
	t.Helper()
	if of[0] == "" {
		return nil
	}
	text, err := os.ReadFile(filepath.Join(vectors.Dir(t), "vectors", of[0]+".json"))
	if err != nil {
		t.Fatal(err)
	}
	read, err := pure.ParseJSON(text)
	if err != nil {
		t.Fatal(err)
	}
	spec, ok := read.(*pure.Object).At("data").(*pure.Object).At("models").(*pure.Object).At(of[1]).(*pure.Object)
	if !ok {
		t.Fatalf("%s names no model %s", of[0], of[1])
	}
	list, _ := spec.At("edits").([]any)
	return list
}

// generated is the folder of the app's generated code, made once per run.
func generated(t *testing.T, a app) string {
	t.Helper()
	if dir, ok := built.apps[a.key]; ok {
		return dir
	}
	if built.root == "" {
		root, err := os.MkdirTemp("", "esdm-golang-vectors-")
		if err != nil {
			t.Fatal(err)
		}
		built.root = root
	}
	dir := filepath.Join(built.root, a.key)
	if err := os.CopyFS(dir, os.DirFS(modeltest.Copy(t, a.example, edits(t, a.edits)))); err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(filepath.Join(dir, "generated"))
	folder := a.folder
	if folder == "" {
		folder = "model"
	}
	config := fmt.Sprintf("model: %s\nout: generated\noptions:\n  appName: v%s\n", folder, a.key)
	if err := os.WriteFile(filepath.Join(dir, "esdmgen.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := emit.Main([]string{"generate", dir, "--target", a.target}, &out, &out); code != 0 {
		t.Fatalf("generate %s: %s", a.key, out.String())
	}
	sub := "golang-esdb"
	if a.target == postgres {
		sub = "golang-postgres"
	}
	gen := filepath.Join(dir, "generated", sub)
	put(t, gen, "v"+a.key, "kit.go.txt", "vectorkit/kit.go", "")
	built.apps[a.key] = gen
	return gen
}

// put copies a file of testdata into the app with its module and package names.
func put(t *testing.T, gen, module, from, to, pkg string) {
	t.Helper()
	text, err := os.ReadFile(filepath.Join("testdata", from))
	if err != nil {
		t.Fatal(err)
	}
	out := strings.ReplaceAll(string(text), `"APP/`, `"`+module+`/`)
	out = strings.ReplaceAll(out, "package PKG_test", "package "+pkg+"_test")
	write(t, filepath.Join(gen, to), out)
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// binary is the test binary of one package of the app with the files of testdata the package takes.
func binary(t *testing.T, a app, pkg string) string {
	t.Helper()
	built.Lock()
	defer built.Unlock()
	key := a.key + "/" + pkg
	if found, ok := built.binaries[key]; ok {
		return found
	}
	gen := generated(t, a)
	module := "v" + a.key
	dir := pkg
	switch pkg {
	case "esdm":
		if a.target == esdb {
			put(t, gen, module, "pure_test.go.txt", "esdm/zz_vpure_test.go", "")
			put(t, gen, module, "storetime_eventsourcingdb_test.go.txt", "esdm/zz_vstoretime_test.go", "")
		} else {
			put(t, gen, module, "storetime_postgres_test.go.txt", "esdm/zz_vstoretime_test.go", "")
		}
	case "process":
		put(t, gen, module, "process_test.go.txt", "process/zz_vprocess_test.go", "")
		write(t, filepath.Join(gen, "process", "zz_vmanagers_test.go"), managersGlue(t, gen, module))
	case "dcb":
		put(t, gen, module, "boundary_test.go.txt", "dcb/zz_vboundary_test.go", "")
	case "query":
		dir = queryPackage(t, gen)
		put(t, gen, module, "query_test.go.txt", dir+"/zz_vquery_test.go", dir)
		write(t, filepath.Join(gen, dir, "zz_vglue_test.go"), queryGlue(t, gen, module, dir))
	default:
		t.Fatalf("no tests for the package %s", pkg)
	}
	out := filepath.Join(built.root, strings.ReplaceAll(key, "/", "-")+".test")
	compile := exec.Command("nice", "-n", "19", "go", "test", "-c", "-o", out, "./"+dir)
	compile.Dir = gen
	if text, err := compile.CombinedOutput(); err != nil {
		t.Fatalf("build of the vector tests of %s: %v\n%s", key, err, text)
	}
	built.binaries[key] = out
	return out
}

var (
	managerType = regexp.MustCompile(`(?m)^func \((?:\w+ )?(\w+)\) Name\(\) string \{\n\treturn "([^"]+)"`)
	queryFunc   = regexp.MustCompile(`(?m)^func (Query(\w+))\(ctx context\.Context, db \*mongo\.Database, raw string\)`)
	readModel   = regexp.MustCompile(`(?m)^var (\w+) = &esdm\.ReadModel\{`)
	projection  = regexp.MustCompile(`(?ms)^func (Project\w+)\(ctx context\.Context, db \*mongo\.Database, event esdm\.StoredEvent\) error \{.*?case "([^"]+)":\n[^\n]*\n[^\n]*Upsert\(`)
)

// managersGlue is appManagers: the emitted process managers of the app by their model names.
func managersGlue(t *testing.T, gen, module string) string {
	t.Helper()
	text, err := os.ReadFile(filepath.Join(gen, "managers", "managers.go"))
	if err != nil {
		t.Fatal(err)
	}
	var entries []string
	for _, m := range managerType.FindAllStringSubmatch(string(text), -1) {
		entries = append(entries, fmt.Sprintf("\t%q: managers.%s{},\n", m[2], m[1]))
	}
	if len(entries) == 0 {
		t.Fatal("the app has no process manager")
	}
	return "package process_test\n\nimport (\n\t\"" + module + "/managers\"\n\t\"" + module + "/process\"\n)\n\n" +
		"var appManagers = map[string]process.Manager{\n" + strings.Join(entries, "") + "}\n"
}

// queryPackage is the package of the app that holds its queries.
func queryPackage(t *testing.T, gen string) string {
	t.Helper()
	entries, err := os.ReadDir(gen)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		text, err := os.ReadFile(filepath.Join(gen, e.Name(), "read.go"))
		if err == nil && queryFunc.Match(text) {
			return e.Name()
		}
	}
	t.Fatal("the app has no query")
	return ""
}

// kebab is the model name of a Go name: FindCompaniesTuned is find-companies-tuned.
func kebab(name string) string {
	var b strings.Builder
	for i, r := range name {
		if unicode.IsUpper(r) && i > 0 {
			b.WriteByte('-')
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// queryGlue is appQueries, appModels and appProjections of the app's query package.
func queryGlue(t *testing.T, gen, module, pkg string) string {
	t.Helper()
	text, err := os.ReadFile(filepath.Join(gen, pkg, "read.go"))
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "package %s_test\n\nimport (\n\t\"context\"\n\n\t\"go.mongodb.org/mongo-driver/v2/mongo\"\n\n\t\"%s/esdm\"\n\t\"%s/%s\"\n)\n\n", pkg, module, module, pkg)
	b.WriteString("var appQueries = map[string]func(context.Context, *mongo.Database, string) (*esdm.Object, *esdm.APIError){\n")
	for _, q := range queryFunc.FindAllStringSubmatch(string(text), -1) {
		fmt.Fprintf(&b, "\t%q: %s.%s,\n", kebab(q[2]), pkg, q[1])
	}
	b.WriteString("}\n\nvar appModels = []*esdm.ReadModel{")
	var models []string
	for _, m := range readModel.FindAllStringSubmatch(string(text), -1) {
		models = append(models, pkg+"."+m[1])
	}
	b.WriteString(strings.Join(models, ", ") + "}\n\n")
	b.WriteString("var appProjections = []struct {\n\tcreated string\n\tproject func(context.Context, *mongo.Database, esdm.StoredEvent) error\n}{\n")
	found := projection.FindAllStringSubmatch(string(text), -1)
	if len(found) == 0 || len(models) == 0 {
		t.Fatalf("no projection with an upsert in %s/read.go", pkg)
	}
	for _, p := range found {
		fmt.Fprintf(&b, "\t{%q, %s.%s},\n", p[2], pkg, p[1])
	}
	b.WriteString("}\n")
	return b.String()
}

// inApp runs one test of a package of the app; VECTOR_MODEL names the model of the vectors when it is not the app's key.
func inApp(t *testing.T, a app, pkg, name string, env ...string) {
	t.Helper()
	family, err := filepath.Abs(vectors.Dir(t))
	if err != nil {
		t.Fatal(err)
	}
	run := exec.Command(binary(t, a, pkg), "-test.run", "^"+name+"$", "-test.count=1", "-test.v", "-test.timeout=20m")
	run.Env = append(slices.Clone(os.Environ()), "FAMILY_DIR="+family)
	run.Env = append(run.Env, env...)
	text, err := run.CombinedOutput()
	switch {
	case strings.Contains(string(text), "--- SKIP: "+name) && err == nil:
		t.Skipf("%s in the app %s skipped:\n%s", name, a.key, text)
	case err != nil || !strings.Contains(string(text), "--- PASS: "+name):
		t.Fatalf("%s in the app %s: %v\n%s", name, a.key, err, text)
	}
	t.Logf("%s in the app %s:\n%s", name, a.key, lastLines(string(text), 6))
}

func lastLines(text string, n int) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}
