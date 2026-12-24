package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	gitopssync "github.com/haiquand/drey/internal/gitops/sync"
	"github.com/haiquand/drey/internal/store"
)

func hmacSignature(body []byte, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func newWebhookTestSync(t *testing.T, env *testEnv, name, branch, secret string, autoApply, enabled bool) *store.GitSync {
	t.Helper()
	cfg, err := env.store.CreateGitSync(context.Background(), store.CreateGitSyncParams{
		Name: name, RepoURL: "https://example.com/infra.git", Branch: branch,
		WebhookSecret: []byte(secret), AutoApply: autoApply, Enabled: &enabled,
	})
	if err != nil {
		t.Fatalf("CreateGitSync(%q) error = %v", name, err)
	}
	return cfg
}

func webhookRequest(env *testEnv, provider, idOrName string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/hooks/"+provider+"/sync/"+idOrName, bytes.NewReader(body))
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	rec := httptest.NewRecorder()
	env.server.Router().ServeHTTP(rec, req)
	return rec
}

func TestWebhookAllProvidersValidAndInvalidSignatures(t *testing.T) {
	t.Parallel()
	const secret = "whsec_provider_test_secret_0123456789"
	body := []byte(`{"ref":"refs/heads/main","after":"abc123"}`)

	providers := []struct {
		name    string
		headers func() map[string]string
		bad     func() map[string]string
	}{
		{
			name: "github",
			headers: func() map[string]string {
				return map[string]string{
					"X-Hub-Signature-256": hmacSignature(body, secret),
					"X-GitHub-Delivery":   "gh-delivery-1",
				}
			},
			bad: func() map[string]string {
				return map[string]string{
					"X-Hub-Signature-256": hmacSignature(body, "wrong-secret"),
					"X-GitHub-Delivery":   "gh-delivery-bad",
				}
			},
		},
		{
			name: "gitea",
			headers: func() map[string]string {
				return map[string]string{
					"X-Hub-Signature-256": hmacSignature(body, secret),
					"X-Gitea-Delivery":    "gitea-delivery-1",
				}
			},
			bad: func() map[string]string {
				return map[string]string{
					"X-Hub-Signature-256": "sha256=" + strings.Repeat("0", 64),
					"X-Gitea-Delivery":    "gitea-delivery-bad",
				}
			},
		},
		{
			name: "gitlab",
			headers: func() map[string]string {
				return map[string]string{
					"X-Gitlab-Token":      secret,
					"X-Gitlab-Event-UUID": "gl-uuid-1",
				}
			},
			bad: func() map[string]string {
				return map[string]string{
					"X-Gitlab-Token":      "wrong-secret",
					"X-Gitlab-Event-UUID": "gl-uuid-bad",
				}
			},
		},
		{
			name: "generic",
			headers: func() map[string]string {
				return map[string]string{
					"X-Drey-Signature-256": hmacSignature(body, secret),
				}
			},
			bad: func() map[string]string {
				return map[string]string{
					"Authorization": "Bearer wrong-secret",
				}
			},
		},
	}

	for _, provider := range providers {
		t.Run(provider.name+"/valid triggers plan", func(t *testing.T) {
			env, engine, _, _ := newSyncAPIEnv(t)
			cfg := newWebhookTestSync(t, env, "prod", "main", secret, false, true)
			rec := webhookRequest(env, provider.name, cfg.ID, body, provider.headers())
			if rec.Code != http.StatusAccepted {
				t.Fatalf("webhook status = %d, want 202: %s", rec.Code, rec.Body.String())
			}
			plans, applies := engine.counts()
			if plans != 1 || applies != 0 {
				t.Fatalf("plans/applies = %d/%d, want 1/0", plans, applies)
			}
			req := engine.lastPlan()
			if req.SyncID != cfg.ID || req.Trigger != "webhook" || req.Actor != "webhook:"+provider.name {
				t.Fatalf("plan request = %+v", req)
			}
			var resp webhookResponse
			decodeBody(t, rec, &resp)
			if !resp.Triggered || resp.Plan == nil {
				t.Fatalf("webhook response = %+v", resp)
			}
		})

		t.Run(provider.name+"/invalid signature 401 zero side effects", func(t *testing.T) {
			env, engine, _, _ := newSyncAPIEnv(t)
			cfg := newWebhookTestSync(t, env, "prod", "main", secret, true, true)
			rec := webhookRequest(env, provider.name, cfg.ID, body, provider.bad())
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("invalid auth status = %d, want 401: %s", rec.Code, rec.Body.String())
			}
			plans, applies := engine.counts()
			if plans != 0 || applies != 0 {
				t.Fatalf("failed auth caused plans/applies %d/%d", plans, applies)
			}
			audits, err := env.store.ListAudits(context.Background(), store.AuditFilter{ResourceType: "git_sync", ResourceID: cfg.ID, Limit: 10})
			if err != nil || len(audits) != 0 {
				t.Fatalf("failed auth recorded audits = %+v, %v", audits, err)
			}
		})
	}

	// Generic bearer auth is accepted as an alternative to the signature header.
	t.Run("generic bearer auth", func(t *testing.T) {
		env, engine, _, _ := newSyncAPIEnv(t)
		cfg := newWebhookTestSync(t, env, "prod", "main", secret, false, true)
		rec := webhookRequest(env, "generic", cfg.Name, body, map[string]string{"Authorization": "Bearer " + secret})
		if rec.Code != http.StatusAccepted {
			t.Fatalf("generic bearer status = %d: %s", rec.Code, rec.Body.String())
		}
		if plans, _ := engine.counts(); plans != 1 {
			t.Fatalf("generic bearer plans = %d, want 1", plans)
		}
	})
}

func TestWebhookAuthFailureDoesNotPoisonDeliveryDedup(t *testing.T) {
	t.Parallel()
	const secret = "whsec_dedup_secret"
	env, engine, _, _ := newSyncAPIEnv(t)
	cfg := newWebhookTestSync(t, env, "prod", "main", secret, false, true)
	body := []byte(`{"ref":"refs/heads/main"}`)

	bad := webhookRequest(env, "github", cfg.ID, body, map[string]string{
		"X-Hub-Signature-256": hmacSignature(body, "wrong"),
		"X-GitHub-Delivery":   "delivery-1",
	})
	if bad.Code != http.StatusUnauthorized {
		t.Fatalf("bad signature status = %d, want 401", bad.Code)
	}
	good := webhookRequest(env, "github", cfg.ID, body, map[string]string{
		"X-Hub-Signature-256": hmacSignature(body, secret),
		"X-GitHub-Delivery":   "delivery-1",
	})
	if good.Code != http.StatusAccepted {
		t.Fatalf("valid signature after failed auth status = %d, want 202: %s", good.Code, good.Body.String())
	}
	if plans, _ := engine.counts(); plans != 1 {
		t.Fatalf("plans = %d, want 1", plans)
	}
}

func TestWebhookBranchFilterDedupAndAutoApply(t *testing.T) {
	t.Parallel()
	const secret = "whsec_branch_dedup"
	env, engine, _, _ := newSyncAPIEnv(t)
	cfg := newWebhookTestSync(t, env, "prod", "main", secret, true, true)
	base := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	env.server.webhookNow = func() time.Time { return base }

	// Branch mismatch is skipped without triggering plan or apply.
	otherBranch := []byte(`{"ref":"refs/heads/feature"}`)
	rec := webhookRequest(env, "github", cfg.ID, otherBranch, map[string]string{
		"X-Hub-Signature-256": hmacSignature(otherBranch, secret),
	})
	if rec.Code != http.StatusOK && rec.Code != http.StatusAccepted {
		t.Fatalf("branch mismatch status = %d: %s", rec.Code, rec.Body.String())
	}
	var skipped webhookResponse
	decodeBody(t, rec, &skipped)
	if !skipped.Skipped || skipped.Triggered {
		t.Fatalf("branch mismatch response = %+v", skipped)
	}
	if plans, applies := engine.counts(); plans != 0 || applies != 0 {
		t.Fatalf("branch mismatch triggered plans/applies %d/%d", plans, applies)
	}

	body := []byte(`{"ref":"refs/heads/main"}`)
	headers := map[string]string{
		"X-Hub-Signature-256": hmacSignature(body, secret),
		"X-GitHub-Delivery":   "dup-delivery-1",
	}
	rec = webhookRequest(env, "github", cfg.ID, body, headers)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("valid webhook status = %d: %s", rec.Code, rec.Body.String())
	}
	plans, applies := engine.counts()
	if plans != 1 || applies != 1 {
		t.Fatalf("auto_apply plans/applies = %d/%d, want 1/1", plans, applies)
	}
	applyReq := engine.lastApply()
	if applyReq.Trigger != "webhook" || applyReq.Actor != "webhook:github" || !applyReq.AutoApply {
		t.Fatalf("apply request = %+v", applyReq)
	}

	// Duplicate delivery is deduplicated without re-triggering.
	rec = webhookRequest(env, "github", cfg.Name, body, headers)
	if rec.Code != http.StatusOK && rec.Code != http.StatusAccepted {
		t.Fatalf("duplicate status = %d: %s", rec.Code, rec.Body.String())
	}
	var duplicate webhookResponse
	decodeBody(t, rec, &duplicate)
	if !duplicate.Deduplicated || duplicate.Triggered {
		t.Fatalf("duplicate response = %+v", duplicate)
	}
	plans, applies = engine.counts()
	if plans != 1 || applies != 1 {
		t.Fatalf("duplicate triggered plans/applies %d/%d", plans, applies)
	}

	// After the 24h TTL the same delivery id is accepted again.
	env.server.webhookNow = func() time.Time { return base.Add(25 * time.Hour) }
	rec = webhookRequest(env, "github", cfg.ID, body, headers)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expired delivery status = %d: %s", rec.Code, rec.Body.String())
	}
	if plans, applies = engine.counts(); plans != 2 || applies != 2 {
		t.Fatalf("expired delivery plans/applies = %d/%d, want 2/2", plans, applies)
	}
}

func TestWebhookDisabledUnknownProviderOversizedAndOwnerAuthIndependent(t *testing.T) {
	t.Parallel()
	const secret = "whsec_edge_cases"
	body := []byte(`{"ref":"refs/heads/main"}`)

	t.Run("disabled sync rejected 401", func(t *testing.T) {
		env, engine, _, _ := newSyncAPIEnv(t)
		cfg := newWebhookTestSync(t, env, "prod", "main", secret, true, false)
		rec := webhookRequest(env, "github", cfg.ID, body, map[string]string{
			"X-Hub-Signature-256": hmacSignature(body, secret),
		})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("disabled sync status = %d, want 401: %s", rec.Code, rec.Body.String())
		}
		if plans, applies := engine.counts(); plans != 0 || applies != 0 {
			t.Fatalf("disabled sync triggered plans/applies %d/%d", plans, applies)
		}
	})

	t.Run("unknown provider 404", func(t *testing.T) {
		env, engine, _, _ := newSyncAPIEnv(t)
		cfg := newWebhookTestSync(t, env, "prod", "main", secret, false, true)
		rec := webhookRequest(env, "bitbucket", cfg.ID, body, map[string]string{
			"X-Hub-Signature-256": hmacSignature(body, secret),
		})
		if rec.Code != http.StatusNotFound {
			t.Fatalf("unknown provider status = %d, want 404", rec.Code)
		}
		if plans, _ := engine.counts(); plans != 0 {
			t.Fatalf("unknown provider triggered plan")
		}
	})

	t.Run("oversized body rejected", func(t *testing.T) {
		env, engine, _, _ := newSyncAPIEnv(t)
		cfg := newWebhookTestSync(t, env, "prod", "main", secret, false, true)
		huge := bytes.Repeat([]byte("a"), maxWebhookBodyBytes+1024)
		rec := webhookRequest(env, "github", cfg.ID, huge, map[string]string{
			"X-Hub-Signature-256": hmacSignature(huge, secret),
		})
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized body status = %d, want 413: %s", rec.Code, rec.Body.String())
		}
		if plans, _ := engine.counts(); plans != 0 {
			t.Fatalf("oversized body triggered plan")
		}
	})

	t.Run("webhook bypasses owner cookie auth", func(t *testing.T) {
		env, engine, _, _ := newSyncAPIEnv(t)
		env.initializeOwner(t)
		cfg := newWebhookTestSync(t, env, "prod", "main", secret, false, true)
		rec := webhookRequest(env, "github", cfg.ID, body, map[string]string{
			"X-Hub-Signature-256": hmacSignature(body, secret),
		})
		if rec.Code != http.StatusAccepted {
			t.Fatalf("webhook with admin auth enabled status = %d: %s", rec.Code, rec.Body.String())
		}
		if plans, _ := engine.counts(); plans != 1 {
			t.Fatalf("webhook with admin auth enabled plans = %d, want 1", plans)
		}
		// The admin API itself remains protected.
		if apiRec := env.request(http.MethodGet, "/api/v1/syncs", nil); apiRec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated /api/v1/syncs status = %d, want 401", apiRec.Code)
		}
	})

	t.Run("missing webhook credential header 401", func(t *testing.T) {
		env, engine, _, _ := newSyncAPIEnv(t)
		cfg := newWebhookTestSync(t, env, "prod", "main", secret, false, true)
		rec := webhookRequest(env, "github", cfg.ID, body, nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("missing credential status = %d, want 401", rec.Code)
		}
		if plans, _ := engine.counts(); plans != 0 {
			t.Fatalf("missing credential triggered plan")
		}
	})
}

func TestWebhookApplyStatusDerivedFromApplyResult(t *testing.T) {
	t.Parallel()
	const secret = "whsec_apply_status_secret"
	body := []byte(`{"ref":"refs/heads/main"}`)

	cases := []struct {
		name       string
		applyState string
		wantStatus string
	}{
		{"succeeded becomes applied", store.GitSyncStatusSucceeded, "applied"},
		{"pending approval stays pending", store.GitSyncStatusPendingApproval, "pending_approval"},
		{"noop is not applied", store.GitSyncStatusNoop, "pending_approval"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, engine, _, _ := newSyncAPIEnv(t)
			cfg := newWebhookTestSync(t, env, "prod", "main", secret, true, true)
			engine.applyFn = func(context.Context, gitopssync.ApplyRequest) (*gitopssync.ApplyResult, error) {
				return &gitopssync.ApplyResult{Status: tc.applyState}, nil
			}
			rec := webhookRequest(env, "github", cfg.ID, body, map[string]string{
				"X-Hub-Signature-256": hmacSignature(body, secret),
				"X-GitHub-Delivery":   "status-delivery-" + tc.name,
			})
			if rec.Code != http.StatusAccepted {
				t.Fatalf("status = %d, want 202: %s", rec.Code, rec.Body.String())
			}
			var resp webhookResponse
			decodeBody(t, rec, &resp)
			if resp.Status != tc.wantStatus {
				t.Fatalf("webhook response status = %q, want %q: %+v", resp.Status, tc.wantStatus, resp)
			}
			if !resp.Triggered || resp.Apply == nil {
				t.Fatalf("webhook response missing trigger/apply = %+v", resp)
			}
		})
	}
}

func TestWebhookMissingRefSkippedForNonGenericProviders(t *testing.T) {
	t.Parallel()
	const secret = "whsec_missing_ref_secret"
	body := []byte(`{"zen":"Keep it logically awesome.","hook_id":1}`)

	providers := []struct {
		name    string
		headers map[string]string
	}{
		{"github", map[string]string{
			"X-Hub-Signature-256": hmacSignature(body, secret),
			"X-GitHub-Delivery":   "ping-github-1",
		}},
		{"gitea", map[string]string{
			"X-Hub-Signature-256": hmacSignature(body, secret),
			"X-Gitea-Delivery":    "ping-gitea-1",
		}},
		{"gitlab", map[string]string{
			"X-Gitlab-Token":      secret,
			"X-Gitlab-Event-UUID": "ping-gitlab-1",
		}},
	}
	for _, provider := range providers {
		t.Run(provider.name, func(t *testing.T) {
			env, engine, _, _ := newSyncAPIEnv(t)
			cfg := newWebhookTestSync(t, env, "prod", "main", secret, true, true)
			rec := webhookRequest(env, provider.name, cfg.ID, body, provider.headers)
			if rec.Code != http.StatusOK && rec.Code != http.StatusAccepted {
				t.Fatalf("status = %d, want 200/202: %s", rec.Code, rec.Body.String())
			}
			var resp webhookResponse
			decodeBody(t, rec, &resp)
			if !resp.Skipped || resp.Triggered || resp.Reason != "missing ref" {
				t.Fatalf("missing ref response = %+v", resp)
			}
			if plans, applies := engine.counts(); plans != 0 || applies != 0 {
				t.Fatalf("missing ref triggered plans/applies %d/%d", plans, applies)
			}
		})
	}

	t.Run("generic missing ref still triggers", func(t *testing.T) {
		env, engine, _, _ := newSyncAPIEnv(t)
		cfg := newWebhookTestSync(t, env, "prod", "main", secret, false, true)
		rec := webhookRequest(env, "generic", cfg.ID, body, map[string]string{
			"X-Drey-Signature-256": hmacSignature(body, secret),
		})
		if rec.Code != http.StatusAccepted {
			t.Fatalf("generic status = %d, want 202: %s", rec.Code, rec.Body.String())
		}
		if plans, _ := engine.counts(); plans != 1 {
			t.Fatalf("generic missing ref plans = %d, want 1", plans)
		}
	})
}

func TestWebhookDeliveryDedupKeyIncludesProvider(t *testing.T) {
	t.Parallel()
	const secret = "whsec_provider_dedup_secret"
	body := []byte(`{"ref":"refs/heads/main"}`)
	env, engine, _, _ := newSyncAPIEnv(t)
	cfg := newWebhookTestSync(t, env, "prod", "main", secret, false, true)
	const deliveryID = "shared-delivery-1"

	first := webhookRequest(env, "github", cfg.ID, body, map[string]string{
		"X-Hub-Signature-256": hmacSignature(body, secret),
		"X-GitHub-Delivery":   deliveryID,
	})
	if first.Code != http.StatusAccepted {
		t.Fatalf("github status = %d: %s", first.Code, first.Body.String())
	}
	duplicate := webhookRequest(env, "github", cfg.ID, body, map[string]string{
		"X-Hub-Signature-256": hmacSignature(body, secret),
		"X-GitHub-Delivery":   deliveryID,
	})
	if duplicate.Code != http.StatusOK && duplicate.Code != http.StatusAccepted {
		t.Fatalf("duplicate status = %d: %s", duplicate.Code, duplicate.Body.String())
	}
	var dupResp webhookResponse
	decodeBody(t, duplicate, &dupResp)
	if !dupResp.Deduplicated {
		t.Fatalf("same provider duplicate was not deduplicated: %+v", dupResp)
	}

	gitea := webhookRequest(env, "gitea", cfg.ID, body, map[string]string{
		"X-Hub-Signature-256": hmacSignature(body, secret),
		"X-Gitea-Delivery":    deliveryID,
	})
	if gitea.Code != http.StatusAccepted {
		t.Fatalf("gitea same delivery id status = %d, want 202: %s", gitea.Code, gitea.Body.String())
	}
	generic := webhookRequest(env, "generic", cfg.ID, body, map[string]string{
		"X-Drey-Signature-256": hmacSignature(body, secret),
		"X-Drey-Delivery":      deliveryID,
	})
	if generic.Code != http.StatusAccepted {
		t.Fatalf("generic same delivery id status = %d, want 202: %s", generic.Code, generic.Body.String())
	}
	if plans, applies := engine.counts(); plans != 3 || applies != 0 {
		t.Fatalf("provider-scoped dedup plans/applies = %d/%d, want 3/0", plans, applies)
	}
}
