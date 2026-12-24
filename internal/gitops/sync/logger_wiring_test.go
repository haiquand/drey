package sync

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/gitops/sops"
	"github.com/haiquand/drey/internal/store"
)

func TestEngineWithLoggerInjectsSanitizedExecLogs(t *testing.T) {
	const (
		pat        = "ghp_1234567890abcdefghijklmnopsync"
		agentToken = "drey_ag_sync_debug_secret_214"
		restPass   = "sync-restic-secret-password-214"
		ageKey     = "AGE-SECRET-KEY-1SYNCDEBUGSECRET214"
	)
	t.Setenv("DREY_AGENT_TOKEN", agentToken)
	t.Setenv("RESTIC_PASSWORD", restPass)

	env := newSyncEnv(t)
	params := defaultFullBundle(t)
	env.gitRepo.commit(t, map[string]string{"bundle.yaml": renderFullBundle(params)})
	cfg := env.createSync("logged-sync", func(p *store.CreateGitSyncParams) {
		p.AuthType = store.GitSyncAuthToken
		p.AuthSecret = []byte(pat)
	})

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	engine := env.newEngine(WithLogger(logger))
	if _, err := engine.Plan(env.ctx, cfg.ID); err != nil {
		t.Fatalf("Plan() error = %v", err)
	}

	all := logs.String()
	for _, secret := range []string{pat, agentToken, restPass, ageKey, params.repoPassword, params.hookSecret} {
		if strings.Contains(all, secret) {
			t.Fatalf("sync DEBUG exec logs leaked %q:\n%s", secret, all)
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
			if entry["bin"] == "git" {
				sawStart = true
			}
		case "exec.done":
			if entry["bin"] == "git" {
				sawDone = true
				if _, ok := entry["duration_ms"]; !ok {
					t.Fatalf("exec.done missing duration_ms: %v", entry)
				}
				if _, ok := entry["exit_code"]; !ok {
					t.Fatalf("exec.done missing exit_code: %v", entry)
				}
			}
		}
	}
	if !sawStart || !sawDone {
		t.Fatalf("sync default puller did not emit git exec logs:\n%s", all)
	}
}

func TestEngineSopsOptionsInheritLogger(t *testing.T) {
	t.Setenv("SOPS_AGE_KEY", "AGE-SECRET-KEY-1SYNCOPTIONS214")
	logger := slog.New(slog.NewJSONHandler(&bytes.Buffer{}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	engine := &Engine{
		logger:      logger,
		sopsOptions: sops.Options{SopsBinary: "sops"},
	}
	opts, hasKey, err := engine.sopsOptionsForPlan(t.Context(), nil)
	if err != nil {
		t.Fatalf("sopsOptionsForPlan() error = %v", err)
	}
	if !hasKey {
		t.Fatal("sopsOptionsForPlan() hasKey = false, want true")
	}
	if opts.Logger != logger {
		t.Fatal("sops options did not inherit engine logger")
	}

	explicitLogger := slog.New(slog.NewJSONHandler(&bytes.Buffer{}, &slog.HandlerOptions{Level: slog.LevelInfo}))
	engine.sopsOptions.Logger = explicitLogger
	opts, _, err = engine.sopsOptionsForPlan(t.Context(), nil)
	if err != nil {
		t.Fatalf("sopsOptionsForPlan(explicit) error = %v", err)
	}
	if opts.Logger != explicitLogger {
		t.Fatal("explicit sops logger was overwritten")
	}
}
