package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func echoReplies(n int) []string {
	var out []string
	for i := 1; i <= n; i++ {
		out = append(out, toolReply("bash", fmt.Sprintf(`{"command": "echo %d"}`, i)))
	}
	return out
}

func harnessMsgs(a *Agent) []string {
	var out []string
	for _, m := range a.msgs {
		if m.Role == "user" && strings.HasPrefix(m.Content, "[harness]") {
			out = append(out, m.Content)
		}
	}
	return out
}

// Tanpa --max-steps dan tanpa limits di profil, giliran tidak punya batas
// langkah: 150 langkah tanpa bukti baru tetap jalan sampai model menjawab.
func TestNoStepLimitByDefault(t *testing.T) {
	a, f, _, screen := newFakeAgent(t, append(echoReplies(150), textReply("Selesai."))...)
	a.cfg.MaxSteps = 0
	a.RunTurn(context.Background(), "cari")
	if len(f.reqs) != 151 {
		t.Fatalf("permintaan = %d, mau 151", len(f.reqs))
	}
	if s := screen.String(); strings.Contains(s, "batas") && strings.Contains(s, "tercapai") || strings.Contains(s, "dihentikan") {
		t.Fatalf("giliran tidak boleh dihentikan harness:\n%s", s)
	}
	// Peringatan tanpa-kemajuan hanya sekali per giliran, sebagai saran.
	warned := 0
	for _, m := range harnessMsgs(a) {
		if strings.Contains(m, "without new evidence") {
			warned++
		}
	}
	if warned != 1 {
		t.Fatalf("peringatan tanpa bukti harus tepat sekali, dapat %d", warned)
	}
	if !strings.Contains(a.describeLimits(), "tanpa batas langkah") {
		t.Fatalf("banner harus bilang tanpa batas: %s", a.describeLimits())
	}
}

// --max-steps eksplisit tetap dihormati.
func TestExplicitMaxStepsStillApplies(t *testing.T) {
	a, f, _, screen := newFakeAgent(t, append(echoReplies(20), textReply("Selesai."))...)
	a.cfg.MaxSteps = 5
	a.RunTurn(context.Background(), "cari")
	if len(f.reqs) != 5 || !strings.Contains(screen.String(), "batas 5 langkah") {
		t.Fatalf("--max-steps 5 harus berhenti di 5 langkah: %d\n%s", len(f.reqs), screen)
	}
}

// Mode minimal: harness tidak menyela model. Tidak ada reflectHint, tidak ada
// pengingat todo/verifikasi, edit kedua tanpa baca ulang boleh, centang todo
// tidak diturunkan, dan jawaban pertama langsung diterima.
func TestMinimalHarnessStaysOut(t *testing.T) {
	a, f, dir, _ := newFakeAgent(t,
		toolReply("todo", `{"items": [{"text": "ubah sapaan", "status": "in_progress"}, {"text": "cek", "status": "pending"}]}`),
		toolReply("bash", `{"command": "exit 3"}`),
		toolReply("bash", `{"command": "exit 3"}`),
		toolReply("bash", `{"command": "exit 3"}`),
		toolReply("edit_file", `{"path": "a.txt", "old_string": "hello", "new_string": "halo"}`),
		toolReply("edit_file", `{"path": "a.txt", "old_string": "halo", "new_string": "hola"}`),
		toolReply("todo", `{"items": [{"text": "ubah sapaan", "status": "done"}, {"text": "cek", "status": "pending"}]}`),
		textReply("Mari saya cek lagi nanti."), // pengumuman tanpa aksi: tetap diterima
		textReply("never reached"),
	)
	a.cfg.Harness = "minimal"
	a.env.VerifyCmds = []string{"test -f tidak-ada.txt"}
	a.RunTurn(context.Background(), "ubah sapaan")

	if len(f.reqs) != 8 {
		t.Fatalf("permintaan = %d, mau 8: jawaban pertama harus diterima", len(f.reqs))
	}
	if h := harnessMsgs(a); len(h) != 0 {
		t.Fatalf("mode minimal tidak boleh mengirim koreksi:\n%s", strings.Join(h, "\n--\n"))
	}
	for _, m := range toolMsgs(a) {
		for _, bad := range []string{"state the cause", "Plan:", "have not read it since", "centang", "proven wrong"} {
			if strings.Contains(m.Content, bad) {
				t.Fatalf("output tool di mode minimal memuat %q:\n%s", bad, m.Content)
			}
		}
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "hola\n" {
		t.Fatalf("edit kedua harus jalan di mode minimal: %q", b)
	}
	if a.todos[0].Status != "done" {
		t.Fatalf("centang model tidak boleh diturunkan di mode minimal: %+v", a.todos)
	}
}

// Mode plan tetap bertanya ke user di akhir, juga di mode minimal.
func TestMinimalHarnessKeepsPlanApproval(t *testing.T) {
	a, f, _, _ := newFakeAgent(t,
		textReply("Rencana: ubah a.txt."),
		toolReply("edit_file", `{"path": "a.txt", "old_string": "hello", "new_string": "halo"}`),
		textReply("Selesai."),
	)
	a.cfg.Harness, a.cfg.Mode = "minimal", "plan"
	asked := 0
	a.ask = func(ctx context.Context, p string) (string, error) { asked++; return "y", nil }
	a.RunTurn(context.Background(), "ubah sapaan")
	if asked != 1 || a.cfg.Mode != "auto" || len(f.reqs) != 3 {
		t.Fatalf("rencana harus ditanyakan sekali lalu dijalankan: asked=%d mode=%s reqs=%d", asked, a.cfg.Mode, len(f.reqs))
	}
}

func TestValidHarness(t *testing.T) {
	for h, ok := range map[string]bool{"full": true, "minimal": true, "": false, "off": false} {
		if validHarness(h) != ok {
			t.Errorf("validHarness(%q) = %v", h, !ok)
		}
	}
}
