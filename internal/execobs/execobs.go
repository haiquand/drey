// Package execobs records sanitized DEBUG-level traces for external commands
// (restic, git, sops). It never logs process environments, stdout/stderr or
// unredacted credentials. Callers must still use explicit argument slices with
// exec.CommandContext; this package only observes start/completion timing.
package execobs

import (
	"context"
	"errors"
	"log/slog"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

var (
	urlUserInfoPattern = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.\-]*://)[^\s/@'"` + "`" + `]+@`)
	tokenPattern       = regexp.MustCompile(`(?i)(drey_(?:ag|ep|rp|join)_[A-Za-z0-9._~+/=%\-]+|gh[pousr]_[A-Za-z0-9]{16,}|github_pat_[A-Za-z0-9_]{16,}|glpat-[A-Za-z0-9_\-]{16,}|AGE-SECRET-KEY-[A-Z0-9]+)`)
	authHeaderPattern  = regexp.MustCompile(`(?i)(authorization\s*:\s*)(?:bearer\s+|basic\s+)?[^\s"',;]+`)
	gitConfigPattern   = regexp.MustCompile(`(?i)(git_config_value_0=)[^\s"',;]+`)
	secretEnvPattern   = regexp.MustCompile(`(?i)([A-Z0-9_]*(?:PASSWORD|TOKEN|SECRET|AGE_KEY)[A-Z0-9_]*=)[^\s"',;]+`)
	sopsRefPattern     = regexp.MustCompile(`(?i)sops://[^\s"']+`)
)

var sensitiveFlagMarkers = []string{
	"password",
	"passwd",
	"passphrase",
	"token",
	"secret",
	"credential",
	"apikey",
	"api-key",
	"access-key",
	"private-key",
	"secret-key",
	"age-key",
}

// SanitizeText removes credentials that may appear in a single log string:
// URL userinfo, Agent/ephemeral tokens, GitHub/GitLab PATs, SOPS age private
// keys, Authorization headers, git config values and sops:// secret references.
func SanitizeText(value string) string {
	if value == "" {
		return value
	}
	out := urlUserInfoPattern.ReplaceAllString(value, "${1}***@")
	out = tokenPattern.ReplaceAllString(out, "***")
	out = authHeaderPattern.ReplaceAllString(out, "${1}***")
	out = gitConfigPattern.ReplaceAllString(out, "${1}***")
	out = secretEnvPattern.ReplaceAllString(out, "${1}***")
	out = sopsRefPattern.ReplaceAllString(out, "***")
	return out
}

// SanitizeArgs returns a copy of args with URL credentials, token-shaped
// values and sensitive flag values redacted. Environment variables are never
// part of this list and must never be logged by callers.
func SanitizeArgs(args []string) []string {
	out := make([]string, len(args))
	redactNext := false
	for i, arg := range args {
		if redactNext {
			out[i] = "***"
			redactNext = false
			continue
		}
		if strings.HasPrefix(arg, "-") {
			name, value, hasValue := strings.Cut(arg, "=")
			if isSensitiveFlagName(name) {
				if hasValue {
					out[i] = name + "=***"
				} else {
					out[i] = name
					redactNext = true
				}
				continue
			}
			_ = value
		}
		out[i] = SanitizeText(arg)
	}
	return out
}

func isSensitiveFlagName(name string) bool {
	trimmed := strings.ToLower(strings.TrimLeft(strings.TrimSpace(name), "-"))
	if trimmed == "" {
		return false
	}
	if trimmed == "key" || strings.HasPrefix(trimmed, "key-") || strings.HasSuffix(trimmed, "-key") ||
		strings.HasSuffix(trimmed, "_key") {
		return true
	}
	if strings.Contains(trimmed, "authorization") {
		return true
	}
	for _, marker := range sensitiveFlagMarkers {
		if strings.Contains(trimmed, marker) {
			return true
		}
	}
	return false
}

// Trace holds the start state of one observed command execution. A nil Trace is
// valid and all methods on it are no-ops, so disabled/log-free callers can use
// Begin unconditionally.
type Trace struct {
	logger *slog.Logger
	bin    string
	start  time.Time
	active bool
}

// Begin emits exec.start at DEBUG level when logger is enabled for DEBUG. The
// returned Trace must be completed with Done after the command exits or fails
// to start. A nil logger or non-DEBUG logger returns nil without logging.
func Begin(ctx context.Context, logger *slog.Logger, bin string, args []string, dir string) *Trace {
	if logger == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !logger.Enabled(ctx, slog.LevelDebug) {
		return nil
	}
	trace := &Trace{
		logger: logger,
		bin:    SanitizeText(bin),
		start:  time.Now(),
		active: true,
	}
	attrs := []any{
		"bin", trace.bin,
		"args", SanitizeArgs(args),
	}
	if dir = strings.TrimSpace(dir); dir != "" {
		attrs = append(attrs, "dir", SanitizeText(dir))
	}
	logger.Log(ctx, slog.LevelDebug, "exec.start", attrs...)
	return trace
}

// Done emits exec.done with duration and exit code. Start failures are
// recorded with exit_code -1 and a sanitized error message.
func (t *Trace) Done(cmd *exec.Cmd, err error) {
	if t == nil || !t.active {
		return
	}
	t.active = false
	attrs := []any{
		"bin", t.bin,
		"duration_ms", time.Since(t.start).Milliseconds(),
		"exit_code", ExitCode(cmd, err),
	}
	if err != nil {
		attrs = append(attrs, "error", SanitizeText(err.Error()))
	}
	t.logger.Log(context.Background(), slog.LevelDebug, "exec.done", attrs...)
}

// ExitCode derives a stable exit code from a finished or failed command.
func ExitCode(cmd *exec.Cmd, err error) int {
	if err == nil {
		return 0
	}
	if cmd != nil && cmd.ProcessState != nil {
		return cmd.ProcessState.ExitCode()
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}
