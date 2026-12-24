package sync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/core/declarative"
	"github.com/haiquand/drey/internal/gitops/git"
	"github.com/haiquand/drey/internal/gitops/sops"
	"github.com/haiquand/drey/internal/store"
)

func TestPlanDescriptionAndAggregatedYAMLStaySecretFree(t *testing.T) {
	t.Parallel()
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
		!strings.Contains(plan.AggregatedYAML, "https://hooks.example.com") ||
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
	t.Parallel()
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

func TestAggregatedYAMLAndLastPlanSanitizeInlineHTTPURLs(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	const (
		hookToken = "inline-hook-path-token-2026"
		stepToken = "inline-step-path-token-2026"
	)
	bundle := fmt.Sprintf(`version: 1
jobs:
  - name: inline-url-job
    hooks:
      on_success:
        - name: inline-alert
          http:
            url: "https://hooks.example.com/secret-path/%s?key=%s"
            method: POST
            body_template: '{"ok":true}'
    steps:
      - id: notify
        http:
          url: "https://hooks.example.com/secret-step/%s?key=%s"
          method: PUT
          body_template: "done"
`, hookToken, hookToken, stepToken, stepToken)
	env.gitRepo.commit(t, map[string]string{"bundle.yaml": bundle})
	cfg := env.createSync("prod", nil)
	engine := env.newEngine()
	plan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	rawPlan, _ := json.Marshal(plan)
	stored, err := env.st.GetGitSyncByID(env.ctx, cfg.ID)
	if err != nil {
		t.Fatal(err)
	}
	haystack := plan.AggregatedYAML + "\n" + string(rawPlan) + "\n" + string(stored.LastPlan)
	for _, forbidden := range []string{hookToken, stepToken, "/secret-path/", "/secret-step/", "?key="} {
		if strings.Contains(haystack, forbidden) {
			t.Fatalf("plan/aggregated YAML/last_plan leaked inline URL content %q:\n%s", forbidden, haystack)
		}
	}
	if !strings.Contains(plan.AggregatedYAML, "https://hooks.example.com") ||
		!strings.Contains(plan.AggregatedYAML, "inline-alert") ||
		!strings.Contains(plan.AggregatedYAML, "method: PUT") {
		t.Fatalf("aggregated_yaml lost readable non-secret fields:\n%s", plan.AggregatedYAML)
	}
}

type scriptedBlockingPuller struct {
	base      Puller
	mu        sync.Mutex
	calls     int
	blockCall int
	entered   chan struct{}
	release   chan struct{}
}

func (p *scriptedBlockingPuller) Sync(ctx context.Context, req git.PullRequest) (git.PullResult, error) {
	p.mu.Lock()
	p.calls++
	call := p.calls
	p.mu.Unlock()
	if p.blockCall > 0 && call == p.blockCall {
		close(p.entered)
		select {
		case <-p.release:
		case <-ctx.Done():
			return git.PullResult{}, ctx.Err()
		}
	}
	return p.base.Sync(ctx, req)
}

func TestPlanDoesNotMarkApplyingOrQueueWebhooks(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	params := defaultFullBundle(t)
	env.gitRepo.commit(t, map[string]string{"bundle.yaml": renderFullBundle(params)})
	cfg := env.createSync("prod", nil)
	puller := &scriptedBlockingPuller{
		base:      git.NewPuller(env.dataDir),
		blockCall: 1,
		entered:   make(chan struct{}),
		release:   make(chan struct{}),
	}
	engine := env.newEngine(WithPuller(puller))
	t.Cleanup(func() { _ = engine.Close() })
	done := make(chan error, 1)
	go func() {
		_, err := engine.PlanWithRequest(env.ctx, PlanRequest{SyncID: cfg.ID, Trigger: store.AuditTriggerManual, Actor: "admin"})
		done <- err
	}()
	select {
	case <-puller.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("plan did not reach puller")
	}
	if applying, commit := engine.Applying(cfg.ID); applying || commit != "" {
		t.Fatalf("Applying() during plan = %v %q, want false/empty", applying, commit)
	}
	if queued, _ := engine.TryQueueWebhook(cfg.ID); queued {
		t.Fatal("TryQueueWebhook returned true during regular plan (no apply)")
	}
	close(puller.release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("PlanWithRequest() error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("plan did not finish")
	}
}

func TestQueuedRefreshCoalescesRacingWebhookAndConcurrentPlan(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	params := defaultFullBundle(t)
	env.gitRepo.commit(t, map[string]string{"bundle.yaml": renderFullBundle(params)})
	cfg := env.createSync("prod", func(p *store.CreateGitSyncParams) { p.AutoApply = true })
	enteredInit := make(chan struct{})
	releaseInit := make(chan struct{})
	var initOnce sync.Once
	puller := &scriptedBlockingPuller{
		base:      git.NewPuller(env.dataDir),
		blockCall: 2, // initial Apply pull is 1; queued refresh Plan pull is 2
		entered:   make(chan struct{}),
		release:   make(chan struct{}),
	}
	engine := env.newEngine(
		WithPuller(puller),
		WithRepoInitializer(func(ctx context.Context, repo core.Repository) error {
			initOnce.Do(func() { close(enteredInit) })
			select {
			case <-releaseInit:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}),
	)
	t.Cleanup(func() { _ = engine.Close() })
	applyDone := make(chan error, 1)
	go func() {
		_, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, Trigger: store.AuditTriggerManual})
		applyDone <- err
	}()
	select {
	case <-enteredInit:
	case <-time.After(3 * time.Second):
		t.Fatal("initial apply did not reach initializer")
	}
	if queued, count := engine.TryQueueWebhook(cfg.ID); !queued || count != 1 {
		t.Fatalf("TryQueueWebhook() while applying = %v %d, want true 1", queued, count)
	}
	close(releaseInit)
	select {
	case err := <-applyDone:
		if err != nil {
			t.Fatalf("initial Apply() error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("initial apply did not finish")
	}
	select {
	case <-puller.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("queued webhook refresh plan did not reach puller")
	}
	// A racing webhook while the handoff refresh is running is accepted as
	// queued and coalesced into this same refresh (no 202/409 race).
	if queued, count := engine.TryQueueWebhook(cfg.ID); !queued || count != 1 {
		t.Fatalf("racing webhook TryQueueWebhook() = %v %d, want true 1", queued, count)
	}
	// A concurrent regular plan must not drop the queued refresh.
	normalPlanDone := make(chan error, 1)
	go func() {
		_, err := engine.PlanWithRequest(env.ctx, PlanRequest{SyncID: cfg.ID, Trigger: store.AuditTriggerManual, Actor: "admin"})
		normalPlanDone <- err
	}()
	close(puller.release)
	select {
	case err := <-normalPlanDone:
		if err != nil {
			t.Fatalf("concurrent PlanWithRequest() error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("concurrent regular plan did not finish")
	}
	deadline := time.Now().Add(5 * time.Second)
	var webhookPlans, webhookApplies int
	for {
		audits, err := env.st.ListAudits(env.ctx, store.AuditFilter{Limit: 200})
		if err != nil {
			t.Fatal(err)
		}
		webhookPlans, webhookApplies = 0, 0
		for _, audit := range audits {
			if audit.ResourceID != cfg.ID || audit.Trigger != store.AuditTriggerWebhook || audit.Actor != "webhook:queued" {
				continue
			}
			switch audit.Action {
			case "sync.plan":
				webhookPlans++
			case "sync.apply":
				webhookApplies++
			}
		}
		if webhookPlans >= 1 && webhookApplies >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("queued refresh did not complete: plans=%d applies=%d", webhookPlans, webhookApplies)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if webhookPlans != 1 {
		t.Fatalf("queued webhook plans = %d, want exactly 1", webhookPlans)
	}
	if webhookApplies != 1 {
		t.Fatalf("queued webhook auto-applies = %d, want exactly 1", webhookApplies)
	}
}

func TestQueuedRefreshWorkerStopsOnEngineClose(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	params := defaultFullBundle(t)
	env.gitRepo.commit(t, map[string]string{"bundle.yaml": renderFullBundle(params)})
	cfg := env.createSync("prod", nil)
	enteredInit := make(chan struct{})
	releaseInit := make(chan struct{})
	var initOnce sync.Once
	puller := &scriptedBlockingPuller{
		base:      git.NewPuller(env.dataDir),
		blockCall: 2,
		entered:   make(chan struct{}),
		release:   make(chan struct{}),
	}
	engine := env.newEngine(
		WithPuller(puller),
		WithRepoInitializer(func(ctx context.Context, repo core.Repository) error {
			initOnce.Do(func() { close(enteredInit) })
			select {
			case <-releaseInit:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}),
	)
	applyDone := make(chan error, 1)
	go func() {
		_, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, Trigger: store.AuditTriggerManual})
		applyDone <- err
	}()
	select {
	case <-enteredInit:
	case <-time.After(3 * time.Second):
		t.Fatal("apply did not reach initializer")
	}
	if queued, _ := engine.TryQueueWebhook(cfg.ID); !queued {
		t.Fatal("webhook was not queued during apply")
	}
	close(releaseInit)
	select {
	case err := <-applyDone:
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("apply did not finish")
	}
	select {
	case <-puller.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("queued refresh worker did not start")
	}
	closed := make(chan struct{})
	go func() {
		_ = engine.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("Engine.Close() did not cancel the blocked queued refresh worker")
	}
	if applying, _ := engine.Applying(cfg.ID); applying {
		t.Fatal("applying remained true after Close")
	}
}

func TestPlanSanitizesDeclarativeHookURLTokens(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	const token = "declarative-hook-url-token-2026"
	bundle := fmt.Sprintf(`version: 1
hooks:
  - name: declarative-alert
    enabled: true
    http:
      url: "https://hooks.example.com/secret-path/%s?key=%s"
      method: POST
      secret: "declarative-hook-secret"
`, token, token)
	env.gitRepo.commit(t, map[string]string{"bundle.yaml": bundle})
	cfg := env.createSync("prod", nil)
	engine := env.newEngine()
	t.Cleanup(func() { _ = engine.Close() })
	plan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	rawPlan, _ := json.Marshal(plan)
	stored, err := env.st.GetGitSyncByID(env.ctx, cfg.ID)
	if err != nil {
		t.Fatal(err)
	}
	haystack := string(rawPlan) + "\n" + string(stored.LastPlan) + "\n" + plan.AggregatedYAML
	for _, forbidden := range []string{token, "/secret-path/", "?key="} {
		if strings.Contains(haystack, forbidden) {
			t.Fatalf("declarative hook plan leaked URL content %q:\n%s", forbidden, haystack)
		}
	}
	hookItem := findPlanItem(t, plan, string(declarative.EntityHooks), "declarative-alert")
	var urlField, methodField *FieldDiff
	for i := range hookItem.Fields {
		switch hookItem.Fields[i].Field {
		case "http.url":
			urlField = &hookItem.Fields[i]
		case "http.method":
			methodField = &hookItem.Fields[i]
		}
	}
	if urlField == nil || urlField.Secret || urlField.New != "https://hooks.example.com" {
		t.Fatalf("hook http.url field = %+v, want sanitized host-level value", urlField)
	}
	if methodField == nil || methodField.New != "POST" {
		t.Fatalf("hook http.method field = %+v, want readable POST", methodField)
	}
	if strings.Contains(string(rawPlan), "declarative-hook-secret") {
		t.Fatal("plan JSON leaked declarative hook secret")
	}
}

type afterPullBlockingPuller struct {
	base      Puller
	mu        sync.Mutex
	calls     int
	blockCall int
	entered   chan struct{}
	release   chan struct{}
}

func (p *afterPullBlockingPuller) Sync(ctx context.Context, req git.PullRequest) (git.PullResult, error) {
	result, err := p.base.Sync(ctx, req)
	p.mu.Lock()
	p.calls++
	call := p.calls
	p.mu.Unlock()
	if p.blockCall > 0 && call == p.blockCall {
		close(p.entered)
		select {
		case <-p.release:
		case <-ctx.Done():
			return git.PullResult{}, ctx.Err()
		}
	}
	return result, err
}

func TestQueuedWebhookAfterRefreshPullTriggersFollowUpRefresh(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	params := defaultFullBundle(t)
	commit1 := env.gitRepo.commit(t, map[string]string{"bundle.yaml": renderFullBundle(params)})
	cfg := env.createSync("prod", func(p *store.CreateGitSyncParams) { p.AutoApply = false })
	puller := &afterPullBlockingPuller{
		base:      git.NewPuller(env.dataDir),
		blockCall: 1,
		entered:   make(chan struct{}),
		release:   make(chan struct{}),
	}
	engine := env.newEngine(WithPuller(puller))
	t.Cleanup(func() { _ = engine.Close() })
	if count := engine.QueueWebhook(cfg.ID); count != 1 {
		t.Fatalf("QueueWebhook() = %d, want 1", count)
	}
	select {
	case <-puller.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("refresh worker did not reach pull")
	}
	// New commit arrives after the refresh's pull completed.
	changed := params
	changed.backupTags = []string{"daily", "newer-commit"}
	commit2 := env.gitRepo.commit(t, map[string]string{"bundle.yaml": renderFullBundle(changed)})
	if queued, _ := engine.TryQueueWebhook(cfg.ID); !queued {
		t.Fatal("webhook arriving while refreshRunning was not accepted as queued")
	}
	close(puller.release)
	deadline := time.Now().Add(5 * time.Second)
	var webhookPlans, webhookApplies int
	for {
		audits, err := env.st.ListAudits(env.ctx, store.AuditFilter{Limit: 200})
		if err != nil {
			t.Fatal(err)
		}
		webhookPlans, webhookApplies = 0, 0
		for _, audit := range audits {
			if audit.ResourceID != cfg.ID || audit.Trigger != store.AuditTriggerWebhook || audit.Actor != "webhook:queued" {
				continue
			}
			switch audit.Action {
			case "sync.plan":
				webhookPlans++
			case "sync.apply":
				webhookApplies++
			}
		}
		stored, _ := env.st.GetGitSyncByID(env.ctx, cfg.ID)
		if webhookPlans >= 2 && stored != nil && stored.LastCommitSHA == commit2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("follow-up refresh did not run: plans=%d applies=%d last_commit_matches=%v",
				webhookPlans, webhookApplies, stored != nil && stored.LastCommitSHA == commit2)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if webhookPlans != 2 {
		t.Fatalf("webhook refresh plans = %d, want 2 (initial + follow-up after post-pull webhook)", webhookPlans)
	}
	if webhookApplies != 0 {
		t.Fatalf("auto_apply=false sync ran %d webhook applies, want 0", webhookApplies)
	}
	stored, err := env.st.GetGitSyncByID(env.ctx, cfg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.LastCommitSHA != commit2 || stored.LastCommitSHA == commit1 {
		t.Fatalf("last commit = %q, want newer commit2 %q", stored.LastCommitSHA, commit2)
	}
}

func TestQueuedWebhookAfterRefreshPullTriggersFollowUpApply(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	params := defaultFullBundle(t)
	env.gitRepo.commit(t, map[string]string{"bundle.yaml": renderFullBundle(params)})
	cfg := env.createSync("prod", func(p *store.CreateGitSyncParams) { p.AutoApply = true })
	puller := &afterPullBlockingPuller{
		base:      git.NewPuller(env.dataDir),
		blockCall: 1,
		entered:   make(chan struct{}),
		release:   make(chan struct{}),
	}
	engine := env.newEngine(WithPuller(puller))
	t.Cleanup(func() { _ = engine.Close() })
	if count := engine.QueueWebhook(cfg.ID); count != 1 {
		t.Fatalf("QueueWebhook() = %d, want 1", count)
	}
	select {
	case <-puller.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("refresh worker did not reach pull")
	}
	changed := params
	changed.backupTags = []string{"daily", "newer-apply-commit"}
	commit2 := env.gitRepo.commit(t, map[string]string{"bundle.yaml": renderFullBundle(changed)})
	if queued, _ := engine.TryQueueWebhook(cfg.ID); !queued {
		t.Fatal("webhook arriving while refreshRunning was not accepted as queued")
	}
	close(puller.release)
	// Apply persists the succeeded sync state before writing the sync.apply
	// audit row, so under load the state can be visible before the audit is.
	// Wait for both convergence and the matching audit in a single deadline
	// loop instead of asserting on a one-shot ListAudits after state settles.
	deadline := time.Now().Add(5 * time.Second)
	var stored *store.GitSync
	appliedNewer := false
	for {
		var err error
		stored, err = env.st.GetGitSyncByID(env.ctx, cfg.ID)
		if err != nil {
			t.Fatal(err)
		}
		audits, err := env.st.ListAudits(env.ctx, store.AuditFilter{Limit: 200})
		if err != nil {
			t.Fatal(err)
		}
		appliedNewer = false
		for _, audit := range audits {
			if audit.ResourceID == cfg.ID && audit.Action == "sync.apply" &&
				audit.Trigger == store.AuditTriggerWebhook && audit.Actor == "webhook:queued" &&
				audit.Status == store.AuditStatusSucceeded &&
				audit.Detail["commit_sha"] == commit2 {
				appliedNewer = true
				break
			}
		}
		if stored.LastCommitSHA == commit2 && stored.LastStatus == store.GitSyncStatusSucceeded && appliedNewer {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("follow-up apply did not converge with webhook auto-apply audit for newer commit %s: last_commit=%q status=%q audit_found=%v",
				commit2, stored.LastCommitSHA, stored.LastStatus, appliedNewer)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
