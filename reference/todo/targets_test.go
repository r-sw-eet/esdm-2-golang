//go:build !postgres

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"todo/esdm"
)

// target is one event store the comparison runs on: the Rust app built for it, the Go build tags, and how the test
// reaches the store past both apps.
type target struct {
	name, short string
	// rustEnv names the variable with the Rust app's binary, storeEnv the one with the store of scripts/stores.sh.
	rustEnv, storeEnv string
	tags              string
	// env is the app's settings for an event store.
	env func(store string) []string
	// shared is the store of a comparison, fresh one no other test reads.
	shared, fresh func(t *testing.T) string
	stored        func(t *testing.T, store, subject string) []any
	write         func(t *testing.T, store, subject, ty, payload string)
	head          func(t *testing.T, store string) int64
	boots         func(store string) []bootCase
	// schemaOf checks the schema the apps made against the one of the other app.
	schemaOf func(t *testing.T, made, store string)
}

// bootCase is a boot with other settings and the exit it ends with.
type bootCase struct {
	name    string
	want    int
	changes []string
}

func targets() []*target {
	esdbEnv := func(store string) []string {
		return []string{"ESDB_URL=" + store, "ESDB_API_TOKEN=" + os.Getenv("ESDM_IT_ESDB_TOKEN")}
	}
	return []*target{
		{
			name: "eventsourcingdb", short: "esdb", rustEnv: "ESDM_RUST_TODO_BIN", storeEnv: "ESDM_IT_ESDB_URL", env: esdbEnv,
			shared: func(*testing.T) string { return os.Getenv("ESDM_IT_ESDB_URL") }, fresh: eventStore, stored: esdbEvents,
			write: writeEvent, head: esdbHead, schemaOf: func(*testing.T, string, string) {},
			boots: func(store string) []bootCase {
				return []bootCase{
					{"no role", 64, nil},
					{"an unknown role", 64, []string{"APP_ROLE=web"}},
					{"a wrong token", 78, []string{"APP_ROLE=api", "ESDB_API_TOKEN=wrong"}},
					{"a host that does not resolve", 78, []string{"APP_ROLE=all", "ESDB_URL=http://no-such-host.invalid:3000"}},
					{"no URL", 78, []string{"APP_ROLE=worker", "ESDB_URL=::"}},
					{"a path where the store answers 404, counted three times", 1, []string{"APP_ROLE=api", "ESDB_URL=" + store + "/elsewhere"}},
				}
			},
		},
		{
			name: "postgresql", short: "pg", rustEnv: "ESDM_RUST_TODO_PG_BIN", storeEnv: "ESDM_IT_POSTGRES_URL", tags: "postgres",
			env:    func(store string) []string { return []string{"DATABASE_URL=" + store} },
			shared: pgDatabase, fresh: pgDatabase, stored: pgRows, write: pgWrite, head: pgHead, schemaOf: pgSchemaOf,
			boots: func(store string) []bootCase {
				at := store[strings.Index(store, "@")+1:]
				host := at[:strings.Index(at, "/")]
				return []bootCase{
					{"no role", 64, nil},
					{"an unknown role", 64, []string{"APP_ROLE=web"}},
					{"a wrong password", 78, []string{"APP_ROLE=api", "DATABASE_URL=postgres://app:wrong@" + at}},
					{"an empty password", 78, []string{"APP_ROLE=api", "DATABASE_URL=postgres://app@" + at}},
					{"a database that does not exist", 78, []string{"APP_ROLE=all", "DATABASE_URL=postgres://app:app@" + host + "/nowhere"}},
					{"a host that does not resolve", 78, []string{"APP_ROLE=all", "DATABASE_URL=postgres://app:app@no-such-host.invalid:5432/app"}},
					{"no URL", 78, []string{"APP_ROLE=worker", "DATABASE_URL=::"}},
				}
			},
		},
	}
}

// eachTarget runs a comparison on every target whose store, and with rust its Rust app, is there.
func eachTarget(t *testing.T, rust bool, compare func(*testing.T, *target)) {
	for _, tg := range targets() {
		t.Run(tg.name, func(t *testing.T) {
			needs := []string{tg.storeEnv, "ESDM_IT_MONGO_URL"}
			if rust {
				needs = append(needs, tg.rustEnv)
			}
			for _, name := range needs {
				if os.Getenv(name) == "" {
					t.Skipf("%s is not set: start the stores with scripts/stores.sh up and build the Rust app (see compare_test.go)", name)
				}
			}
			compare(t, tg)
		})
	}
}

var (
	built   = map[string]string{}
	buildMu sync.Mutex
)

func TestMain(m *testing.M) {
	code := m.Run()
	for _, binary := range built {
		_ = os.RemoveAll(filepath.Dir(binary))
	}
	os.Exit(code)
}

// build is the Go app of the target, built once per test run.
func (tg *target) build(t *testing.T) string {
	buildMu.Lock()
	defer buildMu.Unlock()
	if binary, ok := built[tg.name]; ok {
		return binary
	}
	dir, err := os.MkdirTemp("", "todo-"+tg.short)
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(dir, "app")
	if out, err := exec.Command("go", "build", "-tags", tg.tags, "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build -tags %q: %v\n%s", tg.tags, err, out)
	}
	built[tg.name] = binary
	return binary
}

func esdbHead(t *testing.T, store string) int64 {
	client, err := esdm.NewStore(store, os.Getenv("ESDM_IT_ESDB_TOKEN"), "https://compare")
	if err != nil {
		t.Fatal(err)
	}
	head, err := client.Head(context.Background())
	if err != nil || head == nil {
		t.Fatalf("no head of the store: %v", err)
	}
	return *head
}

// pgDatabase is a database of its own on the PostgreSQL of the tests, as a URL.
func pgDatabase(t *testing.T) string {
	t.Helper()
	admin := os.Getenv("ESDM_IT_POSTGRES_URL")
	name := "cmp_" + strings.ReplaceAll(esdm.MintedId(nil), "-", "")[:20]
	pgExec(t, admin, "CREATE DATABASE "+name)
	return admin[:strings.LastIndex(admin, "/")+1] + name
}

func pgConnect(t *testing.T, store string) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

func pgExec(t *testing.T, store, statements string) {
	t.Helper()
	if _, err := pgConnect(t, store).PgConn().Exec(context.Background(), statements).ReadAll(); err != nil {
		t.Fatalf("%s: %v", statements, err)
	}
}

func pgHead(t *testing.T, store string) int64 {
	var head *int64
	if err := pgConnect(t, store).QueryRow(context.Background(), "SELECT MAX(id) FROM eventstore").Scan(&head); err != nil || head == nil {
		t.Fatalf("no head of the store: %v", err)
	}
	return *head
}

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// pgRows are the rows of one subject as the eventstore table holds them, every column; the global id and the time are
// only named, and a hash only when it has the shape of one.
func pgRows(t *testing.T, store, subject string) []any {
	rows, err := pgConnect(t, store).Query(context.Background(), "SELECT to_jsonb(e)::text FROM eventstore e WHERE subject = $1 ORDER BY playhead", subject)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var found []any
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			t.Fatal(err)
		}
		parsed, err := esdm.ParseJSON([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		row := parsed.(*esdm.Object)
		for _, own := range []string{"id", "recorded_on"} {
			row.Set(own, "<set by the store>")
		}
		for _, hash := range []string{"hash", "predecessor_hash"} {
			if text, ok := row.At(hash).(string); ok && sha256Hex.MatchString(text) {
				row.Set(hash, "<sha256>")
			}
		}
		found = append(found, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return found
}

// pgWrite stores an event with this payload as it is, past every check of the app, and tells the feeds.
func pgWrite(t *testing.T, store, subject, ty, payload string) {
	t.Helper()
	pgExec(t, store, fmt.Sprintf(`INSERT INTO eventstore (subject, playhead, type, source, payload)
		SELECT %s, COALESCE(MAX(playhead), 0) + 1, %s, 'https://compare', %s::jsonb FROM eventstore WHERE subject = %[1]s;
		SELECT pg_notify('eventstore', 'compare')`, quoted(subject), quoted(ty), quoted(payload)))
}

func quoted(text string) string {
	return "'" + strings.ReplaceAll(text, "'", "''") + "'"
}

// schemaQuery is the whole schema of the event store as the server describes it.
const schemaQuery = `SELECT jsonb_build_object(
    'columns', (SELECT jsonb_agg(jsonb_build_array(column_name, data_type, is_nullable, column_default, is_identity, identity_generation)
        ORDER BY ordinal_position) FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = 'eventstore'),
    'constraints', (SELECT jsonb_object_agg(conname, pg_get_constraintdef(oid)) FROM pg_constraint WHERE conrelid = 'eventstore'::regclass),
    'indexes', (SELECT jsonb_object_agg(indexname, indexdef) FROM pg_indexes WHERE schemaname = current_schema() AND tablename = 'eventstore'),
    'triggers', (SELECT jsonb_agg(pg_get_triggerdef(oid) ORDER BY tgname) FROM pg_trigger WHERE tgrelid = 'eventstore'::regclass AND NOT tgisinternal),
    'functions', (SELECT jsonb_object_agg(proname, pg_get_functiondef(oid)) FROM pg_proc
        WHERE pronamespace = current_schema()::regnamespace AND proname LIKE 'eventstore%'))::text`

var (
	schemas   = map[string]string{}
	schemasMu sync.Mutex
)

func pgSchema(t *testing.T, store string) string {
	var text string
	if err := pgConnect(t, store).QueryRow(context.Background(), schemaQuery).Scan(&text); err != nil {
		t.Fatal(err)
	}
	return text
}

// pgSchemaOf compares the schema the apps made with the one the Go app makes alone on an empty database: the same text
// means the same table, indexes, trigger and function bodies, so neither app changes what the other made.
func pgSchemaOf(t *testing.T, made, store string) {
	t.Helper()
	schemasMu.Lock()
	alone, ok := schemas["go"]
	schemasMu.Unlock()
	if !ok {
		empty := pgDatabase(t)
		goApp := launchWith(t, targets()[1], "go_schema_pg", targets()[1].build(t), "api", "/health", empty)
		alone = pgSchema(t, empty)
		_ = goApp
		schemasMu.Lock()
		schemas["go"] = alone
		schemasMu.Unlock()
	}
	if got := pgSchema(t, store); got != alone {
		t.Errorf("DIFFERENCE the schema after %s is not the one the Go app makes alone\n  %s: %s\n  go:   %s", made, made, got, alone)
	}
}

// The store tests of the PostgreSQL target build with its tag, so this run asks them in a run of their own.
func TestPostgresTarget(t *testing.T) {
	cmd := exec.Command("go", "test", "-tags", "postgres", "-count=1", "-v", "./esdm/", "./tasks/")
	out, err := cmd.CombinedOutput()
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, "cases passed") || strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "ok") {
			t.Log(strings.TrimSpace(line))
		}
	}
	if err != nil {
		t.Fatalf("the tests of the PostgreSQL target failed: %v\n%s", err, out)
	}
}
