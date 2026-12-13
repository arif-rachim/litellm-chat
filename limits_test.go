package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLimitsFollowTheModel(t *testing.T) {
	for _, tc := range []struct {
		model            string
		steps, tok, idle int
	}{
		// Tanpa batas langkah bawaan untuk model apa pun: 0 = tidak dibatasi.
		{"qwen3.5-35b-a3b", 0, 32768, 8},
		{"qwen/qwen3.5-35b-a3b", 0, 32768, 8},
		{"qwen3-8b", 0, 32768, 6},
		{"some-local-7b", 0, 0, 6},
		{"claude-sonnet", 0, 32000, 10},
	} {
		a, _, _, _ := newFakeAgent(t)
		a.cfg.MaxSteps = 0
		a.SetModel(tc.model)
		l := a.limits()
		if l.MaxSteps != tc.steps || l.MaxTokens != tc.tok || l.IdleSteps != tc.idle {
			t.Errorf("%s: dapat %+v, mau steps=%d tokens=%d idle=%d", tc.model, l, tc.steps, tc.tok, tc.idle)
		}
	}

	a, _, _, _ := newFakeAgent(t)
	a.cfg.MaxSteps = 0
	a.profile.Limits = &Limits{MaxSteps: 15} // models.json: only what is set overrides
	if l := a.limits(); l.MaxSteps != 15 || l.MaxTokens != 32768 || l.Extend != 2 {
		t.Fatalf("limits profil harus menimpa tier per kolom: %+v", l)
	}
	a.cfg.MaxSteps, a.cfg.MaxTokens = 20, 4096
	if l := a.limits(); l.MaxSteps != 20 || l.MaxTokens != 4096 || l.Extend != 0 {
		t.Fatalf("--max-steps eksplisit menang dan tidak diperpanjang otomatis: %+v", l)
	}
	a.cfg.Extend = 1
	if l := a.limits(); l.Extend != 1 {
		t.Fatalf("--extend eksplisit harus berlaku bersama --max-steps: %+v", l)
	}
}

func TestMaxTokensSentAndFitsContext(t *testing.T) {
	a, f, _, _ := newFakeAgent(t, textReply("ok"))
	a.RunTurn(context.Background(), "halo")
	if got, _ := f.reqs[0]["max_tokens"].(float64); got != 32768 {
		t.Fatalf("qwen3.5 di konteks 64k harus minta 32768 token output, dapat %v", f.reqs[0]["max_tokens"])
	}

	a, f, _, _ = newFakeAgent(t, textReply("ok"))
	a.cfg.Ctx = 16384 // the server's window is smaller than prompt + 32k
	a.RunTurn(context.Background(), "halo")
	got, _ := f.reqs[0]["max_tokens"].(float64)
	if got <= 0 || got >= 16384 {
		t.Fatalf("max_tokens harus diperkecil agar prompt + output muat di konteks, dapat %v", got)
	}

	a, f, _, _ = newFakeAgent(t, textReply("ok"))
	a.SetModel("some-local-7b")
	a.RunTurn(context.Background(), "halo")
	if _, ok := f.reqs[0]["max_tokens"]; ok {
		t.Fatal("tanpa limit token, max_tokens tidak dikirim (default server)")
	}
}

// reads returns n replies, each reading a file not read before: evidence on
// every step.
func reads(t *testing.T, dir string, n int) []string {
	var out []string
	for i := 1; i <= n; i++ {
		name := fmt.Sprintf("f%d.txt", i)
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		out = append(out, toolReply("read_file", fmt.Sprintf(`{"path": %q}`, name)))
	}
	return out
}

func TestBudgetGrowsOnlyWhileProgressing(t *testing.T) {
	// Every step brings evidence: the budget of 3 grows once by 5.
	a, f, dir, screen := newFakeAgent(t)
	f.replies = append(reads(t, dir, 6), textReply("Selesai."))
	a.cfg.MaxSteps = 0
	a.profile.Limits = &Limits{MaxSteps: 3, Extend: 1}
	a.RunTurn(context.Background(), "baca semua")
	if len(f.reqs) != 7 {
		t.Fatalf("anggaran harus bertambah selama ada kemajuan: %d request, mau 7", len(f.reqs))
	}
	if !strings.Contains(screen.String(), "masih menghasilkan kemajuan") {
		t.Fatalf("user harus diberi tahu anggaran bertambah:\n%s", screen)
	}

	// Steps without evidence: no extra room, the turn stops at 3.
	a, f, _, screen = newFakeAgent(t)
	for i := 0; i < 6; i++ {
		f.replies = append(f.replies, toolReply("bash", fmt.Sprintf(`{"command": "echo %d"}`, i)))
	}
	a.cfg.MaxSteps = 0
	a.profile.Limits = &Limits{MaxSteps: 3, Extend: 1, IdleSteps: 2}
	a.RunTurn(context.Background(), "cari")
	if len(f.reqs) != 3 || strings.Contains(screen.String(), "masih menghasilkan kemajuan") {
		t.Fatalf("tanpa kemajuan anggaran tidak boleh bertambah: %d request\n%s", len(f.reqs), screen)
	}

	// An explicit --max-steps never grows.
	a, f, dir, _ = newFakeAgent(t)
	f.replies = append(reads(t, dir, 6), textReply("Selesai."))
	a.cfg.MaxSteps = 3
	a.RunTurn(context.Background(), "baca semua")
	if len(f.reqs) != 3 {
		t.Fatalf("--max-steps eksplisit adalah batas keras: %d request, mau 3", len(f.reqs))
	}
}

func TestCutOffThinkingIsHandedBack(t *testing.T) {
	cut := sse(delta(map[string]any{"reasoning_content": "Panjang sekali... jadi kesimpulannya: bug ada di parseConfig baris 40."}),
		map[string]any{"choices": []any{map[string]any{"delta": map[string]any{}, "finish_reason": "length"}}})
	a, f, _, screen := newFakeAgent(t, cut, textReply("Bug ada di parseConfig."))
	a.RunTurn(context.Background(), "cari bug")
	if len(f.reqs) != 2 {
		t.Fatalf("thinking yang terpotong harus diberi satu kesempatan lagi: %d request", len(f.reqs))
	}
	var nudge string
	for _, m := range a.msgs {
		if m.Role == "user" && strings.Contains(m.Content, "thinking was cut off") {
			nudge = m.Content
		}
	}
	if !strings.Contains(nudge, "parseConfig baris 40") {
		t.Fatalf("bagian akhir reasoning harus dikembalikan ke model, dapat:\n%s", nudge)
	}
	if strings.Contains(nudge, "smaller parts") {
		t.Fatal("thinking terpotong bukan soal file besar; koreksinya salah sasaran")
	}
	if !strings.Contains(screen.String(), "thinking terpotong") {
		t.Fatalf("user tidak diberi tahu:\n%s", screen)
	}
}

func TestVersionLine(t *testing.T) {
	old, oldDate := version, buildDate
	t.Cleanup(func() { version, buildDate = old, oldDate })
	version, buildDate = "v1.2.3", "2026-12-09 10:00 UTC"
	if s := versionLine(); !strings.Contains(s, "v1.2.3") || !strings.Contains(s, "2026-12-09") {
		t.Fatalf("versi dan tanggal build harus tampil: %s", s)
	}
}
