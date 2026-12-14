package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Transient endpoint failures. A rate limit or a restarting vLLM behind
// LiteLLM used to end the whole turn on the first error; now the request is
// sent again a few times with growing waits. Only the request itself is
// retried, never a stream that already printed text: a retry after the first
// token would show the user the same answer twice.

var defaultRetryDelays = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}

// maxRetryAfter caps a server's Retry-After, so a wrong header cannot freeze
// the terminal for an hour.
const maxRetryAfter = 60 * time.Second

// retryable reports whether a failed request is worth sending again.
func retryable(status int, err error) bool {
	if err != nil {
		return !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
	}
	switch status {
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout, 529:
		return true
	}
	return false
}

// retryAfter reads a Retry-After header given in seconds; 0 when absent.
func retryAfter(h http.Header) time.Duration {
	n, err := strconv.Atoi(strings.TrimSpace(h.Get("Retry-After")))
	if err != nil || n <= 0 {
		return 0
	}
	return min(time.Duration(n)*time.Second, maxRetryAfter)
}

// sleepCtx waits d or until ctx ends (Ctrl+C must not wait out a backoff).
func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func describeRetry(status int, err error) string {
	if err != nil {
		return err.Error()
	}
	return fmt.Sprintf("HTTP %d", status)
}

// Context overflow. vLLM and LiteLLM reject a request whose prompt plus
// max_tokens exceed the window instead of shortening the reply. lchat's token
// count is an estimate, so the window it believes in can be too big; the
// rejection is the endpoint telling the truth, and the harness learns from it.

var (
	reOverflow = regexp.MustCompile(`(?i)(context[ _-]?length|context window|maximum context|too many tokens|prompt is too long|input is too long|reduce the length)`)
	reMaxCtx   = regexp.MustCompile(`(?i)maximum context length is (\d+)`)
)

// overflowLimit reports whether err is a context-length rejection and, when
// the message names it, the window the server really has (0 = not named).
func overflowLimit(err error) (bool, int) {
	var ae *APIError
	if !errors.As(err, &ae) || (ae.Status != http.StatusBadRequest && ae.Status != http.StatusRequestEntityTooLarge) {
		return false, 0
	}
	if !reOverflow.MatchString(ae.Body) {
		return false, 0
	}
	if m := reMaxCtx.FindStringSubmatch(ae.Body); m != nil {
		n, _ := strconv.Atoi(m[1])
		return true, n
	}
	return true, 0
}

// learnOverflow shrinks the window lchat believes in after a rejection: to
// the number the server named, or else to 85% of what was just sent. It
// returns false when there is nothing left to learn (the next request would
// be the same size), so the caller does not loop.
func (a *Agent) learnOverflow(err error) bool {
	ok, n := overflowLimit(err)
	if !ok {
		return false
	}
	sent := estTokens(a.msgs)
	limit := sent * 85 / 100
	if n > 0 && n < a.ctxLimit() {
		limit = n
	}
	if limit >= a.ctxLimit() || limit < 4096 {
		return false
	}
	a.learnedCtx = limit
	a.ui.Warn(fmt.Sprintf("endpoint menolak: konteks terlalu panjang; jendela dianggap %dk dan konteks dipangkas", limit/1024))
	return true
}
