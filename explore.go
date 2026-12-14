package main

import (
	"context"
	"fmt"
	"strings"
)

// explore: a read-only helper with its own clean context, after opencode's
// subagent tool, cut down to the one use that pays off for a small model.
// Finding where something lives in an unfamiliar codebase takes many reads,
// and every file read lands in the main context for good. explore runs that
// search in a separate window with only read_file, list_files and grep, and
// returns just its answer: the main context gets a paragraph, not the files.
//
// It is the same agent loop (a.loop), with a different a.msgs and a smaller
// tool set, the way a /task subtask is; while it runs, the harness behaves as
// in --harness minimal (no todo, verification or checkpoint pressure: there
// is nothing to verify in a search). It cannot call explore itself, and it is
// not offered inside a /task subtask, whose plan is the harness's.

const exploreSteps = 15

var exploreToolNames = []string{"read_file", "list_files", "grep"}

const explorePrompt = `You are a read-only search helper inside lchat. Another agent asked you one question about this codebase. Answer it by looking, not by guessing.

Rules:
1. You can only read: read_file, list_files and grep. You cannot change files or run commands.
2. Search first (grep for names, list_files for structure), then read only the parts that matter.
3. Stop as soon as you can answer. Your final answer goes back to the other agent: give file paths with line numbers, the exact names involved, and a short explanation. No more than about 25 lines.
4. If you cannot find it, say what you searched and where it is not.
`

func init() { toolByName("explore").Run = runExplore }

func isExploreTool(name string) bool {
	for _, n := range exploreToolNames {
		if n == name {
			return true
		}
	}
	return false
}

// offeredTools is the tool set of the current context.
func (a *Agent) offeredTools() []*Tool {
	if a.exploring {
		var out []*Tool
		for _, t := range tools {
			if isExploreTool(t.Name) {
				out = append(out, t)
			}
		}
		return out
	}
	return activeTools(a.sub != nil)
}

func runExplore(ctx context.Context, a *Agent, args map[string]any) ToolResult {
	q := strings.TrimSpace(str(args, "question"))
	if q == "" {
		return ToolResult{Invalid: true, ErrKey: "bad_args:explore", Status: "pertanyaan kosong",
			Output: correction("explore: question is empty.", "explore needs one concrete question.", "Ask what you want found.", `{"question": "Where is the HTTP retry logic and which errors does it retry?"}`)}
	}
	// The explore run has its own context; everything of the caller's turn is
	// put back afterwards.
	saved, savedStart, savedTurn, savedMut := a.msgs, a.turnStart, a.turn, a.todoMutations
	a.exploring = true
	defer func() {
		a.msgs, a.turnStart, a.turn, a.todoMutations = saved, savedStart, savedTurn, savedMut
		a.exploring = false
	}()
	a.msgs = []Message{
		{Role: "system", Content: explorePrompt + "\n" + a.env.Block()},
		{Role: "user", Content: q},
	}
	a.turnStart = 1
	st := &turnState{needThink: true}
	a.turn = st
	a.ui.Info("── explore: " + clip(q, 100))
	a.log.Event("explore", map[string]any{"question": q})
	out, err := a.loop(ctx, st, exploreSteps)
	answer := ""
	for i := len(a.msgs) - 1; i > 1; i-- {
		if m := a.msgs[i]; m.Role == "assistant" && len(m.ToolCalls) == 0 && strings.TrimSpace(m.Content) != "" {
			answer = strings.TrimSpace(m.Content)
			break
		}
	}
	a.ui.Info(fmt.Sprintf("── explore selesai (%d langkah)", st.step))
	a.log.Event("explore_end", map[string]any{"outcome": out.String(), "steps": st.step, "answer": logClip(answer, 4000), "err": errString(err)})
	if err != nil {
		if isCanceled(err) {
			return ToolResult{Output: "[harness] explore was cancelled by the user.", Failed: true, Status: "dibatalkan"}
		}
		return ToolResult{Output: "explore failed: " + err.Error(), Failed: true, Status: "gagal"}
	}
	if answer == "" {
		return ToolResult{Output: fmt.Sprintf("explore ran out of steps (%d) without an answer. Search yourself with grep, or ask a narrower question.", st.step),
			Failed: true, Status: "tanpa jawaban"}
	}
	if out == outBudget {
		answer += "\n(explore ran out of steps; this answer may be incomplete)"
	}
	return ToolResult{Output: truncate(answer, 6000), Status: fmt.Sprintf("%d langkah", st.step)}
}
