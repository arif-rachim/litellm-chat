package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const userNotFound = `{"error":{"message":"User not found.","code":401}}`

// A probe whose every request is refused must not produce a profile: saving
// it would override a good built-in profile with "thinking: none".
func TestProbeAuthFailureSavesNothing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, userNotFound)
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "sk-bad")
	c.RetryDelays = []time.Duration{}
	var out bytes.Buffer
	p, err := RunProbe(context.Background(), c, "qwen/qwen4-35b-a3b", SelectProfile("qwen/qwen4-35b-a3b", srv.URL, nil), &out)
	if p != nil || err == nil {
		t.Fatalf("probe should fail: %v %v", p, err)
	}
	for _, want := range []string{"key ditolak endpoint (HTTP 401)", "User not found.", "/config", "tidak disimpan"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	if strings.Contains(out.String(), "tool call") {
		t.Error("probe should stop before the tool-call request")
	}
	if strings.Contains(out.String()+err.Error(), "sk-bad") {
		t.Error("key leaked into the output")
	}
}

// Other failures (endpoint down) also save nothing, with their own message.
func TestProbeAllFailSavesNothing(t *testing.T) {
	c := NewClient("http://127.0.0.1:1", "")
	c.RetryDelays = []time.Duration{}
	p, err := RunProbe(context.Background(), c, "m", SelectProfile("m", "", nil), io.Discard)
	if p != nil || err == nil || !strings.Contains(err.Error(), "semua permintaan probe gagal") {
		t.Fatalf("probe: %v %v", p, err)
	}
}

func TestCheckKey(t *testing.T) {
	good := "sk-good"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+good {
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, userNotFound)
			return
		}
		io.WriteString(w, `{"data":{"label":"x"}}`)
	}))
	defer srv.Close()
	if err := checkKeyURL(context.Background(), NewClient(srv.URL, good), srv.URL+"/key"); err != nil {
		t.Fatalf("good key: %v", err)
	}
	err := checkKeyURL(context.Background(), NewClient(srv.URL, "sk-bad"), srv.URL+"/key")
	if authStatus(err) != 401 || keyRejected(err) != "key ditolak endpoint (HTTP 401): User not found." {
		t.Fatalf("bad key: %v / %q", err, keyRejected(err))
	}
	// Only OpenRouter needs the extra request; elsewhere /models is the check.
	if err := CheckKey(context.Background(), NewClient(srv.URL, "sk-bad")); err != nil {
		t.Fatalf("non-OpenRouter: %v", err)
	}
}

// A LiteLLM that refuses the key on /models: the wizard asks for another key,
// and an empty answer cancels without touching the config file.
func TestConfigWizardRejectedKey(t *testing.T) {
	srv, _ := modelServer(t)
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-master" {
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"error":{"message":"Authentication Error, Invalid proxy server token passed."}}`)
			return
		}
		srv.Config.Handler.ServeHTTP(w, r)
	}))
	defer refusing.Close()
	a, _, _, _ := newFakeAgent(t)
	path := filepath.Join(t.TempDir(), "config.json")

	// Wrong key, then the right one: saved with the right one.
	p := &scriptPrompter{answers: []string{"2", refusing.URL, "sk-wrong", "sk-master", "qwen3.5", "1", "n"}}
	if err := RunConfigWizard(context.Background(), a, p, path); err != nil {
		t.Fatal(err)
	}
	saved, _ := LoadConfigFile(path)
	if saved.APIKey != "sk-master" || saved.Model != "qwen/qwen3.5-35b-a3b" {
		t.Fatalf("saved: %+v", saved)
	}

	// Wrong key, then empty: cancelled, file untouched.
	before, _ := os.ReadFile(path)
	p = &scriptPrompter{answers: []string{"2", refusing.URL, "sk-wrong", ""}}
	if err := RunConfigWizard(context.Background(), a, p, path); err == nil || !strings.Contains(err.Error(), "tidak disimpan") {
		t.Fatalf("want cancel, got %v", err)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("config changed after a refused key")
	}
}
