package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// endpoint serves the given path -> JSON body; everything else is 404.
func endpoint(t *testing.T, routes map[string]string) (*httptest.Server, *[]string) {
	var auth []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = append(auth, r.Header.Get("Authorization"))
		if body, ok := routes[r.URL.Path]; ok {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, body)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, &auth
}

func TestProbeContextSources(t *testing.T) {
	for _, tc := range []struct {
		name, base, model string
		routes            map[string]string
		ctx, out          int
		source            string
	}{
		{"litellm", "", "qwen3.5-35b-a3b", map[string]string{
			"/model/info": `{"data": [
				{"model_name": "other", "model_info": {"max_input_tokens": 8192}},
				{"model_name": "qwen3.5-35b-a3b", "litellm_params": {"model": "hosted_vllm/Qwen/Qwen3.5-35B-A3B"},
				 "model_info": {"max_input_tokens": 131072, "max_output_tokens": 16384}}]}`},
			131072, 16384, "LiteLLM /model/info"},
		{"litellm legacy max_tokens", "", "qwen3.5", map[string]string{
			"/model/info": `{"data": [{"model_name": "qwen3.5", "model_info": {"max_input_tokens": 98304, "max_tokens": 8192}}]}`},
			98304, 8192, "LiteLLM /model/info"},
		{"vllm", "/v1", "Qwen/Qwen3.5-35B-A3B", map[string]string{
			"/v1/models": `{"data": [{"id": "Qwen/Qwen3.5-35B-A3B", "max_model_len": 262144}]}`},
			262144, 0, "/v1/models"},
		{"openrouter", "/api/v1", "qwen/qwen3.5-35b-a3b", map[string]string{
			"/api/v1/models": `{"data": [{"id": "qwen/qwen3.5-35b-a3b", "context_length": 262144,
				"top_provider": {"context_length": 131072, "max_completion_tokens": 65536}}]}`},
			131072, 65536, "/v1/models"},
		{"llama.cpp", "", "anything", map[string]string{
			"/v1/models": `{"data": [{"id": "other"}]}`,
			"/props":     `{"default_generation_settings": {"n_ctx": 32768}}`},
			32768, 0, "llama.cpp /props"},
		{"nothing known", "", "qwen3.5", map[string]string{
			"/v1/models": `{"data": [{"id": "qwen3.5"}]}`},
			0, 0, ""},
	} {
		srv, auth := endpoint(t, tc.routes)
		info := probeContext(context.Background(), NewClient(srv.URL+tc.base, "sk-test"), tc.model)
		if info.Ctx != tc.ctx || info.MaxOut != tc.out || info.Source != tc.source {
			t.Errorf("%s: dapat %+v, mau ctx=%d out=%d dari %q", tc.name, info, tc.ctx, tc.out, tc.source)
		}
		for _, a := range *auth {
			if a != "Bearer sk-test" {
				t.Errorf("%s: request probe tanpa API key: %q", tc.name, a)
			}
		}
	}
}

func TestApplyCtxInfoOnlyLowersOutput(t *testing.T) {
	p := &Profile{Ctx: 65536}
	applyCtxInfo(p, ctxInfo{Ctx: 262144, MaxOut: 65536}, "qwen3.5-35b-a3b")
	if p.Ctx != 262144 || p.Limits != nil {
		t.Fatalf("ctx dari server dipakai; output server di atas tier tidak menaikkan tier: ctx=%d limits=%+v", p.Ctx, p.Limits)
	}
	applyCtxInfo(p, ctxInfo{MaxOut: 8192}, "qwen3.5-35b-a3b")
	if p.Ctx != 262144 || p.Limits == nil || p.Limits.MaxTokens != 8192 {
		t.Fatalf("output server di bawah tier harus menurunkannya; ctx tetap: ctx=%d limits=%+v", p.Ctx, p.Limits)
	}
	p = &Profile{Ctx: 32768}
	applyCtxInfo(p, ctxInfo{MaxOut: 16384}, "some-local-7b")
	if p.Limits == nil || p.Limits.MaxTokens != 16384 {
		t.Fatalf("model tanpa angka tier memakai batas server: %+v", p.Limits)
	}
}

func TestProbeSavesContext(t *testing.T) {
	chat := sse(delta(map[string]any{"content": "42"}))
	srv, _ := endpoint(t, map[string]string{
		"/v1/models": `{"data": [{"id": "qwen3.5-35b-a3b", "max_model_len": 131072}]}`})
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, chat)
	})
	mux.Handle("/", srv.Config.Handler)
	both := httptest.NewServer(mux)
	t.Cleanup(both.Close)

	base := SelectProfile("qwen3.5-35b-a3b", both.URL, nil)
	var out strings.Builder
	p, err := RunProbe(context.Background(), NewClient(both.URL, ""), "qwen3.5-35b-a3b", base, &out)
	if err != nil {
		t.Fatal(err)
	}
	if p.Ctx != 131072 {
		t.Fatalf("probe harus menyimpan ctx dari server, dapat %d\n%s", p.Ctx, out.String())
	}
	if !strings.Contains(out.String(), "konteks 131072") {
		t.Fatalf("hasil probe harus menyebut konteks:\n%s", out.String())
	}
	if c := p.compact(); c.Ctx != 131072 {
		t.Fatal("ctx hilang saat profil disimpan")
	}
}
