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

func TestWebhookDisabledUnknownProviderOversizedAndAdminTokenIndependent(t *testing.T) {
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

	t.Run("webhook bypasses admin bearer token", func(t *testing.T) {
		env, engine, _, _ := newSyncAPIEnv(t, func(cfg *Config) { cfg.AdminToken = testAdminToken })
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
