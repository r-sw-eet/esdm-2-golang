//go:build !postgres

package esdm

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"syscall"
	"testing"
	"time"
)

const thisStore = "eventsourcingdb"

// liveStore is the EventSourcingDB of the tests, started by scripts/stores.sh.
func liveStore(t *testing.T) *Store {
	t.Helper()
	url := os.Getenv("ESDM_IT_ESDB_URL")
	if url == "" {
		t.Skip("ESDM_IT_ESDB_URL is not set: eval \"$(scripts/stores.sh up)\"")
	}
	store, err := NewStore(url, os.Getenv("ESDM_IT_ESDB_TOKEN"), "https://it")
	if err != nil {
		t.Fatal(err)
	}
	if failure := store.Check(context.Background()); failure != nil {
		t.Fatal(failure)
	}
	return store
}

// ofThisStore tells a case of this store, or of none.
func ofThisStore(root *Object) bool {
	return root.At("source") != "postgresql" && root.At("store") != "postgresql"
}

// storeCase is the failure of a case that goes through this store's client: false for a case of no store.
func storeCase(t *testing.T, in *Object) (*Failure, bool) {
	switch in.At("source") {
	case "eventsourcingdb", "transport":
		return storeAnswer(t, in), true
	}
	return nil, false
}

func reply(status int, body string) func(net.Conn) {
	return func(conn net.Conn) {
		defer conn.Close()
		if asked(conn) {
			_, _ = fmt.Fprintf(conn, "HTTP/1.1 %d %s\r\nServer: EventSourcingDB/1.3.0\r\nContent-Type: application/x-ndjson\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
				status, http.StatusText(status), len(body), body)
		}
	}
}

func errorItem(code string) string {
	return fmt.Sprintf(`{"type":"error","data":{"code":"https://docs.eventsourcingdb.io/errors/%s","description":"refused","details":{}}}`+"\n"+`{"type":"end","data":{}}`+"\n", code)
}

// storeAnswer is what the write path makes of the store's answer for a case of the sources eventsourcingdb and transport.
func storeAnswer(t *testing.T, in *Object) *Failure {
	failure, _ := in.At("failure").(string)
	var url string
	var roots *Store
	switch {
	case in.At("source") == "eventsourcingdb" && in.At("code") != nil:
		url = standIn(t, reply(http.StatusOK, errorItem(in.At("code").(string))))
	case in.At("source") == "eventsourcingdb":
		status, _ := in.At("status").(interface{ Int64() (int64, error) }).Int64()
		url = standIn(t, reply(int(status), in.At("body").(string)))
	case failure == "connection-refused":
		url = "http://127.0.0.1:1"
	case failure == "broken-pipe":
		broken := &net.OpError{Op: "write", Net: "tcp", Err: os.NewSyscallError("write", syscall.EPIPE)}
		return Classify(refused(&StoreError{Err: broken}, func() *APIError { return ConcurrencyConflict("probe") }))
	case failure == "connection-reset":
		url = standIn(t, func(conn net.Conn) {
			asked(conn)
			_ = conn.(*net.TCPConn).SetLinger(0)
			_ = conn.Close()
		})
	case failure == "closed-by-peer":
		url = standIn(t, func(conn net.Conn) {
			asked(conn)
			_ = conn.Close()
		})
	case failure == "body-ends-early":
		url = standIn(t, func(conn net.Conn) {
			defer conn.Close()
			asked(conn)
			_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nServer: EventSourcingDB/1.3.0\r\nConnection: close\r\n\r\n")
		})
	case failure == "timeout":
		stall = 300 * time.Millisecond
		t.Cleanup(func() { stall = Stall })
		url = standIn(t, func(conn net.Conn) {
			asked(conn)
			time.Sleep(2 * time.Second)
			_ = conn.Close()
		})
	case failure == "malformed-http":
		url = standIn(t, func(conn net.Conn) {
			defer conn.Close()
			asked(conn)
			_, _ = io.WriteString(conn, "NOT HTTP AT ALL\r\n\r\n")
		})
	case failure == "tls-closed-by-peer", failure == "tls-certificate":
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			conn, _, _ := w.(http.Hijacker).Hijack()
			_ = conn.Close()
		}))
		server.StartTLS()
		t.Cleanup(server.Close)
		url = server.URL
		if failure == "tls-closed-by-peer" {
			pool := server.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
			store, _ := NewStore(url, "token", "https://it")
			roots = store.WithTLS(pool)
		}
	case failure == "tls-handshake":
		url = "https" + standIn(t, func(conn net.Conn) {
			defer conn.Close()
			_, _ = conn.Read(make([]byte, 4096))
			_, _ = io.WriteString(conn, "HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		})[4:]
	case failure == "tls-version":
		url = "https" + standIn(t, func(conn net.Conn) {
			defer conn.Close()
			_, _ = conn.Read(make([]byte, 4096))
			_, _ = conn.Write([]byte("\x15\x03\x03\x00\x02\x02\x46"))
		})[4:]
	default:
		t.Fatalf("the runner does not know the failure %q", failure)
	}
	store := roots
	if store == nil {
		var err error
		if store, err = NewStore(url, "token", "https://it"); err != nil {
			t.Fatal(err)
		}
	}
	err := store.Append(context.Background(), "/row/1", []Written{{Type: "test.row.a", Payload: NewObject()}}, nil, "corr", nil)
	if err == nil {
		t.Fatal("the store took the write")
	}
	return Classify(refused(err, func() *APIError { return ConcurrencyConflict("probe") }))
}
