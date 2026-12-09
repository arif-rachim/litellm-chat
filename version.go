package main

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"
)

// version and buildDate are stamped at build time by the Makefile and
// release.sh: -ldflags "-X main.version=v1.2.3 -X main.buildDate=2026-12-09".
// A plain `go build` leaves them empty; then the commit and its date that Go
// embeds from git (vcs.revision, vcs.time) are used, so every binary still
// says what it was built from.
var (
	version   = "dev"
	buildDate = ""
)

// versionInfo is the version, the build date and the commit, as known.
func versionInfo() (ver, date, commit string) {
	ver, date = version, buildDate
	if bi, ok := debug.ReadBuildInfo(); ok {
		var dirty bool
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				commit = s.Value
				if len(commit) > 12 {
					commit = commit[:12]
				}
			case "vcs.time":
				if date == "" {
					date = strings.Replace(strings.TrimSuffix(s.Value, "Z"), "T", " ", 1) + " UTC (commit)"
				}
			case "vcs.modified":
				dirty = s.Value == "true"
			}
		}
		if commit != "" && dirty {
			commit += "-dirty"
		}
	}
	if date == "" {
		date = "tidak diketahui"
	}
	return ver, date, commit
}

// versionLine is what `lchat --version` prints.
func versionLine() string {
	ver, date, commit := versionInfo()
	s := fmt.Sprintf("lchat %s · dibuat %s", ver, date)
	if c := strings.TrimSuffix(commit, "-dirty"); len(c) >= 7 && !strings.Contains(ver, c[:7]) {
		s += " · commit " + commit
	}
	return s + fmt.Sprintf(" · %s/%s · %s", runtime.GOOS, runtime.GOARCH, runtime.Version())
}
