package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// A conversation is saved after each turn and comes back whole: messages,
// tool calls, elided outputs, plan and changed files. The system prompt is
// rebuilt, images are noted instead of stored.
func TestSaveAndResumeSession(t *testing.T) {
	a, _, dir, screen := newFakeAgent(t,
		toolReply("read_file", `{"path": "a.txt"}`),
		textReply("It says hello."),
	)
	if err := a.RunTurn(context.Background(), "what is in a.txt?"); err != nil {
		t.Fatal(err)
	}
	a.todos = []Todo{{Text: "step", Status: "in_progress"}}
	a.changed = []string{filepath.Join(dir, "a.txt")}
	tool := len(a.msgs) - 2
	a.msgs[tool].elided, a.msgs[tool].summary = true, "read_file a.txt"
	a.msgs[1].Images = []Image{{Mime: "image/png", Data: []byte("x"), Name: "s.png"}}
	if err := a.SaveSession(); err != nil {
		t.Fatal(err)
	}
	saved := append([]Message(nil), a.msgs...)

	a.Reset() // a fresh start in the same folder
	a.msgs[0].Content = "new system prompt"
	if !a.ContinueLatest() {
		t.Fatal("no session found")
	}
	if len(a.msgs) != len(saved) || a.msgs[0].Content != systemPrompt(a.env) {
		t.Fatalf("messages %d want %d; system prompt must be rebuilt", len(a.msgs), len(saved))
	}
	if a.msgs[2].ToolCalls[0].Function.Name != "read_file" || a.msgs[3].ToolCallID == "" {
		t.Errorf("tool call/result lost: %+v %+v", a.msgs[2], a.msgs[3])
	}
	if !a.msgs[tool].elided || a.msgs[tool].summary != "read_file a.txt" {
		t.Error("harness fields lost")
	}
	if !strings.Contains(a.msgs[1].Content, "1 gambar") || len(a.msgs[1].Images) != 0 {
		t.Errorf("image note: %q", a.msgs[1].Content)
	}
	if len(a.todos) != 1 || len(a.changed) != 1 || a.turnStart != len(a.msgs) {
		t.Error("plan, changed files or turnStart not restored")
	}
	if !strings.Contains(screen.String(), "sesi dilanjutkan") {
		t.Error("the user must be told")
	}
	// The resumed session keeps writing to the same file.
	id := a.sessionID
	a.SaveSession()
	if ss := listSessions(a.cwd); len(ss) != 1 || ss[0].ID != id || ss[0].Turns != 1 || ss[0].Title != "what is in a.txt?" {
		t.Errorf("sessions: %+v", ss)
	}
}

func TestResumeListsAndSessionsOff(t *testing.T) {
	a, _, _, screen := newFakeAgent(t)
	a.Resume("")
	if !strings.Contains(screen.String(), "belum ada sesi") {
		t.Error("empty list")
	}
	a.msgs = append(a.msgs, Message{Role: "user", Content: "one"})
	if err := a.SaveSession(); err != nil {
		t.Fatal(err)
	}
	first := a.sessionID
	a.Reset()
	a.msgs = append(a.msgs, Message{Role: "user", Content: "two"})
	a.SaveSession()
	if first == a.sessionID {
		t.Fatal("a new conversation gets a new file")
	}
	a.Resume("")
	if !strings.Contains(screen.String(), "1. ") || !strings.Contains(screen.String(), "2. ") {
		t.Errorf("list: %s", screen)
	}
	t.Setenv("LCHAT_SESSIONS", "off")
	if sessionsDir() != "" {
		t.Error("LCHAT_SESSIONS=off")
	}
}
