package main

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"
)

// A long output is cut for the model, but nothing is lost: the full text is
// saved, the result says where, and reading that file needs no confirmation.
func TestLongOutputIsSaved(t *testing.T) {
	a, _, _, _ := newFakeAgent(t)
	a.cfg.ToolMax = 2000
	res := runBash(context.Background(), a, map[string]any{"command": "seq 1 5000"})
	m := regexp.MustCompile(`saved at (\S+\.txt)`).FindStringSubmatch(res.Output)
	if m == nil {
		t.Fatalf("no saved path in:\n%s", res.Output)
	}
	if strings.Contains(res.Output, "\n2500\n") {
		t.Error("the middle must still be cut from the inline output")
	}
	b, err := os.ReadFile(m[1])
	if err != nil || !strings.Contains(string(b), "\n2500\n") || !strings.HasSuffix(string(b), "5000\n") {
		t.Fatalf("saved file incomplete: %v", err)
	}
	if risk := a.toolRisk("read_file", map[string]any{"path": m[1]}); risk != "" {
		t.Errorf("reading the saved output asks: %s", risk)
	}
	if risk := a.toolRisk("write_file", map[string]any{"path": m[1]}); risk == "" {
		t.Error("only reading is exempt")
	}
	read := runRead(context.Background(), a, map[string]any{"path": m[1], "offset": 2500.0, "limit": 1.0})
	if !strings.Contains(read.Output, "2500") {
		t.Errorf("read_file on the saved output: %s", read.Output)
	}
	short := runBash(context.Background(), a, map[string]any{"command": "echo hi"})
	if strings.Contains(short.Output, "saved at") {
		t.Error("a short output is not saved")
	}
}
