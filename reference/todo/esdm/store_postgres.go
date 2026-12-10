//go:build postgres

package esdm

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The event store on PostgreSQL: one `eventstore` table, where `id` is the global order and `playhead` the per-subject
// version that a unique constraint guards.

const createTable = `CREATE TABLE IF NOT EXISTS eventstore (
    id               BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    subject          TEXT        NOT NULL,
    playhead         BIGINT      NOT NULL,
    type             TEXT        NOT NULL,
    source           TEXT        NOT NULL,
    correlation_id   TEXT,
    payload          JSONB       NOT NULL,
    recorded_on      TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    causation_id     TEXT,
    predecessor_hash TEXT,
    hash             TEXT,
    hash_version     INTEGER,
    CONSTRAINT eventstore_subject_playhead UNIQUE (subject, playhead)
)`

var ownColumns = []string{"id", "subject", "playhead", "type", "source", "correlation_id", "payload", "recorded_on"}

// addedColumns are the columns that tables of earlier releases lack.
var addedColumns = [][2]string{{"causation_id", "TEXT"}, {"predecessor_hash", "TEXT"}, {"hash", "TEXT"}, {"hash_version", "INTEGER"}}

// storeIndex is one of the log's own indexes: the definition from `USING` on as `pg_indexes` shows it, and the statement
// that makes it where the app makes it.
type storeIndex struct {
	name, shape, made string
}

var storeIndexes = []storeIndex{
	{"eventstore_subject_playhead", "USING btree (subject, playhead)", ""},
	{"eventstore_type_idx", "USING btree (type, id)", "CREATE INDEX IF NOT EXISTS eventstore_type_idx ON eventstore (type, id)"},
	{"eventstore_payload", "USING gin (payload jsonb_path_ops)", "CREATE INDEX IF NOT EXISTS eventstore_payload ON eventstore USING gin (payload jsonb_path_ops)"},
}

// hashOf is the one formula of the chain, version 1: the trigger writes with it, Verify reads with it.
func hashOf(row string) string {
	return "encode(sha256(convert_to(jsonb_build_array(" + row + ".predecessor_hash, " + row + ".id, " + row + ".subject, " + row + ".type, " +
		row + ".source, " + row + ".correlation_id, " + row + ".causation_id, " + row + ".payload, to_char(" + row +
		`.recorded_on AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'))::text, 'UTF8')), 'hex')`
}

// The triggers of a table fire in the order of their names: the one of an older release, made again when that release
// boots, sorts before this one, so this one writes last.
const (
	chainTrigger = "eventstore_hash_chain_v1"
	olderTrigger = "eventstore_hash_chain"
)

// storeFunction is a function of the schema. Each release calls the functions of its own version, so a changed body
// needs a new version in its name.
type storeFunction struct {
	name, head, body string
}

var storeFunctions = []storeFunction{
	{chainTrigger, "() RETURNS trigger", `
BEGIN
    SELECT hash INTO NEW.predecessor_hash FROM eventstore WHERE id < NEW.id ORDER BY id DESC LIMIT 1;
    NEW.predecessor_hash := COALESCE(NEW.predecessor_hash, repeat('0', 64));
    NEW.recorded_on := COALESCE(NEW.recorded_on, clock_timestamp());
    NEW.hash_version := 1;
    NEW.hash := ` + hashOf("NEW") + `;
    RETURN NEW;
END `},
	{"eventstore_append_v1", "(item JSONB) RETURNS VOID", `
DECLARE
    p JSONB;
    head BIGINT;
BEGIN
    FOR p IN SELECT * FROM jsonb_array_elements(item -> 'preconditions') LOOP
        IF p ? 'playhead' THEN
            SELECT COALESCE(MAX(playhead), 0) INTO head FROM eventstore WHERE subject = p ->> 'subject';
            IF head <> (p ->> 'playhead')::BIGINT THEN
                RAISE EXCEPTION USING ERRCODE = 'ES409', MESSAGE = format('subject %s is at %s, not at %s', p ->> 'subject', head, p ->> 'playhead');
            END IF;
        ELSIF EXISTS (
            SELECT 1 FROM eventstore s, jsonb_array_elements(p -> 'clauses') c
            WHERE s.id > (p ->> 'after')::BIGINT AND s.type = c ->> 'type' AND s.payload @> (c -> 'data')
        ) THEN
            RAISE EXCEPTION USING ERRCODE = 'ES409', MESSAGE = format('a consistency boundary moved on after %s', p ->> 'after');
        END IF;
    END LOOP;
    SELECT COALESCE(MAX(playhead), 0) INTO head FROM eventstore WHERE subject = item ->> 'subject';
    INSERT INTO eventstore (subject, playhead, type, source, correlation_id, payload, causation_id)
        SELECT item ->> 'subject', head + e.n, e.event ->> 'type', item ->> 'source', item ->> 'correlation', e.event -> 'payload', item ->> 'causation'
        FROM jsonb_array_elements(item -> 'events') WITH ORDINALITY AS e(event, n)
        ORDER BY e.n;
    PERFORM pg_notify('eventstore', item ->> 'origin');
END `},
	// Appends that queued while the last commit ran share one transaction and one WAL flush; each has a subtransaction
	// of its own, so a refused one leaves the others in.
	{"eventstore_append_batch_v1", "(items JSONB, lock_key BIGINT) RETURNS JSONB", `
DECLARE
    item JSONB;
    results JSONB := '[]'::jsonb;
BEGIN
    PERFORM pg_advisory_xact_lock(lock_key);
    FOR item IN SELECT * FROM jsonb_array_elements(items) LOOP
        BEGIN
            PERFORM eventstore_append_v1(item);
            results := results || jsonb_build_array(NULL::jsonb);
        EXCEPTION WHEN OTHERS THEN
            results := results || jsonb_build_array(jsonb_build_object('state', SQLSTATE, 'message', SQLERRM));
        END;
    END LOOP;
    RETURN results;
END `},
}

// catalogQuery is what the database holds of the schema, read without a lock on the table.
const catalogQuery = `
WITH store AS (SELECT to_regclass(quote_ident(current_schema()) || '.eventstore')::oid AS oid),
fields AS (SELECT a.attname, a.attnotnull FROM pg_attribute a, store WHERE a.attrelid = store.oid AND a.attnum > 0 AND NOT a.attisdropped)
SELECT jsonb_build_object(
    'present', (SELECT oid IS NOT NULL FROM store),
    'columns', (SELECT COALESCE(jsonb_object_agg(attname, attnotnull), '{}') FROM fields),
    'triggers', (SELECT COALESCE(jsonb_agg(t.tgname), '[]') FROM pg_trigger t, store WHERE t.tgrelid = store.oid AND NOT t.tgisinternal),
    'functions', (SELECT COALESCE(jsonb_object_agg(p.proname, p.prosrc), '{}') FROM pg_proc p
        WHERE p.pronamespace = current_schema()::regnamespace AND p.proname LIKE 'eventstore%'),
    'indexes', (SELECT COALESCE(jsonb_object_agg(indexname, jsonb_build_array(tablename, indexdef)), '{}') FROM pg_indexes
        WHERE schemaname = current_schema() AND indexname LIKE 'eventstore%')
)`

// catalog is the schema as the database holds it.
type catalog struct {
	Present bool `json:"present"`
	// Columns are each column and whether it is NOT NULL.
	Columns   map[string]bool   `json:"columns"`
	Triggers  []string          `json:"triggers"`
	Functions map[string]string `json:"functions"`
	// Indexes are each index with its table and its definition.
	Indexes map[string][2]string `json:"indexes"`
}

// problems are what no schema statement mends: a table or an index of the name that is not the event store's.
func (c catalog) problems() []string {
	var problems []string
	for _, index := range storeIndexes {
		found, ok := c.Indexes[index.name]
		switch {
		case ok && (found[0] != "eventstore" || !strings.HasSuffix(found[1], index.shape)):
			problems = append(problems, fmt.Sprintf("index %s is not the event store's: %s", index.name, found[1]))
		case !ok && c.Present && index.made == "":
			problems = append(problems, fmt.Sprintf("index %s is missing", index.name))
		}
	}
	if c.Present {
		var lacking []string
		for _, name := range ownColumns {
			if _, ok := c.Columns[name]; !ok {
				lacking = append(lacking, name)
			}
		}
		if len(lacking) > 0 {
			problems = append(problems, "table eventstore has no column "+strings.Join(lacking, ", "))
		}
	}
	return problems
}

// missing are the statements from here to this release, each harmless when another process was first.
func (c catalog) missing() []string {
	var statements []string
	if c.Present {
		var changes []string
		for _, column := range addedColumns {
			if _, ok := c.Columns[column[0]]; !ok {
				changes = append(changes, fmt.Sprintf("ADD COLUMN IF NOT EXISTS %s %s", column[0], column[1]))
			}
		}
		if c.Columns["correlation_id"] {
			changes = append(changes, "ALTER COLUMN correlation_id DROP NOT NULL")
		}
		if len(changes) > 0 {
			statements = append(statements, "ALTER TABLE eventstore "+strings.Join(changes, ", "))
		}
	} else {
		statements = append(statements, createTable)
	}
	for _, index := range storeIndexes {
		if _, ok := c.Indexes[index.name]; !ok && index.made != "" {
			statements = append(statements, index.made)
		}
	}
	for _, f := range storeFunctions {
		if body, ok := c.Functions[f.name]; !ok || body != f.body {
			statements = append(statements, fmt.Sprintf("CREATE OR REPLACE FUNCTION %s%s AS $$%s$$ LANGUAGE plpgsql", f.name, f.head, f.body))
		}
	}
	has := func(trigger string) bool {
		for _, name := range c.Triggers {
			if name == trigger {
				return true
			}
		}
		return false
	}
	if !has(chainTrigger) {
		statements = append(statements, fmt.Sprintf("CREATE OR REPLACE TRIGGER %s BEFORE INSERT ON eventstore FOR EACH ROW EXECUTE FUNCTION %s()", chainTrigger, chainTrigger))
	}
	if has(olderTrigger) {
		statements = append(statements, fmt.Sprintf("DROP TRIGGER IF EXISTS %s ON eventstore", olderTrigger))
	}
	return statements
}

// verifyQuery is one page of the chain: its rows, its last id and hash, the first bad row and the rows that count.
var verifyQuery = `
WITH page AS (SELECT id, subject, type, source, correlation_id, causation_id, payload, recorded_on, predecessor_hash, hash, hash_version FROM eventstore WHERE id > $1 AND id <= $2 ORDER BY id LIMIT $5),
chain AS (
    SELECT id, hash, $4 OR COALESCE(bool_or(hash_version = 1) OVER (ORDER BY id), false) AS sealed,
        hash_version IS DISTINCT FROM 1 OR hash IS DISTINCT FROM ` + hashOf("page") + `
        OR predecessor_hash IS DISTINCT FROM COALESCE(lag(hash, 1, $3) OVER (ORDER BY id), repeat('0', 64)) AS bad
    FROM page
)
SELECT count(*), COALESCE(max(id), 0), (array_agg(hash ORDER BY id DESC))[1], min(id) FILTER (WHERE sealed AND bad), count(*) FILTER (WHERE sealed) FROM chain`

// pageQuery is the next events of a feed, up to FeedPage of them or FeedPageBytes of payload, and the newest of the log.
// Only the payloads of the page are read for their size.
const pageQuery = `
WITH RECURSIVE ids AS (SELECT id, row_number() OVER (ORDER BY id) AS n FROM (SELECT id FROM eventstore WHERE id > $1 ORDER BY id LIMIT $2) next),
page AS (
    SELECT $1 AS id, 0::bigint AS n, 0::bigint AS bytes
    UNION ALL
    SELECT ids.id, ids.n, page.bytes + (SELECT octet_length(payload::text) FROM eventstore WHERE eventstore.id = ids.id)
    FROM page JOIN ids ON ids.n = page.n + 1 WHERE page.bytes < $3
)
SELECT (SELECT COALESCE(MAX(id), 0) FROM eventstore) AS head, page.n, page.bytes,
    e.id, e.subject, e.playhead, e.type, e.correlation_id, e.payload, e.recorded_on, e.causation_id, e.hash
FROM page LEFT JOIN eventstore e ON e.id = page.id AND page.n > 0 ORDER BY page.n`

// appendQuery is up to AppendBatch appends in one transaction and one round trip, each with its own result.
const appendQuery = "SELECT eventstore_append_batch_v1($1, $2)"

const (
	// AppendBatch is the appends one group commit takes; PostgreSQL keeps 64 subtransactions per transaction in memory.
	AppendBatch = 32
	// preconditionFailed is the SQLSTATE eventstore_append_v1 raises when a precondition does not hold.
	preconditionFailed = "ES409"
	// AppendLock is taken by every append, so ids commit in order: a feed reading `id > cursor` never skips a row that
	// commits late, and the hash chain stays one line.
	AppendLock = 4711
	// SchemaLock makes the boots of several processes create the schema one at a time.
	SchemaLock = 4712
	// SchemaLockTimeout: a schema statement that waits for a table holds up every statement behind it, so it gives up early.
	SchemaLockTimeout = 2 * time.Second
	// IdleTransaction: the server ends a transaction idle this long, so a process that stands still cannot keep the append lock.
	IdleTransaction = 5 * time.Second
	// VerifyPage is the rows of one read of Verify.
	VerifyPage = 5_000
	columns    = "id, subject, playhead, type, source, correlation_id, payload, recorded_on, causation_id"
	FeedPage   = 100
	// FeedPageBytes ends a page with the event that brings its payloads to this size, so large events never fill the memory.
	FeedPageBytes = 8_388_608
	// Settles: an open feed has read its first page already.
	Settles = time.Duration(0)
	// Poll is how often a feed reads when no notification arrives, e.g. after a lost listener connection.
	Poll = 2 * time.Second
	// PgPool is the connections of commands and queries; one of them is the append queue's own.
	PgPool = 10
	// FeedConnections is the feeds' own pool, so a busy feed never takes a request's connection.
	FeedConnections = 3
	// ReadDeadline: a read that gets no answer in time is an outage, so nothing waits unseen for a gone store.
	ReadDeadline = 10 * time.Second
	// WriteDeadline is an append's, with its wait for the append lock.
	WriteDeadline = 20 * time.Second
	// PgConnectTimeout fails below the read deadline, so a refused credential surfaces as itself, never as a timed-out read.
	PgConnectTimeout = 5 * time.Second
	// idleFor: a connection idle for so long is opened anew, a firewall may have dropped it without a word.
	idleFor = 600 * time.Second
	// readOnly is a server that takes no writes: a replica, or a primary that another one has replaced.
	readOnly = "25006"
)

// connectTimeout is PgConnectTimeout, shorter in a test of a silent server.
var connectTimeout = PgConnectTimeout

// poll is Poll, longer in a test of the wake by notification.
var poll = Poll

// noAnswer is a call the store did not answer in time, or one that found no free connection until then.
type noAnswer struct {
	deadline time.Duration
}

func (e *noAnswer) Error() string {
	return fmt.Sprintf("the event store gave no answer within %d s", e.deadline/time.Second)
}

// transientState: class 08 (connection) but a protocol violation, 57P01 to 57P03 (going down or starting), 53100 to
// 53300 (full), 40001 and 40P01 (a lost transaction), 55P03, 25P03 and 57014 (it took too long), and a read-only server.
func transientState(code string) bool {
	if strings.HasPrefix(code, "08") {
		return code != "08P01"
	}
	switch code {
	case "57P01", "57P02", "57P03", "53100", "53200", "53300", "40001", "40P01", "55P03", "25P03", "57014", readOnly:
		return true
	}
	return false
}

// misconfiguredState: class 28 (credentials), a missing database, table, column or privilege, and 42P07 / 42710, a
// name the app's schema creates that the schema holds already.
func misconfiguredState(code string) bool {
	if strings.HasPrefix(code, "28") {
		return true
	}
	switch code {
	case "3D000", "42P01", "42703", "42501", "42P07", "42710":
		return true
	}
	return false
}

// storeLink is M1 `classify` for one link of a cause chain: an outage reconnects for as long as it takes, a refused
// setting is misconfigured, anything else of the server counts.
func storeLink(link error) *Failure {
	switch e := link.(type) {
	case *pgconn.PgError:
		return storeFailure(transientState(e.Code), misconfiguredState(e.Code), link.Error())
	case *noAnswer:
		return TransientFailure(link.Error())
	case *pgconn.ParseConfigError:
		return MisconfiguredFailure(link.Error())
	case *pgconn.ConnectError:
		// With sslmode prefer the driver tries TLS first and then plain text: the last try tells what the server said.
		if tries, ok := e.Unwrap().(interface{ Unwrap() []error }); ok && len(tries.Unwrap()) > 1 {
			return Classify(tries.Unwrap()[len(tries.Unwrap())-1])
		}
	}
	if pgconn.Timeout(link) {
		return TransientFailure(link.Error())
	}
	return nil
}

// storeTooLarge: PostgreSQL has no limit of its own below the app's.
func storeTooLarge(error) (string, bool) {
	return "", false
}

// lines are the connections of one kind to the server. A statement the app has given up may still run there: its place
// is free again only once the server has ended it itself, so a blocked server never sees more statements than places.
type lines struct {
	pool       *pgxpool.Pool
	places     chan struct{}
	statements time.Duration
	replace    func()
}

func newLines(base *pgxpool.Config, places int, statements time.Duration, replace func()) (*lines, error) {
	config := base.Copy()
	config.ConnConfig.RuntimeParams["statement_timeout"] = strconv.FormatInt(statements.Milliseconds(), 10)
	config.MaxConns = int32(places)
	config.MinConns = 0
	config.MaxConnIdleTime = idleFor
	// A ping of a silent connection holds its slot in the pool for 15 s after it failed; a call that gets no answer
	// replaces the connections at once instead.
	config.ShouldPing = func(context.Context, pgxpool.ShouldPingParams) bool { return false }
	pool, err := pgxpool.NewWithConfig(context.Background(), config)
	if err != nil {
		return nil, err
	}
	return &lines{pool: pool, places: make(chan struct{}, places), statements: statements, replace: replace}, nil
}

// lend is a connection of its own place; give both back with back.
func (l *lines) lend(ctx context.Context, deadline time.Duration) (*pgxpool.Conn, error) {
	select {
	case l.places <- struct{}{}:
	case <-ctx.Done():
		return nil, &noAnswer{deadline}
	}
	conn, err := l.pool.Acquire(ctx)
	if err != nil {
		<-l.places
		if ctx.Err() != nil {
			// The pool pings an idle connection before it lends it: a silent one is as given up as a call.
			l.replace()
			return nil, &noAnswer{deadline}
		}
		return nil, err
	}
	return conn, nil
}

// back returns a lent connection after a call that began at started. One given up while its statement ran keeps its
// place until the server has ended it.
func (l *lines) back(conn *pgxpool.Conn, err error, givenUp bool, started time.Time) {
	var told *pgconn.PgError
	switch {
	case givenUp:
		// The pool would keep a silent connection's slot until its cleanup times out, so it is closed here at once.
		_ = conn.Hijack().PgConn().Conn().Close()
		l.replace()
		time.AfterFunc(time.Until(started.Add(l.statements+time.Second)), func() { <-l.places })
		return
	case errors.As(err, &told) && told.Code == readOnly:
		l.replace()
	}
	conn.Release()
	<-l.places
}

// within is one call on a connection of its own, both under deadline; no answer in time is an outage, and a call that
// found no free place until then was never sent.
func (l *lines) within(ctx context.Context, deadline time.Duration, call func(context.Context, *pgx.Conn) error) error {
	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	conn, err := l.lend(ctx, deadline)
	if err != nil {
		return err
	}
	started := time.Now()
	err = call(ctx, conn.Conn())
	givenUp := err != nil && ctx.Err() != nil
	l.back(conn, err, givenUp, started)
	if givenUp {
		return &noAnswer{deadline}
	}
	return err
}

// Clause is events of one type whose payload holds these fields.
type Clause struct {
	Type string  `json:"type"`
	Data *Object `json:"data"`
}

// Precondition is what an append requires of the store, checked inside its transaction under the append lock: the
// subject has Playhead events, or (Clauses) no event the clauses name was stored after the position After.
type Precondition struct {
	Subject  string
	Playhead int64
	Clauses  []Clause
	After    int64
}

func (p Precondition) MarshalJSON() ([]byte, error) {
	if p.Clauses != nil {
		return json.Marshal(NewObject("clauses", p.Clauses, "after", p.After))
	}
	return json.Marshal(NewObject("subject", p.Subject, "playhead", p.Playhead))
}

// UnchangedSince guards a write after a load: the subject must still be at its playhead.
func UnchangedSince(subject, token string) Precondition {
	if token == "" {
		return Precondition{Subject: subject}
	}
	playhead, err := strconv.ParseInt(token, 10, 64)
	if err != nil {
		playhead = -1
	}
	return Precondition{Subject: subject, Playhead: playhead}
}

// asStored is a JSON value as the store keeps it: a whole number has no fraction however its sender wrote it (250.0 is
// 250), and any other number is the shortest text of its double, as the other targets write it.
func asStored(value any) any {
	switch x := value.(type) {
	case json.Number:
		text := string(x)
		if n, err := strconv.ParseInt(text, 10, 64); err == nil {
			return json.Number(strconv.FormatInt(n, 10))
		}
		if n, err := strconv.ParseUint(text, 10, 64); err == nil {
			return json.Number(strconv.FormatUint(n, 10))
		}
		f, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return x
		}
		if f == math.Trunc(f) && math.Abs(f) < 9_007_199_254_740_992 {
			return json.Number(strconv.FormatInt(int64(f), 10))
		}
		return json.Number(strconv.FormatFloat(f, 'g', -1, 64))
	case float64:
		return asStored(Number(x))
	case []any:
		items := make([]any, len(x))
		for i, item := range x {
			items[i] = asStored(item)
		}
		return items
	case *Object:
		if x == nil {
			return x
		}
		copied := NewObject()
		for _, key := range x.Keys() {
			copied.Set(key, asStored(x.At(key)))
		}
		return copied
	}
	return value
}

// queued is one append waiting for its group commit, and where its result goes.
type queued struct {
	item json.RawMessage
	// over is when its caller gives up; then it is not sent any more.
	over    time.Time
	done    chan error
	dropped atomic.Bool
}

func (q *queued) wanted() bool {
	return time.Now().Before(q.over) && !q.dropped.Load()
}

// refusal is what the server said of one append of a batch.
type refusal struct {
	State   string `json:"state"`
	Message string `json:"message"`
}

// appendQueue is M1 `AppendQueue` (group commit): one queue per process and one batch in flight; whatever queues
// meanwhile goes into the next.
type appendQueue struct {
	lines *lines
	in    chan *queued
}

func (q *appendQueue) run() {
	for first := range q.in {
		batch := []*queued{first}
	more:
		for len(batch) < AppendBatch {
			select {
			case next := <-q.in:
				batch = append(batch, next)
			default:
				break more
			}
		}
		q.commit(batch)
	}
}

func (q *appendQueue) commit(batch []*queued) {
	// Halves of a batch the server refused as a whole: a payload it cannot read fails alone, and few commits more are made.
	left := [][]*queued{batch}
	for len(left) > 0 {
		batch := left[len(left)-1]
		left = left[:len(left)-1]
		sent, results, err := q.call(batch)
		switch {
		case err == nil:
			for i, item := range sent {
				item.done <- refused409(results[i])
			}
		// After a lost answer nobody knows whether the batch is stored: sent again, it would refuse itself.
		case len(sent) <= 1 || Classify(err).IsTransient():
			for _, item := range sent {
				item.done <- err
			}
		default:
			half := len(sent) / 2
			left = append(left, sent[half:], sent[:half])
		}
	}
}

// call sends what is still wanted of the batch once there is a connection for it.
func (q *appendQueue) call(batch []*queued) ([]*queued, []*refusal, error) {
	last := time.Time{}
	for _, item := range batch {
		if item.over.After(last) {
			last = item.over
		}
	}
	ctx, cancel := context.WithDeadline(context.Background(), last)
	defer cancel()
	conn, err := q.lines.lend(ctx, WriteDeadline)
	if err != nil {
		return batch, nil, err
	}
	var sent []*queued
	for _, item := range batch {
		if item.wanted() {
			sent = append(sent, item)
		} else {
			item.done <- nil
		}
	}
	if len(sent) == 0 {
		q.lines.back(conn, nil, false, time.Now())
		return nil, nil, nil
	}
	items := make([]json.RawMessage, len(sent))
	for i, item := range sent {
		items[i] = item.item
	}
	text, err := json.Marshal(items)
	if err != nil {
		q.lines.back(conn, nil, false, time.Now())
		return sent, nil, err
	}
	writing, stop := context.WithTimeout(context.Background(), WriteDeadline)
	defer stop()
	started := time.Now()
	var answer []byte
	err = conn.Conn().QueryRow(writing, appendQuery, text, int64(AppendLock)).Scan(&answer)
	givenUp := err != nil && writing.Err() != nil
	q.lines.back(conn, err, givenUp, started)
	if givenUp {
		return sent, nil, &noAnswer{WriteDeadline}
	}
	if err != nil {
		return sent, nil, err
	}
	var results []*refusal
	if err := json.Unmarshal(answer, &results); err != nil {
		return sent, nil, err
	}
	for _, result := range results {
		if result != nil && result.State == readOnly {
			q.lines.replace()
		}
	}
	if len(results) != len(sent) {
		return sent, nil, fmt.Errorf("%d appends got %d results", len(sent), len(results))
	}
	return sent, results, nil
}

// refused409 is the result of one append: a lost precondition, the server's error as the driver tells it, or nil.
func refused409(result *refusal) error {
	switch {
	case result == nil:
		return nil
	case result.State == preconditionFailed:
		return &PreconditionFailed{Description: result.Message}
	}
	return &pgconn.PgError{Severity: "ERROR", Code: result.State, Message: result.Message}
}

// signal wakes everyone who waits on it at once.
type signal struct {
	mu sync.Mutex
	ch chan struct{}
}

func (s *signal) wait() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ch
}

func (s *signal) fire() {
	s.mu.Lock()
	defer s.mu.Unlock()
	close(s.ch)
	s.ch = make(chan struct{})
}

// Store is the event store on PostgreSQL through pgx.
type Store struct {
	config   *pgxpool.Config
	requests *lines
	feeds    *lines
	queue    *appendQueue
	source   string
	// origin tags this process's notifications, so its listener skips the appends it woke the feeds for.
	origin string
	wake   *signal
	// age goes up when every open connection is to be replaced; the listener follows it.
	age     atomic.Uint64
	listens sync.Once
	closed  chan struct{}
}

// NewStore is the store at a URL; nothing is called before the first use, Prepare makes the schema.
func NewStore(rawURL, source string) (*Store, error) {
	return SizedStore(rawURL, source, PgPool-1, FeedConnections)
}

// SizedStore is NewStore with other numbers of connections for the requests and the feeds.
func SizedStore(rawURL, source string, requests, feeds int) (*Store, error) {
	config, err := pgxpool.ParseConfig(rawURL)
	if err != nil {
		return nil, err
	}
	// An empty password lets in whoever reaches a server that asks for none, so it is a setting nobody meant.
	if config.ConnConfig.Password == "" {
		return nil, errors.New("DATABASE_URL has an empty password")
	}
	config.ConnConfig.ConnectTimeout = connectTimeout
	// With another default of the database a writer would check against a snapshot older than the append lock.
	config.ConnConfig.RuntimeParams["idle_in_transaction_session_timeout"] = strconv.FormatInt(IdleTransaction.Milliseconds(), 10)
	config.ConnConfig.RuntimeParams["default_transaction_isolation"] = "read committed"
	s := &Store{config: config, source: source, origin: originID(), wake: &signal{ch: make(chan struct{})}, closed: make(chan struct{})}
	if s.requests, err = newLines(config, requests, ReadDeadline, s.replace); err != nil {
		return nil, err
	}
	if s.feeds, err = newLines(config, feeds, ReadDeadline, s.replace); err != nil {
		return nil, err
	}
	appends, err := newLines(config, 1, WriteDeadline, s.replace)
	if err != nil {
		return nil, err
	}
	s.queue = &appendQueue{lines: appends, in: make(chan *queued, 4*AppendBatch)}
	go s.queue.run()
	return s, nil
}

func originID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%x", b)
}

// replace makes every connection that is open now be replaced before its next use.
func (s *Store) replace() {
	s.age.Add(1)
	for _, l := range []*lines{s.requests, s.feeds} {
		if l != nil {
			l.pool.Reset()
		}
	}
	if s.queue != nil {
		s.queue.lines.pool.Reset()
	}
}

// Close ends the listener and the connections.
func (s *Store) Close() {
	select {
	case <-s.closed:
		return
	default:
	}
	close(s.closed)
	s.requests.pool.Close()
	s.feeds.pool.Close()
}

// Host is the host and port of the store, for the boot check that it resolves.
func (s *Store) Host() (string, string) {
	return s.config.ConnConfig.Host, strconv.Itoa(int(s.config.ConnConfig.Port))
}

// Prepare makes the schema; both roles do it at boot. A complete one is only read: a schema statement would queue behind
// a long reader, and every statement of the app behind that.
func (s *Store) Prepare(ctx context.Context) *Failure {
	var text []byte
	err := s.requests.within(ctx, ReadDeadline, func(ctx context.Context, c *pgx.Conn) error {
		return c.QueryRow(ctx, catalogQuery).Scan(&text)
	})
	if err != nil {
		return Classify(err)
	}
	var have catalog
	if err := json.Unmarshal(text, &have); err != nil {
		return FatalFailure("the PostgreSQL catalog: " + err.Error())
	}
	if problems := have.problems(); len(problems) > 0 {
		return MisconfiguredFailure("the PostgreSQL schema: " + strings.Join(problems, "; "))
	}
	missing := have.missing()
	if len(missing) == 0 {
		return nil
	}
	// One message without parameters is one transaction, so a lost connection leaves nothing half made. An index on a
	// large table outlasts every deadline: the server completes it, and the next try finds it done.
	head := []string{
		"SELECT set_config('statement_timeout', '0', true)",
		fmt.Sprintf("SELECT set_config('lock_timeout', '%d', true)", SchemaLockTimeout.Milliseconds()),
		fmt.Sprintf("SELECT pg_advisory_xact_lock(%d)", SchemaLock),
	}
	script := strings.Join(append(head, missing...), ";\n")
	// The server ends a statement whose connection closes, so the script keeps a connection of its own open until the
	// server has answered, also after the app gave up on it.
	done := make(chan error, 1)
	go func() { done <- s.runSchema(script) }()
	select {
	case err = <-done:
	case <-time.After(WriteDeadline):
		err = &noAnswer{WriteDeadline}
	case <-ctx.Done():
		err = &noAnswer{WriteDeadline}
	}
	if err != nil {
		return Classify(err)
	}
	return nil
}

func (s *Store) runSchema(script string) error {
	connecting, stop := context.WithTimeout(context.Background(), connectTimeout)
	defer stop()
	conn, err := pgx.ConnectConfig(connecting, s.config.ConnConfig.Copy())
	if err != nil {
		return err
	}
	defer conn.Close(context.Background())
	_, err = conn.PgConn().Exec(context.Background(), script).ReadAll()
	return err
}

// row is a scanned row of the table, every column nullable as a feed page's first row has none.
type row struct {
	id, playhead                                *int64
	subject, ty, source, correlation, causation *string
	payload                                     []byte
	recorded                                    *time.Time
	hash                                        *string
}

// event is the row in the shape the EventSourcingDB target reads: data holds the payload and, under nimbusMeta, the
// correlation id and the causation of a reaction's event.
func (r row) event() (StoredEvent, error) {
	payload, err := ParseJSON(r.payload)
	if err != nil {
		return StoredEvent{}, err
	}
	meta := NewObject()
	if r.correlation != nil {
		meta.Set("correlationid", *r.correlation)
	}
	if r.causation != nil {
		meta.Set("causationid", *r.causation)
	}
	data, err := json.Marshal(NewObject("payload", payload, "nimbusMeta", meta))
	if err != nil {
		return StoredEvent{}, err
	}
	event := StoredEvent{ID: strconv.FormatInt(*r.id, 10), Subject: deref(r.subject), Type: deref(r.ty), Source: deref(r.source), Data: data,
		Playhead: r.playhead, Hash: deref(r.hash)}
	if r.recorded != nil {
		event.Time = r.recorded.UTC().Format(time.RFC3339Nano)
	}
	return event, nil
}

func deref(text *string) string {
	if text == nil {
		return ""
	}
	return *text
}

// events reads rows of the own columns.
func (s *Store) events(ctx context.Context, query string, args ...any) ([]StoredEvent, error) {
	var events []StoredEvent
	err := s.requests.within(ctx, ReadDeadline, func(ctx context.Context, c *pgx.Conn) error {
		events = nil
		rows, err := c.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.subject, &r.playhead, &r.ty, &r.source, &r.correlation, &r.payload, &r.recorded, &r.causation); err != nil {
				return err
			}
			event, err := r.event()
			if err != nil {
				return err
			}
			events = append(events, event)
		}
		return rows.Err()
	})
	return events, err
}

// Load is M1 `load`: the events of one subject, oldest first, with the subject's playhead as the token.
func Load[E any](ctx context.Context, s *Store, subject string, decode Decoder[E]) (Loaded[E], error) {
	var loaded Loaded[E]
	events, err := s.events(ctx, "SELECT "+columns+" FROM eventstore WHERE subject = $1 ORDER BY playhead", subject)
	if err != nil {
		return Loaded[E]{}, err
	}
	for _, event := range events {
		if decode != nil {
			if domain, ok := decode(event.Type, event.Payload()); ok {
				loaded.Events = append(loaded.Events, domain)
			}
		}
		if causation := event.Causation(); causation != "" {
			loaded.Causations = append(loaded.Causations, causation)
		}
		loaded.Token = strconv.FormatInt(*event.Playhead, 10)
	}
	return loaded, nil
}

// Append is M1 `append`: it checks every precondition and appends, in a batch that other appends may share. New rows
// continue the subject's playhead; causation is stored with every event, so a replay can tell its effect is there.
func (s *Store) Append(ctx context.Context, subject string, events []Written, preconditions []Precondition, correlationID string, causation *string) error {
	if appendBegins != nil {
		appendBegins(subject)
	}
	rows := make([]any, len(events))
	for i, event := range events {
		if err := CheckPayload(event.Type, event.Payload); err != nil {
			return err
		}
		rows[i] = NewObject("type", event.Type, "payload", asStored(event.Payload))
		if text, err := json.Marshal(rows[i]); err == nil {
			EventSize(ctx, len(text))
		}
	}
	if preconditions == nil {
		preconditions = []Precondition{}
	}
	// No correlation or causation is stored as null, never as an empty text: the hash chain hashes the column.
	var correlation, cause any
	if correlationID != "" {
		correlation = correlationID
	}
	if causation != nil && *causation != "" {
		cause = *causation
	}
	item, err := json.Marshal(NewObject("preconditions", preconditions, "events", rows, "subject", subject, "source", s.source,
		"correlation", correlation, "causation", cause, "origin", s.origin))
	if err != nil {
		return err
	}
	if err := StoreCall(ctx, "writeEvents", func(ctx context.Context) error { return s.enqueue(ctx, item) }); err != nil {
		return err
	}
	s.wake.fire()
	return nil
}

func (s *Store) enqueue(ctx context.Context, item json.RawMessage) error {
	over := time.Now().Add(WriteDeadline)
	q := &queued{item: item, over: over, done: make(chan error, 1)}
	timer := time.NewTimer(time.Until(over))
	defer timer.Stop()
	select {
	case s.queue.in <- q:
	case <-timer.C:
		return &noAnswer{WriteDeadline}
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-q.done:
		return err
	case <-timer.C:
		q.dropped.Store(true)
		return &noAnswer{WriteDeadline}
	case <-ctx.Done():
		q.dropped.Store(true)
		return ctx.Err()
	}
}

// Check is one authenticated read of the app's own table; it makes nothing.
func (s *Store) Check(ctx context.Context) *Failure {
	err := s.requests.within(ctx, ReadDeadline, func(ctx context.Context, c *pgx.Conn) error {
		rows, err := c.Query(ctx, "SELECT 1 FROM eventstore LIMIT 1")
		if err != nil {
			return err
		}
		rows.Close()
		return rows.Err()
	})
	if err != nil {
		return Classify(err)
	}
	return nil
}

// Probe is M1 `probe`, one try of the boot check (D4): the host resolves, the schema is in place, the app may read its
// table. A host that does not resolve at boot is a setting to fix, whatever the name server says of it.
func (s *Store) Probe(ctx context.Context) *Failure {
	host, _ := s.Host()
	if !strings.HasPrefix(host, "/") {
		found, err := net.DefaultResolver.LookupHost(ctx, host)
		if err != nil || len(found) == 0 {
			why := "no address"
			if err != nil {
				why = err.Error()
			}
			return MisconfiguredFailure(fmt.Sprintf("%s does not resolve: %s", host, why))
		}
	}
	if failure := s.Prepare(ctx); failure != nil {
		return failure
	}
	return s.Check(ctx)
}

// Verify computes the chain again from its first row of version 1 on, older rows before it unchecked. It reads in pages
// up to the head at its start: one long read would hold up a schema change, and that every append.
func (s *Store) Verify(ctx context.Context) (*Object, error) {
	head, err := s.Head(ctx)
	if err != nil {
		return nil, err
	}
	until := int64(0)
	if head != nil {
		until = *head
	}
	var checked, unchecked int64
	var brokenAt any
	after, before := int64(0), (*string)(nil)
	for {
		var rows, last, sealed int64
		var hash *string
		var broken *int64
		err := s.requests.within(ctx, ReadDeadline, func(ctx context.Context, c *pgx.Conn) error {
			return c.QueryRow(ctx, verifyQuery, after, until, before, checked > 0, int64(VerifyPage)).Scan(&rows, &last, &hash, &broken, &sealed)
		})
		if err != nil {
			return nil, Classify(err)
		}
		checked += sealed
		unchecked += rows - sealed
		if brokenAt == nil && broken != nil {
			brokenAt = strconv.FormatInt(*broken, 10)
		}
		if rows < VerifyPage {
			return NewObject("intact", brokenAt == nil, "brokenAt", brokenAt, "checked", checked, "unchecked", unchecked), nil
		}
		after, before = last, hash
	}
}

// Head is M1 `head`: the position of the newest event in the store, nil for an empty one.
func (s *Store) Head(ctx context.Context) (*int64, error) {
	var head *int64
	err := s.requests.within(ctx, ReadDeadline, func(ctx context.Context, c *pgx.Conn) error {
		return c.QueryRow(ctx, "SELECT MAX(id) FROM eventstore").Scan(&head)
	})
	if err != nil {
		return nil, Classify(err)
	}
	return head, nil
}

// HashAt is M1 `hash_at`: the hash of the event at a position, nil when there is none.
func (s *Store) HashAt(ctx context.Context, id string) (*string, error) {
	position, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return nil, nil
	}
	var hash *string
	err = s.requests.within(ctx, ReadDeadline, func(ctx context.Context, c *pgx.Conn) error {
		err := c.QueryRow(ctx, "SELECT hash FROM eventstore WHERE id = $1", position).Scan(&hash)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil {
		return nil, Classify(err)
	}
	return hash, nil
}

// Recent is the newest count events, newest first, each with its stored playhead.
func (s *Store) Recent(ctx context.Context, count int) ([]StoredEvent, error) {
	return s.events(ctx, "SELECT "+columns+" FROM eventstore ORDER BY id DESC LIMIT $1", int64(count))
}

// Events is every event of a subject, oldest first; recursive takes the subjects below it too.
func (s *Store) Events(ctx context.Context, subject string, recursive bool) ([]StoredEvent, error) {
	if recursive {
		return s.events(ctx, "SELECT "+columns+" FROM eventstore WHERE subject = $1 OR starts_with(subject, rtrim($1, '/') || '/') ORDER BY id", subject)
	}
	return s.events(ctx, "SELECT "+columns+" FROM eventstore WHERE subject = $1 ORDER BY id", subject)
}

// Observe is M1 `observe`: every event after `after` (all of them for nil), then each new one as it is committed. The
// first page is read here, so an open feed means the store answered at the cursor.
func (s *Store) Observe(ctx context.Context, after *int64) (*Feed, error) {
	cursor := int64(0)
	if after != nil {
		cursor = *after
	}
	s.listens.Do(func() { go s.listen() })
	first, err := s.page(ctx, cursor)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	feed := &Feed{items: make(chan feedItem), cancel: cancel}
	go func() {
		defer close(feed.items)
		buffer := first
		for {
			for _, event := range buffer {
				select {
				case feed.items <- feedItem{event: event}:
				case <-ctx.Done():
					return
				}
				cursor, _ = strconv.ParseInt(event.ID, 10, 64)
			}
			woken := s.wake.wait()
			next, err := s.page(ctx, cursor)
			if err != nil {
				select {
				case feed.items <- feedItem{err: err}:
				case <-ctx.Done():
				}
				return
			}
			if len(next) == 0 {
				select {
				case <-woken:
				case <-time.After(poll):
				case <-ctx.Done():
					return
				}
			}
			buffer = next
		}
	}()
	return feed, nil
}

// page is the next events of a feed after a position.
func (s *Store) page(ctx context.Context, after int64) ([]StoredEvent, error) {
	var read []row
	var head, bytes []int64
	err := s.feeds.within(ctx, ReadDeadline, func(ctx context.Context, c *pgx.Conn) error {
		read, head, bytes = nil, nil, nil
		rows, err := c.Query(ctx, pageQuery, after, int64(FeedPage), int64(FeedPageBytes))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r row
			var newest, n, sum int64
			if err := rows.Scan(&newest, &n, &sum, &r.id, &r.subject, &r.playhead, &r.ty, &r.correlation, &r.payload, &r.recorded,
				&r.causation, &r.hash); err != nil {
				return err
			}
			read, head, bytes = append(read, r), append(head, newest), append(bytes, sum)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, Classify(err)
	}
	if len(read) == 0 {
		return nil, FatalFailure("a page of the feed has no head")
	}
	// A restore may be over between two pages, without a call that failed.
	if head[0] < after {
		return nil, OtherStore(fmt.Sprintf("the feed is at %d, and the newest event is %d", after, head[0]))
	}
	// The first row only opens the page, and the size in each row holds those before it.
	events := make([]StoredEvent, 0, len(read)-1)
	for i := 1; i < len(read); i++ {
		event, err := read[i].event()
		if err != nil {
			return nil, Classify(err)
		}
		event.bytes = int(bytes[i] - bytes[i-1])
		events = append(events, event)
	}
	return events, nil
}

// listen wakes the feeds when another process appends; this process's own appends wake them directly. The listener has
// its own connection, is replaced with the others, and ends with the store.
func (s *Store) listen() {
	for {
		opened := s.age.Load()
		err := func() error {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() {
				select {
				case <-s.closed:
					cancel()
				case <-ctx.Done():
				}
			}()
			connecting, stop := context.WithTimeout(ctx, connectTimeout)
			defer stop()
			conn, err := pgx.ConnectConfig(connecting, s.config.ConnConfig)
			if err != nil {
				return err
			}
			defer conn.Close(context.Background())
			if _, err := conn.Exec(connecting, "LISTEN eventstore"); err != nil {
				return err
			}
			for s.age.Load() == opened {
				waiting, done := context.WithTimeout(ctx, Poll)
				told, err := conn.WaitForNotification(waiting)
				done()
				switch {
				case err == nil && told.Payload != s.origin:
					s.wake.fire()
				case err != nil && ctx.Err() != nil:
					return nil
				case err != nil && waiting.Err() == nil:
					return err
				}
			}
			return nil
		}()
		select {
		case <-s.closed:
			return
		default:
		}
		if err != nil {
			slog.Warn("cannot listen for appends, polling", "error", err)
		}
		select {
		case <-s.closed:
			return
		case <-time.After(Poll):
		}
	}
}
