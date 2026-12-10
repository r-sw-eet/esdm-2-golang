//go:build postgres

package esdm

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const thisStore = "postgresql"

const zeros = "0000000000000000000000000000000000000000000000000000000000000000"

// database is a database of its own on the PostgreSQL of the tests (scripts/stores.sh), and its URL.
func database(t *testing.T) string {
	t.Helper()
	admin := os.Getenv("ESDM_IT_POSTGRES_URL")
	if admin == "" {
		t.Skip("ESDM_IT_POSTGRES_URL is not set: eval \"$(scripts/stores.sh up)\"")
	}
	conn, err := pgx.Connect(context.Background(), admin)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	name := "it_" + strings.ReplaceAll(MintedId(nil), "-", "")[:20]
	if _, err := conn.Exec(context.Background(), "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	return admin[:strings.LastIndex(admin, "/")+1] + name
}

// liveStore is a store with its schema on a database of its own.
func liveStore(t *testing.T) *Store {
	t.Helper()
	store, err := NewStore(database(t), "https://it")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	if failure := store.Probe(context.Background()); failure != nil {
		t.Fatal(failure)
	}
	return store
}

// sql runs statements on the store's database past the app.
func sql(t *testing.T, store *Store, statements string) {
	t.Helper()
	err := store.requests.within(context.Background(), WriteDeadline, func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.PgConn().Exec(ctx, statements).ReadAll()
		return err
	})
	if err != nil {
		t.Fatalf("%s: %v", statements, err)
	}
}

// ofThisStore tells a case of this store, or of none.
func ofThisStore(root *Object) bool {
	return root.At("source") != "eventsourcingdb"
}

// raised is the driver's error for a SQLSTATE that the server raises.
func raised(t *testing.T, state string) error {
	if os.Getenv("ESDM_IT_POSTGRES_URL") == "" {
		return &pgconn.PgError{Severity: "ERROR", Code: state, Message: "told"}
	}
	store := liveStore(t)
	err := store.requests.within(context.Background(), ReadDeadline, func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.Exec(ctx, fmt.Sprintf("DO $$ BEGIN RAISE EXCEPTION USING ERRCODE = '%s', MESSAGE = 'told'; END $$", state))
		return err
	})
	var told *pgconn.PgError
	if !errorsAs(err, &told) || told.Code != state {
		t.Fatalf("the server raised %v, not %s", err, state)
	}
	return err
}

func errorsAs(err error, target **pgconn.PgError) bool {
	for link := err; link != nil; link = unwrap(link) {
		if found, ok := link.(*pgconn.PgError); ok {
			*target = found
			return true
		}
	}
	return false
}

// poolTimeout is the store's error when no connection of a full pool is free in time.
func poolTimeout(t *testing.T) error {
	if os.Getenv("ESDM_IT_POSTGRES_URL") == "" {
		return &noAnswer{ReadDeadline}
	}
	store, err := SizedStore(database(t), "https://it", 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	busy := make(chan struct{})
	go func() {
		defer close(busy)
		_ = store.requests.within(context.Background(), ReadDeadline, func(ctx context.Context, c *pgx.Conn) error {
			_, err := c.Exec(ctx, "SELECT pg_sleep(1.5)")
			return err
		})
	}()
	time.Sleep(200 * time.Millisecond)
	short, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, err = store.Head(short)
	<-busy
	if err == nil {
		t.Fatal("the full pool gave a connection")
	}
	return err
}

// selfSigned is a TLS certificate for 127.0.0.1 and the file of its PEM, which a client may trust.
func selfSigned(t *testing.T) (tls.Certificate, string) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "127.0.0.1"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "root.pem")
	if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, file
}

// startup reads the first message a client sends: an SSL request or the startup message.
func startup(conn net.Conn) bool {
	var size [4]byte
	if _, err := io.ReadFull(conn, size[:]); err != nil {
		return false
	}
	n := int(size[0])<<24 | int(size[1])<<16 | int(size[2])<<8 | int(size[3])
	_, err := io.CopyN(io.Discard, conn, int64(n-4))
	return err == nil
}

// tlsStandIn answers the SSL request with yes, then does with the connection what serve says.
func tlsStandIn(t *testing.T, serve func(net.Conn)) string {
	return standIn(t, func(conn net.Conn) {
		if startup(conn) {
			_, _ = conn.Write([]byte("S"))
			serve(conn)
		}
	})[len("http://"):]
}

// connectAnswer is what an append makes of a server at the URL that is no PostgreSQL that works.
func connectAnswer(t *testing.T, url string) *Failure {
	store, err := NewStore(url, "https://it")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	err = store.Append(context.Background(), "/row/1", []Written{{Type: "test.row.a", Payload: NewObject()}}, nil, "corr", nil)
	if err == nil {
		t.Fatal("the store took the write")
	}
	return Classify(refused(err, func() *APIError { return ConcurrencyConflict("probe") }))
}

// storeCase is the failure of a case that goes through this store's driver: false for a case of no store.
func storeCase(t *testing.T, in *Object) (*Failure, bool) {
	plain := func(serve func(net.Conn)) *Failure {
		return connectAnswer(t, "postgres://app:app@"+standIn(t, serve)[len("http://"):]+"/app?sslmode=disable")
	}
	switch in.At("source") {
	case "postgresql":
		return Classify(raised(t, in.At("sqlstate").(string))), true
	case "pool":
		if in.At("store") != "postgresql" {
			return nil, false
		}
		return Classify(poolTimeout(t)), true
	case "wrapped":
		root := in.At("root").(*Object)
		if root.At("source") != "postgresql" {
			return nil, false
		}
		links, _ := in.At("links").(interface{ Int64() (int64, error) }).Int64()
		err := raised(t, root.At("sqlstate").(string))
		for range links {
			err = around{err}
		}
		return Classify(err), true
	case "transport":
	default:
		return nil, false
	}
	switch failure := in.At("failure"); failure {
	case "connection-refused":
		return connectAnswer(t, "postgres://app:app@127.0.0.1:1/app?sslmode=disable"), true
	case "broken-pipe":
		broken := &net.OpError{Op: "write", Net: "tcp", Err: os.NewSyscallError("write", syscall.EPIPE)}
		return Classify(refused(broken, func() *APIError { return ConcurrencyConflict("probe") })), true
	case "connection-reset":
		return plain(func(conn net.Conn) {
			startup(conn)
			_ = conn.(*net.TCPConn).SetLinger(0)
			_ = conn.Close()
		}), true
	case "closed-by-peer":
		return plain(func(conn net.Conn) {
			startup(conn)
			_ = conn.Close()
		}), true
	case "body-ends-early":
		return plain(func(conn net.Conn) {
			defer conn.Close()
			startup(conn)
			_, _ = conn.Write([]byte{'R', 0, 0, 0, 8, 0})
		}), true
	case "timeout":
		connectTimeout = 300 * time.Millisecond
		t.Cleanup(func() { connectTimeout = PgConnectTimeout })
		return plain(func(conn net.Conn) {
			startup(conn)
			time.Sleep(2 * time.Second)
			_ = conn.Close()
		}), true
	case "malformed-http":
		return plain(func(conn net.Conn) {
			defer conn.Close()
			startup(conn)
			_, _ = io.WriteString(conn, "NOT HTTP AT ALL\r\n\r\n")
		}), true
	case "tls-closed-by-peer", "tls-certificate":
		certificate, root := selfSigned(t)
		address := tlsStandIn(t, func(conn net.Conn) {
			server := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12})
			_ = server.Handshake()
			_ = server.Close()
		})
		if failure == "tls-closed-by-peer" {
			return connectAnswer(t, "postgres://app:app@"+address+"/app?sslmode=verify-full&sslrootcert="+root), true
		}
		return connectAnswer(t, "postgres://app:app@"+address+"/app?sslmode=verify-full"), true
	case "tls-handshake":
		address := tlsStandIn(t, func(conn net.Conn) {
			defer conn.Close()
			_, _ = conn.Read(make([]byte, 4096))
			_, _ = io.WriteString(conn, "HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		})
		return connectAnswer(t, "postgres://app:app@"+address+"/app?sslmode=require"), true
	case "tls-version":
		address := tlsStandIn(t, func(conn net.Conn) {
			defer conn.Close()
			_, _ = conn.Read(make([]byte, 4096))
			_, _ = conn.Write([]byte("\x15\x03\x03\x00\x02\x02\x46"))
		})
		return connectAnswer(t, "postgres://app:app@"+address+"/app?sslmode=require"), true
	}
	t.Fatalf("the runner does not know the failure %v", in.At("failure"))
	return nil, false
}

// blueprint-test: V.hash-chain
func TestVHashChain(t *testing.T) {
	cases := loadVectors(t, "hash-chain", "id", "subject", "type", "source", "correlation", "causation", "data", "time")
	store := liveStore(t)
	passed := 0
	for n, c := range cases {
		in := c.input
		text := func(field string) any {
			if value, ok := in.At(field).(string); ok {
				return value
			}
			return nil
		}
		id, _ := in.At("id").(json.Number).Int64()
		payload, err := json.Marshal(asStored(in.At("data")))
		if err != nil {
			t.Fatal(err)
		}
		var predecessor, hash string
		err = store.requests.within(context.Background(), ReadDeadline, func(ctx context.Context, conn *pgx.Conn) error {
			return conn.QueryRow(ctx, `INSERT INTO eventstore (id, subject, playhead, type, source, correlation_id, causation_id, payload, recorded_on)
				OVERRIDING SYSTEM VALUE VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::text::timestamptz) RETURNING predecessor_hash, hash`,
				id, text("subject"), int64(n+1), text("type"), text("source"), text("correlation"), text("causation"), payload, text("time"),
			).Scan(&predecessor, &hash)
		})
		if err != nil {
			t.Fatalf("%s: %v", c.id, err)
		}
		got := NewObject("predecessorHash", predecessor, "hash", hash)
		if want := c.expect.At("value"); !Same(got, want) {
			t.Errorf("%s: got %s, want %s", c.id, Text(got), Text(want))
			continue
		}
		passed++
	}
	chain, err := store.Verify(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf(`{"intact":true,"brokenAt":null,"checked":%d,"unchecked":0}`, len(cases)); Text(chain) != want {
		t.Errorf("verify: got %s, want %s", Text(chain), want)
	}
	t.Logf("V.hash-chain: %d of %d cases passed, verify %s", passed, len(cases), Text(chain))
}

// eight is a store with 8 events of the ids 1 to 8, each with a correlation and a causation.
func eight(t *testing.T) *Store {
	store := liveStore(t)
	for n := 1; n <= 8; n++ {
		causation := fmt.Sprintf("cause-%d", n)
		err := store.Append(context.Background(), fmt.Sprintf("/row/%d", n), []Written{{Type: "test.row.a", Payload: NewObject("n", Number(n))}}, nil,
			fmt.Sprintf("corr-%d", n), &causation)
		if err != nil {
			t.Fatal(err)
		}
	}
	return store
}

// verdict is what Verify answers after the statement, which is taken back afterwards.
func verdict(t *testing.T, store *Store, change string) string {
	t.Helper()
	sql(t, store, "DROP TABLE IF EXISTS kept; CREATE TABLE kept AS TABLE eventstore; ALTER TABLE eventstore DISABLE TRIGGER USER")
	sql(t, store, change)
	chain, err := store.Verify(context.Background())
	sql(t, store, "DELETE FROM eventstore; ALTER TABLE eventstore ALTER COLUMN id SET GENERATED ALWAYS; "+
		"INSERT INTO eventstore OVERRIDING SYSTEM VALUE SELECT * FROM kept ORDER BY id; ALTER TABLE eventstore ENABLE TRIGGER USER")
	if err != nil {
		t.Fatal(err)
	}
	return Text(chain)
}

func report(brokenAt string, checked, unchecked int) string {
	broken := "null"
	if brokenAt != "" {
		broken = `"` + brokenAt + `"`
	}
	return fmt.Sprintf(`{"intact":%v,"brokenAt":%s,"checked":%d,"unchecked":%d}`, brokenAt == "", broken, checked, unchecked)
}

// blueprint-test: R7-14.intact-chain-verifies
func TestIntactChainVerifies(t *testing.T) {
	store := eight(t)
	if got := verdict(t, store, "SELECT 1"); got != report("", 8, 0) {
		t.Fatal(got)
	}
	links := zeros
	err := store.requests.within(context.Background(), ReadDeadline, func(ctx context.Context, c *pgx.Conn) error {
		rows, err := c.Query(ctx, "SELECT id, predecessor_hash, hash, hash_version FROM eventstore ORDER BY id")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			var predecessor, hash string
			var version int32
			if err := rows.Scan(&id, &predecessor, &hash, &version); err != nil {
				return err
			}
			if predecessor != links || version != 1 {
				t.Errorf("row %d links to %s with version %d", id, predecessor, version)
			}
			links = hash
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	empty, err := liveStore(t).Verify(context.Background())
	if err != nil || Text(empty) != report("", 0, 0) {
		t.Fatal(Text(empty), err)
	}
}

// blueprint-test: R7-14.changed-field-names-its-event
func TestChangedFieldNamesItsEvent(t *testing.T) {
	store := eight(t)
	for _, change := range []string{
		"subject = '/row/x'", "type = 'test.row.b'", "source = 'https://other'", "correlation_id = NULL", "causation_id = NULL", `payload = '{"n": 5}'`,
		"recorded_on = recorded_on + interval '1 microsecond'", "hash = repeat('1', 64)", "predecessor_hash = repeat('1', 64)",
	} {
		if got := verdict(t, store, "UPDATE eventstore SET "+change+" WHERE id = 4"); got != report("4", 8, 0) {
			t.Errorf("%s: %s", change, got)
		}
	}
	if got := verdict(t, store, "SELECT 1"); got != report("", 8, 0) {
		t.Errorf("taken back: %s", got)
	}
}

// blueprint-test: R7-14.removed-row-names-the-next
func TestRemovedRowNamesTheNext(t *testing.T) {
	store := eight(t)
	if got := verdict(t, store, "DELETE FROM eventstore WHERE id = 4"); got != report("5", 7, 0) {
		t.Error(got)
	}
	if got := verdict(t, store, "DELETE FROM eventstore WHERE id = 1"); got != report("2", 7, 0) {
		t.Error(got)
	}
}

// blueprint-test: R7-14.swapped-rows-name-the-lower-id
func TestSwappedRowsNameTheLowerId(t *testing.T) {
	store := eight(t)
	swap := "ALTER TABLE eventstore ALTER COLUMN id SET GENERATED BY DEFAULT; UPDATE eventstore SET id = 99 WHERE id = 4; " +
		"UPDATE eventstore SET id = 4 WHERE id = 5; UPDATE eventstore SET id = 5 WHERE id = 99"
	if got := verdict(t, store, swap); !strings.Contains(got, `"intact":false,"brokenAt":"4"`) {
		t.Error(got)
	}
}

// blueprint-test: R7-14.reset-version-names-its-row
func TestResetVersionNamesItsRow(t *testing.T) {
	store := eight(t)
	for _, version := range []string{"NULL", "2"} {
		if got := verdict(t, store, "UPDATE eventstore SET hash_version = "+version+" WHERE id = 4"); got != report("4", 8, 0) {
			t.Errorf("%s: %s", version, got)
		}
	}
}

// blueprint-test: R7-14.limits-are-as-stated
func TestLimitsAreAsStated(t *testing.T) {
	store := eight(t)
	if got := verdict(t, store, "DELETE FROM eventstore WHERE id = 8"); got != report("", 7, 0) {
		t.Error(got)
	}
	if got := verdict(t, store, "UPDATE eventstore SET hash_version = NULL WHERE id <= 3"); got != report("", 5, 3) {
		t.Error(got)
	}
}

// blueprint-test: R7-14.refused-append-leaves-the-chain-intact
func TestRefusedAppendLeavesTheChainIntact(t *testing.T) {
	store := eight(t)
	ctx := context.Background()
	fact := func(payload *Object) []Written { return []Written{{Type: "test.row.b", Payload: payload}} }
	err := store.Append(ctx, "/row/1", fact(NewObject()), []Precondition{UnchangedSince("/row/1", "")}, "corr", nil)
	if _, lost := err.(*PreconditionFailed); !lost {
		t.Fatalf("a broken precondition was %v", err)
	}
	// A refused payload draws an id and leaves a gap.
	sql(t, store, "ALTER TABLE eventstore ADD CONSTRAINT small CHECK (NOT payload ? 'big')")
	if err := store.Append(ctx, "/row/9", fact(NewObject("big", Number(1))), nil, "corr", nil); err == nil {
		t.Fatal("the store took a refused payload")
	}
	if err := store.Append(ctx, "/row/9", fact(NewObject()), nil, "corr", nil); err != nil {
		t.Fatal(err)
	}
	if head, err := store.Head(ctx); err != nil || *head <= 9 {
		t.Fatalf("no gap: %v %v", head, err)
	}
	chain, err := store.Verify(ctx)
	if err != nil || Text(chain) != report("", 9, 0) {
		t.Fatal(Text(chain), err)
	}
}

// blueprint-test: R8-11.null-correlation-is-none
func TestNullCorrelationIsNone(t *testing.T) {
	store := liveStore(t)
	sql(t, store, "INSERT INTO eventstore (subject, playhead, type, source, payload) VALUES ('/row/1', 1, 'test.row.a', 'https://it', '{}')")
	loaded, err := Load(context.Background(), store, "/row/1", func(ty string, payload any) (any, bool) { return payload, true })
	if err != nil || len(loaded.Events) != 1 {
		t.Fatal(loaded, err)
	}
	events, err := store.Recent(context.Background(), 1)
	if err != nil || strings.Contains(string(events[0].Data), "null") || strings.Contains(string(events[0].Data), "correlationid") {
		t.Fatal(events, err)
	}
	if err := store.Append(context.Background(), "/row/2", []Written{{Type: "test.row.a", Payload: NewObject()}}, nil, "", nil); err != nil {
		t.Fatal(err)
	}
	sql(t, store, `DO $$ BEGIN IF EXISTS (SELECT 1 FROM eventstore WHERE correlation_id = '' OR causation_id = '') THEN
		RAISE EXCEPTION 'an empty text was stored instead of null'; END IF; END $$`)
}

// A feed wakes on the notification of an append in another process, long before its poll.
func TestAFeedWakesOnAnotherProcessesAppend(t *testing.T) {
	store := liveStore(t)
	other, err := NewStore(store.config.ConnString(), "https://other")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	feed, err := store.Observe(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer feed.Close()
	time.Sleep(300 * time.Millisecond)
	started := time.Now()
	if err := other.Append(ctx, "/row/1", []Written{{Type: "test.row.a", Payload: NewObject()}}, nil, "corr", nil); err != nil {
		t.Fatal(err)
	}
	event, err := feed.Next(ctx)
	if err != nil || event.Subject != "/row/1" || *event.Playhead != 1 {
		t.Fatal(event, err)
	}
	if waited := time.Since(started); waited >= Poll {
		t.Fatalf("the feed woke after %s", waited)
	}
}
