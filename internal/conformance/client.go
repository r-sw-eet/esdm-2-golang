package conformance

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// Client is a small JSON client for the api under test.
type Client struct {
	Base string
	http *http.Client
}

// Reply is a status and a body: JSON when it parses, the raw text otherwise, nil when empty.
type Reply struct {
	Status int
	Body   any
}

// NewClient talks to a base URL such as `http://127.0.0.1:18160`.
func NewClient(base string) *Client {
	return &Client{Base: strings.TrimSuffix(base, "/"), http: &http.Client{Timeout: 15 * time.Second}}
}

// Get reads a path relative to the base.
func (c *Client) Get(path string) (Reply, error) {
	return c.send(http.MethodGet, path, "", nil)
}

// Post sends a body as JSON; a nil body is an empty request body, as the oracle sends it.
func (c *Client) Post(path string, body any) (Reply, error) {
	raw := ""
	if body != nil {
		raw = pure.Text(body)
	}
	return c.PostRaw(path, raw, nil)
}

// PostRaw sends a raw JSON text with extra headers, so a signature covers exactly the bytes sent.
func (c *Client) PostRaw(path, raw string, headers map[string]string) (Reply, error) {
	return c.send(http.MethodPost, path, raw, headers)
}

func (c *Client) send(method, path, raw string, headers map[string]string) (Reply, error) {
	url := c.Base + "/" + path
	var body io.Reader
	if method == http.MethodPost {
		body = strings.NewReader(raw)
	}
	request, err := http.NewRequest(method, url, body)
	if err != nil {
		return Reply{}, fmt.Errorf("%s %s: %w", method, url, err)
	}
	if method == http.MethodPost {
		request.Header.Set("Content-Type", "application/json")
	}
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response, err := c.http.Do(request)
	if err != nil {
		return Reply{}, fmt.Errorf("%s %s: %w", method, url, err)
	}
	defer func() { _ = response.Body.Close() }()
	text, err := io.ReadAll(response.Body)
	if err != nil {
		return Reply{}, fmt.Errorf("reading the answer to %s %s: %w", method, url, err)
	}
	return Reply{Status: response.StatusCode, Body: ParseBody(string(text))}, nil
}

// ParseBody is JSON when it parses, the raw text otherwise, nil when empty.
func ParseBody(text string) any {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	if value, err := pure.ParseJSON([]byte(text)); err == nil {
		return value
	}
	return text
}
