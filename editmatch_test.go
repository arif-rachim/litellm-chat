package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func editOnce(t *testing.T, content string, args map[string]any) (string, ToolResult) {
	t.Helper()
	a, _, dir, _ := newFakeAgent(t)
	p := filepath.Join(dir, "f.txt")
	os.WriteFile(p, []byte(content), 0o644)
	args["path"] = "f.txt"
	res := runEdit(context.Background(), a, args)
	b, _ := os.ReadFile(p)
	return string(b), res
}

// The tiers that save a small model a failed edit and a re-read, each locked
// on both sides: what it accepts, and that it says so.
func TestTolerantEdit(t *testing.T) {
	cases := []struct {
		name, content, old, new, want, tier string
	}{
		{"exact", "a\nb\nc\n", "b", "B", "a\nB\nc\n", ""},
		{"curly quotes in file", "say(“hi”)\nx\n", `say("hi")`, `say("yo")`, "say(\"yo\")\nx\n", "typographic"},
		{"trailing spaces in file", "if x {   \n\treturn 1\n}\n", "if x {\n\treturn 1", "if y {\n\treturn 2", "if y {\n\treturn 2\n}\n", "trailing"},
		{"indent drift", "func f() {\n\t\tif ok {\n\t\t\tdo()\n\t\t}\n}\n", "\tif ok {\n\t\tdo()\n\t}", "\tif !ok {\n\t\tskip()\n\t}",
			"func f() {\n\t\tif !ok {\n\t\t\tskip()\n\t\t}\n}\n", "indentation"},
	}
	for _, c := range cases {
		got, res := editOnce(t, c.content, map[string]any{"old_string": c.old, "new_string": c.new})
		if res.Invalid || got != c.want {
			t.Errorf("%s: got %q (%s), want %q", c.name, got, res.Output, c.want)
			continue
		}
		if (c.tier == "") == strings.Contains(res.Output, "did not match exactly") || !strings.Contains(res.Output, c.tier) {
			t.Errorf("%s: output %q should name tier %q", c.name, res.Output, c.tier)
		}
	}
}

// A loose match that is not unique is refused: guessing the place is worse
// than failing.
func TestTolerantEditRefusesAmbiguity(t *testing.T) {
	content := "  x = \u201c1\u201d\n  y\n    x = \u201c1\u201d\n"
	got, res := editOnce(t, content, map[string]any{"old_string": "x = \"1\"\n", "new_string": "x = 2\n"})
	if got != content || !res.Invalid || !strings.Contains(res.Output, "2 places") {
		t.Errorf("got %q, %s", got, res.Output)
	}
	got, res = editOnce(t, "a\nb\n", map[string]any{"old_string": "zzz", "new_string": "q"})
	if got != "a\nb\n" || !strings.HasPrefix(res.ErrKey, "edit_nomatch") {
		t.Errorf("no match must still fail with the nearest snippet: %s", res.Output)
	}
}

func TestReplaceAll(t *testing.T) {
	got, res := editOnce(t, "foo(1)\nfoo(2)\n", map[string]any{"old_string": "foo", "new_string": "bar", "replace_all": true})
	if got != "bar(1)\nbar(2)\n" || !strings.Contains(res.Output, "2 occurrences") {
		t.Errorf("got %q, %s", got, res.Output)
	}
	got, res = editOnce(t, "foo(1)\nfoo(2)\n", map[string]any{"old_string": "foo", "new_string": "bar"})
	if got != "foo(1)\nfoo(2)\n" || !strings.Contains(res.Output, "replace_all") {
		t.Errorf("without replace_all a repeat is refused and the flag suggested: %q, %s", got, res.Output)
	}
	tool := toolByName("edit_file")
	args, problem := validateArgs(tool, map[string]any{"path": "f", "old_string": "a", "new_string": "b", "replace_all": "true"})
	if problem != "" || args["replace_all"] != true {
		t.Errorf("a string boolean is accepted: %v %s", args, problem)
	}
}

// A CRLF file is matched with "\n" strings and stays CRLF.
func TestEditKeepsCRLF(t *testing.T) {
	got, res := editOnce(t, "a\r\nb\r\nc\r\n", map[string]any{"old_string": "b\nc", "new_string": "B\nC"})
	if got != "a\r\nB\r\nC\r\n" {
		t.Errorf("got %q (%s)", got, res.Output)
	}
}
