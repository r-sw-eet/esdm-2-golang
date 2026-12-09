package esdm

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// vectorCase is one case of a shared vector file.
type vectorCase struct {
	id     string
	input  *Object
	expect *Object
}

// loadVectors reads a vector file of the family from FAMILY_DIR or from esdm-extensions beside this repository; a field
// the runner does not know would go unchecked, so it fails.
func loadVectors(t *testing.T, name string, inputs ...string) []vectorCase {
	t.Helper()
	dir := os.Getenv("FAMILY_DIR")
	if dir == "" {
		dir = filepath.Join("..", "..", "..", "..", "esdm-extensions", "blueprint")
	}
	text, err := os.ReadFile(filepath.Join(dir, "vectors", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	read, err := ParseJSON(text)
	if err != nil {
		t.Fatal(err)
	}
	top, _ := read.(*Object)
	var cases []vectorCase
	for _, item := range top.At("cases").([]any) {
		c := item.(*Object)
		in, out := c.At("input").(*Object), c.At("expect").(*Object)
		for _, key := range in.Keys() {
			known := false
			for _, field := range inputs {
				known = known || field == key
			}
			if !known {
				t.Fatalf("%s: case %s has the input %q the runner does not know", name, c.At("id"), key)
			}
		}
		cases = append(cases, vectorCase{id: c.At("id").(string), input: in, expect: out})
	}
	return cases
}

func told(f *Failure) string {
	switch {
	case f.Kind == Transient:
		return "transient"
	case f.Misconfigured:
		return "misconfigured"
	case f.Kind == Refusal:
		return "final"
	}
	return "counted"
}

func appError(code string) *APIError {
	switch code {
	case "ILLEGAL_TRANSITION":
		return IllegalTransitionOf("probe", "").API()
	case "GUARD_VIOLATION":
		return GuardViolationOf("probe", "x > 1").API()
	case "INVARIANT_VIOLATION":
		return InvariantViolation("probe", "stock", "x > 1")
	case "SUBJECT_NOT_PRISTINE":
		return SubjectNotPristine("/row/1")
	case "INVALID_ID":
		return InvalidId()
	case "INVALID_INPUT":
		return InvalidInput("probe")
	case "SCHEMA_MISMATCH":
		return SchemaMismatch("probe")
	case "CONCURRENCY_CONFLICT":
		return ConcurrencyConflict("probe")
	case "CONCURRENT_WRITE":
		return ConcurrentWrite("probe", "stock", BoundaryAttempts)
	}
	panic("the runner does not know " + code)
}

// around is an error of no driver with another one behind it.
type around struct{ cause error }

func (a around) Error() string { return "around" }
func (a around) Unwrap() error { return a.cause }

// standIn is a server on a local port that does with each connection what serve says.
func standIn(t *testing.T, serve func(net.Conn)) string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go serve(conn)
		}
	}()
	return "http://" + listener.Addr().String()
}

// asked reads one request from the connection.
func asked(conn net.Conn) bool {
	request, err := http.ReadRequest(bufio.NewReader(conn))
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, request.Body)
	return true
}

// mongoClient is a client of the read store of the tests, named so a fail point finds only its commands.
func mongoClient(t *testing.T, name string, configure func(*options.ClientOptions)) *mongo.Client {
	opts := options.Client().ApplyURI(os.Getenv("ESDM_IT_MONGO_URL")).SetAppName(name).SetServerSelectionTimeout(5 * time.Second)
	if configure != nil {
		configure(opts)
	}
	client, err := mongo.Connect(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Disconnect(context.Background()) })
	return client
}

// mongoServerError is the driver's error for a code and labels the server answers a find with.
func mongoServerError(t *testing.T, code int64, labels []any) error {
	name := fmt.Sprintf("classify-%d-%d", code, time.Now().UnixNano())
	// Without a retry of the read, the driver does not wait for the server it marked unknown.
	asking := mongoClient(t, name, func(o *options.ClientOptions) { o.SetRetryReads(false) })
	telling := mongoClient(t, name+"-admin", nil)
	ctx := context.Background()
	data := bson.D{{Key: "failCommands", Value: bson.A{"find"}}, {Key: "errorCode", Value: code}, {Key: "appName", Value: name}}
	if len(labels) > 0 {
		data = append(data, bson.E{Key: "errorLabels", Value: labels})
	}
	admin := telling.Database("admin")
	point := bson.D{{Key: "configureFailPoint", Value: "failCommand"}, {Key: "mode", Value: bson.D{{Key: "times", Value: 1}}}, {Key: "data", Value: data}}
	if err := admin.RunCommand(ctx, point).Err(); err != nil {
		t.Fatalf("no fail point: %v", err)
	}
	defer admin.RunCommand(ctx, bson.D{{Key: "configureFailPoint", Value: "failCommand"}, {Key: "mode", Value: "off"}})
	err := asking.Database("classify").Collection("rows").FindOne(ctx, bson.D{}).Err()
	if err == nil || errors.Is(err, mongo.ErrNoDocuments) {
		t.Fatalf("the server answered the find: %v", err)
	}
	return err
}

// mongoPoolTimeout is the driver's error when no connection of a full pool is free in time.
func mongoPoolTimeout(t *testing.T) error {
	client := mongoClient(t, "classify-pool", func(o *options.ClientOptions) { o.SetMaxPoolSize(1) })
	ctx := context.Background()
	if err := client.Ping(ctx, nil); err != nil {
		t.Fatal(err)
	}
	busy := make(chan struct{})
	go func() {
		defer close(busy)
		_ = client.Database("admin").RunCommand(ctx, bson.D{{Key: "sleep", Value: 1}, {Key: "millis", Value: 1500}}).Err()
	}()
	time.Sleep(200 * time.Millisecond)
	short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	err := client.Ping(short, nil)
	<-busy
	if err == nil {
		t.Fatal("the full pool gave a connection")
	}
	return err
}

// blueprint-test: V.classify
func TestVClassify(t *testing.T) {
	cases := loadVectors(t, "classify", "source", "sqlstate", "store", "code", "labels", "status", "body", "failure", "errorCode", "message", "links", "root")
	live := os.Getenv("ESDM_IT_MONGO_URL") != ""
	passed, otherStore, noStore := 0, 0, 0
	for _, c := range cases {
		in := c.input
		root := in
		if in.At("source") == "wrapped" {
			root = in.At("root").(*Object)
		}
		if !ofThisStore(root) {
			otherStore++
			continue
		}
		needsMongo := in.At("source") == "mongodb" || in.At("source") == "pool" && in.At("store") == "mongodb"
		if needsMongo && !live {
			noStore++
			continue
		}
		ok := t.Run(c.id, func(t *testing.T) {
			failure, handled := storeCase(t, in)
			switch {
			case handled:
			case in.At("source") == "app":
				failure = Classify(appError(in.At("errorCode").(string)))
			case in.At("source") == "handler":
				failure = Classify(errors.New(in.At("message").(string)))
			case in.At("source") == "wrapped":
				links, _ := in.At("links").(interface{ Int64() (int64, error) }).Int64()
				var err error = &url.Error{Op: "Post", URL: "http://127.0.0.1:1", Err: &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}}
				err = errors.Unwrap(errors.Unwrap(err.(*url.Error).Err))
				for range links {
					err = around{err}
				}
				failure = Classify(err)
			case in.At("source") == "mongodb":
				code, _ := in.At("code").(interface{ Int64() (int64, error) }).Int64()
				labels, _ := in.At("labels").([]any)
				failure = Classify(mongoServerError(t, code, labels))
			case in.At("source") == "pool":
				failure = Classify(mongoPoolTimeout(t))
			default:
				t.Fatalf("the runner does not know the source %v", in.At("source"))
			}
			if got, want := told(failure), c.expect.At("value"); got != want {
				t.Errorf("%s: got %s, want %s (%s)", c.id, got, want, failure.Message)
			}
		})
		if ok {
			passed++
		}
	}
	t.Logf("V.classify on %s: %d of %d cases passed, %d of the other target, %d need a live store", thisStore, passed, len(cases), otherStore, noStore)
}
