// SPDX-License-Identifier: Apache-2.0

// Package rest is a small authenticated HTTP client for the GCP and Azure
// REST APIs, so those providers need no SDK (their Go SDKs pull in large
// dependency trees; see internal/cloud/gcp and azure doc comments).
//
// Errors carry the HTTP status and the service's error message, never the
// request body, headers or token.
package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"strings"
	"sync"
	"time"
)

// TokenFunc returns a bearer token for a request.
type TokenFunc func(ctx context.Context) (string, error)

// Client sends authenticated requests.
type Client struct {
	HTTP  *http.Client
	Token TokenFunc
	// Header is added to every request (for example x-ms-version).
	Header http.Header
}

// Error is a non-2xx response.
type Error struct {
	Status  int
	Service string
	Message string
}

func (e *Error) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("%s: HTTP %d", e.Service, e.Status)
	}
	return fmt.Sprintf("%s: HTTP %d: %s", e.Service, e.Status, e.Message)
}

// Unwrap makes 404 match fs.ErrNotExist.
func (e *Error) Unwrap() error {
	if e.Status == http.StatusNotFound {
		return fs.ErrNotExist
	}
	return nil
}

// StatusOf returns the HTTP status of err, or 0.
func StatusOf(err error) int {
	var e *Error
	if errors.As(err, &e) {
		return e.Status
	}
	return 0
}

// Do sends a request and returns the response for a 2xx status. Any other
// status is returned as *Error (body closed).
func (c *Client) Do(ctx context.Context, service, method, url string, body io.Reader, header http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, err
	}
	for k, vs := range c.Header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	for k, vs := range header {
		for _, v := range vs {
			req.Header.Set(k, v)
		}
	}
	if c.Token != nil {
		tok, err := c.Token(ctx)
		if err != nil {
			return nil, fmt.Errorf("%s: token: %w", service, err)
		}
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s: %s: %w", service, method, err)
	}
	if resp.StatusCode/100 == 2 {
		return resp, nil
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return nil, &Error{Status: resp.StatusCode, Service: service, Message: errorMessage(b)}
}

// errorMessage extracts a short message from Google ({"error":{"message"}}),
// Azure ({"error":{"message"}} or XML <Message>) error bodies.
func errorMessage(b []byte) string {
	var g struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(b, &g) == nil && g.Error.Message != "" {
		return trim(g.Error.Message)
	}
	s := string(b)
	if i := strings.Index(s, "<Message>"); i >= 0 {
		s = s[i+len("<Message>"):]
		if j := strings.Index(s, "</Message>"); j >= 0 {
			return trim(s[:j])
		}
	}
	return ""
}

func trim(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

// JSON sends in (if not nil) as JSON and decodes the response into out (if not nil).
func (c *Client) JSON(ctx context.Context, service, method, url string, in, out any) error {
	var body io.Reader
	h := http.Header{}
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
		h.Set("Content-Type", "application/json")
	}
	resp, err := c.Do(ctx, service, method, url, body, h)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("%s: decode response: %w", service, err)
	}
	return nil
}

// CachedToken caches a token until shortly before it expires.
type CachedToken struct {
	Fetch func(ctx context.Context) (token string, expires time.Time, err error)
	Now   func() time.Time

	mu  sync.Mutex
	tok string
	exp time.Time
}

// Token returns a cached or fresh token.
func (c *CachedToken) Token(ctx context.Context) (string, error) {
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tok != "" && now().Add(2*time.Minute).Before(c.exp) {
		return c.tok, nil
	}
	tok, exp, err := c.Fetch(ctx)
	if err != nil {
		return "", err
	}
	c.tok, c.exp = tok, exp
	return tok, nil
}

// TTLCache caches byte values for at most ttl (secret values).
type TTLCache struct {
	TTL time.Duration
	Now func() time.Time

	mu sync.Mutex
	m  map[string]ttlEntry
}

type ttlEntry struct {
	v  []byte
	at time.Time
}

func (c *TTLCache) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Get returns a copy of a fresh value.
func (c *TTLCache) Get(k string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[k]
	if !ok || c.now().Sub(e.at) >= c.TTL {
		return nil, false
	}
	return bytes.Clone(e.v), true
}

// Put stores a copy of v.
func (c *TTLCache) Put(k string, v []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]ttlEntry{}
	}
	c.m[k] = ttlEntry{v: bytes.Clone(v), at: c.now()}
}
