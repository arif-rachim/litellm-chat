package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Layered instructions and custom commands, after opencode's instruction
// discovery and Claude Code's commands.
//
// Instructions: the global ~/.config/lchat/AGENTS.md, then AGENTS.md (or
// CLAUDE.md where there is none) in every folder from the git root down to
// the working folder. Nearer files come later, so they read as the more
// specific word. When the whole is over maxInstructions, the farthest files
// are cut first: the working folder's own rules matter most.
//
// Custom commands: .lchat/commands/<name>.md in the project, or
// ~/.config/lchat/commands/<name>.md, become /<name> in the REPL. The file is
// a prompt; $ARGUMENTS is replaced with what follows the command (or the
// arguments are appended when the file has no placeholder). A project command
// wins over a global one with the same name; built-in commands cannot be
// shadowed. This is lchat's cheap form of "custom agents": a saved prompt.

const maxInstructions = 8192

type instrFile struct{ path, text string }

func configDir() string { return filepath.Dir(configPath()) }

// gitRoot is the nearest folder at or above dir holding .git; "" when none.
func gitRoot(dir string) string {
	for d := dir; ; {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return d
		}
		p := filepath.Dir(d)
		if p == d {
			return ""
		}
		d = p
	}
}

// findInstructions returns the instruction files that apply to cwd, farthest first.
func findInstructions(cwd string) []instrFile {
	var out []instrFile
	read := func(p string) bool {
		b, err := os.ReadFile(p)
		if err != nil || strings.TrimSpace(string(b)) == "" {
			return false
		}
		out = append(out, instrFile{p, strings.TrimSpace(string(b))})
		return true
	}
	read(filepath.Join(configDir(), "AGENTS.md"))
	var dirs []string
	root := gitRoot(cwd)
	for d := cwd; ; d = filepath.Dir(d) {
		dirs = append(dirs, d)
		if root == "" || d == root || filepath.Dir(d) == d {
			break
		}
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if !read(filepath.Join(dirs[i], "AGENTS.md")) {
			read(filepath.Join(dirs[i], "CLAUDE.md"))
		}
	}
	return out
}

// renderInstructions joins the files under one budget, cutting the farthest
// first. It returns the text and the list of files used (for the header).
func renderInstructions(files []instrFile, cwd string, budget int) (string, string) {
	name := func(p string) string {
		if r, err := filepath.Rel(cwd, p); err == nil && !strings.HasPrefix(r, "..") {
			return filepath.ToSlash(r)
		}
		if strings.HasPrefix(p, configDir()) {
			return "global " + filepath.Base(p)
		}
		return filepath.ToSlash(p)
	}
	var parts, texts, names []string
	used := 0
	for i := len(files) - 1; i >= 0; i-- { // nearest first, so it is never the one cut
		f := files[i]
		if budget-used < 200 {
			break
		}
		text := truncate(f.text, budget-used)
		used += len(text)
		parts = append([]string{fmt.Sprintf("--- %s ---\n%s", name(f.path), text)}, parts...)
		texts = append([]string{text}, texts...)
		names = append([]string{name(f.path)}, names...)
	}
	if len(parts) == 1 {
		return texts[0], names[0]
	}
	return strings.Join(parts, "\n\n"), strings.Join(names, ", ")
}

// CustomCommand is one /name prompt file.
type CustomCommand struct {
	Name, Path, Desc string
	global           bool
}

// loadCommands finds the custom commands, project ones over global ones.
func loadCommands(cwd string) []CustomCommand {
	builtin := map[string]bool{}
	for _, c := range slashCmds {
		builtin[strings.TrimPrefix(c.Name, "/")] = true
	}
	seen := map[string]bool{}
	var out []CustomCommand
	for _, src := range []struct {
		dir    string
		global bool
	}{{filepath.Join(cwd, ".lchat", "commands"), false}, {filepath.Join(configDir(), "commands"), true}} {
		paths, _ := filepath.Glob(filepath.Join(src.dir, "*.md"))
		sort.Strings(paths)
		for _, p := range paths {
			n := strings.ToLower(strings.TrimSuffix(filepath.Base(p), ".md"))
			if n == "" || strings.ContainsAny(n, " \t") || builtin[n] || seen[n] {
				continue
			}
			seen[n] = true
			out = append(out, CustomCommand{Name: n, Path: p, Desc: commandDesc(p, src.global), global: src.global})
		}
	}
	return out
}

// commandDesc is the first non-empty line of the file, for /help.
func commandDesc(p string, global bool) string {
	b, _ := os.ReadFile(p)
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(strings.TrimLeft(l, "# ")); l != "" {
			d := clip(l, 60)
			if global {
				d += " (global)"
			}
			return d
		}
	}
	return "perintah kustom"
}

// expandCommand turns "/name args" into the prompt to send, or ok=false when
// name is not a custom command.
func expandCommand(cmds []CustomCommand, input string) (string, bool, error) {
	name, args, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(input), "/"), " ")
	for _, c := range cmds {
		if c.Name != strings.ToLower(name) {
			continue
		}
		b, err := os.ReadFile(c.Path)
		if err != nil {
			return "", true, err
		}
		text, args := strings.TrimSpace(string(b)), strings.TrimSpace(args)
		if strings.Contains(text, "$ARGUMENTS") {
			return strings.ReplaceAll(text, "$ARGUMENTS", args), true, nil
		}
		if args != "" {
			text += "\n\n" + args
		}
		return text, true, nil
	}
	return "", false, nil
}
