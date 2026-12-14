package main

import (
	"fmt"
	"strings"
)

// Limits is how tight the harness holds a model: the step budget of a turn,
// the output tokens one reply may use, and how long it may go without new
// evidence. They depend on what the model can do, so they live with the
// model, not in the loop. A model's profile in models.json may set its own
// ("limits": {...}); otherwise the built-in tier for its name applies.
//
// A tier is only a starting point. The real measure of a model is what it
// does in this session, which is why the step budget can grow at run time
// while the model keeps producing evidence (see extendBudget): a capable
// model earns the room, a lost one never gets it.
type Limits struct {
	MaxSteps  int `json:"max_steps,omitempty"`  // steps per turn before the budget is checked; 0 = no limit
	MaxTokens int `json:"max_tokens,omitempty"` // output tokens per reply, reasoning included; 0 = server default
	IdleSteps int `json:"idle_steps,omitempty"` // steps without new evidence before the harness says so
	Extend    int `json:"extend,omitempty"`     // how often the step budget may grow while progress continues
}

type limitTier struct {
	Name, Match string
	Limits
}

// limitTiers, most specific match wins (the same rule as profiles). The
// default is the original small-model harness, unchanged. Output tokens are
// set for the Qwen3 family because its model card asks for 32k and reasoning
// counts against them: left to a server default, a long think is cut off
// before the model gets to act.
var limitTiers = []limitTier{
	// MaxSteps is 0 everywhere: a turn has no step limit unless the user
	// (--max-steps) or a model's profile sets one. Ctrl+C is the brake. The
	// tiers still differ in output tokens and in how long a model may go
	// without new evidence before the harness says so once.
	{"small", "*", Limits{IdleSteps: 6, Extend: 1}},
	{"qwen3", "*qwen3*", Limits{MaxTokens: 32768, IdleSteps: 6, Extend: 1}},
	{"qwen3.5", "*qwen3.5*", Limits{MaxTokens: 32768, IdleSteps: 8, Extend: 2}},
	{"qwen3.6", "*qwen3.6*", Limits{MaxTokens: 32768, IdleSteps: 8, Extend: 2}},
	{"qwen4", "*qwen4*", Limits{MaxTokens: 32768, IdleSteps: 8, Extend: 2}},
	{"large", "*claude*", Limits{MaxTokens: 32000, IdleSteps: 10, Extend: 3}},
	{"large", "*gpt-5*", Limits{IdleSteps: 10, Extend: 3}},
	{"large", "*deepseek*", Limits{IdleSteps: 10, Extend: 3}},
	{"large", "*kimi-k2*", Limits{IdleSteps: 10, Extend: 3}},
	{"large", "*glm-4.6*", Limits{IdleSteps: 10, Extend: 3}},
	{"large", "*qwen3-coder-480b*", Limits{MaxTokens: 32768, IdleSteps: 10, Extend: 3}},
}

// tierFor returns the built-in limits for a model name.
func tierFor(model string) limitTier {
	best, score := limitTiers[0], -1
	for _, t := range limitTiers {
		if s := len(strings.ReplaceAll(t.Match, "*", "")); globMatch(t.Match, model) && s > score {
			best, score = t, s
		}
	}
	return best
}

// limits resolves what applies now: flags and env first, then the profile's
// own limits, then the tier. Every zero falls through to the next source.
func (a *Agent) limits() Limits {
	t := tierFor(a.model)
	l := t.Limits
	if p := a.profile.Limits; p != nil {
		l = mergeLimits(*p, l)
	}
	if a.cfg.MaxSteps > 0 {
		l.MaxSteps = a.cfg.MaxSteps
	}
	if a.cfg.MaxTokens > 0 {
		l.MaxTokens = a.cfg.MaxTokens
	}
	if a.cfg.MaxSteps > 0 && a.cfg.Extend == 0 {
		// An explicit --max-steps is a promise to the user; it does not grow
		// unless they also ask for that.
		l.Extend = 0
	}
	if a.cfg.Extend != 0 {
		l.Extend = max(a.cfg.Extend, 0)
	}
	if l.MaxSteps < 0 {
		l.MaxSteps = 0
	}
	if l.IdleSteps <= 0 {
		l.IdleSteps = noProgressSteps
	}
	return l
}

func mergeLimits(a, b Limits) Limits {
	if a.MaxSteps == 0 {
		a.MaxSteps = b.MaxSteps
	}
	if a.MaxTokens == 0 {
		a.MaxTokens = b.MaxTokens
	}
	if a.IdleSteps == 0 {
		a.IdleSteps = b.IdleSteps
	}
	if a.Extend == 0 {
		a.Extend = b.Extend
	}
	return a
}

// describeLimits is the one line /model and the banner show.
func (a *Agent) describeLimits() string {
	l := a.limits()
	src := "tier " + tierFor(a.model).Name
	if a.profile.Limits != nil {
		src = "profil"
	}
	tok := "default server"
	if l.MaxTokens > 0 {
		tok = fmt.Sprintf("%dk", l.MaxTokens/1024)
	}
	steps := "tanpa batas langkah"
	if l.MaxSteps > 0 {
		steps = fmt.Sprintf("%d langkah (+%d× kalau maju)", l.MaxSteps, l.Extend)
	}
	idle := fmt.Sprintf(", %d langkah tanpa bukti", l.IdleSteps)
	if a.cfg.Harness == "minimal" {
		idle = ""
	}
	return fmt.Sprintf("batas: %s, output %s%s · %s · harness %s", steps, tok, idle, src, a.cfg.Harness)
}

// minimal reports whether the harness stays out of the model's way in this
// turn: no nudges, reminders, rejected answers or context checkpoints.
// Protocol repair, safety guards and plan mode still apply. A /task subtask
// always runs with the full harness: its verify gate is what the plan is
// built on.
func (a *Agent) minimal() bool {
	return (a.cfg.Harness == "minimal" && a.sub == nil) || a.exploring
}

func validHarness(h string) bool { return h == "full" || h == "minimal" }

func harnessLabel(h string) string {
	if h == "minimal" {
		return "minimal · model tidak disela: tanpa pengingat, tanpa penolakan jawaban, tanpa checkpoint"
	}
	return "full · pengingat todo/verifikasi, deteksi tanpa-kemajuan, tangga kegagalan, checkpoint"
}

// maxOutput is the max_tokens to send with this request: the limit, shrunk
// so that prompt + output still fit the context the harness believes in.
// Servers like vLLM reject a request whose sum is over their window rather
// than shortening the reply, so asking for 32k on a nearly full 64k context
// would turn a long think into an error. 0 = send nothing.
func (a *Agent) maxOutput(msgs []Message) int {
	want := a.limits().MaxTokens
	if want <= 0 {
		return 0
	}
	room := a.ctxLimit() - estTokens(msgs) - 512
	if room < want {
		want = room
	}
	return max(want, 2048)
}

// extendBudget decides, when a turn reaches its step budget, whether it gets
// more. This is the run-time half of "how capable is this model": it is not
// asked to promise anything, the harness looks at what it did. More room
// only while the search is moving - new evidence within the idle window, no
// failure being repeated - and a bounded number of times, so a hard ceiling
// remains. Subtasks never extend; their budget is part of the plan's shape
// and running out of it is what triggers a split.
func (a *Agent) extendBudget(st *turnState, maxSteps *int) bool {
	l := a.limits()
	if a.minimal() {
		return false // minimal does not judge progress, so a set limit is a hard one
	}
	if a.sub != nil || st.extended >= l.Extend {
		return false
	}
	moving := st.evidence || st.hasEvidence && st.step-st.evidenceAt < l.IdleSteps || len(st.handoffs) > st.handoffsAtExtend
	if !moving || st.failStreak >= 2 {
		return false
	}
	st.extended++
	st.handoffsAtExtend = len(st.handoffs)
	more := max(l.MaxSteps/2, 5)
	*maxSteps += more
	a.ui.Harness(fmt.Sprintf("batas %d langkah tercapai, tapi model masih menghasilkan kemajuan: +%d langkah (%d/%d)",
		st.step, more, st.extended, l.Extend))
	a.log.Event("harness", map[string]any{"screen": "budget extended", "steps": st.step, "more": more, "nth": st.extended})
	return true
}

// tail keeps the last n bytes of s, cut on a rune boundary, marked when cut.
func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for i := 0; i < len(s) && i < 4; i++ {
		if s[i]&0xC0 != 0x80 {
			return "…" + s[i:]
		}
	}
	return "…" + s
}
