package sync

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/gitops/sops"
	"github.com/haiquand/drey/internal/store"
)

func TestPlanDescriptionAndAggregatedYAMLStaySecretFree(t *testing.T) {
	env := newSyncEnv(t)
	params := defaultFullBundle(t)
	bundle := strings.Replace(renderFullBundle(params), "version: 1\n", "version: 1\ndescription: Production stack overview\n", 1)
	env.gitRepo.commit(t, map[string]string{"bundle.yaml": bundle})
	cfg := env.createSync("prod", nil)
	engine := env.newEngine()
	plan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	if plan.Description != "Production stack overview" {
		t.Fatalf("plan.Description = %q", plan.Description)
	}
	if !strings.Contains(plan.AggregatedYAML, "description: Production stack overview") ||
		!strings.Contains(plan.AggregatedYAML, params.repoLocation) ||
		!strings.Contains(plan.AggregatedYAML, params.hookURL) ||
		!strings.Contains(plan.AggregatedYAML, "***") {
		t.Fatalf("aggregated_yaml missing readable metadata or mask:\n%s", plan.AggregatedYAML)
	}
	rawPlan, _ := json.Marshal(plan)
	stored, err := env.st.GetGitSyncByID(env.ctx, cfg.ID)
	if err != nil {
		t.Fatal(err)
	}
	haystack := string(rawPlan) + "\n" + string(stored.LastPlan)
	for _, secret := range []string{params.repoPassword, params.hookSecret} {
		if strings.Contains(haystack, secret) {
			t.Fatalf("plan/last_plan leaked secret %q:\n%s", secret, haystack)
		}
	}
	// Applying preserves description in the persisted plan / sync state.
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, Trigger: store.AuditTriggerManual}); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	stored, _ = env.st.GetGitSyncByID(env.ctx, cfg.ID)
	var decoded SyncPlan
	if err := json.Unmarshal(stored.LastPlan, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Description != "Production stack overview" || decoded.AggregatedYAML == "" {
		t.Fatalf("stored last plan lost description/aggregated_yaml: %+v", decoded)
	}
}

func TestEngineUsesStoredSopsAgeKeyAndSafeMissingKeyError(t *testing.T) {
	// Ensure process env does not override the stored key.
	t.Setenv("SOPS_AGE_KEY", "")
	t.Setenv("SOPS_AGE_KEY_FILE", "")
	env := newSyncEnv(t)
	script := filepath.Join(t.TempDir(), "fake-sops.sh")
	keyOut := filepath.Join(t.TempDir(), "seen-key")
	plaintextPath := filepath.Join(t.TempDir(), "plain.yaml")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf '%s' \"$SOPS_AGE_KEY\" > \"$DREY_FAKE_KEY_OUT\"\ncat \"$DREY_FAKE_SOPS_OUTPUT\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DREY_FAKE_KEY_OUT", keyOut)
	t.Setenv("DREY_FAKE_SOPS_OUTPUT", plaintextPath)
	const storedKey = "AGE-SECRET-KEY-1-STOREDKEYFORTEST"
	const repoPassword = "sops-repo-password-2026"
	const hookSecret = "sops-hook-secret-2026"
	repoLocation := filepath.Join(t.TempDir(), "restic-repo")
	sourcePath := filepath.Join(t.TempDir(), "source")
	plaintext := "version: 1\nrepositories:\n  - name: main-repo\n    type: local\n    location: " + quoteYAML(repoLocation) +
		"\n    password: " + quoteYAML(repoPassword) + "\nsources:\n  - name: photos\n    paths:\n      - " + quoteYAML(sourcePath) +
		"\nhooks:\n  - name: alert\n    http:\n      url: https://hooks.example.com/notify\n      secret: " + quoteYAML(hookSecret) + "\n"
	if err := os.WriteFile(plaintextPath, []byte(plaintext), 0o640); err != nil {
		t.Fatal(err)
	}
	env.gitRepo.commit(t, map[string]string{"secret-bundle.yaml": "sops:\n  version: 3.8.1\n  age:\n    - recipient: age1test\n"})
	cfg := env.createSync("prod", nil)
	if _, err := env.st.SetSopsAgeKey(env.ctx, []byte(storedKey)); err != nil {
		t.Fatal(err)
	}
	engine := env.newEngine(WithSopsOptions(sops.Options{SopsBinary: script}))
	plan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan(with stored key) error = %v", err)
	}
	seen, err := os.ReadFile(keyOut)
	if err != nil || string(seen) != storedKey {
		t.Fatalf("sops child SOPS_AGE_KEY = %q, %v, want stored key", seen, err)
	}
	rawPlan, _ := json.Marshal(plan)
	for _, secret := range []string{repoPassword, hookSecret, storedKey} {
		if strings.Contains(string(rawPlan), secret) {
			t.Fatalf("plan leaked secret %q", secret)
		}
	}
	if err := env.st.DeleteSopsAgeKey(env.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Plan(env.ctx, cfg.ID); err == nil || !strings.Contains(err.Error(), "Settings → Credentials") {
		t.Fatalf("Plan(without key) error = %v, want safe Settings → Credentials error", err)
	}
}

func TestApplyLockRejectsConcurrentApplyAndQueuesWebhooks(t *testing.T) {
	env := newSyncEnv(t)
	params := defaultFullBundle(t)
	env.gitRepo.commit(t, map[string]string{"bundle.yaml": renderFullBundle(params)})
	cfg := env.createSync("prod", nil)
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	engine := env.newEngine(WithRepoInitializer(func(ctx context.Context, repo core.Repository) error {
		once.Do(func() { close(entered) })
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}))
	applyDone := make(chan error, 1)
	go func() {
		_, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, Trigger: store.AuditTriggerManual})
		applyDone <- err
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("apply did not reach repository initializer")
	}
	applying, commit := engine.Applying(cfg.ID)
	if !applying || commit == "" {
		t.Fatalf("Applying() = %v %q, want true with commit", applying, commit)
	}
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, Trigger: store.AuditTriggerManual}); !errors.Is(err, ErrApplyInProgress) {
		t.Fatalf("concurrent Apply error = %v, want ErrApplyInProgress", err)
	}
	if queued, count := engine.TryQueueWebhook(cfg.ID); !queued || count != 1 {
		t.Fatalf("first TryQueueWebhook() = %v %d, want true 1", queued, count)
	}
	if queued, count := engine.TryQueueWebhook(cfg.ID); !queued || count != 2 {
		t.Fatalf("second TryQueueWebhook() = %v %d, want true 2", queued, count)
	}
	if got := engine.QueuedWebhookCount(cfg.ID); got != 2 {
		t.Fatalf("QueuedWebhookCount() = %d, want 2", got)
	}
	close(release)
	select {
	case err := <-applyDone:
		if err != nil {
			t.Fatalf("first Apply() error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first apply did not finish")
	}
	// The queued webhooks coalesce into exactly one follow-up webhook plan.
	deadline := time.Now().Add(5 * time.Second)
	for {
		audits, err := env.st.ListAudits(env.ctx, store.AuditFilter{Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		webhookPlans := 0
		for _, audit := range audits {
			if audit.ResourceID == cfg.ID && audit.Action == "sync.plan" && audit.Trigger == store.AuditTriggerWebhook &&
				audit.Actor == "webhook:queued" {
				webhookPlans++
			}
		}
		if webhookPlans > 0 {
			if webhookPlans != 1 {
				t.Fatalf("coalesced queued webhook plans = %d, want 1", webhookPlans)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("queued webhook follow-up plan did not run")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
