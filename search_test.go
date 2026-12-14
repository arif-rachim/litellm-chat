package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGrepTool(t *testing.T) {
	a, _, dir, _ := newFakeAgent(t)
	os.MkdirAll(filepath.Join(dir, "src", "deep"), 0o755)
	os.MkdirAll(filepath.Join(dir, "node_modules", "x"), 0o755)
	os.WriteFile(filepath.Join(dir, "src", "main.go"), []byte("package main\nfunc parseConfig() {}\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "src", "deep", "a.ts"), []byte("const x = parseConfig(1)\r\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "node_modules", "x", "i.js"), []byte("parseConfig\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "bin.dat"), []byte("parseConfig\x00\x01"), 0o644)

	res := runGrep(context.Background(), a, map[string]any{"pattern": "parseConfig"})
	want := []string{filepath.Join("src", "deep", "a.ts") + ":1: const x = parseConfig(1)", filepath.Join("src", "main.go") + ":2: func parseConfig() {}"}
	if res.Output != strings.Join(want, "\n") {
		t.Errorf("got:\n%s\nwant:\n%s", res.Output, strings.Join(want, "\n"))
	}
	res = runGrep(context.Background(), a, map[string]any{"pattern": "parseconfig", "ignore_case": true, "include": "*.{ts,tsx}"})
	if !strings.Contains(res.Output, "a.ts") || strings.Contains(res.Output, "main.go") {
		t.Errorf("include/ignore_case: %s", res.Output)
	}
	res = runGrep(context.Background(), a, map[string]any{"pattern": "parseConfig(", "literal": true})
	if !strings.Contains(res.Output, "a.ts:1") {
		t.Errorf("literal: %s", res.Output)
	}
	res = runGrep(context.Background(), a, map[string]any{"pattern": "parseConfig("})
	if !res.Invalid || !strings.Contains(res.Output, "literal") {
		t.Errorf("a broken regex is corrected with literal: %s", res.Output)
	}
	res = runGrep(context.Background(), a, map[string]any{"pattern": "nothing-here"})
	if !strings.HasPrefix(res.Output, "No matches") {
		t.Errorf("no match: %s", res.Output)
	}
	if toolByName(normalizeToolName("search_files")) == nil || normalizeToolName("rg") != "grep" {
		t.Error("grep aliases")
	}
}

func TestListFilesPathPattern(t *testing.T) {
	a, _, dir, _ := newFakeAgent(t)
	os.MkdirAll(filepath.Join(dir, "src", "a", "b"), 0o755)
	for _, f := range []string{"src/x.ts", "src/a/b/y.ts", "src/a/z.go", "top.ts"} {
		os.WriteFile(filepath.Join(dir, filepath.FromSlash(f)), nil, 0o644)
	}
	res := runList(context.Background(), a, map[string]any{"pattern": "src/**/*.ts"})
	got := strings.ReplaceAll(res.Output, "\\", "/")
	if got != "src/a/b/y.ts\nsrc/x.ts" {
		t.Errorf("got %q", got)
	}
	res = runList(context.Background(), a, map[string]any{"pattern": "*.{go,ts}"})
	if strings.Count(res.Output, "\n") != 3 {
		t.Errorf("name glob with alternatives: %q", res.Output)
	}
}
