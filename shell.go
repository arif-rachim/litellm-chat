package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// Which shell the bash tool runs. On Linux that is bash. On Windows "bash" on
// the PATH is often C:\Windows\System32\bash.exe, the WSL launcher: commands
// then run inside Linux, where the project's C:\ paths, node and go do not
// exist, and every call fails in confusing ways. Or there is no bash at all.
// So on Windows lchat looks for Git Bash first and falls back to PowerShell,
// and the <env> block tells the model which one it is talking to.

type Shell struct {
	Path string
	Kind string // bash | powershell
}

// Args is the argv that runs one command line.
func (s Shell) Args(command string) []string {
	if s.Kind == "powershell" {
		return []string{s.Path, "-NoProfile", "-NonInteractive", "-Command", command}
	}
	return []string{s.Path, "-c", command}
}

// Describe is the shell line of the <env> block.
func (s Shell) Describe() string {
	if s.Kind == "powershell" {
		return "PowerShell (no bash on this machine: the bash tool runs PowerShell, so write PowerShell commands, " +
			"not bash; chain with ; instead of &&; use the grep and list_files tools instead of grep/find/ls)"
	}
	if runtime.GOOS == "windows" {
		return "bash (Git Bash on Windows: Unix tools like grep, sed and find work; paths may be written C:/Users/... or /c/Users/...)"
	}
	return "bash"
}

// FindShell picks the shell for this machine. LCHAT_SHELL overrides it.
func FindShell() Shell {
	if p := getenv("LCHAT_SHELL"); p != "" {
		return shellFor(p)
	}
	if runtime.GOOS != "windows" {
		if p, err := exec.LookPath("bash"); err == nil {
			return Shell{p, "bash"}
		}
		return Shell{"sh", "bash"}
	}
	return pickWindowsShell(exec.LookPath, func(p string) bool { _, err := os.Stat(p); return err == nil }, os.Getenv)
}

func shellFor(p string) Shell {
	b := strings.ToLower(filepath.Base(strings.ReplaceAll(p, `\`, "/")))
	if strings.HasPrefix(b, "pwsh") || strings.HasPrefix(b, "powershell") {
		return Shell{p, "powershell"}
	}
	return Shell{p, "bash"}
}

// pickWindowsShell is FindShell on Windows, with the lookups passed in so it
// can be tested on any OS.
func pickWindowsShell(look func(string) (string, error), exists func(string) bool, env func(string) string) Shell {
	join := func(parts ...string) string { return strings.Join(parts, `\`) }
	parent := func(p string) string {
		p = strings.TrimRight(strings.ReplaceAll(p, "/", `\`), `\`)
		if i := strings.LastIndex(p, `\`); i > 0 {
			return p[:i]
		}
		return p
	}
	if p, err := look("bash"); err == nil && !isWSLLauncher(p, env("SystemRoot")) {
		return Shell{p, "bash"}
	}
	var cands []string
	if g, err := look("git"); err == nil {
		// ...\Git\cmd\git.exe or ...\Git\mingw64\bin\git.exe
		cands = append(cands, join(parent(parent(g)), "bin", "bash.exe"), join(parent(parent(parent(g))), "bin", "bash.exe"))
	}
	for _, k := range []string{"ProgramW6432", "ProgramFiles", "ProgramFiles(x86)"} {
		if d := env(k); d != "" {
			cands = append(cands, join(d, "Git", "bin", "bash.exe"))
		}
	}
	if d := env("LOCALAPPDATA"); d != "" {
		cands = append(cands, join(d, "Programs", "Git", "bin", "bash.exe"))
	}
	for _, c := range cands {
		if exists(c) {
			return Shell{c, "bash"}
		}
	}
	for _, ps := range []string{"pwsh", "powershell"} {
		if p, err := look(ps); err == nil {
			return Shell{p, "powershell"}
		}
	}
	return Shell{"powershell.exe", "powershell"}
}

// isWSLLauncher reports whether a bash.exe is the WSL one in System32 or the
// Store's WindowsApps alias, not a Windows bash.
func isWSLLauncher(p, systemRoot string) bool {
	l := strings.ToLower(strings.ReplaceAll(p, "/", `\`))
	if systemRoot == "" {
		systemRoot = `C:\Windows`
	}
	return strings.HasPrefix(l, strings.ToLower(systemRoot)+`\system32\`) || strings.Contains(l, `\windowsapps\`)
}

// msysPath turns the Unix-style Windows paths a model copies from Git Bash
// output (/c/Users/x, /mnt/c/Users/x) into C:/Users/x. Other paths are
// returned unchanged.
var reMsysPath = regexp.MustCompile(`^/(?:mnt/)?([a-zA-Z])(/.*)?$`)

func msysPath(p string) string {
	m := reMsysPath.FindStringSubmatch(p)
	if m == nil {
		return p
	}
	rest := m[2]
	if rest == "" {
		rest = "/"
	}
	return strings.ToUpper(m[1]) + ":" + rest
}

// notFoundHint explains a "command not found" from the wrong kind of shell.
func (s Shell) notFoundHint(out string) string {
	l := strings.ToLower(out)
	if s.Kind == "powershell" && (strings.Contains(l, "is not recognized as") || strings.Contains(l, "the token '&&' is not a valid")) {
		return "\n[harness] This shell is PowerShell, not bash. Use PowerShell syntax (Get-ChildItem, Select-String, ; between commands), or the grep/list_files/read_file tools."
	}
	if runtime.GOOS == "windows" && s.Kind == "bash" && strings.Contains(l, "command not found") {
		return "\n[harness] This is Git Bash on Windows: some Unix tools are missing. Use the grep, list_files and read_file tools, or a Windows command (cmd //c ...)."
	}
	return ""
}
