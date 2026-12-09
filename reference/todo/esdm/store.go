//go:build !postgres

package esdm

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Stall is how long an open request or stream may hear nothing before it counts as a lost connection: the server sends
// a heartbeat every second while a feed waits. A write ends within it as a whole.
const Stall = 10 * time.Second

// stall is Stall, shorter in a test of a silent store.
var stall = Stall

// tokenVerified is the type of the event with which EventSourcingDB answers a valid token.
const tokenVerified = "io.eventsourcingdb.api.token-verified"

// methodQuery is the method with which the v2 API reads.
const methodQuery = "QUERY"

var (
	errStalled = errors.New("the event store sent nothing within the stall timeout")
	errCutOff  = errors.New("the answer of the event store ended before its end item")
)

// StoreError is an answer of the event store that is no success: a status other than 200, or an error item.
type StoreError struct {
	Status int
	// Code is the last part of the code of an error item.
	Code        string
	Description string
	// NotStore marks an answer without the Server header of EventSourcingDB: a proxy or a gateway in between.
	NotStore bool
	// Err is the failure of the transport, when no answer came.
	Err error
}

func (e *StoreError) Error() string {
	switch {
	case e.Err != nil:
		return "event store: " + e.Err.Error()
	case e.Code != "":
		return fmt.Sprintf("event store: %s: %s", e.Code, e.Description)
	case e.NotStore:
		return fmt.Sprintf("event store: an answer %d that does not come from EventSourcingDB", e.Status)
	}
	return fmt.Sprintf("event store: answered %d: %s", e.Status, e.Description)
}

func (e *StoreError) Unwrap() error {
	return e.Err
}

// is tells whether the store answered with one of these codes: the last part of the code counts, never the text.
func (e *StoreError) is(codes ...string) bool {
	for _, code := range codes {
		if e.Code == code {
			return true
		}
	}
	return false
}

func lastPart(code string) string {
	return code[strings.LastIndex(code, "/")+1:]
}

// takesNothingNow is a store that takes no request or no write for now and says so by a code in an answer 200.
func (e *StoreError) takesNothingNow() bool {
	return e.is("server-shutting-down", "store-read-only", "disk-full", "restore-in-progress", "store-failed", "indexes-rebuilding")
}

func briefly(status int) bool {
	return status == http.StatusTooManyRequests || status >= 500
}

// classify is M1 `classify`: an outage, a store going down or asking to slow down, a lost race or a cut-off stream is
// transient; a refused token or license is a setting; anything else counts. A transport failure is judged further down.
func (e *StoreError) classify() *Failure {
	if e.Err != nil {
		return nil
	}
	misconfigured := e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden || e.is("license-invalid", "capacity-exceeded")
	transient := briefly(e.Status) || e.NotStore || e.takesNothingNow() || e.is("precondition-violated")
	return storeFailure(transient, misconfigured, e.Error())
}

// tooLarge is what the store says of an event above its limit, or of a query with such a text in it.
func (e *StoreError) tooLarge() bool {
	return e.Status == http.StatusRequestEntityTooLarge || e.is("event-too-large", "query-too-long")
}

// Precondition is one condition of a write, as the v2 API takes it.
type Precondition struct {
	Type    string            `json:"type"`
	Payload map[string]string `json:"payload"`
}

// IsSubjectPristine holds while the subject has no event.
func IsSubjectPristine(subject string) Precondition {
	return Precondition{Type: "isSubjectPristine", Payload: map[string]string{"subject": subject}}
}

// IsSubjectOnEventId holds while the newest event of the subject is the one with this id.
func IsSubjectOnEventId(subject, id string) Precondition {
	return Precondition{Type: "isSubjectOnEventId", Payload: map[string]string{"subject": subject, "eventId": id}}
}

// UnchangedSince guards a write after a load: the subject must still be where it was read.
func UnchangedSince(subject, token string) Precondition {
	if token == "" {
		return IsSubjectPristine(subject)
	}
	return IsSubjectOnEventId(subject, token)
}

// Store is the event store on EventSourcingDB, over the v2 API only. The client is the app's own: the official one
// falls back to the v1 API when the server answers its ping with 404 or 405, and nothing can hold it to v2.
type Store struct {
	url    *url.URL
	token  string
	source string
	http   *http.Client
}

// NewStore is the store at a URL; nothing is called yet.
func NewStore(rawURL, token, source string) (*Store, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" || parsed.Host == "" {
		return nil, fmt.Errorf("%q is no http or https URL", rawURL)
	}
	return &Store{url: parsed, token: token, source: source, http: &http.Client{Transport: transport(nil)}}, nil
}

// WithTLS is the same store trusting these roots, for a test of the transport.
func (s *Store) WithTLS(roots *x509.CertPool) *Store {
	copied := *s
	copied.http = &http.Client{Transport: transport(roots)}
	return &copied
}

func transport(roots *x509.CertPool) *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = (&net.Dialer{Timeout: Stall, KeepAlive: 30 * time.Second}).DialContext
	t.TLSHandshakeTimeout = Stall
	t.ResponseHeaderTimeout = 0
	t.MaxIdleConnsPerHost = 64
	if roots != nil {
		t.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	return t
}

// Host is the host and port of the store, for the boot check that it resolves.
func (s *Store) Host() (string, string) {
	port := s.url.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[s.url.Scheme]
	}
	return s.url.Hostname(), port
}

// guard ends a call that hears nothing for Stall; every byte that arrives starts the clock again.
type guard struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
	timer  *time.Timer
	mu     sync.Mutex
}

func newGuard(parent context.Context) *guard {
	ctx, cancel := context.WithCancelCause(parent)
	g := &guard{ctx: ctx, cancel: cancel}
	g.timer = time.AfterFunc(stall, func() { cancel(errStalled) })
	return g
}

func (g *guard) heard() {
	g.mu.Lock()
	g.timer.Reset(stall)
	g.mu.Unlock()
}

func (g *guard) end() {
	g.timer.Stop()
	g.cancel(nil)
}

// failed is the error of a call, the stall when the guard ended it.
func (g *guard) failed(err error) error {
	if cause := context.Cause(g.ctx); errors.Is(cause, errStalled) {
		return &StoreError{Err: errStalled}
	}
	var store *StoreError
	if errors.As(err, &store) {
		return err
	}
	return &StoreError{Err: err}
}

type heardReader struct {
	body io.Reader
	g    *guard
}

func (r heardReader) Read(p []byte) (int, error) {
	n, err := r.body.Read(p)
	if n > 0 {
		r.g.heard()
	}
	return n, err
}

// send sends one request; an answer that is not 200 is a StoreError, the body of a 200 is the caller's to close.
func (s *Store) send(g *guard, method, path string, body any) (*http.Response, error) {
	text, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(g.ctx, method, s.url.JoinPath(path).String(), bytes.NewReader(text))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+s.token)
	request.Header.Set("Content-Type", "application/json")
	// A write is sent once: without GetBody no transport sends it again by itself.
	request.GetBody = nil
	response, err := s.http.Do(request)
	if err != nil {
		return nil, g.failed(err)
	}
	g.heard()
	fromStore := strings.HasPrefix(response.Header.Get("Server"), "EventSourcingDB/")
	if response.StatusCode == http.StatusOK && fromStore {
		return response, nil
	}
	defer response.Body.Close()
	described, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
	return nil, &StoreError{Status: response.StatusCode, Description: strings.TrimSpace(string(described)), NotStore: !fromStore && !briefly(response.StatusCode)}
}

type item struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

// items reads a finite answer of the v2 API: an error item ends it with its error, and one without its end item was
// cut off.
func items(g *guard, body io.Reader, each func(item) (bool, error)) error {
	lines := bufio.NewReaderSize(heardReader{body, g}, 64*1024)
	for {
		line, err := lines.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var read item
			if json.Unmarshal(line, &read) != nil {
				if err != nil {
					return g.failed(errCutOff)
				}
				return &StoreError{Status: http.StatusOK, Description: "an answer line that is no JSON"}
			}
			switch read.Type {
			case "heartbeat":
			case "end":
				return nil
			case "error":
				var told struct {
					Code        string `json:"code"`
					Description string `json:"description"`
				}
				_ = json.Unmarshal(read.Data, &told)
				return &StoreError{Status: http.StatusOK, Code: lastPart(told.Code), Description: told.Description}
			default:
				more, failed := each(read)
				if failed != nil || !more {
					return failed
				}
			}
		}
		if err == io.EOF {
			return g.failed(errCutOff)
		}
		if err != nil {
			return g.failed(err)
		}
	}
}

// Check is one authenticated call: the store answers and takes the app's token. EventSourcingDB is known by its token
// answer; the whole answer is read within Stall.
func (s *Store) Check(ctx context.Context) *Failure {
	ctx, cancel := context.WithTimeoutCause(ctx, stall, errStalled)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url.JoinPath("/api/v2/system/verify-token").String(), strings.NewReader("{}"))
	if err != nil {
		return MisconfiguredFailure(err.Error())
	}
	request.Header.Set("Authorization", "Bearer "+s.token)
	request.Header.Set("Content-Type", "application/json")
	unreachable := func(err error) *Failure {
		if errors.Is(context.Cause(ctx), errStalled) {
			return TransientFailure(fmt.Sprintf("the event store gave no answer within %d s", Stall/time.Second))
		}
		return Classify(&StoreError{Err: err})
	}
	response, err := s.http.Do(request)
	if err != nil {
		return unreachable(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return unreachable(err)
	}
	status := response.StatusCode
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return MisconfiguredFailure(fmt.Sprintf("the event store refused the API token (%d)", status))
	case briefly(status):
		return TransientFailure(fmt.Sprintf("the event store answered %d", status))
	case status < 200 || status > 299:
		return FatalFailure(fmt.Sprintf("the event store refused the token check (%d)", status))
	}
	var answer struct {
		Type string `json:"type"`
		Data struct {
			Type string `json:"type"`
			Code string `json:"code"`
		} `json:"data"`
	}
	_ = json.Unmarshal(body, &answer)
	switch {
	case answer.Data.Type == tokenVerified:
		return nil
	case answer.Type == "error" && answer.Data.Code != "":
		told := &StoreError{Status: http.StatusOK, Code: lastPart(answer.Data.Code)}
		if told.takesNothingNow() {
			return TransientFailure("the event store answered " + told.Code)
		}
		return MisconfiguredFailure(fmt.Sprintf("the event store refused the token check (%s)", told.Code))
	}
	return MisconfiguredFailure(fmt.Sprintf("%s is not an EventSourcingDB: its answer is not %s", s.url, tokenVerified))
}

type readOptions struct {
	Recursive  bool   `json:"recursive"`
	Order      string `json:"order,omitempty"`
	LowerBound *bound `json:"lowerBound,omitempty"`
	UpperBound *bound `json:"upperBound,omitempty"`
}

// bound is one end of a range of event ids.
type bound struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}

// read gives every event of a subject to each, until it says no more.
func (s *Store) read(ctx context.Context, subject string, options readOptions, each func(StoredEvent) bool) error {
	g := newGuard(ctx)
	defer g.end()
	response, err := s.send(g, methodQuery, "/api/v2/data/read-events", map[string]any{"subject": subject, "options": options})
	if err != nil {
		return err
	}
	defer response.Body.Close()
	return items(g, response.Body, func(read item) (bool, error) {
		if read.Type != "event" {
			return true, nil
		}
		var event StoredEvent
		if err := json.Unmarshal(read.Data, &event); err != nil {
			return false, &StoreError{Status: http.StatusOK, Description: "an event that is not one: " + err.Error()}
		}
		return each(event), nil
	})
}

// Load is M1 `load`: the events of one subject. A subject the store refuses as malformed holds no event, so it loads as
// an unknown one.
func Load[E any](ctx context.Context, s *Store, subject string, decode Decoder[E]) (Loaded[E], error) {
	var loaded Loaded[E]
	err := s.read(ctx, subject, readOptions{}, func(event StoredEvent) bool {
		if decode != nil {
			if domain, ok := decode(event.Type, event.Payload()); ok {
				loaded.Events = append(loaded.Events, domain)
			}
		}
		if causation := event.Causation(); causation != "" {
			loaded.Causations = append(loaded.Causations, causation)
		}
		loaded.Token = event.ID
		return true
	})
	var store *StoreError
	if errors.As(err, &store) && store.is("subject-malformed") && loaded.Token == "" {
		return Loaded[E]{}, nil
	}
	if err != nil {
		return Loaded[E]{}, err
	}
	return loaded, nil
}

// Append is M1 `append`. causation names the reaction that sent the command; it is stored with every event, so a
// replay of the reaction can tell that its effect is already there. The write is sent once and ends within Stall.
func (s *Store) Append(ctx context.Context, subject string, events []Written, preconditions []Precondition, correlationID string, causation *string) error {
	if appendBegins != nil {
		appendBegins(subject)
	}
	meta := NewObject("correlationid", correlationID)
	if causation != nil {
		meta.Set("causationid", *causation)
	}
	candidates := make([]map[string]any, len(events))
	for i, event := range events {
		if err := CheckPayload(event.Type, event.Payload); err != nil {
			return err
		}
		candidates[i] = map[string]any{
			"source": s.source, "subject": subject, "type": event.Type,
			"data": NewObject("payload", event.Payload, "nimbusMeta", meta),
		}
		traced(ctx, candidates[i])
		if text, err := json.Marshal(candidates[i]); err == nil {
			EventSize(ctx, len(text))
		}
	}
	if preconditions == nil {
		preconditions = []Precondition{}
	}
	ctx, cancel := context.WithTimeoutCause(ctx, stall, errStalled)
	defer cancel()
	g := newGuard(ctx)
	defer g.end()
	err := StoreCall(ctx, "writeEvents", func(context.Context) error {
		response, err := s.send(g, http.MethodPost, "/api/v2/data/write-events", map[string]any{"events": candidates, "preconditions": preconditions})
		if err == nil {
			defer response.Body.Close()
			err = items(g, response.Body, func(item) (bool, error) { return true, nil })
		}
		if err != nil && errors.Is(context.Cause(ctx), errStalled) {
			err = &StoreError{Err: errStalled}
		}
		return err
	})
	var store *StoreError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &store) && store.is("precondition-violated"):
		return &PreconditionFailed{Description: store.Description}
	case errors.As(err, &store) && store.is("subject-malformed"):
		return ErrMalformedSubject
	}
	return err
}

// Recent is the newest count events, newest first.
func (s *Store) Recent(ctx context.Context, count int) ([]StoredEvent, error) {
	var events []StoredEvent
	err := s.read(ctx, "/", readOptions{Recursive: true, Order: "antichronological"}, func(event StoredEvent) bool {
		events = append(events, event)
		return len(events) < count
	})
	return events, err
}

// Events is every event of a subject, oldest first.
func (s *Store) Events(ctx context.Context, subject string, recursive bool) ([]StoredEvent, error) {
	var events []StoredEvent
	err := s.read(ctx, subject, readOptions{Recursive: recursive}, func(event StoredEvent) bool {
		events = append(events, event)
		return true
	})
	return events, err
}

// Probe is M1 `probe`, one try of the boot check: the host resolves and the store takes the app's token. A host that
// does not resolve at boot is a setting to fix, whatever the name server says of it.
func (s *Store) Probe(ctx context.Context) *Failure {
	host, _ := s.Host()
	found, err := net.DefaultResolver.LookupHost(ctx, host)
	if err != nil || len(found) == 0 {
		why := "no address"
		if err != nil {
			why = err.Error()
		}
		return MisconfiguredFailure(fmt.Sprintf("%s does not resolve: %s", host, why))
	}
	return s.Check(ctx)
}

// storeTooLarge is the store's text for an event above its limit.
func storeTooLarge(err error) (string, bool) {
	var store *StoreError
	if errors.As(err, &store) && store.tooLarge() {
		return store.Description, true
	}
	return "", false
}

// storeLink is what the store says of one link of a cause chain, nil when the link is none of its own.
func storeLink(link error) *Failure {
	switch e := link.(type) {
	case *StoreError:
		return e.classify()
	}
	if link == errStalled || link == errCutOff {
		return TransientFailure(link.Error())
	}
	return nil
}
