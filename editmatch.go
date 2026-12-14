package main

import (
	"strings"
)

// Tolerant matching for edit_file, after opencode's edit tool. Small models
// copy old_string from memory, not from the file: curly quotes come back
// straight, trailing spaces vanish, and indentation drifts by a level. Each of
// those used to cost a failed edit plus a re-read. The tiers below are tried
// only after an exact match failed, from strictest to loosest, and a tier is
// accepted only when it finds exactly one place: a loose match that is
// ambiguous is worse than a failure. The tier used is named in the result, so
// the session log shows how often each one saves a step.

// editMatch is one place old_string was found, in line terms.
type editMatch struct {
	start, end int    // byte offsets into the content
	indent     string // the file's indentation of the first matched line (tier "indentation")
	oldIndent  string // old_string's indentation of its first line
}

type editTier struct {
	name string
	norm func(string) string
}

var typographic = strings.NewReplacer(
	"‘", "'", "’", "'", "‚", "'", "‛", "'",
	"“", `"`, "”", `"`, "„", `"`, "‟", `"`,
	"‐", "-", "‑", "-", "‒", "-", "–", "-", "—", "-", "−", "-",
	" ", " ", " ", " ", " ", " ", " ", " ", " ", " ",
	"…", "...",
)

var editTiers = []editTier{
	{"typographic quotes/dashes", func(s string) string { return typographic.Replace(s) }},
	{"trailing whitespace", func(s string) string { return strings.TrimRight(typographic.Replace(s), " \t") }},
	{"indentation", func(s string) string { return strings.TrimSpace(typographic.Replace(s)) }},
}

// fuzzyFind tries the tiers in order. It returns the tier name and the single
// match, or the number of matches the first tier that found any saw (>1 =
// ambiguous), or 0 when no tier matched.
func fuzzyFind(content, oldS string) (string, editMatch, int) {
	lines := splitKeep(content)
	old := strings.Split(strings.TrimRight(oldS, "\n"), "\n")
	if len(old) == 0 || len(old) > len(lines) {
		return "", editMatch{}, 0
	}
	for _, t := range editTiers {
		want := make([]string, len(old))
		for i, l := range old {
			want[i] = t.norm(l)
		}
		if strings.TrimSpace(strings.Join(want, "")) == "" {
			return "", editMatch{}, 0 // only blank lines: would match anywhere
		}
		var found []int
		for i := 0; i+len(old) <= len(lines); i++ {
			ok := true
			for j := range old {
				if t.norm(strings.TrimRight(lines[i+j], "\n")) != want[j] {
					ok = false
					break
				}
			}
			if ok {
				found = append(found, i)
			}
		}
		switch {
		case len(found) == 1:
			i := found[0]
			start := 0
			for _, l := range lines[:i] {
				start += len(l)
			}
			end := start
			for _, l := range lines[i : i+len(old)] {
				end += len(l)
			}
			if !strings.HasSuffix(oldS, "\n") && strings.HasSuffix(content[:end], "\n") {
				end-- // old_string did not include the final newline: keep it
			}
			return t.name, editMatch{start: start, end: end, indent: leadingWS(lines[i]), oldIndent: leadingWS(old[0])}, 1
		case len(found) > 1:
			return t.name, editMatch{}, len(found)
		}
	}
	return "", editMatch{}, 0
}

// reindent moves new_string from old_string's indentation to the file's, for
// a match that ignored indentation.
func reindent(newS, from, to string) string {
	if from == to {
		return newS
	}
	ls := strings.Split(newS, "\n")
	for i, l := range ls {
		if strings.TrimSpace(l) == "" {
			continue
		}
		ls[i] = to + strings.TrimPrefix(l, from)
	}
	return strings.Join(ls, "\n")
}

func leadingWS(s string) string {
	return s[:len(s)-len(strings.TrimLeft(s, " \t"))]
}

// splitKeep splits into lines that keep their "\n".
func splitKeep(s string) []string {
	var out []string
	for s != "" {
		i := strings.IndexByte(s, '\n')
		if i < 0 {
			out = append(out, s)
			break
		}
		out = append(out, s[:i+1])
		s = s[i+1:]
	}
	return out
}

// crlfFile reports whether every line break in s is "\r\n". Such a file is
// edited as LF and written back as CRLF, so a model that writes "\n" in its
// strings still matches it and does not leave mixed endings behind.
func crlfFile(s string) bool {
	n := strings.Count(s, "\n")
	return n > 0 && strings.Count(s, "\r\n") == n
}
