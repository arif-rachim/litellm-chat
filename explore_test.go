package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// explore runs a read-only search in its own context: the search request sees
// only read tools, a write is refused, and the caller's context receives the
// answer, not the files that were read.
func TestExploreRunsInItsOwnContext(t *testing.T) {
	a, f, dir, _ := newFakeAgent(t,
		toolReply("explore", `{"question": "where is retry handled?"}`),
		toolReply("grep", `{"pattern": "func retryable"}`),
		toolReply("bash", `{"command": "rm x"}`),
		textReply("retry.go:27 retryable decides; Client.send in llm.go retries."),
		textReply("It is in retry.go."),
	)
	os.WriteFile(filepath.Join(dir, "retry.go"), []byte("package main\n\nfunc retryable() bool { return true }\n"), 0o644)
	a.todos = []Todo{{Text: "open step", Status: "in_progress"}}
	if err := a.RunTurn(context.Background(), "find retry"); err != nil {
		t.Fatal(err)
	}
	// 4 for the main turn and explore, plus one: the main turn (not explore)
	// is reminded of its open todo.
	if len(f.reqs) != 6 {
		t.Fatalf("requests %d, want 6", len(f.reqs))
	}
	m := f.reqs[5]["messages"].([]any)
	if c := m[len(m)-1].(map[string]any)["content"].(string); !strings.Contains(c, "open step") {
		t.Errorf("the extra request should be the main turn's todo reminder: %s", c)
	}
	if m := f.reqs[3]["messages"].([]any); strings.Contains(m[0].(map[string]any)["content"].(string), "open step") {
		t.Error("explore must not see the caller's plan")
	}
	names := func(i int) []string {
		var n []string
		for _, s := range f.reqs[i]["tools"].([]any) {
			n = append(n, s.(map[string]any)["function"].(map[string]any)["name"].(string))
		}
		return n
	}
	if got := strings.Join(names(1), ","); got != "read_file,list_files,grep" {
		t.Errorf("explore tools: %s", got)
	}
	if !strings.Contains(strings.Join(names(0), ","), "explore") {
		t.Error("the main turn must offer explore")
	}
	sys := f.reqs[1]["messages"].([]any)[0].(map[string]any)["content"].(string)
	if !strings.HasPrefix(sys, "You are a read-only search helper") {
		t.Errorf("explore system prompt: %.60s", sys)
	}
	if _, err := os.Stat(filepath.Join(dir, "x")); err == nil {
		t.Fatal("unreachable")
	}
	tm := toolMsgs(a)
	if len(tm) != 1 || !strings.Contains(tm[0].Content, "retry.go:27") {
		t.Fatalf("main context should hold only the explore answer: %+v", tm)
	}
	for _, m := range a.msgs {
		if strings.Contains(m.Content, "func retryable() bool") {
			t.Error("the files explore read must not reach the main context")
		}
	}
	// The bash call inside explore was refused as out of scope.
	last := f.reqs[3]["messages"].([]any)
	if c := last[len(last)-1].(map[string]any)["content"].(string); !strings.Contains(c, "read-only search") {
		t.Errorf("bash in explore: %s", c)
	}
	if a.exploring {
		t.Error("exploring must be reset")
	}
}

func TestExploreNotInSubtasks(t *testing.T) {
	for _, tl := range activeTools(true) {
		if tl.Name == "explore" {
			t.Fatal("explore must not be offered inside a subtask")
		}
	}
}
