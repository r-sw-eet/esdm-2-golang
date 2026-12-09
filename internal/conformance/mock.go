package conformance

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// MockSecret is the webhook secret the harness signs with and hands to the app as the route's variable.
const MockSecret = "c4-webhook-secret"

// MockKey is what an outbound call authenticates with: without its key the app does not send it.
const MockKey = "c4-outbound-key"

// MockRoute is one wired call: method, path and the capability it serves.
type MockRoute struct {
	Method, Path, Capability string
}

// Wiring is what the wiring of a scenario needs from the harness (0010).
type Wiring struct {
	Outbound map[string][]MockRoute
	// Bases are the variable a `base-url: ${NAME}` reads, per system.
	Bases map[string]string
	// Keys are the variables the outbound calls read their credential from; Secrets those of the inbound routes.
	Keys, Secrets []string
	// Headers are the header a route's token travels in, by route path without its leading slash.
	Headers map[string]string
}

// LoadWiring reads the `outbound/` and `inbound/` files of a wiring folder.
func LoadWiring(dir string) (*Wiring, error) {
	w := &Wiring{Outbound: map[string][]MockRoute{}, Bases: map[string]string{}, Headers: map[string]string{}}
	for _, side := range []string{"outbound", "inbound"} {
		entries, err := os.ReadDir(filepath.Join(dir, side))
		if err != nil {
			continue
		}
		var names []string
		for _, e := range entries {
			name := e.Name()
			if (strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml")) && strings.Count(name, ".") == 1 {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		for _, name := range names {
			raw, err := LoadYAML(filepath.Join(dir, side, name))
			if err != nil {
				return nil, err
			}
			doc, _ := raw.(*pure.Object)
			system, ok := doc.At("system").(string)
			if !ok {
				system, _, _ = strings.Cut(name, ".")
			}
			if side == "outbound" {
				calls, _ := doc.At("calls").(*pure.Object)
				var routes []MockRoute
				for _, capability := range calls.Keys() {
					call, _ := calls.At(capability).(*pure.Object)
					method, ok := call.At("method").(string)
					if !ok {
						method = "POST"
					}
					path, ok := call.At("path").(string)
					if !ok {
						path = "/"
					}
					routes = append(routes, MockRoute{Method: strings.ToUpper(method), Path: path, Capability: capability})
				}
				base := baseEnv(system)
				if url, ok := doc.At("base-url").(string); ok {
					if inner, cut := strings.CutPrefix(url, "${"); cut && strings.HasSuffix(inner, "}") {
						base = strings.TrimSuffix(inner, "}")
					}
				}
				w.Bases[system] = base
				if auth, ok := doc.At("auth").(*pure.Object); ok {
					if env, ok := auth.At("env").(string); ok {
						w.Keys = append(w.Keys, env)
					}
				}
				w.Outbound[system] = routes
				continue
			}
			routes, _ := doc.At("routes").(*pure.Object)
			for _, key := range routes.Keys() {
				route, _ := routes.At(key).(*pure.Object)
				header := "Authorization"
				if token, ok := route.At("token").(*pure.Object); ok {
					if env, ok := token.At("env").(string); ok {
						w.Secrets = append(w.Secrets, env)
					}
					if h, ok := token.At("header").(string); ok {
						header = h
					}
				}
				path, _ := route.At("path").(string)
				w.Headers[strings.TrimLeft(path, "/")] = header
			}
		}
	}
	return w, nil
}

func baseEnv(system string) string {
	var b strings.Builder
	for _, c := range system {
		switch {
		case 'a' <= c && c <= 'z':
			b.WriteRune(c - 'a' + 'A')
		case 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
			b.WriteRune(c)
		default:
			b.WriteByte('_')
		}
	}
	return b.String() + "_BASE_URL"
}

// SignatureHeader is the header a route reads its signature from, `X-Signature` when the route is not wired.
func (w *Wiring) SignatureHeader(path string) string {
	if w != nil {
		if h, ok := w.Headers[strings.TrimLeft(path, "/")]; ok {
			return h
		}
	}
	return "X-Signature"
}

// Environment is what the app needs: each system's base URL on the mock, each credential, each route secret.
func (w *Wiring) Environment(mockBase string) [][2]string {
	systems := make([]string, 0, len(w.Bases))
	for system := range w.Bases {
		systems = append(systems, system)
	}
	sort.Strings(systems)
	var env [][2]string
	for _, system := range systems {
		env = append(env, [2]string{w.Bases[system], mockBase + "/" + system})
	}
	for _, k := range w.Keys {
		env = append(env, [2]string{k, MockKey})
	}
	for _, s := range w.Secrets {
		env = append(env, [2]string{s, MockSecret})
	}
	return env
}

// Sign is the lower-case hex HMAC-SHA256 of the raw body: the signature a generated route checks.
func Sign(body []byte) string {
	mac := hmac.New(sha256.New, []byte(MockSecret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

type attempts struct{ count, order int }

// Mock stands in for every outbound system at `/<system>/<path>`: the first call of a capability answers 500, every
// later one 200, and the attempts are counted. No real provider is contacted.
type Mock struct {
	Wiring *Wiring
	server *http.Server
	mu     sync.Mutex
	seen   map[[2]string]*attempts
	total  int
}

// StartMock serves on all interfaces, so the app's container reaches it through the host gateway.
func StartMock(port int, wiring *Wiring) (*Mock, error) {
	listener, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", port))
	if err != nil {
		return nil, fmt.Errorf("mock port %d is taken: %w", port, err)
	}
	m := &Mock{Wiring: wiring, seen: map[[2]string]*attempts{}}
	m.server = &http.Server{Handler: http.HandlerFunc(m.serve)}
	go func() {
		if err := m.server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(os.Stderr, "  WARN mock: %v\n", err)
		}
	}()
	return m, nil
}

// Close stops the mock.
func (m *Mock) Close() { _ = m.server.Close() }

// Read is `mock/<system>/calls`: the capability called last and its attempts.
func (m *Mock) Read(path string) any {
	system, _, _ := strings.Cut(strings.TrimPrefix(path, "mock/"), "/")
	m.mu.Lock()
	defer m.mu.Unlock()
	var last *attempts
	capability := ""
	for key, a := range m.seen {
		if key[0] == system && (last == nil || a.order > last.order) {
			last, capability = a, key[1]
		}
	}
	if last == nil {
		return pure.NewObject("capability", nil, "attempts", pure.Number(0))
	}
	return pure.NewObject("capability", capability, "attempts", pure.Number(last.count))
}

func (m *Mock) answer(method, path string) int {
	trimmed, _, _ := strings.Cut(path, "?")
	system, rest, _ := strings.Cut(strings.TrimLeft(trimmed, "/"), "/")
	rest = "/" + rest
	var capability string
	for _, r := range m.Wiring.Outbound[system] {
		if r.Method == method && r.Path == rest {
			capability = r.Capability
			break
		}
	}
	if capability == "" {
		return http.StatusNotFound
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.total++
	key := [2]string{system, capability}
	a := m.seen[key]
	if a == nil {
		a = &attempts{}
		m.seen[key] = a
	}
	a.count++
	a.order = m.total
	if a.count == 1 {
		return http.StatusInternalServerError
	}
	return http.StatusOK
}

func (m *Mock) serve(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	asked := strings.TrimLeft(r.URL.RequestURI(), "/")
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodGet && strings.HasPrefix(asked, "mock/") {
		_, _ = io.WriteString(w, pure.Text(m.Read(asked)))
		return
	}
	status := m.answer(r.Method, r.URL.RequestURI())
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `{"status":%d}`, status)
}
