package sync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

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

func TestEngineLogsExactlyOneRedactedErrorAcrossAllFailurePaths(t *testing.T) {
	countErrors := func(t *testing.T, raw string) []map[string]any {
		t.Helper()
		var out []map[string]any
		for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var entry map[string]any
			if err := json.Unmarshal([]byte(line), &entry); err != nil {
				t.Fatalf("invalid JSON log line %q: %v", line, err)
			}
			if entry["level"] == "ERROR" {
				out = append(out, entry)
			}
		}
		return out
	}

	t.Run("plan loadSync error logs once", func(t *testing.T) {
		env := newSyncEnv(t)
		var logs bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
		engine := env.newEngine(WithLogger(logger))
		if _, err := engine.PlanWithRequest(env.ctx, PlanRequest{SyncID: "missing-sync-id", Trigger: store.AuditTriggerPoll}); err == nil {
			t.Fatal("expected error for missing sync")
		}
		errs := countErrors(t, logs.String())
		if len(errs) != 1 || errs[0]["msg"] != "gitops plan failed" {
			t.Fatalf("error logs = %+v, want exactly 1 gitops plan failed", errs)
		}
	})

	t.Run("apply commit mismatch logs once", func(t *testing.T) {
		env := newSyncEnv(t)
		env.gitRepo.commit(t, map[string]string{"bundle.yaml": "version: 1\n"})
		cfg := env.createSync("mismatch-log", nil)
		var logs bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
		engine := env.newEngine(WithLogger(logger))
		if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: "deadbeef", Trigger: store.AuditTriggerPoll}); err == nil {
			t.Fatal("expected commit mismatch error")
		}
		errs := countErrors(t, logs.String())
		if len(errs) != 1 || errs[0]["msg"] != "gitops apply failed" {
			t.Fatalf("error logs = %+v, want exactly 1 gitops apply failed", errs)
		}
	})

	t.Run("apply validation failure logs once without leaking secret", func(t *testing.T) {
		const secret = "ghp_super_secret_token_apply_err_247"
		env := newSyncEnv(t)
		env.gitRepo.commit(t, map[string]string{"bundle.yaml": "version: 1\ninvalid_key: " + secret + "\n"})
		cfg := env.createSync("secret-err-log", func(p *store.CreateGitSyncParams) {
			p.AuthType = store.GitSyncAuthToken
			p.AuthSecret = []byte(secret)
		})
		var logs bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
		engine := env.newEngine(WithLogger(logger))
		if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, Trigger: store.AuditTriggerPoll}); err == nil {
			t.Fatal("expected validation error")
		}
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("logs leaked secret:\n%s", logs.String())
		}
		errs := countErrors(t, logs.String())
		if len(errs) != 1 || errs[0]["msg"] != "gitops apply failed" {
			t.Fatalf("error logs = %+v, want exactly 1 gitops apply failed", errs)
		}
	})

	t.Run("apply loadSync error logs once", func(t *testing.T) {
		env := newSyncEnv(t)
		var logs bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
		engine := env.newEngine(WithLogger(logger))
		if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: "missing-apply-sync", Trigger: store.AuditTriggerPoll}); err == nil {
			t.Fatal("expected error for missing sync")
		}
		errs := countErrors(t, logs.String())
		if len(errs) != 1 || errs[0]["msg"] != "gitops apply failed" {
			t.Fatalf("error logs = %+v, want exactly 1 gitops apply failed", errs)
		}
	})

	t.Run("concurrent apply returning ErrApplyInProgress logs zero errors", func(t *testing.T) {
		env := newSyncEnv(t)
		env.gitRepo.commit(t, map[string]string{"bundle.yaml": "version: 1\n"})
		cfg := env.createSync("busy-apply-log", nil)
		var logs bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		engine := env.newEngine(WithLogger(logger))
		if err := engine.beginApply(cfg.ID, false); err != nil {
			t.Fatalf("beginApply() error = %v", err)
		}
		defer engine.endApply(cfg.ID)

		_, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, Trigger: store.AuditTriggerWebhook})
		if !errors.Is(err, ErrApplyInProgress) {
			t.Fatalf("Apply() error = %v, want ErrApplyInProgress", err)
		}
		if errs := countErrors(t, logs.String()); len(errs) != 0 {
			t.Fatalf("error logs = %+v, want 0 errors for ErrApplyInProgress", errs)
		}
	})

	t.Run("canceled and deadline exceeded plan/apply downgrade to DEBUG", func(t *testing.T) {
		env := newSyncEnv(t)
		env.gitRepo.commit(t, map[string]string{"bundle.yaml": "version: 1\n"})
		cfg := env.createSync("canceled-log", nil)

		for _, tc := range []struct {
			name string
			ctx  func() (context.Context, context.CancelFunc)
		}{
			{"canceled", func() (context.Context, context.CancelFunc) {
				c, cancel := context.WithCancel(env.ctx)
				cancel()
				return c, cancel
			}},
			{"deadline_exceeded", func() (context.Context, context.CancelFunc) {
				return context.WithDeadline(env.ctx, time.Now().Add(-time.Second))
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var logs bytes.Buffer
				logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
				engine := env.newEngine(WithLogger(logger))
				c, cancel := tc.ctx()
				defer cancel()

				if _, err := engine.PlanWithRequest(c, PlanRequest{SyncID: cfg.ID, Trigger: store.AuditTriggerPoll}); err == nil {
					t.Fatalf("PlanWithRequest(%s) expected error", tc.name)
				}
				if _, err := engine.Apply(c, ApplyRequest{SyncID: cfg.ID, Trigger: store.AuditTriggerPoll}); err == nil {
					t.Fatalf("Apply(%s) expected error", tc.name)
				}
				if errs := countErrors(t, logs.String()); len(errs) != 0 {
					t.Fatalf("expected zero ERROR logs for %s, got %+v", tc.name, errs)
				}
				if !strings.Contains(logs.String(), `"level":"DEBUG"`) {
					t.Fatalf("expected DEBUG log for %s, got:\n%s", tc.name, logs.String())
				}
			})
		}
	})
}
