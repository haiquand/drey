package sops

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDecryptDebugExecLogsAreSanitized(t *testing.T) {
	const (
		ageKey     = "AGE-SECRET-KEY-1SOPSDEBUGSECRET214"
		restPass   = "sops-restic-secret-password-214"
		agentToken = "drey_ag_sops_debug_secret_214"
		ephemeral  = "drey_ep_sops_debug_secret_214"
		gitPAT     = "ghp_1234567890abcdefghijklmnopsops"
	)
	t.Setenv("RESTIC_PASSWORD", restPass)
	t.Setenv("DREY_AGENT_TOKEN", agentToken)

	dir := t.TempDir()
	script := writeMockSops(t, "#!/bin/sh\ncat <<'EOF'\nrepositories:\n  password: \"decrypted-value\"\nEOF\n")
	filePath := filepath.Join(dir, "secrets.yaml")

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	opts := Options{
		SopsBinary: script,
		Env: []string{
			"SOPS_AGE_KEY=" + ageKey,
			"RESTIC_PASSWORD=" + restPass,
			"DREY_AGENT_TOKEN=" + agentToken,
			"UNUSED_SECRET=" + gitPAT + ephemeral,
		},
		Logger: logger,
	}
	if _, err := DecryptBytesWithOptions(context.Background(), filePath, []byte(encryptedFixture), opts); err != nil {
		t.Fatalf("DecryptBytesWithOptions() error = %v", err)
	}

	all := logs.String()
	for _, secret := range []string{ageKey, restPass, agentToken, ephemeral, gitPAT, "decrypted-value"} {
		if strings.Contains(all, secret) {
			t.Fatalf("sops DEBUG exec logs leaked %q:\n%s", secret, all)
		}
	}
	wantCWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd() error = %v", err)
	}
	var sawStart, sawDone bool
	for _, line := range strings.Split(strings.TrimSpace(all), "\n") {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("invalid JSON log line %q: %v", line, err)
		}
		switch entry["msg"] {
		case "exec.start":
			sawStart = true
			if entry["bin"] != script {
				t.Fatalf("exec.start bin = %v, want %s", entry["bin"], script)
			}
			args, _ := entry["args"].([]any)
			if len(args) != 3 || args[0] != "-d" || args[1] != "--" || args[2] != filePath {
				t.Fatalf("exec.start args = %v, want [-d -- %s]", entry["args"], filePath)
			}
			if entry["dir"] != wantCWD {
				t.Fatalf("exec.start dir = %v, want %q", entry["dir"], wantCWD)
			}
		case "exec.done":
			sawDone = true
			if entry["bin"] != script {
				t.Fatalf("exec.done bin = %v, want %s", entry["bin"], script)
			}
			if _, ok := entry["duration_ms"]; !ok {
				t.Fatalf("exec.done missing duration_ms: %v", entry)
			}
			if code, ok := entry["exit_code"].(float64); !ok || int(code) != 0 {
				t.Fatalf("exec.done exit_code = %v, want 0", entry["exit_code"])
			}
		}
	}
	if !sawStart || !sawDone {
		t.Fatalf("sops DEBUG logs missing exec.start/exec.done:\n%s", all)
	}

	// Failing sops must not leak its stdout/stderr and must record the exit code.
	failScript := writeMockSops(t, failureScript())
	t.Setenv("MOCK_SOPS_LOG", filepath.Join(dir, "sops.log"))
	logs.Reset()
	failOpts := opts
	failOpts.SopsBinary = failScript
	failOpts.Logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	if _, err := DecryptBytesWithOptions(context.Background(), filePath, []byte(encryptedFixture), failOpts); err == nil {
		t.Fatal("failing sops error = nil, want error")
	}
	failLogs := logs.String()
	for _, secret := range []string{"DECRYPTED_STDOUT_SECRET_DO_NOT_LEAK", "DECRYPTED_STDERR_SECRET_DO_NOT_LEAK", ageKey} {
		if strings.Contains(failLogs, secret) {
			t.Fatalf("failing sops logs leaked %q:\n%s", secret, failLogs)
		}
	}
	foundExit := false
	for _, line := range strings.Split(strings.TrimSpace(failLogs), "\n") {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatal(err)
		}
		if entry["msg"] == "exec.done" {
			if code, ok := entry["exit_code"].(float64); ok && int(code) == 7 {
				foundExit = true
			}
		}
	}
	if !foundExit {
		t.Fatalf("failing sops exec.done missing exit_code 7:\n%s", failLogs)
	}

	// INFO logger must not emit exec tracing; nil logger must be silent.
	logs.Reset()
	infoOpts := opts
	infoOpts.Logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if _, err := DecryptBytesWithOptions(context.Background(), filePath, []byte(encryptedFixture), infoOpts); err != nil {
		t.Fatalf("DecryptBytesWithOptions(INFO) error = %v", err)
	}
	if strings.Contains(logs.String(), "exec.start") || strings.Contains(logs.String(), "exec.done") {
		t.Fatalf("INFO logger emitted sops exec logs:\n%s", logs.String())
	}
	nilOpts := opts
	nilOpts.Logger = nil
	if _, err := DecryptBytesWithOptions(context.Background(), filePath, []byte(encryptedFixture), nilOpts); err != nil {
		t.Fatalf("DecryptBytesWithOptions(nil logger) error = %v", err)
	}
}
