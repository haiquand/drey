package core

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"testing"
)

func TestRunnerDebugExecLogsAreSanitized(t *testing.T) {
	const (
		restPassword   = fakeResticRESTPassword
		ageKey         = "AGE-SECRET-KEY-1COREDEBUGSECRET214"
		agentToken     = "drey_ag_core_debug_secret_214"
		ephemeralToken = "drey_ep_core_debug_secret_214"
		gitPAT         = "ghp_1234567890abcdefghijklmnop214"
		urlSecret      = "https://user:urlpass214@example.com/org/repo.git"
	)
	t.Setenv("RESTIC_REST_PASSWORD", restPassword)
	t.Setenv("SOPS_AGE_KEY", ageKey)
	t.Setenv("DREY_AGENT_TOKEN", agentToken)

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	runner := NewRunner(RunnerConfig{
		ResticPath: os.Args[0],
		PrefixArgs: []string{"-test.run=TestResticHelperProcess", "--"},
		Env:        []string{fakeResticEnv + "=1"},
		Logger:     logger,
	})
	repo := Repository{
		Location: "fake://snapshots-ok",
		Password: fakeResticPassword,
		Env:      []string{"SOPS_AGE_KEY=" + ageKey, "DREY_AGENT_TOKEN=" + agentToken},
	}
	_, err := runner.Snapshots(context.Background(), repo, SnapshotsOptions{
		RunID: "run-debug-logs",
		Tags:  []string{agentToken, ephemeralToken, gitPAT, urlSecret},
		Paths: []string{urlSecret},
	})
	if err != nil {
		t.Fatalf("Snapshots() error = %v", err)
	}

	all := logs.String()
	for _, secret := range []string{
		fakeResticPassword, restPassword, ageKey, agentToken, ephemeralToken, gitPAT, "urlpass214",
	} {
		if strings.Contains(all, secret) {
			t.Fatalf("DEBUG exec logs leaked %q:\n%s", secret, all)
		}
	}
	wantCWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd() error = %v", err)
	}
	lines := strings.Split(strings.TrimSpace(all), "\n")
	var sawStart, sawDone bool
	for _, line := range lines {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("invalid JSON log line %q: %v", line, err)
		}
		switch entry["msg"] {
		case "exec.start":
			sawStart = true
			if entry["bin"] != os.Args[0] {
				t.Fatalf("exec.start bin = %v, want %s", entry["bin"], os.Args[0])
			}
			if entry["dir"] != wantCWD {
				t.Fatalf("exec.start dir = %v, want %q", entry["dir"], wantCWD)
			}
			args, ok := entry["args"].([]any)
			if !ok || len(args) == 0 {
				t.Fatalf("exec.start args = %v", entry["args"])
			}
			joined := ""
			for _, item := range args {
				if text, ok := item.(string); ok {
					joined += text + " "
				}
			}
			if !strings.Contains(joined, "snapshots") || !strings.Contains(joined, "https://***@example.com/org/repo.git") {
				t.Fatalf("exec.start args missing sanitized snapshot/URL: %s", joined)
			}
		case "exec.done":
			sawDone = true
			if entry["bin"] != os.Args[0] {
				t.Fatalf("exec.done bin = %v, want %s", entry["bin"], os.Args[0])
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
		t.Fatalf("DEBUG logs missing exec.start/exec.done:\n%s", all)
	}

	// INFO logger must not emit exec tracing.
	logs.Reset()
	infoRunner := NewRunner(RunnerConfig{
		ResticPath: os.Args[0],
		PrefixArgs: []string{"-test.run=TestResticHelperProcess", "--"},
		Env:        []string{fakeResticEnv + "=1"},
		Logger:     slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo})),
	})
	if _, err := infoRunner.Snapshots(context.Background(), repo, SnapshotsOptions{RunID: "run-info"}); err != nil {
		t.Fatalf("Snapshots(INFO) error = %v", err)
	}
	if strings.Contains(logs.String(), "exec.start") || strings.Contains(logs.String(), "exec.done") {
		t.Fatalf("INFO logger emitted exec logs:\n%s", logs.String())
	}
}
