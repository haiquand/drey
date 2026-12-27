package execobs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestSanitizeArgsRedactsCredentials(t *testing.T) {
	args := []string{
		"clone", "--", "https://user:super-secret@git.example.com/org/repo.git",
		"--password", "repo-password",
		"--token=token-value",
		"--api-key", "api-value",
		"--secret", "secret-value",
		"--key", "age-private-value",
		"sops://secrets/db.yaml#password",
		"drey_ag_agent_token_123",
		"drey_ep_ephemeral_token_456",
		"drey_pat_owner_token_789",
		"drey_sess_session_token_012",
		"ghp_1234567890abcdefghijklmnop",
		"Authorization: Bearer header-secret second-part",
		"RESTIC_PASSWORD=env-secret",
		"SOPS_AGE_KEY=age-env-secret",
		"--", "/data/normal/path",
	}
	got := SanitizeArgs(args)
	joined := strings.Join(got, "\n")
	for _, leaked := range []string{
		"super-secret", "repo-password", "token-value", "api-value", "secret-value",
		"age-private-value", "secrets/db.yaml", "drey_ag_agent_token_123",
		"drey_ep_ephemeral_token_456", "drey_pat_owner_token_789", "drey_sess_session_token_012",
		"ghp_1234567890abcdefghijklmnop", "header-secret", "second-part",
	} {
		if strings.Contains(joined, leaked) {
			t.Fatalf("SanitizeArgs leaked %q in %q", leaked, joined)
		}
	}
	for _, want := range []string{
		"https://***@git.example.com/org/repo.git",
		"--password", "--token=***", "--api-key", "--key",
		"***", "/data/normal/path",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("SanitizeArgs missing %q in %q", want, joined)
		}
	}
}

func TestBeginLogsStartAndDoneAtDebugOnly(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	trace := Begin(context.Background(), logger, "restic", []string{
		"backup", "--repo", "https://u:p@example.com/repo", "--token", "tok", "drey_pat_begin_secret_999", "/data",
	}, "/work/dir")
	if trace == nil {
		t.Fatal("Begin returned nil for DEBUG logger")
	}
	trace.Done(nil, errors.New("exec: not started"))

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d log lines, want 2:\n%s", len(lines), buf.String())
	}
	var start, done map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &start); err != nil {
		t.Fatalf("decode start: %v", err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &done); err != nil {
		t.Fatalf("decode done: %v", err)
	}
	if start["msg"] != "exec.start" || start["bin"] != "restic" || start["dir"] != "/work/dir" {
		t.Fatalf("exec.start fields = %v", start)
	}
	args, ok := start["args"].([]any)
	if !ok || len(args) == 0 {
		t.Fatalf("exec.start args = %v", start["args"])
	}
	joinedArgs := strings.Join(toStrings(args), " ")
	if strings.Contains(joinedArgs, "https://u:p@") || strings.Contains(joinedArgs, " tok ") || strings.Contains(joinedArgs, "drey_pat_begin_secret_999") {
		t.Fatalf("exec.start args leaked credentials: %s", joinedArgs)
	}
	if !strings.Contains(joinedArgs, "https://***@example.com/repo") {
		t.Fatalf("exec.start args missing redacted URL: %s", joinedArgs)
	}
	if done["msg"] != "exec.done" || done["bin"] != "restic" {
		t.Fatalf("exec.done fields = %v", done)
	}
	if _, ok := done["duration_ms"]; !ok {
		t.Fatalf("exec.done missing duration_ms: %v", done)
	}
	if code, ok := done["exit_code"].(float64); !ok || int(code) != -1 {
		t.Fatalf("exec.done exit_code = %v, want -1", done["exit_code"])
	}

	// Empty dir resolves to the effective process working directory.
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd() error = %v", err)
	}
	buf.Reset()
	emptyDirTrace := Begin(context.Background(), logger, "sops", []string{"-d", "secrets.yaml"}, "")
	if emptyDirTrace == nil {
		t.Fatal("Begin returned nil for DEBUG logger with empty dir")
	}
	emptyDirTrace.Done(nil, nil)
	startLine := strings.Split(strings.TrimSpace(buf.String()), "\n")[0]
	var emptyDirStart map[string]any
	if err := json.Unmarshal([]byte(startLine), &emptyDirStart); err != nil {
		t.Fatalf("decode empty-dir start: %v", err)
	}
	if emptyDirStart["dir"] != cwd {
		t.Fatalf("exec.start dir for empty arg = %v, want cwd %q", emptyDirStart["dir"], cwd)
	}

	// INFO logger must not emit any exec logs.
	buf.Reset()
	infoLogger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if trace := Begin(context.Background(), infoLogger, "restic", []string{"snapshots"}, ""); trace != nil {
		t.Fatal("Begin returned trace for INFO logger")
	}
	if buf.Len() != 0 {
		t.Fatalf("INFO logger emitted debug logs: %s", buf.String())
	}

	// Nil logger is a no-op.
	if trace := Begin(context.Background(), nil, "restic", []string{"snapshots"}, ""); trace != nil {
		t.Fatal("Begin returned trace for nil logger")
	}
	var nilTrace *Trace
	nilTrace.Done(nil, nil)
}

func TestExitCode(t *testing.T) {
	if got := ExitCode(nil, nil); got != 0 {
		t.Fatalf("ExitCode(success) = %d, want 0", got)
	}
	cmd := exec.Command("sh", "-c", "exit 7")
	err := cmd.Run()
	if got := ExitCode(cmd, err); got != 7 {
		t.Fatalf("ExitCode(exit 7) = %d, want 7", got)
	}
	if got := ExitCode(nil, errors.New("start failed")); got != -1 {
		t.Fatalf("ExitCode(start failed) = %d, want -1", got)
	}
}

func TestSanitizeArgsPreservesV014ResticFlagsAndRedactsFromCreds(t *testing.T) {
	args := []string{
		"copy", "--json",
		"--copy-chunker-params",
		"--host", "nas-01",
		"--compression", "max",
		"--skip-if-unchanged",
		"--iexclude", "*.jpg",
		"--exclude-caches",
		"--exclude-if-present", ".nobackup",
		"--exclude-larger-than", "100M",
		"--one-file-system",
		"--limit-upload", "1024",
		"--limit-download", "2048",
		"--read-concurrency", "4",
		"--tag", "nightly",
		"--path", "/data",
		"RESTIC_FROM_REPOSITORY=rest:https://src-user:src-secret-pass@src.example.com/repo",
		"RESTIC_FROM_PASSWORD=from-env-secret",
		"RESTIC_REST_PASSWORD=dest-rest-env-secret",
	}
	got := SanitizeArgs(args)
	joined := strings.Join(got, " ")
	for _, secret := range []string{"src-user", "src-secret-pass", "from-env-secret", "dest-rest-env-secret"} {
		if strings.Contains(joined, secret) {
			t.Fatalf("SanitizeArgs leaked %q in %q", secret, joined)
		}
	}
	for _, want := range []string{
		"copy --json",
		"--copy-chunker-params",
		"--host nas-01",
		"--compression max",
		"--skip-if-unchanged",
		"--iexclude *.jpg",
		"--exclude-caches",
		"--exclude-if-present .nobackup",
		"--exclude-larger-than 100M",
		"--one-file-system",
		"--limit-upload 1024",
		"--limit-download 2048",
		"--read-concurrency 4",
		"--tag nightly",
		"--path /data",
		"RESTIC_FROM_REPOSITORY=rest:https://***@src.example.com/repo",
		"RESTIC_FROM_PASSWORD=***",
		"RESTIC_REST_PASSWORD=***",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("SanitizeArgs missing %q in %q", want, joined)
		}
	}
}

func toStrings(values []any) []string {
	out := make([]string, len(values))
	for i, v := range values {
		if s, ok := v.(string); ok {
			out[i] = s
		}
	}
	return out
}
