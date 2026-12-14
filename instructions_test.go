package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, p, s string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Global, then git root down to the working folder; CLAUDE.md only where a
// folder has no AGENTS.md; nothing above the git root.
func TestLayeredInstructions(t *testing.T) {
	top := t.TempDir()
	cfg := t.TempDir()
	t.Setenv("LCHAT_CONFIG", filepath.Join(cfg, "config.json"))
	repo := filepath.Join(top, "repo")
	cwd := filepath.Join(repo, "svc", "api")
	os.MkdirAll(filepath.Join(repo, ".git"), 0o755)
	write(t, filepath.Join(top, "AGENTS.md"), "ABOVE THE REPO")
	write(t, filepath.Join(cfg, "AGENTS.md"), "global rule")
	write(t, filepath.Join(repo, "AGENTS.md"), "repo rule")
	write(t, filepath.Join(repo, "svc", "CLAUDE.md"), "svc claude rule")
	write(t, filepath.Join(cwd, "AGENTS.md"), "api rule")
	write(t, filepath.Join(cwd, "CLAUDE.md"), "IGNORED: AGENTS.md exists here")

	e := DetectEnv(cwd)
	got := e.Instructions
	order := []string{"global rule", "repo rule", "svc claude rule", "api rule"}
	last := -1
	for _, w := range order {
		i := strings.Index(got, w)
		if i < 0 || i < last {
			t.Fatalf("%q missing or out of order in:\n%s", w, got)
		}
		last = i
	}
	if strings.Contains(got, "ABOVE THE REPO") || strings.Contains(got, "IGNORED") {
		t.Errorf("wrong files included:\n%s", got)
	}
	if !strings.Contains(e.InstructionsFile, "AGENTS.md") || !strings.Contains(e.Block(), "api rule") {
		t.Errorf("header %q", e.InstructionsFile)
	}
}

// Over budget, the farthest file is cut first; a single file keeps the old
// plain form.
func TestInstructionsBudget(t *testing.T) {
	d := t.TempDir()
	files := []instrFile{{filepath.Join(d, "far.md"), strings.Repeat("far ", 3000)}, {filepath.Join(d, "AGENTS.md"), "near rule"}}
	text, _ := renderInstructions(files, d, 1000)
	if !strings.Contains(text, "near rule") || len(text) > 1200 {
		t.Errorf("near file must survive the cut (len %d)", len(text))
	}
	one, name := renderInstructions(files[1:], d, 1000)
	if one != "near rule" || name != "AGENTS.md" {
		t.Errorf("single file: %q %q", one, name)
	}
}

func TestCustomCommands(t *testing.T) {
	cwd := t.TempDir()
	cfg := t.TempDir()
	t.Setenv("LCHAT_CONFIG", filepath.Join(cfg, "config.json"))
	write(t, filepath.Join(cwd, ".lchat", "commands", "review.md"), "# Review a file\nReview $ARGUMENTS for bugs.")
	write(t, filepath.Join(cfg, "commands", "review.md"), "global review, shadowed")
	write(t, filepath.Join(cfg, "commands", "tests.md"), "Run the tests and fix failures.")
	write(t, filepath.Join(cwd, ".lchat", "commands", "clear.md"), "cannot shadow a built-in")
	cmds := loadCommands(cwd)
	if len(cmds) != 2 {
		t.Fatalf("commands %+v", cmds)
	}
	p, ok, _ := expandCommand(cmds, "/review src/a.go")
	if !ok || p != "# Review a file\nReview src/a.go for bugs." {
		t.Errorf("review: %q", p)
	}
	p, ok, _ = expandCommand(cmds, "/tests only unit")
	if !ok || p != "Run the tests and fix failures.\n\nonly unit" {
		t.Errorf("tests: %q", p)
	}
	if _, ok, _ := expandCommand(cmds, "/nope"); ok {
		t.Error("unknown")
	}
	if help := replHelp(allCommands(cwd)); !strings.Contains(help, "/review") || !strings.Contains(help, "Review a file") {
		t.Errorf("help: %s", help)
	}
}
