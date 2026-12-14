package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A transient failure is sent again with growing waits; the turn no longer
// dies on the first 503 from a restarting vLLM.
func TestRetryTransientFailures(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) <= 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, "loading model")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, textReply("ok"))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "")
	c.RetryDelays = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	var seen []string
	c.OnRetry = func(attempt int, why string, wait time.Duration) { seen = append(seen, why) }
	resp, err := c.Chat(context.Background(), map[string]any{}, ParseOpts{}, Handlers{})
	if err != nil || resp.Content != "ok" {
		t.Fatalf("got %v, %v", resp, err)
	}
	if n.Load() != 3 || len(seen) != 2 || !strings.HasPrefix(seen[0], "HTTP 503") {
		t.Errorf("requests %d, retries %v", n.Load(), seen)
	}
}

// A request error (400, 401, 404) is the caller's mistake: sending it again
// changes nothing, so it is returned at once.
func TestNoRetryOnClientError(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, "bad request")
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "")
	c.RetryDelays = []time.Duration{time.Millisecond, time.Millisecond}
	if _, err := c.Chat(context.Background(), map[string]any{}, ParseOpts{}, Handlers{}); err == nil || n.Load() != 1 {
		t.Errorf("err %v after %d requests, want an error after 1", err, n.Load())
	}
}

// The attempts run out, and the last error is what the caller sees. A
// Retry-After header replaces the backoff step.
func TestRetryGivesUpAndHonoursRetryAfter(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		io.WriteString(w, "rate limited")
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "")
	c.RetryDelays = []time.Duration{time.Millisecond}
	var waits []time.Duration
	c.OnRetry = func(_ int, _ string, wait time.Duration) { waits = append(waits, wait) }
	_, err := c.Chat(context.Background(), map[string]any{}, ParseOpts{}, Handlers{})
	if err == nil || !strings.Contains(err.Error(), "429") || n.Load() != 2 {
		t.Errorf("err %v after %d requests", err, n.Load())
	}
	if len(waits) != 1 || waits[0] != time.Second {
		t.Errorf("waits %v, want [1s] from Retry-After", waits)
	}
	if retryAfter(http.Header{"Retry-After": {"3600"}}) != maxRetryAfter {
		t.Error("Retry-After must be capped")
	}
}

// Ctrl+C during a backoff ends the wait at once.
func TestRetryStopsOnCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "")
	c.RetryDelays = []time.Duration{time.Hour}
	ctx, cancel := context.WithCancel(context.Background())
	c.OnRetry = func(int, string, time.Duration) { cancel() }
	start := time.Now()
	if _, err := c.Chat(ctx, map[string]any{}, ParseOpts{}, Handlers{}); err == nil || time.Since(start) > 5*time.Second {
		t.Errorf("err %v after %s", err, time.Since(start))
	}
}

func TestOverflowLimit(t *testing.T) {
	cases := []struct {
		err  error
		ok   bool
		want int
	}{
		{&APIError{400, `{"error":{"message":"This model's maximum context length is 32768 tokens. However, you requested 40000 tokens"}}`}, true, 32768},
		{&APIError{400, `ContextWindowExceededError: litellm.BadRequestError: prompt is too long`}, true, 0},
		{&APIError{400, `invalid tool schema`}, false, 0},
		{&APIError{500, `maximum context length is 100`}, false, 0},
	}
	for _, c := range cases {
		ok, n := overflowLimit(c.err)
		if ok != c.ok || n != c.want {
			t.Errorf("%v: got %v %d, want %v %d", c.err, ok, n, c.ok, c.want)
		}
	}
}

// A context-length rejection teaches the agent the real window: it trims to
// it and sends the request again instead of ending the turn.
func TestOverflowShrinksWindowAndRetries(t *testing.T) {
	a, f, _, screen := newFakeAgent(t, textReply("done"))
	var first atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !first.Swap(true) {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":{"message":"This model's maximum context length is 16384 tokens."}}`)
			return
		}
		f.ServeHTTP(w, r)
	}))
	defer srv.Close()
	a.client.BaseURL = srv.URL
	if err := a.RunTurn(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	if a.ctxLimit() != 16384 {
		t.Errorf("ctxLimit %d, want 16384 learned from the error", a.ctxLimit())
	}
	if mt, _ := f.reqs[0]["max_tokens"].(float64); mt <= 0 || int(mt) > 16384 {
		t.Errorf("max_tokens %v must fit the learned window", f.reqs[0]["max_tokens"])
	}
	if !strings.Contains(screen.String(), "konteks terlalu panjang") {
		t.Error("the user must be told")
	}
	a.SetModel("other")
	if a.learnedCtx != 0 {
		t.Error("a new model forgets the learned window")
	}
}
