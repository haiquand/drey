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
	var sawClone, sawReset bool
	for _, line := range strings.Split(strings.TrimSpace(all), "\n") {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("invalid JSON log line %q: %v", line, err)
		}
		switch entry["msg"] {
		case "git.clone":
			sawClone = true
			if entry["branch"] != "main" {
				t.Fatalf("git.clone branch = %v, want main", entry["branch"])
			}
			if _, ok := entry["duration_ms"]; !ok {
				t.Fatalf("git.clone missing duration_ms: %v", entry)
			}
			if entry["ok"] != true {
				t.Fatalf("git.clone ok = %v, want true", entry["ok"])
			}
		case "git.reset":
			sawReset = true
			if _, ok := entry["duration_ms"]; !ok {
				t.Fatalf("git.reset missing duration_ms: %v", entry)
			}
			if entry["ok"] != true {
				t.Fatalf("git.reset ok = %v, want true", entry["ok"])
			}
		}
	}
	if !sawClone || !sawReset {
		t.Fatalf("sync default puller did not emit git.clone/git.reset logs:\n%s", all)
	}
}

func TestEngineSopsOptionsInheritLogger(t *testing.T) {
	t.Setenv("SOPS_AGE_KEY", "AGE-SECRET-KEY-1SYNCOPTIONS214")
	logger := slog.New(slog.NewJSONHandler(&bytes.Buffer{}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	engine := &Engine{
		logger:      logger,
		sopsOptions: sops.Options{},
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
