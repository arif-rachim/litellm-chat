package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ctxInfo is what an endpoint says about a model's window: Ctx is the
// context the harness may fill (prompt + reply), MaxOut the most output
// tokens one reply may ask for. Zero means the endpoint did not say.
type ctxInfo struct {
	Ctx, MaxOut int
	Source      string // which endpoint answered, for the probe report
}

// probeContext asks the endpoint for the model's context window instead of
// guessing it from the name. A built-in profile can only know the model
// (Qwen3.5 supports 262k); the server decides what it actually serves
// (vLLM --max-model-len), and asking past that turns a long reply into an
// HTTP 400. Every source is tried in turn; the first that names the model
// with a usable number wins. Errors are not fatal: the probe falls back to
// the profile's numbers.
func probeContext(ctx context.Context, c *Client, model string) ctxInfo {
	root := strings.TrimRight(c.BaseURL, "/")
	v1 := root
	if !strings.HasSuffix(v1, "/v1") {
		v1 += "/v1"
	}
	root = strings.TrimSuffix(root, "/v1")
	sources := []struct {
		name, url string
		parse     func([]byte, string) ctxInfo
	}{
		{"LiteLLM /model/info", root + "/model/info", parseLiteLLMInfo},
		{"LiteLLM /v1/model/info", v1 + "/model/info", parseLiteLLMInfo},
		{"/v1/models", v1 + "/models", parseModelList},
		{"llama.cpp /props", root + "/props", parseLlamaProps},
	}
	for _, s := range sources {
		b, err := c.getJSON(ctx, s.url)
		if err != nil {
			continue
		}
		if info := s.parse(b, model); info.Ctx > 0 || info.MaxOut > 0 {
			info.Source = s.name
			return info
		}
	}
	return ctxInfo{}
}

// getJSON is a small authenticated GET with its own timeout: a probe must
// never hang on an endpoint that does not serve the path.
func (c *Client) getJSON(ctx context.Context, url string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &APIError{Status: resp.StatusCode, Body: strings.TrimSpace(string(b[:min(len(b), 300)]))}
	}
	return b, nil
}

// sane drops numbers no real window has (0, garbage, or placeholders).
func sane(n float64) int {
	if n < 1024 || n > 50_000_000 {
		return 0
	}
	return int(n)
}

func jsonNum(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case string:
		var f float64
		fmt.Sscan(x, &f)
		return f
	}
	return 0
}

// sameModel matches the name the user configured against an endpoint's id:
// exact, case-insensitive, or the same after a provider prefix
// ("openrouter/qwen/qwen3.5-35b-a3b" vs "qwen/qwen3.5-35b-a3b").
func sameModel(id, model string) bool {
	id, model = strings.ToLower(id), strings.ToLower(model)
	return id != "" && (id == model || strings.HasSuffix(id, "/"+model) || strings.HasSuffix(model, "/"+id))
}

// LiteLLM: {"data": [{"model_name": "...", "litellm_params": {"model": "..."},
// "model_info": {"max_input_tokens": n, "max_output_tokens": n, "max_tokens": n}}]}
// max_input_tokens is what the model can read; max_tokens is LiteLLM's
// legacy name for the output limit.
func parseLiteLLMInfo(b []byte, model string) ctxInfo {
	var r struct {
		Data []struct {
			ModelName string         `json:"model_name"`
			Params    map[string]any `json:"litellm_params"`
			Info      map[string]any `json:"model_info"`
		} `json:"data"`
	}
	if json.Unmarshal(b, &r) != nil {
		return ctxInfo{}
	}
	for _, d := range r.Data {
		under, _ := d.Params["model"].(string)
		if !sameModel(d.ModelName, model) && !sameModel(under, model) {
			continue
		}
		out := sane(jsonNum(d.Info["max_output_tokens"]))
		if out == 0 {
			out = sane(jsonNum(d.Info["max_tokens"]))
		}
		return ctxInfo{Ctx: sane(jsonNum(d.Info["max_input_tokens"])), MaxOut: out}
	}
	return ctxInfo{}
}

// OpenAI-style model list, as the servers extend it:
// vLLM / SGLang: {"id", "max_model_len"}; OpenRouter: {"id", "context_length",
// "top_provider": {"context_length", "max_completion_tokens"}};
// llama.cpp: {"id", "meta": {"n_ctx_train"}} (training window, the upper bound).
func parseModelList(b []byte, model string) ctxInfo {
	var r struct {
		Data []map[string]any `json:"data"`
	}
	if json.Unmarshal(b, &r) != nil {
		return ctxInfo{}
	}
	for _, d := range r.Data {
		id, _ := d["id"].(string)
		if !sameModel(id, model) {
			continue
		}
		var info ctxInfo
		top, _ := d["top_provider"].(map[string]any)
		for _, v := range []any{d["max_model_len"], top["context_length"], d["context_length"]} {
			if info.Ctx = sane(jsonNum(v)); info.Ctx > 0 {
				break
			}
		}
		info.MaxOut = sane(jsonNum(top["max_completion_tokens"]))
		if meta, _ := d["meta"].(map[string]any); info.Ctx == 0 && meta != nil {
			info.Ctx = sane(jsonNum(meta["n_ctx_train"]))
		}
		return info
	}
	return ctxInfo{}
}

// llama.cpp server: {"default_generation_settings": {"n_ctx": n}} - the
// window it was started with, one model per server.
func parseLlamaProps(b []byte, _ string) ctxInfo {
	var r struct {
		Settings map[string]any `json:"default_generation_settings"`
		NCtx     any            `json:"n_ctx"`
	}
	if json.Unmarshal(b, &r) != nil {
		return ctxInfo{}
	}
	n := sane(jsonNum(r.Settings["n_ctx"]))
	if n == 0 {
		n = sane(jsonNum(r.NCtx))
	}
	return ctxInfo{Ctx: n}
}

// applyCtxInfo writes what the endpoint said into a probed profile. The
// output limit only ever lowers the tier's: a tier asks for what the model
// needs to think, the endpoint says what it allows. With no tier number
// (an unknown model) the endpoint's limit is taken as is; maxOutput still
// shrinks every request to fit the context.
func applyCtxInfo(p *Profile, info ctxInfo, model string) {
	if info.Ctx > 0 {
		p.Ctx = info.Ctx
	}
	if info.MaxOut <= 0 {
		return
	}
	want := tierFor(model).MaxTokens
	if p.Limits != nil && p.Limits.MaxTokens > 0 {
		want = p.Limits.MaxTokens
	}
	if want == 0 || info.MaxOut < want {
		l := Limits{}
		if p.Limits != nil {
			l = *p.Limits
		}
		l.MaxTokens = info.MaxOut
		p.Limits = &l
	}
}
