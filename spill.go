package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Long command output used to be cut to its head and tail, and the middle was
// gone for good: a failing test in the middle of a long run could only be seen
// by running everything again. Now the full output is kept in a private file
// and the model is told where, so it can read_file or grep that file instead
// (the opencode way). Files older than spillKeep are removed at start.

const spillKeep = 7 * 24 * time.Hour

// spillDir is where full tool outputs are kept: next to the session logs.
func spillDir() string {
	if d := os.Getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, "lchat", "tool-output")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".local", "state", "lchat", "tool-output")
	}
	return filepath.Join(os.TempDir(), "lchat-tool-output")
}

// spill saves text and returns its path, or "" when it cannot.
func spill(text string) string {
	dir := spillDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ""
	}
	b := make([]byte, 4)
	rand.Read(b)
	path := filepath.Join(dir, time.Now().Format("20060102-150405")+"-"+hex.EncodeToString(b)+".txt")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		return ""
	}
	return path
}

// spillNote is appended to a cut output that was saved in full.
func spillNote(path, text string) string {
	return fmt.Sprintf("\n[harness] The output above is cut. The full output (%d lines) is saved at %s - "+
		"read it with read_file (offset/limit) or search it with grep instead of running the command again.",
		strings.Count(text, "\n")+1, path)
}

// isSpillPath reports whether p is one of the saved outputs: reading it needs
// no confirmation even though it lies outside the project.
func isSpillPath(p string) bool {
	return within(realPath(p), realPath(spillDir()))
}

// cleanSpills removes saved outputs older than spillKeep.
func cleanSpills() {
	dir := spillDir()
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > spillKeep {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}
