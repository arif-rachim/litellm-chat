package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// grep: search file contents without composing a shell pipeline. Small models
// get `grep -rn` flags, quoting and excludes wrong often enough that a failed
// search costs a step, and on Windows there may be no grep at all. This is
// pure Go (regexp + WalkDir), so it behaves the same everywhere and skips
// what a search should skip: ignoredDirs, binary files, very large files.

const (
	grepMaxMatches = 100
	grepMaxFile    = 2 << 20
	grepMaxLine    = 300
)

func runGrep(ctx context.Context, a *Agent, args map[string]any) ToolResult {
	pattern := str(args, "pattern")
	root := a.resolve(str(args, "path"))
	include := str(args, "include")
	literal, _ := args["literal"].(bool)
	icase, _ := args["ignore_case"].(bool)
	expr := pattern
	if literal {
		expr = regexp.QuoteMeta(pattern)
	}
	if icase {
		expr = "(?i)" + expr
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return ToolResult{Invalid: true, ErrKey: "grep_regex", Status: "regex tidak valid",
			Output: correction("grep: the pattern is not a valid regular expression: "+err.Error()+".",
				"pattern is a Go regular expression; characters like ( [ { . * + ? have a special meaning.",
				"Escape them with a backslash, or set literal to true to search for the exact text.",
				`{"pattern": "foo(", "literal": true}`)}
	}
	info, err := os.Stat(root)
	if err != nil {
		return a.fileError("grep", root, err)
	}
	var hits []string
	files, more := 0, 0
	search := func(p string) {
		if ctx.Err() != nil {
			return
		}
		f, err := os.Open(p)
		if err != nil {
			return
		}
		defer f.Close()
		if st, err := f.Stat(); err != nil || st.Size() > grepMaxFile {
			return
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64<<10), grepMaxFile)
		rel := a.rel(p)
		matched := false
		for n := 1; sc.Scan(); n++ {
			line := sc.Bytes()
			if n == 1 && bytes.IndexByte(line, 0) >= 0 {
				return // binary
			}
			if !re.Match(line) {
				continue
			}
			if bytes.IndexByte(line, 0) >= 0 {
				return
			}
			matched = true
			if len(hits) >= grepMaxMatches {
				more++
				continue
			}
			s := strings.TrimRight(string(line), "\r")
			if len(s) > grepMaxLine {
				s = s[:grepMaxLine] + "…"
			}
			hits = append(hits, fmt.Sprintf("%s:%d: %s", rel, n, s))
		}
		if matched {
			files++
		}
	}
	if !info.IsDir() {
		search(root)
	} else {
		var paths []string
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if p != root && (ignoredDirs[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
					return filepath.SkipDir
				}
				return nil
			}
			if include != "" && !matchInclude(include, d.Name()) {
				return nil
			}
			paths = append(paths, p)
			return nil
		})
		sort.Strings(paths)
		for _, p := range paths {
			search(p)
		}
	}
	if len(hits) == 0 {
		where := a.rel(root)
		if include != "" {
			where += " (" + include + ")"
		}
		return ToolResult{Output: "No matches for " + fmt.Sprintf("%q", pattern) + " in " + where + ".", Status: "0 hasil"}
	}
	out := strings.Join(hits, "\n")
	if more > 0 {
		out += fmt.Sprintf("\n... %d more matches not shown (narrow with path, include or a more specific pattern)", more)
	}
	return ToolResult{Output: out, Status: fmt.Sprintf("%d hasil di %d file", len(hits)+more, files)}
}

// matchInclude matches a file name against a glob, with {a,b} alternatives
// ("*.{ts,tsx}") because that is how models write it.
func matchInclude(pattern, name string) bool {
	if i := strings.IndexByte(pattern, '{'); i >= 0 {
		if j := strings.IndexByte(pattern[i:], '}'); j > 0 {
			for _, alt := range strings.Split(pattern[i+1:i+j], ",") {
				if matchInclude(pattern[:i]+alt+pattern[i+j+1:], name) {
					return true
				}
			}
			return false
		}
	}
	ok, _ := filepath.Match(pattern, name)
	return ok
}

// matchPath matches a slash-separated relative path against a glob where **
// spans any number of directories ("src/**/*.test.ts").
func matchPath(pattern, rel string) bool {
	return matchSegs(strings.Split(pattern, "/"), strings.Split(rel, "/"))
}

func matchSegs(pat, segs []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			for i := 0; i <= len(segs); i++ {
				if matchSegs(pat[1:], segs[i:]) {
					return true
				}
			}
			return false
		}
		if len(segs) == 0 || !matchInclude(pat[0], segs[0]) {
			return false
		}
		pat, segs = pat[1:], segs[1:]
	}
	return len(segs) == 0
}
