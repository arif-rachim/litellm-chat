package main

import (
	"context"
	"fmt"
	"strings"
)

// Compaction across turns, after opencode's session compaction. fitContext
// used to drop the oldest turns whole once the context passed 90%: the
// decisions, the user's requirements and what was already changed vanished
// with them. Now, once the earlier turns push the context past compactAt,
// they are replaced by one summary. The summary has two parts:
//
//   - facts the harness recorded itself (files changed this session, the plan),
//     which cannot be wrong;
//   - a summary the model writes in a fixed template (opencode's, shortened),
//     from a transcript in which tool outputs are clipped.
//
// The current turn is never summarized: it is the evidence the model is
// working from, and within a turn the checkpoint (harness.md §3.6) already
// keeps the window small. When the summary call fails, the facts alone stand
// in for it. fitContext's old drop-the-oldest-turn step remains only as the
// last resort.

const (
	compactAt       = 80  // percent of the window at which earlier turns are summarized
	compactToolClip = 600 // bytes of each tool output in the summary transcript
	compactUserClip = 4000
)

const compactPrompt = `You summarize a coding session so another agent can continue it. You do not call tools.
Use exactly these sections, terse single-line bullets, "(none)" when empty:

## Objective
## Requirements
(constraints and preferences the user stated, in their words where it matters)
## Decisions
## Work State
(completed / in progress / blocked)
## Next Move
## Relevant Files
(at most 10 paths, each with why it matters)
## Important Context
(facts the next agent cannot easily find again: error messages, commands that work, answers the user gave)

Keep exact paths, identifiers, commands and error strings. Carry forward only requests that are still open. Do not mention that this is a summary.`

// compactNeeded reports whether earlier turns should be summarized now.
func (a *Agent) compactNeeded() bool {
	return a.sub == nil && a.turnStart > 1 && estTokens(a.msgs) >= a.ctxLimit()*compactAt/100
}

// compact replaces a.msgs[1:upto] (whole earlier turns) with one summary
// exchange. upto is a.turnStart for an automatic compaction; /compact passes
// the start of the last turn so that turn stays verbatim.
func (a *Agent) compact(ctx context.Context, upto int, why string) bool {
	if upto <= 1 || upto > len(a.msgs) {
		return false
	}
	before := estTokens(a.msgs)
	old := a.msgs[1:upto]
	facts := a.compactFacts()
	summary := ""
	msgs := []Message{
		{Role: "system", Content: compactPrompt},
		{Role: "user", Content: compactTranscript(old, a.ctxLimit()*3/2) + "\n\n" + facts + "\n\nWrite the summary now."},
	}
	if resp, err := a.chatWith(ctx, a.model, a.profile, msgs, false, Handlers{}); err == nil {
		summary = strings.TrimSpace(resp.Content)
	} else if isCanceled(err) {
		return false
	}
	body := "[harness] Earlier conversation, compacted to save context (" + why + ").\n\n"
	if facts != "" {
		body += facts + "\n\n"
	}
	if summary != "" {
		body += summary
	} else {
		body += "(the summary could not be written; the facts above are what the harness recorded)"
	}
	pair := []Message{
		{Role: "user", Content: body},
		{Role: "assistant", Content: "Understood. I will continue from this summary."},
	}
	rest := a.msgs[upto:]
	a.msgs = append(append([]Message{a.msgs[0]}, pair...), rest...)
	a.turnStart -= upto - 1 - len(pair)
	after := estTokens(a.msgs)
	a.ui.Info(fmt.Sprintf("konteks dipadatkan (%s): %d pesan lama → ringkasan, ~%dk → ~%dk token", why, len(old), before/1000, after/1000))
	a.log.Event("harness", map[string]any{"kind": "compact", "why": why, "messages": len(old), "tokens_before": before,
		"tokens_after": after, "summary_ok": summary != "", "summary": logClip(summary, 4000)})
	return true
}

// compactFacts is what the harness itself knows about the session.
func (a *Agent) compactFacts() string {
	var b strings.Builder
	if len(a.changed) > 0 {
		var rel []string
		for _, p := range a.changed {
			rel = append(rel, a.rel(p))
		}
		fmt.Fprintf(&b, "Files changed in this session (recorded by the harness): %s\n", strings.Join(rel, ", "))
	}
	if len(a.todos) > 0 {
		b.WriteString("Current plan:\n" + todoList(a.todos))
	}
	return strings.TrimSpace(b.String())
}

// compactTranscript renders messages as plain text for the summarizer, with
// tool outputs clipped and the whole kept under budget tokens (oldest cut).
func compactTranscript(msgs []Message, budget int) string {
	var parts []string
	for _, m := range msgs {
		switch m.Role {
		case "user":
			parts = append(parts, "USER: "+truncate(m.Content, compactUserClip))
		case "assistant":
			s := strings.TrimSpace(m.Content)
			for _, c := range m.ToolCalls {
				s += fmt.Sprintf("\n-> %s %s", c.Function.Name, clip(c.Function.Arguments, 300))
			}
			if s != "" {
				parts = append(parts, "ASSISTANT: "+s)
			}
		case "tool":
			parts = append(parts, "TOOL RESULT: "+truncate(m.Content, compactToolClip))
		}
	}
	for len(parts) > 1 && len(strings.Join(parts, "\n\n"))/4 > budget {
		parts = parts[1:]
	}
	return "<transcript>\n" + strings.Join(parts, "\n\n") + "\n</transcript>"
}

// lastTurnStart is the index of the last user message that starts a turn,
// for /compact between turns.
func (a *Agent) lastTurnStart() int {
	for i := len(a.msgs) - 1; i > 0; i-- {
		if a.msgs[i].Role == "user" && !strings.HasPrefix(a.msgs[i].Content, "[harness]") {
			return i
		}
	}
	return 0
}

// CompactNow is /compact: summarize everything before the last turn.
func (a *Agent) CompactNow(ctx context.Context) {
	upto := a.lastTurnStart()
	if upto <= 1 {
		a.ui.Info("belum ada giliran lama untuk dipadatkan")
		return
	}
	a.compact(ctx, upto, "manual")
	a.turnStart = a.lastTurnStart()
}
