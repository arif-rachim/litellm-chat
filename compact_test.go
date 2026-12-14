package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// oldTurns fills the history with n finished turns, each with a big tool output.
func oldTurns(a *Agent, n int, size int) {
	for i := 0; i < n; i++ {
		a.msgs = append(a.msgs,
			Message{Role: "user", Content: "please do step " + string(rune('A'+i))},
			Message{Role: "assistant", ToolCalls: []ToolCall{{ID: "c", Function: FunctionCall{Name: "bash", Arguments: `{"command":"ls"}`}}}},
			Message{Role: "tool", ToolCallID: "c", Content: strings.Repeat("x", size), summary: "bash ls"},
			Message{Role: "assistant", Content: "done with step " + string(rune('A'+i))})
	}
}

// Past the threshold, earlier turns become one summary written by the model
// plus the facts the harness recorded; the current turn stays verbatim.
func TestAutoCompaction(t *testing.T) {
	a, f, dir, screen := newFakeAgent(t,
		textReply("## Objective\n- build the parser\n## Decisions\n- use stdlib only"),
		textReply("All good."),
	)
	a.cfg.Ctx = 12000
	oldTurns(a, 4, 8000)
	a.changed = []string{filepath.Join(dir, "parser.go")}
	if err := a.RunTurn(context.Background(), "now continue"); err != nil {
		t.Fatal(err)
	}
	if len(f.reqs) != 2 {
		t.Fatalf("requests %d, want summary + turn", len(f.reqs))
	}
	if f.reqs[0]["tools"] != nil {
		t.Error("the summary call must not offer tools")
	}
	sum := a.msgs[1].Content
	for _, want := range []string{"Earlier conversation", "build the parser", "parser.go"} {
		if !strings.Contains(sum, want) {
			t.Errorf("summary misses %q:\n%s", want, sum)
		}
	}
	if a.msgs[2].Role != "assistant" || a.msgs[3].Content != "now continue" || a.turnStart != 3 {
		t.Errorf("layout after compaction: turnStart %d, msgs[3] %q", a.turnStart, a.msgs[3].Content)
	}
	if strings.Contains(sum, strings.Repeat("x", 1000)) {
		t.Error("old tool output must not survive whole")
	}
	if !strings.Contains(screen.String(), "konteks dipadatkan") {
		t.Error("the user must be told")
	}
}

// When the summary cannot be written, the harness facts still stand in.
func TestCompactionFallsBackToFacts(t *testing.T) {
	a, _, dir, _ := newFakeAgent(t, textReply(""), textReply("ok"))
	a.cfg.Ctx = 12000
	oldTurns(a, 4, 8000)
	a.changed = []string{filepath.Join(dir, "x.go")}
	a.RunTurn(context.Background(), "next")
	if s := a.msgs[1].Content; !strings.Contains(s, "x.go") || !strings.Contains(s, "could not be written") {
		t.Errorf("fallback summary: %s", s)
	}
}

// /compact keeps the last turn verbatim and summarizes the rest; with one
// turn there is nothing to do.
func TestManualCompact(t *testing.T) {
	a, _, _, screen := newFakeAgent(t, textReply("## Objective\n- x"))
	oldTurns(a, 1, 10)
	a.CompactNow(context.Background())
	if !strings.Contains(screen.String(), "belum ada giliran lama") {
		t.Error("one turn: nothing to compact")
	}
	oldTurns(a, 2, 10)
	n := len(a.msgs)
	a.CompactNow(context.Background())
	if !strings.HasPrefix(a.msgs[1].Content, "[harness] Earlier conversation") || a.msgs[3].Content != "please do step B" {
		t.Errorf("after /compact: %+v", a.msgs[1:4])
	}
	if len(a.msgs) >= n {
		t.Error("nothing was compacted")
	}
}
