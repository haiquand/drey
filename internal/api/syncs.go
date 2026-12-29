package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/gitops/git"
	gitopssync "github.com/haiquand/drey/internal/gitops/sync"
	"github.com/haiquand/drey/internal/scheduler"
	"github.com/haiquand/drey/internal/store"
)

// GitSyncEngine executes GitOps plan/apply operations. *sync.Engine satisfies
// it; tests can substitute a fake.
type GitSyncEngine interface {
	PlanWithRequest(ctx context.Context, req gitopssync.PlanRequest) (*gitopssync.SyncPlan, error)
	Apply(ctx context.Context, req gitopssync.ApplyRequest) (*gitopssync.ApplyResult, error)
}

// SyncWorkspaceCleaner removes a deleted sync's working tree. *git.Puller
// satisfies it.
type SyncWorkspaceCleaner interface {
	Cleanup(syncID string) error
}

// SyncNotifier receives hot GitOps poller changes after sync mutations.
type SyncNotifier interface {
	Reload(ctx context.Context) error
}

var (
	_ GitSyncEngine = (*gitopssync.Engine)(nil)
	_ SyncNotifier  = (*scheduler.SyncPoller)(nil)
)

type gitSyncResponse struct {
	ID                string     `json:"id"`
	Name              string     `json:"name"`
	Description       string     `json:"description,omitempty"`
	RepoURL           string     `json:"repo_url"`
	Branch            string     `json:"branch"`
	ScanPaths         []string   `json:"scan_paths"`
	AuthType          string     `json:"auth_type"`
	HasAuthSecret     bool       `json:"has_auth_secret"`
	HasWebhookSecret  bool       `json:"has_webhook_secret"`
	WebhookEnabled    bool       `json:"webhook_enabled"`
	ProviderID        string     `json:"provider_id,omitempty"`
	PollIntervalSec   int        `json:"poll_interval_sec"`
	AutoApply         bool       `json:"auto_apply"`
	AutoApplyDeletes  bool       `json:"auto_apply_deletes"`
	Enabled           bool       `json:"enabled"`
	SopsEnabled       bool       `json:"sops_enabled"`
	LastCommitSHA     string     `json:"last_commit_sha"`
	RemoteHeadSHA     string     `json:"remote_head_sha"`
	LastStatus        string     `json:"last_status"`
	LastError         string     `json:"last_error"`
	LastPlan          any        `json:"last_plan,omitempty"`
	LastSyncedAt      *time.Time `json:"last_synced_at,omitempty"`
	WebhookURL        string     `json:"webhook_url"`
	WebhookSecret     string     `json:"webhook_secret,omitempty"`
	Applying          bool       `json:"applying"`
	ApplyingCommitSHA string     `json:"applying_commit_sha,omitempty"`
	QueuedWebhooks    int        `json:"queued_webhooks,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

// gitSyncApplyState is the optional capability exposed by *sync.Engine for
// applying lock / webhook queue coordination.
type gitSyncApplyState interface {
	Applying(syncID string) (bool, string)
	TryQueueWebhook(syncID string) (bool, int)
	QueuedWebhookCount(syncID string) int
}

type gitSyncListResponse struct {
	Syncs []gitSyncResponse `json:"syncs"`
}

type gitSyncListOutput struct{ Body gitSyncListResponse }
type gitSyncOutput struct{ Body gitSyncResponse }
type gitSyncPlanOutput struct{ Body *gitopssync.SyncPlan }
type gitSyncApplyOutput struct{ Body *gitopssync.ApplyResult }

type createGitSyncRequest struct {
	Name             string   `json:"name"`
	RepoURL          string   `json:"repo_url"`
	Branch           string   `json:"branch,omitempty"`
	ScanPaths        []string `json:"scan_paths,omitempty"`
	AuthType         string   `json:"auth_type,omitempty"`
	AuthSecret       string   `json:"auth_secret,omitempty"`
	ProviderID       string   `json:"provider_id,omitempty"`
	PollIntervalSec  int      `json:"poll_interval_sec,omitempty"`
	AutoApply        bool     `json:"auto_apply,omitempty"`
	AutoApplyDeletes bool     `json:"auto_apply_deletes,omitempty"`
	Enabled          *bool    `json:"enabled,omitempty"`
	WebhookEnabled   *bool    `json:"webhook_enabled,omitempty"`
	SopsEnabled      *bool    `json:"sops_enabled,omitempty"`
}

type updateGitSyncRequest struct {
	Name             *string   `json:"name,omitempty"`
	RepoURL          *string   `json:"repo_url,omitempty"`
	Branch           *string   `json:"branch,omitempty"`
	ScanPaths        *[]string `json:"scan_paths,omitempty"`
	AuthType         *string   `json:"auth_type,omitempty"`
	AuthSecret       *string   `json:"auth_secret,omitempty"`
	ProviderID       *string   `json:"provider_id,omitempty"`
	PollIntervalSec  *int      `json:"poll_interval_sec,omitempty"`
	AutoApply        *bool     `json:"auto_apply,omitempty"`
	AutoApplyDeletes *bool     `json:"auto_apply_deletes,omitempty"`
	Enabled          *bool     `json:"enabled,omitempty"`
	WebhookEnabled   *bool     `json:"webhook_enabled,omitempty"`
	SopsEnabled      *bool     `json:"sops_enabled,omitempty"`
}

type createGitSyncInput struct{ Body createGitSyncRequest }

type updateGitSyncInput struct {
	ID   string `path:"id" doc:"Git sync id"`
	Body updateGitSyncRequest
}

type gitSyncIDInput struct {
	ID string `path:"id" doc:"Git sync id"`
}

type applyGitSyncRequest struct {
	ExpectedCommitSHA string   `json:"expected_commit_sha,omitempty"`
	ConfirmDeletes    bool     `json:"confirm_deletes,omitempty"`
	ConfirmRepoNames  []string `json:"confirm_repo_names,omitempty"`
}

type applyGitSyncInput struct {
	ID   string `path:"id" doc:"Git sync id"`
	Body *applyGitSyncRequest
}

func (s *Server) registerSyncOperations(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "listGitSyncs",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/syncs",
		Summary:     "List GitOps sync sources",
		Tags:        []string{"syncs"},
	}, s.listGitSyncs)
	huma.Register(api, huma.Operation{
		OperationID:   "createGitSync",
		Method:        http.MethodPost,
		Path:          apiPrefix + "/syncs",
		Summary:       "Create a GitOps sync (webhook secret is returned once)",
		Tags:          []string{"syncs"},
		DefaultStatus: http.StatusCreated,
		MaxBodyBytes:  MaxRequestBodyBytes,
	}, s.createGitSync)
	huma.Register(api, huma.Operation{
		OperationID: "getGitSync",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/syncs/{id}",
		Summary:     "Get one GitOps sync",
		Tags:        []string{"syncs"},
	}, s.getGitSync)
	huma.Register(api, huma.Operation{
		OperationID:  "updateGitSync",
		Method:       http.MethodPatch,
		Path:         apiPrefix + "/syncs/{id}",
		Summary:      "Update a GitOps sync (rename is rejected)",
		Tags:         []string{"syncs"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.updateGitSync)
	huma.Register(api, huma.Operation{
		OperationID:   "deleteGitSync",
		Method:        http.MethodDelete,
		Path:          apiPrefix + "/syncs/{id}",
		Summary:       "Delete a GitOps sync and its workspace",
		Tags:          []string{"syncs"},
		DefaultStatus: http.StatusNoContent,
	}, s.deleteGitSync)
	huma.Register(api, huma.Operation{
		OperationID: "rotateGitSyncWebhookSecret",
		Method:      http.MethodPost,
		Path:        apiPrefix + "/syncs/{id}/rotate-webhook-secret",
		Summary:     "Rotate a sync's webhook secret (new secret returned once)",
		Tags:        []string{"syncs"},
	}, s.rotateGitSyncWebhookSecret)
	huma.Register(api, huma.Operation{
		OperationID: "planGitSync",
		Method:      http.MethodPost,
		Path:        apiPrefix + "/syncs/{id}/plan",
		Summary:     "Pull the latest commit and compute a structured SyncPlan",
		Tags:        []string{"syncs"},
	}, s.planGitSync)
	huma.Register(api, huma.Operation{
		OperationID:  "applyGitSync",
		Method:       http.MethodPost,
		Path:         apiPrefix + "/syncs/{id}/apply",
		Summary:      "Apply a previously planned GitOps convergence",
		Tags:         []string{"syncs"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.applyGitSync)
	huma.Register(api, huma.Operation{
		OperationID: "listGitSyncAudits",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/syncs/{id}/audits",
		Summary:     "List audit records of one GitOps sync",
		Tags:        []string{"syncs", "audits"},
	}, s.listSyncAudits)
}

func (s *Server) webhookURL(providerType, syncName string) string {
	provider := strings.TrimSpace(providerType)
	if provider == "" {
		provider = string(store.GitProviderGeneric)
	}
	path := "/hooks/" + provider + "/sync/" + url.PathEscape(strings.TrimSpace(syncName))
	if s.publicURL != "" {
		return s.publicURL + path
	}
	return path
}

func (s *Server) syncProviderType(ctx context.Context, cfg *store.GitSync) string {
	if cfg == nil || strings.TrimSpace(cfg.ProviderID) == "" {
		return string(store.GitProviderGeneric)
	}
	provider, err := s.store.GetGitProviderByID(ctx, cfg.ProviderID)
	if err != nil || provider == nil || strings.TrimSpace(string(provider.ProviderType)) == "" {
		return string(store.GitProviderGeneric)
	}
	return string(provider.ProviderType)
}

func (s *Server) toGitSyncResponse(ctx context.Context, cfg *store.GitSync) gitSyncResponse {
	scanPaths := cfg.ScanPaths
	if scanPaths == nil {
		scanPaths = []string{}
	}
	resp := gitSyncResponse{
		ID:               cfg.ID,
		Name:             cfg.Name,
		RepoURL:          cfg.RepoURL,
		Branch:           cfg.Branch,
		ScanPaths:        scanPaths,
		AuthType:         string(cfg.AuthType),
		HasAuthSecret:    cfg.HasAuthSecret,
		HasWebhookSecret: cfg.HasWebhookSecret,
		WebhookEnabled:   cfg.WebhookEnabled,
		ProviderID:       cfg.ProviderID,
		PollIntervalSec:  cfg.PollIntervalSec,
		AutoApply:        cfg.AutoApply,
		AutoApplyDeletes: cfg.AutoApplyDeletes,
		Enabled:          cfg.Enabled,
		SopsEnabled:      cfg.SopsEnabled,
		LastCommitSHA:    cfg.LastCommitSHA,
		RemoteHeadSHA:    cfg.RemoteHeadSHA,
		LastStatus:       cfg.LastStatus,
		LastError:        cfg.LastError,
		LastSyncedAt:     cfg.LastSyncedAt,
		WebhookURL:       s.webhookURL(s.syncProviderType(ctx, cfg), cfg.Name),
		CreatedAt:        cfg.CreatedAt,
		UpdatedAt:        cfg.UpdatedAt,
	}
	if len(cfg.LastPlan) > 0 {
		var decoded any
		if err := json.Unmarshal(cfg.LastPlan, &decoded); err == nil {
			resp.LastPlan = decoded
			if planMap, ok := decoded.(map[string]any); ok {
				if description, ok := planMap["description"].(string); ok {
					resp.Description = description
				}
			}
		}
	}
	if state, ok := s.gitSyncs.(gitSyncApplyState); ok && state != nil {
		resp.Applying, resp.ApplyingCommitSHA = state.Applying(cfg.ID)
		resp.QueuedWebhooks = state.QueuedWebhookCount(cfg.ID)
	}
	return resp
}

func (s *Server) gitSyncApplying(ctx context.Context, syncID string) (bool, string) {
	if state, ok := s.gitSyncs.(gitSyncApplyState); ok && state != nil {
		return state.Applying(syncID)
	}
	return false, ""
}

func (s *Server) notifySyncReload(ctx context.Context) {
	if s.syncs == nil {
		return
	}
	if err := s.syncs.Reload(ctx); err != nil && !errors.Is(err, scheduler.ErrNotStarted) {
		s.logger.Error("sync poller: reload failed", "error", err)
	}
}

func apiGitSyncError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrNotFound):
		return huma.Error404NotFound("resource not found")
	case errors.Is(err, store.ErrInvalid), errors.Is(err, gitopssync.ErrValidation):
		return huma.Error400BadRequest(err.Error())
	case errors.Is(err, store.ErrConflict),
		errors.Is(err, gitopssync.ErrApplyInProgress),
		errors.Is(err, gitopssync.ErrCommitMismatch),
		errors.Is(err, gitopssync.ErrPlanHasConflicts),
		errors.Is(err, gitopssync.ErrDeleteConfirmationRequired),
		errors.Is(err, gitopssync.ErrRepoConfirmationRequired),
		errors.Is(err, gitopssync.ErrNonEmptyDirDisallowed),
		errors.Is(err, gitopssync.ErrManagedByConflict):
		return huma.Error409Conflict(err.Error())
	default:
		return huma.Error500InternalServerError("gitops sync failed")
	}
}

func (s *Server) listGitSyncs(ctx context.Context, _ *struct{}) (*gitSyncListOutput, error) {
	syncs, err := s.store.ListGitSyncs(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	out := make([]gitSyncResponse, 0, len(syncs))
	for i := range syncs {
		out = append(out, s.toGitSyncResponse(ctx, &syncs[i]))
	}
	return &gitSyncListOutput{Body: gitSyncListResponse{Syncs: out}}, nil
}

func (s *Server) getGitSync(ctx context.Context, in *gitSyncIDInput) (*gitSyncOutput, error) {
	cfg, err := s.store.GetGitSyncByID(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	return &gitSyncOutput{Body: s.toGitSyncResponse(ctx, cfg)}, nil
}

const defaultGitSyncBranch = "main"

func (s *Server) validateGitSyncRepoURL(raw string) (string, error) {
	repoURL, err := git.ValidateRepoURL(raw, s.gitOpsAllowLocalRepos)
	if err != nil {
		return "", huma.Error400BadRequest(err.Error())
	}
	return repoURL, nil
}

func validateGitSyncBranch(raw string) (string, error) {
	branch, err := git.ValidateBranch(raw)
	if err != nil {
		return "", huma.Error400BadRequest(err.Error())
	}
	return branch, nil
}

func validateGitSyncAuthType(authType store.GitSyncAuthType) error {
	if authType != store.GitSyncAuthNone && authType != store.GitSyncAuthToken {
		return huma.Error400BadRequest(`only Token (PAT) authentication is supported; auth_type must be "none" or "token"`)
	}
	return nil
}

func requireHTTPSForTokenAuth(authType store.GitSyncAuthType, repoURL string) error {
	if authType == store.GitSyncAuthToken && !strings.HasPrefix(strings.ToLower(repoURL), "https://") {
		return huma.Error400BadRequest(`auth_type "token" requires an https:// repo_url`)
	}
	return nil
}

func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (s *Server) createGitSync(ctx context.Context, in *createGitSyncInput) (*gitSyncOutput, error) {
	providerID := strings.TrimSpace(in.Body.ProviderID)
	var provider *store.GitProvider
	if providerID != "" {
		var err error
		provider, err = s.store.GetGitProviderByID(ctx, providerID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil, huma.Error400BadRequest("git sync references an unknown provider_id")
			}
			return nil, apiError(err)
		}
	}
	authType := store.GitSyncAuthType(strings.TrimSpace(in.Body.AuthType))
	if authType == "" {
		if provider != nil {
			authType = provider.AuthType
		} else {
			authType = store.GitSyncAuthNone
		}
	}
	if provider != nil {
		// A bound provider is authoritative for runtime credentials.
		authType = provider.AuthType
	}
	if err := validateGitSyncAuthType(authType); err != nil {
		return nil, err
	}
	repoURL, err := s.validateGitSyncRepoURL(in.Body.RepoURL)
	if err != nil {
		return nil, err
	}
	branch := strings.TrimSpace(in.Body.Branch)
	if branch == "" {
		branch = defaultGitSyncBranch
	}
	branch, err = validateGitSyncBranch(branch)
	if err != nil {
		return nil, err
	}
	if err := requireHTTPSForTokenAuth(authType, repoURL); err != nil {
		return nil, err
	}
	authSecret := strings.TrimSpace(in.Body.AuthSecret)
	providerHasSecret := provider != nil && provider.AuthType == store.GitSyncAuthToken && provider.HasAuthSecret
	if authType == store.GitSyncAuthToken && authSecret == "" && !providerHasSecret {
		return nil, huma.Error400BadRequest("auth_secret is required when auth_type is token (or bind a provider with a stored secret)")
	}
	webhookSecret, err := generateWebhookSecret()
	if err != nil {
		return nil, huma.Error500InternalServerError("cannot generate webhook secret")
	}
	var authBytes []byte
	if authType == store.GitSyncAuthToken {
		authBytes = []byte(authSecret)
	}
	sopsEnabled := false
	if in.Body.SopsEnabled != nil {
		sopsEnabled = *in.Body.SopsEnabled
	}
	created, err := s.store.CreateGitSync(ctx, store.CreateGitSyncParams{
		Name:             in.Body.Name,
		RepoURL:          repoURL,
		Branch:           branch,
		ScanPaths:        in.Body.ScanPaths,
		AuthType:         authType,
		AuthSecret:       authBytes,
		WebhookSecret:    []byte(webhookSecret),
		WebhookEnabled:   in.Body.WebhookEnabled,
		ProviderID:       providerID,
		SopsEnabled:      sopsEnabled,
		PollIntervalSec:  in.Body.PollIntervalSec,
		AutoApply:        in.Body.AutoApply,
		AutoApplyDeletes: in.Body.AutoApplyDeletes,
		Enabled:          in.Body.Enabled,
	})
	if err != nil {
		return nil, apiError(err)
	}
	s.recordAdminAudit(ctx, "sync.create", "git_sync", created.ID, created.Name, map[string]any{
		"name":               created.Name,
		"branch":             created.Branch,
		"auth_type":          string(created.AuthType),
		"has_auth_secret":    created.HasAuthSecret,
		"has_webhook_secret": created.HasWebhookSecret,
		"provider_id":        created.ProviderID,
		"poll_interval_sec":  created.PollIntervalSec,
		"auto_apply":         created.AutoApply,
		"auto_apply_deletes": created.AutoApplyDeletes,
		"enabled":            created.Enabled,
	})
	s.notifySyncReload(ctx)
	response := s.toGitSyncResponse(ctx, created)
	response.WebhookSecret = webhookSecret
	return &gitSyncOutput{Body: response}, nil
}

func (s *Server) updateGitSync(ctx context.Context, in *updateGitSyncInput) (*gitSyncOutput, error) {
	if applying, _ := s.gitSyncApplying(ctx, in.ID); applying {
		return nil, huma.Error409Conflict("git sync apply is in progress; retry after it completes")
	}
	current, err := s.store.GetGitSyncByID(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	params := store.UpdateGitSyncParams{}
	changed := make([]string, 0, 10)
	configChanged := false
	if in.Body.Name != nil {
		name := strings.TrimSpace(*in.Body.Name)
		if name != current.Name {
			return nil, huma.Error409Conflict("git sync name cannot be changed while the sync exists; create a new sync and delete this one to rename it")
		}
	}
	effectiveRepoURL := current.RepoURL
	if in.Body.RepoURL != nil {
		repoURL, err := s.validateGitSyncRepoURL(*in.Body.RepoURL)
		if err != nil {
			return nil, err
		}
		params.RepoURL = &repoURL
		effectiveRepoURL = repoURL
		changed = append(changed, "repo_url")
		if repoURL != current.RepoURL {
			configChanged = true
		}
	}
	effectiveBranch := current.Branch
	if in.Body.Branch != nil {
		branch, err := validateGitSyncBranch(*in.Body.Branch)
		if err != nil {
			return nil, err
		}
		params.Branch = &branch
		effectiveBranch = branch
		changed = append(changed, "branch")
		if branch != current.Branch {
			configChanged = true
		}
	}
	if in.Body.ScanPaths != nil {
		paths := append([]string(nil), (*in.Body.ScanPaths)...)
		if len(paths) == 0 {
			paths = []string{"."}
		}
		params.ScanPaths = &paths
		changed = append(changed, "scan_paths")
		if !stringSlicesEqual(paths, current.ScanPaths) {
			configChanged = true
		}
	}
	// Validate the effective repository URL and branch even when unchanged.
	if _, err := s.validateGitSyncRepoURL(effectiveRepoURL); err != nil {
		return nil, err
	}
	if _, err := validateGitSyncBranch(effectiveBranch); err != nil {
		return nil, err
	}

	effectiveProviderID := current.ProviderID
	if in.Body.ProviderID != nil {
		providerID := strings.TrimSpace(*in.Body.ProviderID)
		if providerID != "" {
			if _, err := s.store.GetGitProviderByID(ctx, providerID); err != nil {
				if errors.Is(err, store.ErrNotFound) {
					return nil, huma.Error400BadRequest("git sync references an unknown provider_id")
				}
				return nil, apiError(err)
			}
		}
		params.ProviderID = &providerID
		effectiveProviderID = providerID
		changed = append(changed, "provider_id")
		if providerID != current.ProviderID {
			configChanged = true
		}
	}
	var effectiveProvider *store.GitProvider
	if effectiveProviderID != "" {
		var err error
		effectiveProvider, err = s.store.GetGitProviderByID(ctx, effectiveProviderID)
		if err != nil {
			return nil, apiError(err)
		}
	}

	effectiveAuthType := current.AuthType
	if in.Body.AuthType != nil {
		authType := store.GitSyncAuthType(strings.TrimSpace(*in.Body.AuthType))
		if authType == "" {
			authType = store.GitSyncAuthNone
		}
		if err := validateGitSyncAuthType(authType); err != nil {
			return nil, err
		}
		params.AuthType = &authType
		effectiveAuthType = authType
		changed = append(changed, "auth_type")
		if authType != current.AuthType {
			configChanged = true
		}
	}
	if effectiveProvider != nil {
		effectiveAuthType = effectiveProvider.AuthType
		if in.Body.AuthType != nil && *params.AuthType != effectiveAuthType {
			params.AuthType = &effectiveAuthType
		}
	}
	if err := validateGitSyncAuthType(effectiveAuthType); err != nil {
		return nil, err
	}
	var newSecret []byte
	if in.Body.AuthSecret != nil {
		secret := strings.TrimSpace(*in.Body.AuthSecret)
		if secret == "" {
			newSecret = []byte{}
		} else {
			newSecret = []byte(secret)
		}
	}
	if effectiveAuthType == store.GitSyncAuthNone {
		// Switching to (or remaining on) auth_type "none" clears any sealed auth
		// secret, regardless of whether one was supplied in the request.
		if newSecret != nil || current.HasAuthSecret || current.AuthType != store.GitSyncAuthNone {
			newSecret = []byte{}
		}
	}
	effectiveHasSecret := current.HasAuthSecret
	if newSecret != nil {
		effectiveHasSecret = len(newSecret) > 0
		params.AuthSecret = newSecret
		changed = append(changed, "auth_secret")
		if len(newSecret) == 0 {
			if current.HasAuthSecret {
				configChanged = true
			}
		} else {
			configChanged = true
		}
	}
	providerHasSecret := effectiveProvider != nil && effectiveAuthType == store.GitSyncAuthToken && effectiveProvider.HasAuthSecret
	if effectiveAuthType == store.GitSyncAuthToken && !effectiveHasSecret && !providerHasSecret {
		return nil, huma.Error400BadRequest("auth_secret is required when auth_type is token (or bind a provider with a stored secret)")
	}
	if err := requireHTTPSForTokenAuth(effectiveAuthType, effectiveRepoURL); err != nil {
		return nil, err
	}
	if in.Body.PollIntervalSec != nil {
		params.PollIntervalSec = in.Body.PollIntervalSec
		changed = append(changed, "poll_interval_sec")
	}
	if in.Body.AutoApply != nil {
		params.AutoApply = in.Body.AutoApply
		changed = append(changed, "auto_apply")
	}
	if in.Body.AutoApplyDeletes != nil {
		params.AutoApplyDeletes = in.Body.AutoApplyDeletes
		changed = append(changed, "auto_apply_deletes")
	}
	if in.Body.Enabled != nil {
		params.Enabled = in.Body.Enabled
		changed = append(changed, "enabled")
	}
	if in.Body.WebhookEnabled != nil {
		params.WebhookEnabled = in.Body.WebhookEnabled
		changed = append(changed, "webhook_enabled")
	}
	if in.Body.SopsEnabled != nil {
		params.SopsEnabled = in.Body.SopsEnabled
		changed = append(changed, "sops_enabled")
		if *in.Body.SopsEnabled != current.SopsEnabled {
			configChanged = true
		}
	}
	if configChanged {
		empty := ""
		idle := store.GitSyncStatusIdle
		var emptyPlan json.RawMessage
		params.LastCommitSHA = &empty
		params.LastStatus = &idle
		params.LastError = &empty
		params.LastPlan = &emptyPlan
	}
	updated, err := s.store.UpdateGitSync(ctx, in.ID, params)
	if err != nil {
		return nil, apiError(err)
	}
	s.recordAdminAudit(ctx, "sync.update", "git_sync", updated.ID, updated.Name, map[string]any{
		"name":               updated.Name,
		"changed_fields":     changed,
		"has_auth_secret":    updated.HasAuthSecret,
		"has_webhook_secret": updated.HasWebhookSecret,
		"provider_id":        updated.ProviderID,
		"enabled":            updated.Enabled,
	})
	s.notifySyncReload(ctx)
	return &gitSyncOutput{Body: s.toGitSyncResponse(ctx, updated)}, nil
}

func (s *Server) deleteGitSync(ctx context.Context, in *gitSyncIDInput) (*deleteOutput, error) {
	if applying, _ := s.gitSyncApplying(ctx, in.ID); applying {
		return nil, huma.Error409Conflict("git sync apply is in progress; retry after it completes")
	}
	current, err := s.store.GetGitSyncByID(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	own := "git:" + current.Name
	ownedRepos := make([]store.Repository, 0)
	if repositories, listErr := s.store.ListRepositories(ctx); listErr == nil {
		for i := range repositories {
			if repositories[i].ManagedBy == own {
				ownedRepos = append(ownedRepos, repositories[i])
			}
		}
	} else {
		return nil, apiError(listErr)
	}
	if err := s.store.DeleteGitSyncCascade(ctx, current.ID); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil, huma.Error409Conflict(err.Error())
		}
		return nil, apiError(err)
	}
	for i := range ownedRepos {
		s.invalidateRepo(ownedRepos[i].Name)
		s.invalidateSnapshots(ownedRepos[i].ID)
	}
	if s.syncCleanup != nil {
		if cleanupErr := s.syncCleanup.Cleanup(current.ID); cleanupErr != nil {
			s.logger.Warn("remove git sync workspace failed after DB delete", "sync_id", current.ID, "error", cleanupErr)
		}
	}
	s.recordAdminAudit(ctx, "sync.delete", "git_sync", current.ID, current.Name, map[string]any{
		"name": current.Name,
	})
	s.notifyScheduleReload(ctx)
	s.notifySyncReload(ctx)
	return &deleteOutput{}, nil
}

func (s *Server) rotateGitSyncWebhookSecret(ctx context.Context, in *gitSyncIDInput) (*gitSyncOutput, error) {
	webhookSecret, err := generateWebhookSecret()
	if err != nil {
		return nil, huma.Error500InternalServerError("cannot generate webhook secret")
	}
	updated, err := s.store.UpdateGitSync(ctx, in.ID, store.UpdateGitSyncParams{
		WebhookSecret: []byte(webhookSecret),
	})
	if err != nil {
		return nil, apiError(err)
	}
	s.recordAdminAudit(ctx, "sync.rotate_webhook_secret", "git_sync", updated.ID, updated.Name, map[string]any{
		"name":               updated.Name,
		"has_webhook_secret": updated.HasWebhookSecret,
		"rotated":            true,
	})
	response := s.toGitSyncResponse(ctx, updated)
	response.WebhookSecret = webhookSecret
	return &gitSyncOutput{Body: response}, nil
}

func (s *Server) planGitSync(ctx context.Context, in *gitSyncIDInput) (*gitSyncPlanOutput, error) {
	if s.gitSyncs == nil {
		return nil, huma.Error503ServiceUnavailable("GitOps sync engine is not configured")
	}
	plan, err := s.gitSyncs.PlanWithRequest(ctx, gitopssync.PlanRequest{
		SyncID:  strings.TrimSpace(in.ID),
		Trigger: store.AuditTriggerManual,
		Actor:   "admin",
	})
	if err != nil {
		return nil, apiGitSyncError(err)
	}
	return &gitSyncPlanOutput{Body: plan}, nil
}

func (s *Server) applyGitSync(ctx context.Context, in *applyGitSyncInput) (*gitSyncApplyOutput, error) {
	if s.gitSyncs == nil {
		return nil, huma.Error503ServiceUnavailable("GitOps sync engine is not configured")
	}
	body := applyGitSyncRequest{}
	if in.Body != nil {
		body = *in.Body
	}
	result, err := s.gitSyncs.Apply(ctx, gitopssync.ApplyRequest{
		SyncID:            strings.TrimSpace(in.ID),
		ExpectedCommitSHA: strings.TrimSpace(body.ExpectedCommitSHA),
		ConfirmDeletes:    body.ConfirmDeletes,
		ConfirmRepoNames:  body.ConfirmRepoNames,
		Trigger:           store.AuditTriggerManual,
		Actor:             "admin",
	})
	if err != nil {
		return nil, apiGitSyncError(err)
	}
	return &gitSyncApplyOutput{Body: result}, nil
}
