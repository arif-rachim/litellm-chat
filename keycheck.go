package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// authStatus reports the HTTP status when err says the endpoint refused the
// key (401 Unauthorized, 403 Forbidden), 0 otherwise.
func authStatus(err error) int {
	var ae *APIError
	if errors.As(err, &ae) && (ae.Status == http.StatusUnauthorized || ae.Status == http.StatusForbidden) {
		return ae.Status
	}
	return 0
}

// keyRejected is the message for a refused key, without the key itself.
func keyRejected(err error) string {
	msg := fmt.Sprintf("key ditolak endpoint (HTTP %d)", authStatus(err))
	var ae *APIError
	if errors.As(err, &ae) {
		if s := apiErrorMessage(ae.Body); s != "" {
			msg += ": " + s
		}
	}
	return msg
}

// apiErrorMessage pulls {"error":{"message":...}} out of an error body, or a
// short prefix of the body when it is not that shape.
func apiErrorMessage(body string) string {
	var v struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(body), &v) == nil && v.Error.Message != "" {
		return clip(v.Error.Message, 120)
	}
	return clip(strings.TrimSpace(body), 120)
}

// CheckKey asks the endpoint whether it accepts the key, before anything is
// saved. OpenRouter serves its model list without a key, so a bad key only
// shows up at the first chat request; GET /key is its cheap authenticated
// check. Other endpoints (LiteLLM) require the key for /models already, so
// FetchModels is the check there and CheckKey returns nil.
func CheckKey(ctx context.Context, c *Client) error {
	if !strings.Contains(c.BaseURL, "openrouter.ai") {
		return nil
	}
	return checkKeyURL(ctx, c, strings.TrimRight(c.BaseURL, "/")+"/key")
}

func checkKeyURL(ctx context.Context, c *Client, u string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return err
	}
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	cl := c.HTTP
	if cl == nil {
		cl = &http.Client{}
	}
	resp, err := cl.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return &APIError{Status: resp.StatusCode, Body: string(b)}
	}
	return nil
}
