package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"log/slog"
)

func TestRunLogsRedactedStartupLifecycle(t *testing.T) {
	const secretToken = "drey_ag_startup_secret_token"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	env := map[string]string{
		"DREY_SERVER_URL":  "https://drey.example.invalid",
		"DREY_AGENT_TOKEN": secretToken,
		"RESTIC_BIN":       "restic",
	}
	var stdout, stderr bytes.Buffer
	err := run(ctx, nil, func(key string) string { return env[key] }, &stdout, &stderr)
	if err != nil {
		t.Fatalf("run() error = %v", err)
	}
	logs := stderr.String()
	if !strings.Contains(logs, `msg="drey-agent starting"`) {
		t.Fatalf("startup INFO log missing: %s", logs)
	}
	if strings.Contains(logs, secretToken) || strings.Contains(logs, "drey_ag_") {
		t.Fatalf("startup logs leaked token: %s", logs)
	}
	if strings.Contains(logs, "secret/path") {
		t.Fatalf("startup logs leaked unexpected path: %s", logs)
	}
}

func TestAgentJSONLifecycleLogsRedacted(t *testing.T) {
	const token = "drey_ag_json_secret_token"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	serverURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name        string
		level       slog.Level
		wantBackoff bool
	}{
		{name: "info omits reconnect backoff", level: slog.LevelInfo, wantBackoff: false},
		{name: "debug includes reconnect backoff", level: slog.LevelDebug, wantBackoff: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs lockedBuffer
			logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: tc.level}))
			opts := defaultAgentOptions()
			opts.DialTimeout = 500 * time.Millisecond
			opts.HelloTimeout = 500 * time.Millisecond
			opts.WriteTimeout = 500 * time.Millisecond
			opts.GracefulTimeout = 500 * time.Millisecond
			opts.CloseTimeout = 500 * time.Millisecond
			opts.AuthBackoffBase = time.Hour
			opts.AuthBackoffCap = time.Hour
			client := newAgentClient(config{
				ServerURL:  serverURL,
				Token:      token,
				ResticPath: "restic",
			}, logger, opts)
			defer client.Close()
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- client.run(ctx) }()
			waitFor := `"msg":"agent authentication failed"`
			if tc.wantBackoff {
				waitFor = `"msg":"agent reconnect backoff"`
			}
			deadline := time.Now().Add(3 * time.Second)
			for !strings.Contains(logs.String(), waitFor) && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("client.run() error = %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("client.run() did not stop after cancel")
			}
			lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
			foundAuthFailed := false
			foundBackoff := false
			for _, line := range lines {
				if strings.TrimSpace(line) == "" {
					continue
				}
				var entry map[string]any
				if err := json.Unmarshal([]byte(line), &entry); err != nil {
					t.Fatalf("log line is not valid JSON: %q: %v", line, err)
				}
				if entry["msg"] == "agent authentication failed" {
					foundAuthFailed = true
				}
				if entry["msg"] == "agent reconnect backoff" {
					foundBackoff = true
				}
			}
			if !foundAuthFailed {
				t.Fatalf("JSON logs missing auth failure lifecycle line:\n%s", logs.String())
			}
			if foundBackoff != tc.wantBackoff {
				t.Fatalf("foundBackoff = %v, want %v:\n%s", foundBackoff, tc.wantBackoff, logs.String())
			}
			all := logs.String()
			if strings.Contains(all, token) || strings.Contains(all, "drey_ag_") {
				t.Fatalf("JSON logs leaked token:\n%s", all)
			}
		})
	}
}
