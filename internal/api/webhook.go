package api

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	gitopssync "github.com/haiquand/drey/internal/gitops/sync"
	"github.com/haiquand/drey/internal/redact"
	"github.com/haiquand/drey/internal/store"
)

const (
	maxWebhookBodyBytes    = 1 << 20 // 1 MiB
	webhookDeliveryTTL     = 24 * time.Hour
	webhookDeliveryMaxSize = 10000
	webhookSecretBytes     = 32
	maxDeliveryIDBytes     = 256
)

type gitSyncWebhookQueue interface {
	QueueWebhook(syncID string) int
}

type webhookResponse struct {
	Status       string                  `json:"status"`
	SyncID       string                  `json:"sync_id"`
	SyncName     string                  `json:"sync_name,omitempty"`
	Triggered    bool                    `json:"triggered,omitempty"`
	Queued       bool                    `json:"queued,omitempty"`
	Deduplicated bool                    `json:"deduplicated,omitempty"`
	Skipped      bool                    `json:"skipped,omitempty"`
	Reason       string                  `json:"reason,omitempty"`
	Plan         *gitopssync.SyncPlan    `json:"plan,omitempty"`
	Apply        *gitopssync.ApplyResult `json:"apply,omitempty"`
}

func generateWebhookSecret() (string, error) {
	raw := make([]byte, webhookSecretBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

type webhookDeliveryCache struct {
	mu         sync.Mutex
	ttl        time.Duration
	maxEntries int
	entries    map[string]time.Time
}

func newWebhookDeliveryCache(ttl time.Duration, maxEntries int) *webhookDeliveryCache {
	if ttl <= 0 {
		ttl = webhookDeliveryTTL
	}
	if maxEntries <= 0 {
		maxEntries = webhookDeliveryMaxSize
	}
	return &webhookDeliveryCache{
		ttl:        ttl,
		maxEntries: maxEntries,
		entries:    make(map[string]time.Time),
	}
}

// seenOrAdd records a delivery id and reports whether it was already present in
// the TTL window. Keys are bounded in memory and expired entries are pruned.
func (c *webhookDeliveryCache) seenOrAdd(provider, syncID, deliveryID string, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := provider + "\x00" + syncID + "\x00" + deliveryID
	if expires, ok := c.entries[key]; ok {
		if now.Before(expires) {
			return true
		}
		delete(c.entries, key)
	}
	if len(c.entries) >= c.maxEntries {
		for existingKey, expires := range c.entries {
			if !now.Before(expires) {
				delete(c.entries, existingKey)
			}
		}
	}
	if len(c.entries) >= c.maxEntries {
		var oldestKey string
		var oldest time.Time
		for existingKey, expires := range c.entries {
			if oldestKey == "" || expires.Before(oldest) {
				oldestKey, oldest = existingKey, expires
			}
		}
		if oldestKey != "" {
			delete(c.entries, oldestKey)
		}
	}
	c.entries[key] = now.Add(c.ttl)
	return false
}

func normalizeWebhookProvider(raw string) (string, bool) {
	switch provider := strings.ToLower(strings.TrimSpace(raw)); provider {
	case "github", "gitea", "forgejo", "gitlab", "generic":
		return provider, true
	default:
		return "", false
	}
}

func (s *Server) findGitSyncByIdOrName(ctx context.Context, idOrName string) (*store.GitSync, error) {
	trimmed := strings.TrimSpace(idOrName)
	if trimmed == "" {
		return nil, store.ErrNotFound
	}
	if cfg, err := s.store.GetGitSyncByID(ctx, trimmed); err == nil {
		return cfg, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	cfg, err := s.store.GetGitSyncByName(ctx, trimmed)
	if err != nil {
		return nil, err
	}
	return cfg, nil
}

func webhookDeliveryID(provider string, header http.Header) string {
	var candidates []string
	switch provider {
	case "github":
		candidates = []string{"X-GitHub-Delivery"}
	case "gitea":
		candidates = []string{"X-Gitea-Delivery"}
	case "forgejo":
		candidates = []string{"X-Forgejo-Delivery", "X-Gitea-Delivery"}
	case "gitlab":
		candidates = []string{"X-Gitlab-Event-UUID"}
	default:
		candidates = []string{"X-Drey-Delivery", "X-GitHub-Delivery", "X-Gitea-Delivery", "X-Forgejo-Delivery", "X-Gitlab-Event-UUID"}
	}
	for _, name := range candidates {
		if value := strings.TrimSpace(header.Get(name)); value != "" {
			if len(value) > maxDeliveryIDBytes {
				sum := sha256.Sum256([]byte(value))
				return hex.EncodeToString(sum[:])
			}
			return value
		}
	}
	return ""
}

func verifySHA256HMAC(signature string, body, secret []byte) bool {
	signature = strings.TrimSpace(signature)
	const prefix = "sha256="
	if !strings.HasPrefix(signature, prefix) {
		return false
	}
	supplied, err := hex.DecodeString(signature[len(prefix):])
	if err != nil || len(supplied) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(body)
	expected := mac.Sum(nil)
	return subtle.ConstantTimeCompare(supplied, expected) == 1
}

func hasWebhookCredential(provider string, header http.Header) bool {
	switch provider {
	case "github", "gitea", "forgejo":
		return strings.TrimSpace(header.Get("X-Hub-Signature-256")) != ""
	case "gitlab":
		return strings.TrimSpace(header.Get("X-Gitlab-Token")) != ""
	case "generic":
		return strings.TrimSpace(header.Get("X-Drey-Signature-256")) != "" ||
			strings.TrimSpace(header.Get("Authorization")) != ""
	default:
		return false
	}
}

func verifyWebhookCredential(provider string, header http.Header, body, secret []byte) bool {
	switch provider {
	case "github", "gitea", "forgejo":
		return verifySHA256HMAC(header.Get("X-Hub-Signature-256"), body, secret)
	case "gitlab":
		provided := strings.TrimSpace(header.Get("X-Gitlab-Token"))
		if provided == "" {
			return false
		}
		return subtle.ConstantTimeCompare([]byte(provided), secret) == 1
	case "generic":
		if signature := strings.TrimSpace(header.Get("X-Drey-Signature-256")); signature != "" &&
			verifySHA256HMAC(signature, body, secret) {
			return true
		}
		if token, ok := bearerTokenFromHeader(header.Get("Authorization")); ok {
			return subtle.ConstantTimeCompare([]byte(token), secret) == 1
		}
		return false
	default:
		return false
	}
}

func bearerTokenFromHeader(header string) (string, bool) {
	trimmed := strings.TrimSpace(header)
	const prefix = "bearer "
	if len(trimmed) <= len(prefix) || !strings.EqualFold(trimmed[:len(prefix)], prefix) {
		return "", false
	}
	token := strings.TrimSpace(trimmed[len(prefix):])
	return token, token != ""
}

func webhookRef(body []byte) string {
	if len(strings.TrimSpace(string(body))) == 0 {
		return ""
	}
	var payload struct {
		Ref string `json:"ref"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}
	return strings.TrimSpace(payload.Ref)
}

func writeWebhookUnauthorized(w http.ResponseWriter) {
	writeError(w, http.StatusUnauthorized, "unauthorized", "webhook authentication failed")
}

func (s *Server) writeQueuedWebhook(w http.ResponseWriter, cfg *store.GitSync) {
	writeJSON(w, http.StatusAccepted, webhookResponse{
		Status:   "queued",
		SyncID:   cfg.ID,
		SyncName: cfg.Name,
		Queued:   true,
	})
}

func (s *Server) queueWebhookRefresh(syncID string) {
	if queuer, ok := s.gitSyncs.(gitSyncWebhookQueue); ok && queuer != nil {
		queuer.QueueWebhook(syncID)
		return
	}
	if state, ok := s.gitSyncs.(gitSyncApplyState); ok && state != nil {
		_, _ = state.TryQueueWebhook(syncID)
	}
}

// handleWebhook implements POST /hooks/{provider}/sync/{idOrName}. It is
// mounted outside /api/v1 and never consults the admin bearer token. Any
// authentication failure returns 401 before touching plans, applies or the
// delivery dedup cache.
func (s *Server) handleWebhook(w http.ResponseWriter, r *http.Request) {
	provider, ok := normalizeWebhookProvider(chi.URLParam(r, "provider"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "unknown webhook provider")
		return
	}
	idOrName, err := url.PathUnescape(chi.URLParam(r, "idOrName"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid sync identifier")
		return
	}
	cfg, err := s.findGitSyncByIdOrName(r.Context(), idOrName)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "resource not found")
			return
		}
		s.logger.Error("webhook sync lookup failed", "provider", provider, "error", redact.Patterns(err.Error()))
		writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	if !cfg.WebhookEnabled {
		writeError(w, http.StatusNotFound, "not_found", "webhook is disabled for this sync")
		return
	}
	if !cfg.Enabled || !cfg.HasWebhookSecret {
		s.logger.Warn("webhook verification failed", "provider", provider, "sync_id", cfg.ID, "reason", "sync_disabled_or_no_secret")
		writeWebhookUnauthorized(w)
		return
	}
	secret, err := s.store.DecryptGitSyncWebhookSecret(r.Context(), cfg.ID)
	if err != nil {
		if errors.Is(err, store.ErrInvalid) || errors.Is(err, store.ErrNotFound) {
			s.logger.Warn("webhook verification failed", "provider", provider, "sync_id", cfg.ID, "reason", "secret_unavailable")
			writeWebhookUnauthorized(w)
			return
		}
		s.logger.Error("webhook secret decrypt failed", "provider", provider, "sync_id", cfg.ID, "error", redact.Patterns(err.Error()))
		writeError(w, http.StatusInternalServerError, "internal_error", "webhook authentication failed")
		return
	}
	if !hasWebhookCredential(provider, r.Header) {
		s.logger.Warn("webhook verification failed", "provider", provider, "sync_id", cfg.ID, "reason", "missing_credential")
		writeWebhookUnauthorized(w)
		return
	}

	limited := http.MaxBytesReader(w, r.Body, maxWebhookBodyBytes)
	body, err := io.ReadAll(limited)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "webhook payload exceeds 1MB")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_request", "cannot read webhook payload")
		return
	}
	if !verifyWebhookCredential(provider, r.Header, body, secret) {
		s.logger.Warn("webhook verification failed", "provider", provider, "sync_id", cfg.ID, "reason", "invalid_signature")
		writeWebhookUnauthorized(w)
		return
	}

	now := time.Now
	if s.webhookNow != nil {
		now = s.webhookNow
	}
	if deliveryID := webhookDeliveryID(provider, r.Header); deliveryID != "" {
		if s.webhookDeliveries == nil {
			s.webhookDeliveries = newWebhookDeliveryCache(webhookDeliveryTTL, webhookDeliveryMaxSize)
		}
		if s.webhookDeliveries.seenOrAdd(provider, cfg.ID, deliveryID, now()) {
			writeJSON(w, http.StatusOK, webhookResponse{
				Status:       "deduplicated",
				SyncID:       cfg.ID,
				SyncName:     cfg.Name,
				Deduplicated: true,
			})
			return
		}
	}

	ref := webhookRef(body)
	if provider != "generic" && ref == "" {
		writeJSON(w, http.StatusOK, webhookResponse{
			Status:   "skipped",
			SyncID:   cfg.ID,
			SyncName: cfg.Name,
			Skipped:  true,
			Reason:   "missing ref",
		})
		return
	}
	if ref != "" && ref != "refs/heads/"+cfg.Branch {
		writeJSON(w, http.StatusOK, webhookResponse{
			Status:   "skipped",
			SyncID:   cfg.ID,
			SyncName: cfg.Name,
			Skipped:  true,
			Reason:   "branch mismatch",
		})
		return
	}

	if s.gitSyncs == nil {
		writeError(w, http.StatusServiceUnavailable, "sync_unavailable", "GitOps sync engine is not configured")
		return
	}
	if state, ok := s.gitSyncs.(gitSyncApplyState); ok && state != nil {
		if queued, _ := state.TryQueueWebhook(cfg.ID); queued {
			s.writeQueuedWebhook(w, cfg)
			return
		}
	}
	trigger := store.AuditTriggerWebhook
	actor := "webhook:" + provider
	plan, err := s.gitSyncs.PlanWithRequest(r.Context(), gitopssync.PlanRequest{
		SyncID:  cfg.ID,
		Trigger: trigger,
		Actor:   actor,
	})
	if err != nil {
		if errors.Is(err, gitopssync.ErrApplyInProgress) {
			s.queueWebhookRefresh(cfg.ID)
			s.writeQueuedWebhook(w, cfg)
			return
		}
		writeAPIError(w, apiGitSyncError(err))
		return
	}
	response := webhookResponse{
		Status:    "planned",
		SyncID:    cfg.ID,
		SyncName:  cfg.Name,
		Triggered: true,
		Plan:      plan,
	}
	if gitopssync.AutoApplyEnabled(cfg, s.gitopsOnly) {
		result, applyErr := s.gitSyncs.Apply(r.Context(), gitopssync.ApplyRequest{
			SyncID:    cfg.ID,
			Trigger:   trigger,
			Actor:     actor,
			AutoApply: true,
		})
		if applyErr != nil {
			if errors.Is(applyErr, gitopssync.ErrApplyInProgress) {
				s.queueWebhookRefresh(cfg.ID)
				s.writeQueuedWebhook(w, cfg)
				return
			}
			writeAPIError(w, apiGitSyncError(applyErr))
			return
		}
		if result != nil && result.Status == store.GitSyncStatusSucceeded {
			response.Status = "applied"
		} else {
			response.Status = "pending_approval"
		}
		response.Apply = result
	}
	writeJSON(w, http.StatusAccepted, response)
}
