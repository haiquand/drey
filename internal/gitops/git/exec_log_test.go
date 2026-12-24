package git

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

func TestPullerDebugExecLogsAreSanitized(t *testing.T) {
	const (
		pat        = "ghp_1234567890abcdefghijklmnopgit"
		urlSecret  = "https://user:giturlpass214@example.com/org/repo.git"
		agentToken = "drey_ag_git_debug_secret_214"
		ephemeral  = "drey_ep_git_debug_secret_214"
		restPass   = "git-restic-secret-password-214"
		ageKey     = "AGE-SECRET-KEY-1GITDEBUGSECRET214"
	)
	t.Setenv("DREY_AGENT_TOKEN", agentToken)
	t.Setenv("SOPS_AGE_KEY", ageKey)
	t.Setenv("RESTIC_PASSWORD", restPass)

	dir := t.TempDir()
	script := filepath.Join(dir, "git-fake.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	puller := NewPuller(dir, WithLogger(logger))
	puller.GitBin = script
	env := puller.buildEnv(pat)
	env = append(env, "GIT_CONFIG_VALUE_0=Authorization: Bearer "+pat)

	if _, err := puller.run(context.Background(), dir, env, pat,
		"clone", "--depth=1", "--", urlSecret, filepath.Join(dir, "work")); err != nil {
		t.Fatalf("puller.run() error = %v", err)
	}

	all := logs.String()
	for _, secret := range []string{pat, "giturlpass214", agentToken, ephemeral, restPass, ageKey} {
		if strings.Contains(all, secret) {
			t.Fatalf("git DEBUG exec logs leaked %q:\n%s", secret, all)
		}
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
			if entry["dir"] != dir {
				t.Fatalf("exec.start dir = %v, want %s", entry["dir"], dir)
			}
			args, _ := entry["args"].([]any)
			joined := ""
			for _, item := range args {
				if text, ok := item.(string); ok {
					joined += text + " "
				}
			}
			if !strings.Contains(joined, "https://***@example.com/org/repo.git") {
				t.Fatalf("exec.start args missing redacted URL: %s", joined)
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
		t.Fatalf("git DEBUG logs missing exec.start/exec.done:\n%s", all)
	}

	// Failure exit code is reflected in exec.done.
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 7\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	logs.Reset()
	if _, err := puller.run(context.Background(), dir, env, pat, "clone", "--", urlSecret, "dst"); err == nil {
		t.Fatal("puller.run(failing script) error = nil, want error")
	}
	foundExit := false
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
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
		t.Fatalf("exec.done did not record exit code 7:\n%s", logs.String())
	}

	// INFO logger must stay quiet about exec.
	logs.Reset()
	infoPuller := NewPuller(dir, WithLogger(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo}))))
	infoPuller.GitBin = script
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := infoPuller.run(context.Background(), dir, env, pat, "rev-parse", "HEAD"); err != nil {
		t.Fatalf("info puller.run() error = %v", err)
	}
	if strings.Contains(logs.String(), "exec.start") || strings.Contains(logs.String(), "exec.done") {
		t.Fatalf("INFO logger emitted git exec logs:\n%s", logs.String())
	}
}
