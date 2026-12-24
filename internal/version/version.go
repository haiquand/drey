// Package version provides build and version metadata for Drey binaries.
package version

import (
	"fmt"
	"runtime/debug"
	"strings"
)

// Version is overridden at build time via -ldflags.
var Version = "0.0.0-dev"

// Commit is the source commit reported by the server settings API. It can be
// overridden at build time via -ldflags; otherwise it falls back to the Go
// build-info VCS revision, and finally to "dev".
var Commit = ""

func init() {
	if strings.TrimSpace(Commit) != "" {
		return
	}
	Commit = detectVCSCommit()
}

func detectVCSCommit() string {
	info, ok := debug.ReadBuildInfo()
	if !ok || info == nil {
		return "dev"
	}
	for _, setting := range info.Settings {
		if setting.Key == "vcs.revision" && strings.TrimSpace(setting.Value) != "" {
			return strings.TrimSpace(setting.Value)
		}
	}
	return "dev"
}

// ShortCommit returns the 7-character short SHA when available, else the raw
// non-empty value or "dev".
func ShortCommit() string {
	commit := strings.TrimSpace(Commit)
	if commit == "" {
		return "dev"
	}
	if len(commit) > 7 {
		return commit[:7]
	}
	return commit
}

// Info returns a formatted component version string.
func Info(component string) string {
	return fmt.Sprintf("%s %s", component, Version)
}
