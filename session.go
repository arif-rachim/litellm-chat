package main

import (
	"crypto/rand"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Saved sessions: lchat --continue and /resume. The JSONL session log is for
// analysis and holds no resumable state; this file holds exactly what the
// next request needs - the messages, the plan, the files changed - written
// after every turn. The system prompt is not stored: it is rebuilt on resume
// from the environment as it is then. Images are not stored either (they are
// large and already described in the text); a resumed message says so.
//
// Files live in <state>/lchat/saved/, private (0700/0600) like the logs,
// because they contain tool output. LCHAT_SESSIONS=off turns saving off.

type savedMsg struct {
	Msg     Message `json:"msg"` // a named field: Message's MarshalJSON would swallow the others
	Summary string  `json:"summary,omitempty"`
	Elided  bool    `json:"elided,omitempty"`
	Images  int     `json:"images,omitempty"`
}

type savedSession struct {
	ID      string     `json:"id"`
	Cwd     string     `json:"cwd"`
	Model   string     `json:"model"`
	Mode    string     `json:"mode,omitempty"`
	Title   string     `json:"title"`
	Updated time.Time  `json:"updated"`
	Turns   int        `json:"turns"`
	Msgs    []savedMsg `json:"messages"`
	Todos   []Todo     `json:"todos,omitempty"`
	Changed []string   `json:"changed,omitempty"`
}

func sessionsDir() string {
	switch getenv("LCHAT_SESSIONS") {
	case "off", "0", "false", "no":
		return ""
	}
	if d := os.Getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, "lchat", "saved")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".local", "state", "lchat", "saved")
	}
	return ""
}

// cwdKey groups sessions by project folder in their file names.
func cwdKey(cwd string) string {
	s := sha1.Sum([]byte(cwd))
	return hex.EncodeToString(s[:4])
}

// SaveSession writes the conversation so far. Nothing to save (no user
// message yet) is not an error; neither is saving being off.
func (a *Agent) SaveSession() error {
	dir := sessionsDir()
	if dir == "" || len(a.msgs) < 2 {
		return nil
	}
	if a.sessionID == "" {
		r := make([]byte, 3)
		rand.Read(r)
		a.sessionID = time.Now().Format("20060102-150405") + "-" + hex.EncodeToString(r) + "-" + cwdKey(a.cwd)
	}
	s := savedSession{ID: a.sessionID, Cwd: a.cwd, Model: a.model, Mode: a.cfg.Mode, Updated: time.Now(),
		Todos: a.todos, Changed: a.changed}
	for _, m := range a.msgs[1:] {
		sm := savedMsg{Msg: m, Summary: m.summary, Elided: m.elided, Images: len(m.Images)}
		sm.Msg.Images = nil
		s.Msgs = append(s.Msgs, sm)
		if m.Role == "user" && !strings.HasPrefix(m.Content, "[harness]") {
			s.Turns++
			if s.Title == "" {
				first, _, _ := strings.Cut(strings.TrimSpace(m.Content), "\n")
				s.Title = clip(first, 80)
			}
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, s.ID+".json.tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, s.ID+".json"))
}

// listSessions returns the saved sessions of this folder, newest first.
func listSessions(cwd string) []savedSession {
	dir := sessionsDir()
	if dir == "" {
		return nil
	}
	paths, _ := filepath.Glob(filepath.Join(dir, "*-"+cwdKey(cwd)+".json"))
	var out []savedSession
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var s savedSession
		if json.Unmarshal(b, &s) != nil || s.Cwd != cwd {
			continue
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Updated.After(out[j].Updated) })
	return out
}

// restore replaces the conversation with a saved one.
func (a *Agent) restore(s savedSession) {
	a.Reset()
	for _, sm := range s.Msgs {
		m := sm.Msg
		m.summary, m.elided = sm.Summary, sm.Elided
		if sm.Images > 0 {
			m.Content = strings.TrimSpace(m.Content + fmt.Sprintf("\n[%d gambar dari sesi sebelumnya tidak disimpan]", sm.Images))
		}
		a.msgs = append(a.msgs, m)
	}
	a.todos, a.changed = s.Todos, s.Changed
	a.sessionID = s.ID
	a.turnStart = len(a.msgs)
	if s.Model != "" && s.Model != a.model {
		a.ui.Info(fmt.Sprintf("sesi itu memakai model %s; sekarang %s (ganti dengan /model kalau perlu)", s.Model, a.model))
	}
	a.ui.Info(fmt.Sprintf("sesi dilanjutkan: %q · %d giliran · disimpan %s", s.Title, s.Turns, s.Updated.Format("2006-01-02 15:04")))
}

// ContinueLatest is --continue: the newest saved session of this folder.
func (a *Agent) ContinueLatest() bool {
	ss := listSessions(a.cwd)
	if len(ss) == 0 {
		a.ui.Info("belum ada sesi tersimpan di folder ini; mulai sesi baru")
		return false
	}
	a.restore(ss[0])
	return true
}

// Resume is /resume [n]: without n it lists, with n it restores.
func (a *Agent) Resume(arg string) {
	ss := listSessions(a.cwd)
	if len(ss) > 10 {
		ss = ss[:10]
	}
	if len(ss) == 0 {
		a.ui.Info("belum ada sesi tersimpan di folder ini")
		return
	}
	var n int
	if _, err := fmt.Sscan(arg, &n); err != nil || n < 1 || n > len(ss) {
		var b strings.Builder
		b.WriteString("Sesi tersimpan di folder ini (pilih dengan /resume <nomor>):")
		for i, s := range ss {
			fmt.Fprintf(&b, "\n  %2d. %s · %d giliran · %s", i+1, s.Updated.Format("2006-01-02 15:04"), s.Turns, s.Title)
		}
		a.ui.Info(b.String())
		return
	}
	a.restore(ss[n-1])
}
