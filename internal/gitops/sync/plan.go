package sync

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/core/declarative"
	"github.com/haiquand/drey/internal/core/job"
	"github.com/haiquand/drey/internal/gitops/git"
	"github.com/haiquand/drey/internal/gitops/sops"
	"github.com/haiquand/drey/internal/store"
)

type computedPlan struct {
	cfg       *store.GitSync
	plan      *SyncPlan
	bundle    *declarative.Bundle
	workDir   string
	resolver  declarative.SecretValueResolver
	redactor  *redactor
	commitSHA string
}

func isCancellationError(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// Plan pulls the configured commit, validates the entire bundle and computes a
// structured diff against SQLite. Any validation error aborts the whole plan.
// It accepts either a sync id string or a PlanRequest.
func (e *Engine) Plan(ctx context.Context, target any) (*SyncPlan, error) {
	switch value := target.(type) {
	case string:
		return e.PlanWithRequest(ctx, PlanRequest{SyncID: value})
	case PlanRequest:
		return e.PlanWithRequest(ctx, value)
	case *PlanRequest:
		if value == nil {
			return nil, fmt.Errorf("%w: plan request is nil", ErrValidation)
		}
		return e.PlanWithRequest(ctx, *value)
	default:
		return nil, fmt.Errorf("%w: unsupported plan target %T", ErrValidation, target)
	}
}

// PlanWithRequest is Plan with explicit trigger/actor attribution.
func (e *Engine) PlanWithRequest(ctx context.Context, req PlanRequest) (retPlan *SyncPlan, retErr error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var (
		loggedErr bool
		logCfg    *store.GitSync
		logRed    *redactor
		logStart  = e.timestamp()
		logTrig   = strings.TrimSpace(req.Trigger)
	)
	defer func() {
		if retErr == nil || loggedErr || e.logger == nil {
			return
		}
		attrs := []any{
			"sync_id", strings.TrimSpace(req.SyncID),
			"trigger", logTrig,
			"duration_ms", e.timestamp().Sub(logStart).Milliseconds(),
			"error", logRed.scrub(retErr.Error()),
		}
		if logCfg != nil {
			attrs = append(attrs, "sync_name", logCfg.Name)
		}
		if isCancellationError(retErr) {
			e.logger.Debug("gitops plan canceled", attrs...)
			return
		}
		e.logger.Error("gitops plan failed", attrs...)
	}()
	id := strings.TrimSpace(req.SyncID)
	if id == "" {
		return nil, fmt.Errorf("%w: sync id must not be empty", ErrValidation)
	}
	trigger, err := normalizeTrigger(req.Trigger)
	if err != nil {
		return nil, err
	}
	logTrig = string(trigger)
	lock := e.lockFor(id)
	lock.Lock()
	defer lock.Unlock()

	start := e.timestamp()
	cfg, err := e.loadSync(ctx, id)
	if err != nil {
		return nil, err
	}
	logCfg = cfg
	computed, red, planErr := e.computePlan(ctx, cfg)
	logRed = red
	now := e.timestamp()
	duration := now.Sub(start).Milliseconds()
	if planErr != nil {
		message := red.scrub(planErr.Error())
		statusFailed := store.GitSyncStatusFailed
		persistErr := e.persistSyncState(ctx, cfg, store.UpdateGitSyncParams{
			LastStatus: &statusFailed,
			LastError:  &message,
		})
		auditErr := e.recordAudit(ctx, cfg, "sync.plan", trigger, req.Actor, store.AuditStatusFailed,
			map[string]any{"status": "failed"}, message, duration)
		if e.logger != nil {
			loggedErr = true
			if isCancellationError(planErr) {
				e.logger.Debug("gitops plan canceled",
					"sync_id", cfg.ID,
					"sync_name", cfg.Name,
					"trigger", string(trigger),
					"duration_ms", duration,
					"error", message,
				)
			} else {
				e.logger.Error("gitops plan failed",
					"sync_id", cfg.ID,
					"sync_name", cfg.Name,
					"trigger", string(trigger),
					"duration_ms", duration,
					"error", message,
				)
			}
		}
		return nil, combineErrors(planErr, persistErr, auditErr)
	}

	status, auditStatus := planStatuses(computed.plan)
	rawPlan, err := MarshalPlanJSON(computed.plan)
	if err != nil {
		return nil, err
	}
	emptyErr := ""
	commit := computed.commitSHA
	if err := e.persistSyncState(ctx, cfg, store.UpdateGitSyncParams{
		LastCommitSHA: &commit,
		RemoteHeadSHA: &commit,
		LastPlan:      &rawPlan,
		LastStatus:    &status,
		LastError:     &emptyErr,
		LastSyncedAt:  &now,
	}); err != nil {
		return nil, err
	}
	if err := e.recordAudit(ctx, cfg, "sync.plan", trigger, req.Actor, auditStatus, planAuditDetail(computed.plan, nil), "", duration); err != nil {
		return nil, err
	}
	if e.logger != nil {
		level := slog.LevelDebug
		if trigger == store.AuditTriggerManual || computed.plan.HasWork() {
			level = slog.LevelInfo
		}
		e.logger.Log(ctx, level, "gitops plan completed",
			"sync_id", cfg.ID,
			"sync_name", cfg.Name,
			"trigger", string(trigger),
			"commit", computed.commitSHA,
			"status", status,
			"has_changes", computed.plan.HasChanges(),
			"duration_ms", duration,
		)
	}
	return computed.plan, nil
}

// Apply pulls the current commit, re-computes the plan, verifies the expected
// commit SHA and converges SQLite in topological order.
func (e *Engine) Apply(ctx context.Context, req ApplyRequest) (retRes *ApplyResult, retErr error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var (
		loggedErr bool
		logCfg    *store.GitSync
		logRed    *redactor
		logStart  = e.timestamp()
		logTrig   = strings.TrimSpace(req.Trigger)
	)
	defer func() {
		if retErr == nil || loggedErr || e.logger == nil || errors.Is(retErr, ErrApplyInProgress) {
			return
		}
		attrs := []any{
			"sync_id", strings.TrimSpace(req.SyncID),
			"trigger", logTrig,
			"duration_ms", e.timestamp().Sub(logStart).Milliseconds(),
			"error", logRed.scrub(retErr.Error()),
		}
		if logCfg != nil {
			attrs = append(attrs, "sync_name", logCfg.Name)
		}
		if isCancellationError(retErr) {
			e.logger.Debug("gitops apply canceled", attrs...)
			return
		}
		e.logger.Error("gitops apply failed", attrs...)
	}()
	id := strings.TrimSpace(req.SyncID)
	if id == "" {
		return nil, fmt.Errorf("%w: sync id must not be empty", ErrValidation)
	}
	trigger, err := normalizeTrigger(req.Trigger)
	if err != nil {
		return nil, err
	}
	logTrig = string(trigger)
	if err := e.beginApply(id, req.clearQueuedOnStart); err != nil {
		return nil, err
	}
	defer e.endApply(id)
	lock := e.lockFor(id)
	lock.Lock()
	defer lock.Unlock()

	start := e.timestamp()
	cfg, err := e.loadSync(ctx, id)
	if err != nil {
		return nil, err
	}
	logCfg = cfg
	e.setApplyingCommit(id, cfg.LastCommitSHA)
	computed, red, planErr := e.computePlan(ctx, cfg)
	logRed = red
	if computed != nil && computed.plan != nil {
		e.setApplyingCommit(id, computed.plan.CommitSHA)
	}
	now := e.timestamp()
	duration := now.Sub(start).Milliseconds()
	if planErr != nil {
		message := red.scrub(planErr.Error())
		statusFailed := store.GitSyncStatusFailed
		persistErr := e.persistSyncState(ctx, cfg, store.UpdateGitSyncParams{
			LastStatus: &statusFailed,
			LastError:  &message,
		})
		auditErr := e.recordAudit(ctx, cfg, "sync.apply", trigger, req.Actor, store.AuditStatusFailed,
			map[string]any{"status": "failed"}, message, duration)
		if e.logger != nil {
			loggedErr = true
			if isCancellationError(planErr) {
				e.logger.Debug("gitops apply canceled",
					"sync_id", cfg.ID,
					"sync_name", cfg.Name,
					"trigger", string(trigger),
					"duration_ms", duration,
					"error", message,
				)
			} else {
				e.logger.Error("gitops apply failed",
					"sync_id", cfg.ID,
					"sync_name", cfg.Name,
					"trigger", string(trigger),
					"duration_ms", duration,
					"error", message,
				)
			}
		}
		return nil, combineErrors(planErr, persistErr, auditErr)
	}

	plan := computed.plan
	effectiveAutoApply := AutoApplyEnabled(cfg, e.gitopsOnly) && req.AutoApply
	if expected := strings.TrimSpace(req.ExpectedCommitSHA); expected != "" && expected != plan.CommitSHA {
		message := fmt.Sprintf("expected commit %s does not match current commit %s", expected, plan.CommitSHA)
		auditErr := e.recordAudit(ctx, cfg, "sync.apply", trigger, req.Actor, store.AuditStatusFailed,
			map[string]any{
				"commit_sha":          plan.CommitSHA,
				"expected_commit_sha": expected,
				"counts":              countDetail(plan.Counts),
			}, message, duration)
		commitErr := fmt.Errorf("%w: %s", ErrCommitMismatch, message)
		return nil, combineErrors(commitErr, auditErr)
	}

	persistPlanState := func(status string, clearError bool) error {
		rawPlan, err := MarshalPlanJSON(plan)
		if err != nil {
			return err
		}
		commit := plan.CommitSHA
		syncedAt := e.timestamp()
		params := store.UpdateGitSyncParams{
			LastCommitSHA: &commit,
			RemoteHeadSHA: &commit,
			LastPlan:      &rawPlan,
			LastStatus:    &status,
			LastSyncedAt:  &syncedAt,
		}
		if clearError {
			empty := ""
			params.LastError = &empty
		}
		return e.persistSyncState(ctx, cfg, params)
	}

	// failApply records a failed apply audit and persists the desired sync
	// state. Refusals keep pending_approval so the plan remains actionable;
	// execution failures persist last_status=failed.
	failApply := func(cause error, auditStatus store.AuditStatus, syncStatus string, detail map[string]any) (*ApplyResult, error) {
		clean := red.scrub(cause.Error())
		var persistErr error
		rawPlan, err := MarshalPlanJSON(plan)
		if err != nil {
			persistErr = fmt.Errorf("gitops sync: encode plan: %w", err)
		} else {
			commit := plan.CommitSHA
			syncedAt := e.timestamp()
			params := store.UpdateGitSyncParams{
				LastStatus:    &syncStatus,
				LastCommitSHA: &commit,
				RemoteHeadSHA: &commit,
				LastPlan:      &rawPlan,
				LastSyncedAt:  &syncedAt,
			}
			if syncStatus == store.GitSyncStatusFailed {
				params.LastError = &clean
			} else {
				empty := ""
				params.LastError = &empty
			}
			persistErr = e.persistSyncState(ctx, cfg, params)
		}
		auditErr := e.recordAudit(ctx, cfg, "sync.apply", trigger, req.Actor, auditStatus, detail, clean, e.timestamp().Sub(start).Milliseconds())
		if e.logger != nil {
			loggedErr = true
			if isCancellationError(cause) {
				e.logger.Debug("gitops apply canceled",
					"sync_id", cfg.ID,
					"sync_name", cfg.Name,
					"trigger", string(trigger),
					"commit", plan.CommitSHA,
					"status", syncStatus,
					"error", clean,
				)
			} else {
				e.logger.Error("gitops apply failed",
					"sync_id", cfg.ID,
					"sync_name", cfg.Name,
					"trigger", string(trigger),
					"commit", plan.CommitSHA,
					"status", syncStatus,
					"error", clean,
				)
			}
		}
		causeErr := wrapRedactedError(cause, clean)
		return nil, combineErrors(causeErr, persistErr, auditErr)
	}

	// Auto-apply downgrade guard: high-risk changes always wait for a human.
	if effectiveAutoApply && (plan.HasConflicts || (plan.HasDeletes && !cfg.AutoApplyDeletes) || plan.HasRepoWarnings) {
		if err := persistPlanState(store.GitSyncStatusPendingApproval, true); err != nil {
			return nil, err
		}
		detail := planAuditDetail(plan, map[string]any{"downgraded": true, "reason": "auto_apply_high_risk"})
		if err := e.recordAudit(ctx, cfg, "sync.apply", trigger, req.Actor, store.AuditStatusPendingApproval, detail, "", e.timestamp().Sub(start).Milliseconds()); err != nil {
			return nil, err
		}
		if e.logger != nil {
			e.logger.Warn("gitops apply requires approval",
				"sync_id", cfg.ID,
				"sync_name", cfg.Name,
				"trigger", string(trigger),
				"commit", plan.CommitSHA,
				"has_conflicts", plan.HasConflicts,
				"has_deletes", plan.HasDeletes,
				"has_repo_warnings", plan.HasRepoWarnings,
			)
		}
		return &ApplyResult{
			Plan:       plan,
			Status:     store.GitSyncStatusPendingApproval,
			CommitSHA:  plan.CommitSHA,
			HasChanges: plan.HasChanges(),
		}, nil
	}

	if err := e.blockedDeleteConflict(ctx, plan, computed.own()); err != nil {
		return failApply(err, store.AuditStatusFailed, store.GitSyncStatusPendingApproval, planAuditDetail(plan, map[string]any{"reason": "foreign_delete_dependents"}))
	}
	if plan.HasConflicts {
		cause := fmt.Errorf("%w: resolve conflicting managed_by entities before applying%s", ErrPlanHasConflicts, conflictPlanSummary(plan))
		return failApply(cause, store.AuditStatusFailed, store.GitSyncStatusPendingApproval, planAuditDetail(plan, map[string]any{"reason": "conflicts"}))
	}
	if plan.HasDeletes && !req.ConfirmDeletes && !(effectiveAutoApply && cfg.AutoApplyDeletes) {
		cause := fmt.Errorf("%w: re-run apply with confirm_deletes=true", ErrDeleteConfirmationRequired)
		return failApply(cause, store.AuditStatusFailed, store.GitSyncStatusPendingApproval, planAuditDetail(plan, map[string]any{"reason": "deletes_need_confirmation"}))
	}
	if plan.HasRepoWarnings {
		if !e.allowInitNonEmptyDir {
			cause := fmt.Errorf("%w: %s", ErrNonEmptyDirDisallowed, core.NonEmptyDirectoryWarning)
			return failApply(cause, store.AuditStatusFailed, store.GitSyncStatusPendingApproval, planAuditDetail(plan, map[string]any{"reason": "non_empty_dir_disabled"}))
		}
		for _, item := range plan.Items {
			if item.EntityType == string(declarative.EntityRepositories) && item.Action == ActionWarning && item.RequiresRepoConfirm {
				if !containsRepoConfirm(req.ConfirmRepoNames, item.Name) {
					cause := fmt.Errorf("%w: confirm_repo_names must include repository %q", ErrRepoConfirmationRequired, item.Name)
					return failApply(cause, store.AuditStatusFailed, store.GitSyncStatusPendingApproval, planAuditDetail(plan, map[string]any{"reason": "repo_confirmation_required", "repository": item.Name}))
				}
			}
		}
	}

	if !plan.HasChanges() && !plan.HasConflicts && !plan.HasRepoWarnings {
		if err := persistPlanState(store.GitSyncStatusNoop, true); err != nil {
			return nil, err
		}
		detail := planAuditDetail(plan, map[string]any{"applied": 0, "skipped": 0, "errors": 0})
		if err := e.recordAudit(ctx, cfg, "sync.apply", trigger, req.Actor, store.AuditStatusNoop, detail, "", e.timestamp().Sub(start).Milliseconds()); err != nil {
			return nil, err
		}
		if e.logger != nil {
			level := slog.LevelDebug
			if trigger == store.AuditTriggerManual {
				level = slog.LevelInfo
			}
			e.logger.Log(ctx, level, "gitops apply noop",
				"sync_id", cfg.ID,
				"sync_name", cfg.Name,
				"trigger", string(trigger),
				"commit", plan.CommitSHA,
			)
		}
		return &ApplyResult{
			Plan:      plan,
			Status:    store.GitSyncStatusNoop,
			CommitSHA: plan.CommitSHA,
		}, nil
	}

	// Re-check delete ownership before making any mutation so a stolen/UI
	// entity aborts the whole apply rather than partially converging.
	if err := e.precheckDeletes(ctx, plan, computed.own()); err != nil {
		return failApply(err, store.AuditStatusFailed, store.GitSyncStatusFailed, planAuditDetail(plan, map[string]any{"reason": "delete_ownership_changed"}))
	}

	applier := &applyRunner{
		engine:        e,
		computed:      computed,
		plan:          plan,
		confirmRepos:  req.ConfirmRepoNames,
		allowNonEmpty: e.allowInitNonEmptyDir,
		redactor:      red,
	}
	result, err := applier.run(ctx)
	if err != nil {
		return failApply(err, store.AuditStatusFailed, store.GitSyncStatusFailed, planAuditDetail(plan, map[string]any{"reason": "apply_failed"}))
	}

	if err := persistPlanState(store.GitSyncStatusSucceeded, true); err != nil {
		return result, err
	}
	detail := planAuditDetail(plan, map[string]any{
		"applied": result.Applied,
		"skipped": result.Skipped,
		"errors":  result.Errors,
		"created": result.Created,
		"updated": result.Updated,
		"deleted": result.Deleted,
	})
	if err := e.recordAudit(ctx, cfg, "sync.apply", trigger, req.Actor, store.AuditStatusSucceeded, detail, "", e.timestamp().Sub(start).Milliseconds()); err != nil {
		return result, err
	}
	if e.logger != nil {
		e.logger.Info("gitops apply succeeded",
			"sync_id", cfg.ID,
			"sync_name", cfg.Name,
			"trigger", string(trigger),
			"commit", plan.CommitSHA,
			"applied", result.Applied,
			"created", result.Created,
			"updated", result.Updated,
			"deleted", result.Deleted,
			"duration_ms", e.timestamp().Sub(start).Milliseconds(),
		)
	}
	result.Status = store.GitSyncStatusSucceeded
	result.CommitSHA = plan.CommitSHA
	result.HasChanges = plan.HasChanges()
	return result, nil
}

func (c *computedPlan) own() string {
	if c == nil || c.cfg == nil {
		return ""
	}
	return managedByFor(c.cfg)
}

func planStatuses(plan *SyncPlan) (string, store.AuditStatus) {
	// Keep non-blocking warnings (e.g. agent_repo_grant_missing) out of
	// pending_approval so plan status matches Apply's noop condition.
	if plan == nil || (!plan.HasChanges() && !plan.HasConflicts && !plan.HasRepoWarnings) {
		return store.GitSyncStatusNoop, store.AuditStatusNoop
	}
	return store.GitSyncStatusPendingApproval, store.AuditStatusPendingApproval
}

func conflictPlanSummary(plan *SyncPlan) string {
	if plan == nil {
		return ""
	}
	parts := make([]string, 0, 2)
	for _, item := range plan.Items {
		if item.Action != ActionConflict {
			continue
		}
		location := item.Location
		if location == "" && item.File != "" {
			if item.Line > 0 {
				location = fmt.Sprintf("%s:%d", item.File, item.Line)
			} else {
				location = item.File
			}
		}
		entry := fmt.Sprintf("%s %q", item.EntityType, item.Name)
		if location != "" {
			entry += " at " + location
		}
		if len(item.Fields) > 0 {
			names := make([]string, 0, len(item.Fields))
			for _, field := range item.Fields {
				names = append(names, field.Field)
			}
			entry += " (fields: " + strings.Join(names, ", ") + ")"
		}
		parts = append(parts, entry)
	}
	if len(parts) == 0 {
		return ""
	}
	return ": " + strings.Join(parts, "; ")
}

func planAuditDetail(plan *SyncPlan, extra map[string]any) map[string]any {
	detail := map[string]any{
		"commit_sha":        "",
		"counts":            map[string]any{},
		"has_conflicts":     false,
		"has_deletes":       false,
		"has_repo_warnings": false,
		"managed_by":        "",
		"applied":           0,
		"skipped":           0,
		"errors":            0,
	}
	if plan != nil {
		detail["commit_sha"] = plan.CommitSHA
		detail["counts"] = countDetail(plan.Counts)
		detail["has_conflicts"] = plan.HasConflicts
		detail["has_deletes"] = plan.HasDeletes
		detail["has_repo_warnings"] = plan.HasRepoWarnings
		detail["managed_by"] = plan.ManagedBy
	}
	for key, value := range extra {
		detail[key] = value
	}
	return detail
}

func wrapValidation(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrValidation) {
		return err
	}
	return fmt.Errorf("%w: %v", ErrValidation, err)
}

func (e *Engine) computePlan(ctx context.Context, cfg *store.GitSync) (*computedPlan, *redactor, error) {
	red := &redactor{}
	pat := ""
	effectiveAuthType := cfg.AuthType
	var provider *store.GitProvider
	if strings.TrimSpace(cfg.ProviderID) != "" {
		loaded, err := e.store.GetGitProviderByID(ctx, cfg.ProviderID)
		if err != nil {
			return nil, red, red.err(fmt.Errorf("gitops sync: load git provider: %w", err))
		}
		provider = loaded
		effectiveAuthType = provider.AuthType
		if effectiveAuthType == store.GitSyncAuthToken && provider.HasAuthSecret {
			secret, err := e.store.DecryptGitProviderAuthSecret(ctx, provider.ID)
			if err != nil {
				return nil, red, red.err(fmt.Errorf("gitops sync: decrypt git provider secret: %w", err))
			}
			pat = string(secret)
			red.add(pat)
		}
	}
	// A provider-stored secret takes precedence; otherwise fall back to the
	// sync-level sealed secret for backward compatibility.
	if pat == "" && effectiveAuthType == store.GitSyncAuthToken && cfg.AuthType == store.GitSyncAuthToken && cfg.HasAuthSecret {
		secret, err := e.store.DecryptGitSyncAuthSecret(ctx, cfg.ID)
		if err != nil {
			return nil, red, red.err(fmt.Errorf("gitops sync: decrypt auth secret: %w", err))
		}
		pat = string(secret)
		red.add(pat)
	}
	if pat == "" && provider == nil && cfg.AuthType == store.GitSyncAuthToken {
		secret, err := e.store.DecryptGitSyncAuthSecret(ctx, cfg.ID)
		if err != nil {
			return nil, red, red.err(fmt.Errorf("gitops sync: decrypt auth secret: %w", err))
		}
		pat = string(secret)
		red.add(pat)
	}
	if e.puller == nil {
		return nil, red, red.err(fmt.Errorf("%w: git puller is not configured", ErrValidation))
	}
	pulled, err := e.puller.Sync(ctx, git.PullRequest{
		SyncID:  cfg.ID,
		RepoURL: cfg.RepoURL,
		Branch:  cfg.Branch,
		PAT:     pat,
	})
	if err != nil {
		return nil, red, red.err(err)
	}
	sopsOpts, hasSOPSKey, keyErr := e.sopsOptionsForPlan(ctx, red)
	if keyErr != nil {
		return nil, red, red.err(keyErr)
	}
	resolver, err := sops.NewResolver(pulled.WorkDir, sopsOpts)
	if err != nil {
		return nil, red, red.err(wrapValidation(err))
	}
	recording := &recordingResolver{base: resolver, redactor: red}
	lookup := e.desiredReferenceLookup(ctx, managedByFor(cfg))
	opts := declarative.ValidationOptions{
		Resolver: recording,
		Lookup:   lookup,
		FilePreprocessor: func(preCtx context.Context, absPath string, raw []byte) ([]byte, error) {
			if !sops.IsSOPSYAML(raw) {
				return raw, nil
			}
			if !hasSOPSKey {
				return nil, fmt.Errorf("SOPS decryption requires an age private key; configure it under Settings → Credentials or set SOPS_AGE_KEY_FILE/SOPS_AGE_KEY")
			}
			decrypted, err := sops.DecryptBytesWithOptions(preCtx, absPath, raw, sopsOpts)
			if err != nil {
				return nil, fmt.Errorf("%w: cannot decrypt SOPS file; check the SOPS age private key under Settings → Credentials", err)
			}
			return decrypted, nil
		},
	}
	bundle, sopsFiles, err := scanBundle(ctx, pulled.WorkDir, cfg.ScanPaths, opts, red)
	if err != nil {
		return nil, red, red.err(wrapValidation(err))
	}
	if err := e.validateBundle(ctx, cfg, bundle, recording); err != nil {
		return nil, red, red.err(wrapValidation(err))
	}
	plan, err := e.buildPlan(ctx, cfg, pulled, bundle, recording, red, sopsFiles)
	if err != nil {
		return nil, red, red.err(wrapValidation(err))
	}
	scrubPlanSecrets(plan, red)
	return &computedPlan{
		cfg:       cfg,
		plan:      plan,
		bundle:    bundle,
		workDir:   pulled.WorkDir,
		resolver:  recording,
		redactor:  red,
		commitSHA: pulled.CommitSHA,
	}, red, nil
}

type planBuilder struct {
	ctx          context.Context
	engine       *Engine
	cfg          *store.GitSync
	own          string
	bundle       *declarative.Bundle
	plan         *SyncPlan
	secretSource declarative.SecretValueResolver
	redactor     *redactor
	sopsFiles    map[string]bool

	reposByName        map[string]*store.Repository
	repoNameByID       map[string]string
	sourcesByName      map[string]*store.Source
	bundleSourceByName map[string]*declarative.SourceSpec
	sourceNameID       map[string]string
	backsByName        map[string]*store.Backup
	hooksByName        map[string]*store.Hook
	jobsByName         map[string]*store.Job
	agentNameByID      map[string]string
	agentIDByName      map[string]string

	repoList   []store.Repository
	sourceList []store.Source
	hookList   []store.Hook
	backupList []store.Backup
	jobList    []store.Job
}

func (e *Engine) buildPlan(ctx context.Context, cfg *store.GitSync, pulled git.PullResult, bundle *declarative.Bundle, secretSource declarative.SecretValueResolver, red *redactor, sopsFiles map[string]bool) (*SyncPlan, error) {
	plan := &SyncPlan{
		SyncID:      cfg.ID,
		SyncName:    cfg.Name,
		ManagedBy:   managedByFor(cfg),
		Description: bundle.Description,
		CommitSHA:   pulled.CommitSHA,
		GeneratedAt: e.timestamp(),
		Items:       []PlanItem{},
	}
	aggregatedYAML, err := renderAggregatedBundleYAML(bundle, red)
	if err != nil {
		return nil, fmt.Errorf("gitops sync: render aggregated bundle YAML: %w", err)
	}
	plan.AggregatedYAML = aggregatedYAML
	builder := &planBuilder{
		ctx:                ctx,
		engine:             e,
		cfg:                cfg,
		own:                plan.ManagedBy,
		bundle:             bundle,
		plan:               plan,
		secretSource:       secretSource,
		redactor:           red,
		sopsFiles:          sopsFiles,
		reposByName:        map[string]*store.Repository{},
		repoNameByID:       map[string]string{},
		sourcesByName:      map[string]*store.Source{},
		bundleSourceByName: map[string]*declarative.SourceSpec{},
		sourceNameID:       map[string]string{},
		backsByName:        map[string]*store.Backup{},
		hooksByName:        map[string]*store.Hook{},
		jobsByName:         map[string]*store.Job{},
		agentNameByID:      map[string]string{},
		agentIDByName:      map[string]string{},
	}
	repos, err := e.store.ListRepositories(ctx)
	if err != nil {
		return nil, err
	}
	builder.repoList = repos
	for i := range repos {
		item := &repos[i]
		builder.reposByName[item.Name] = item
		builder.repoNameByID[item.ID] = item.Name
	}
	sources, err := e.store.ListSources(ctx)
	if err != nil {
		return nil, err
	}
	builder.sourceList = sources
	for i := range sources {
		item := &sources[i]
		builder.sourcesByName[item.Name] = item
		builder.sourceNameID[item.ID] = item.Name
	}
	backups, err := e.store.ListBackups(ctx)
	if err != nil {
		return nil, err
	}
	builder.backupList = backups
	for i := range backups {
		item := &backups[i]
		builder.backsByName[item.Name] = item
	}
	hooks, err := e.store.ListHooks(ctx)
	if err != nil {
		return nil, err
	}
	builder.hookList = hooks
	for i := range hooks {
		item := &hooks[i]
		builder.hooksByName[item.Name] = item
	}
	jobs, err := e.store.ListJobs(ctx)
	if err != nil {
		return nil, err
	}
	builder.jobList = jobs
	for i := range jobs {
		item := &jobs[i]
		builder.jobsByName[item.Name] = item
	}
	agents, err := e.store.ListAgents(ctx)
	if err != nil {
		return nil, err
	}
	for _, agent := range agents {
		builder.agentNameByID[agent.ID] = agent.Name
		builder.agentIDByName[agent.Name] = agent.ID
	}
	for i := range bundle.Sources {
		spec := &bundle.Sources[i]
		builder.bundleSourceByName[spec.Name] = spec
	}

	for _, spec := range bundle.Repositories {
		if err := builder.diffRepository(spec); err != nil {
			return nil, err
		}
	}
	builder.addRepositoryDeletes()
	for _, spec := range bundle.Sources {
		if err := builder.diffSource(spec); err != nil {
			return nil, err
		}
	}
	builder.addSourceDeletes()
	for _, spec := range bundle.Hooks {
		if err := builder.diffHook(spec); err != nil {
			return nil, err
		}
	}
	builder.addHookDeletes()
	for _, spec := range bundle.Backups {
		if err := builder.diffBackup(spec); err != nil {
			return nil, err
		}
	}
	builder.addBackupDeletes()
	for _, spec := range bundle.Jobs {
		if err := builder.diffJob(spec); err != nil {
			return nil, err
		}
	}
	builder.addJobDeletes()
	return plan, nil
}

func (b *planBuilder) addItem(item PlanItem) {
	if item.Fields == nil {
		item.Fields = []FieldDiff{}
	}
	switch item.Action {
	case ActionCreate:
		b.plan.Counts.Create++
	case ActionUpdate:
		b.plan.Counts.Update++
	case ActionDelete:
		b.plan.Counts.Delete++
		b.plan.HasDeletes = true
	case ActionConflict:
		b.plan.Counts.Conflict++
		b.plan.HasConflicts = true
	case ActionWarning:
		b.plan.Counts.Warning++
		if item.EntityType == string(declarative.EntityRepositories) && item.RequiresRepoConfirm {
			b.plan.HasRepoWarnings = true
		}
	}
	b.plan.Items = append(b.plan.Items, item)
}

func (b *planBuilder) addUnchanged() { b.plan.Counts.Unchanged++ }

func (b *planBuilder) conflictItemAt(entityType, name, resourceID, managedBy string, loc declarative.SourceLocation, fields []FieldDiff) {
	fields = b.finalizeFields(loc, fields)
	reason := fmt.Sprintf("managed_by is %q, expected %q", managedBy, b.own)
	item := PlanItem{
		EntityType: entityType,
		Name:       name,
		ResourceID: resourceID,
		Action:     ActionConflict,
		Reason:     reason,
		Fields:     fields,
	}
	if !loc.IsZero() {
		item.File = loc.File
		item.Line = loc.Line
		item.Location = loc.String()
		item.Reason = reason + " at " + loc.String()
	}
	b.addItem(item)
}

func managedByFieldDiff(existing, desired string) FieldDiff {
	return FieldDiff{Field: "managed_by", Old: existing, New: desired}
}

func (b *planBuilder) diffRepository(spec declarative.RepositorySpec) error {
	existing := b.reposByName[spec.Name]
	if existing != nil && existing.ManagedBy != b.own {
		fields := []FieldDiff{managedByFieldDiff(existing.ManagedBy, b.own)}
		if repoType := store.RepoType(spec.Type); existing.Type != repoType {
			fields = append(fields, FieldDiff{Field: "type", Old: string(existing.Type), New: spec.Type})
		}
		computed, err := b.repositoryUpdateFields(spec, existing)
		if err != nil {
			return err
		}
		fields = append(fields, computed...)
		b.conflictItemAt(string(declarative.EntityRepositories), spec.Name, existing.ID, existing.ManagedBy, spec.SourceLocation, fields)
		return nil
	}
	repoType := store.RepoType(spec.Type)
	warning := ""
	probeAction := "init"
	if repoType == store.RepoTypeLocal {
		onboarding, err := core.PlanLocalRepositoryOnboarding(spec.Location, b.engine.allowInitNonEmptyDir, "", spec.Name)
		if err != nil {
			return fmt.Errorf("%w: cannot inspect repository %q location", ErrValidation, spec.Name)
		}
		if onboarding.Info.State == core.RepositoryPathNotDirectory {
			return fmt.Errorf("%w: repository %q location exists but is not a directory", ErrValidation, spec.Name)
		}
		warning = onboarding.Warning
		probeAction = string(onboarding.Action)
	}

	if existing == nil {
		fields := []FieldDiff{
			{Field: "type", Old: nil, New: spec.Type},
			{Field: "location", Old: nil, New: spec.Location},
		}
		if spec.Password != "" {
			fields = append(fields, FieldDiff{Field: "password", Old: nil, New: "***", Secret: true})
		}
		fields = b.finalizeFields(spec.SourceLocation, fields)
		if warning != "" {
			b.addItem(PlanItem{
				EntityType:          string(declarative.EntityRepositories),
				Name:                spec.Name,
				Action:              ActionWarning,
				Reason:              warning,
				Fields:              fields,
				RequiresRepoConfirm: true,
			})
			return nil
		}
		b.addItem(PlanItem{
			EntityType: string(declarative.EntityRepositories),
			Name:       spec.Name,
			Action:     ActionCreate,
			Reason:     fmt.Sprintf("new repository (%s)", probeAction),
			Fields:     fields,
		})
		return nil
	}

	if repoType != existing.Type {
		return fmt.Errorf("%w: repository %q type cannot be changed", ErrValidation, spec.Name)
	}
	fields, err := b.repositoryUpdateFields(spec, existing)
	if err != nil {
		return err
	}
	fields = b.finalizeFields(spec.SourceLocation, fields)
	if warning != "" {
		b.addItem(PlanItem{
			EntityType:          string(declarative.EntityRepositories),
			Name:                spec.Name,
			ResourceID:          existing.ID,
			Action:              ActionWarning,
			Reason:              warning,
			Fields:              fields,
			RequiresRepoConfirm: true,
		})
		return nil
	}
	if len(fields) == 0 {
		b.addUnchanged()
		return nil
	}
	b.addItem(PlanItem{
		EntityType: string(declarative.EntityRepositories),
		Name:       spec.Name,
		ResourceID: existing.ID,
		Action:     ActionUpdate,
		Reason:     "repository fields changed",
		Fields:     fields,
	})
	return nil
}

func (b *planBuilder) repositoryUpdateFields(spec declarative.RepositorySpec, existing *store.Repository) ([]FieldDiff, error) {
	fields := []FieldDiff{}
	if existing.Location != spec.Location {
		fields = append(fields, FieldDiff{Field: "location", Old: existing.Location, New: spec.Location})
	}
	if spec.Password != "" {
		resolved, err := declarative.ResolveSecret(b.ctx, spec.Password, b.secretSource)
		if err != nil {
			return nil, err
		}
		b.redactor.add(resolved)
		existingPassword, err := b.engine.store.DecryptRepositoryPassword(existing)
		if err != nil {
			return nil, fmt.Errorf("gitops sync: decrypt repository %q password: %w", existing.Name, err)
		}
		if string(existingPassword) != resolved {
			fields = append(fields, FieldDiff{Field: "password", Old: "***", New: "***", Secret: true})
		}
	}
	repoType := store.RepoType(spec.Type)
	if repoType == store.RepoTypeREST {
		auth, err := resolveRepositoryRestAuth(b.ctx, b.engine.store, b.secretSource, b.redactor, spec, repoType, existing)
		if err != nil {
			return nil, err
		}
		existingEnabled := strings.TrimSpace(existing.RestUsername) != "" && !existing.RestPassword.Empty()
		if existingEnabled != auth.Enabled {
			fields = append(fields, FieldDiff{Field: "rest_auth_enabled", Old: existingEnabled, New: auth.Enabled})
		}
		if auth.Enabled {
			if existing.RestUsername != auth.Username {
				fields = append(fields, FieldDiff{Field: "rest_username", Old: existing.RestUsername, New: auth.Username})
			}
			if auth.PasswordProvided {
				changed := existing.RestPassword.Empty()
				if !changed {
					existingRestPassword, err := b.engine.store.DecryptRepositoryRestPassword(existing)
					if err != nil {
						return nil, fmt.Errorf("gitops sync: decrypt repository %q REST password: %w", existing.Name, err)
					}
					b.redactor.add(string(existingRestPassword))
					changed = string(existingRestPassword) != auth.Password
				}
				if changed {
					fields = append(fields, FieldDiff{Field: "rest_password", Old: "***", New: "***", Secret: true})
				}
			}
		} else {
			if strings.TrimSpace(existing.RestUsername) != "" {
				fields = append(fields, FieldDiff{Field: "rest_username", Old: existing.RestUsername, New: ""})
			}
			if !existing.RestPassword.Empty() {
				fields = append(fields, FieldDiff{Field: "rest_password", Old: "***", New: "", Secret: true})
			}
		}
	}
	return fields, nil
}

func (b *planBuilder) foreignBackupsForRepo(repoID string) []store.Backup {
	var foreign []store.Backup
	for i := range b.backupList {
		backup := &b.backupList[i]
		if backup.RepoID == repoID && backup.ManagedBy != b.own {
			foreign = append(foreign, *backup)
		}
	}
	return foreign
}

func (b *planBuilder) foreignBackupsForSource(sourceID string) []store.Backup {
	var foreign []store.Backup
	for i := range b.backupList {
		backup := &b.backupList[i]
		if backup.SourceID == sourceID && backup.ManagedBy != b.own {
			foreign = append(foreign, *backup)
		}
	}
	return foreign
}

func foreignBackupSummary(backups []store.Backup) string {
	parts := make([]string, 0, len(backups))
	for _, backup := range backups {
		parts = append(parts, fmt.Sprintf("%q (managed_by=%q)", backup.Name, backup.ManagedBy))
	}
	return strings.Join(parts, ", ")
}

func (b *planBuilder) addRepositoryDeletes() {
	declared := make(map[string]struct{}, len(b.bundle.Repositories))
	for _, spec := range b.bundle.Repositories {
		declared[spec.Name] = struct{}{}
	}
	for i := range b.repoList {
		repo := &b.repoList[i]
		if repo.ManagedBy != b.own {
			continue
		}
		if _, ok := declared[repo.Name]; ok {
			continue
		}
		if foreign := b.foreignBackupsForRepo(repo.ID); len(foreign) > 0 {
			b.addItem(PlanItem{
				EntityType:    string(declarative.EntityRepositories),
				Name:          repo.Name,
				ResourceID:    repo.ID,
				Action:        ActionConflict,
				Reason:        fmt.Sprintf("cannot delete repository: referenced by foreign-managed backup(s) %s", foreignBackupSummary(foreign)),
				blockedDelete: true,
			})
			continue
		}
		b.addItem(PlanItem{
			EntityType: string(declarative.EntityRepositories),
			Name:       repo.Name,
			ResourceID: repo.ID,
			Action:     ActionDelete,
			Reason:     "repository no longer declared in Git (SQLite detach only)",
		})
	}
}

func (b *planBuilder) diffSource(spec declarative.SourceSpec) error {
	existing := b.sourcesByName[spec.Name]
	if existing != nil && existing.ManagedBy != b.own {
		b.conflictItemAt(string(declarative.EntitySources), spec.Name, existing.ID, existing.ManagedBy, spec.SourceLocation,
			append([]FieldDiff{managedByFieldDiff(existing.ManagedBy, b.own)}, b.sourceUpdateFields(spec, existing)...))
		return nil
	}
	if existing == nil {
		fields := []FieldDiff{{Field: "paths", Old: nil, New: normalizeStrings(spec.Paths)}}
		if len(spec.Excludes) > 0 {
			fields = append(fields, FieldDiff{Field: "excludes", Old: nil, New: normalizeStrings(spec.Excludes)})
		}
		if agentName := strings.TrimSpace(spec.AgentName); agentName != "" {
			fields = append(fields, FieldDiff{Field: "agent_name", Old: nil, New: agentName})
		}
		fields = b.finalizeFields(spec.SourceLocation, fields)
		b.addItem(PlanItem{
			EntityType: string(declarative.EntitySources),
			Name:       spec.Name,
			Action:     ActionCreate,
			Reason:     "new source",
			Fields:     fields,
		})
		return nil
	}
	fields := b.finalizeFields(spec.SourceLocation, b.sourceUpdateFields(spec, existing))
	if len(fields) == 0 {
		b.addUnchanged()
		return nil
	}
	b.addItem(PlanItem{
		EntityType: string(declarative.EntitySources),
		Name:       spec.Name,
		ResourceID: existing.ID,
		Action:     ActionUpdate,
		Reason:     "source fields changed",
		Fields:     fields,
	})
	return nil
}

func (b *planBuilder) sourceUpdateFields(spec declarative.SourceSpec, existing *store.Source) []FieldDiff {
	fields := []FieldDiff{}
	if !stringSlicesEqual(existing.Paths, spec.Paths) {
		fields = append(fields, FieldDiff{Field: "paths", Old: normalizeStrings(existing.Paths), New: normalizeStrings(spec.Paths)})
	}
	if !stringSlicesEqual(existing.Excludes, spec.Excludes) {
		fields = append(fields, FieldDiff{Field: "excludes", Old: normalizeStrings(existing.Excludes), New: normalizeStrings(spec.Excludes)})
	}
	existingAgentName := ""
	if existing.AgentID != "" {
		existingAgentName = b.agentNameByID[existing.AgentID]
	}
	desiredAgentName := strings.TrimSpace(spec.AgentName)
	if existingAgentName != desiredAgentName {
		fields = append(fields, FieldDiff{Field: "agent_name", Old: existingAgentName, New: desiredAgentName})
	}
	return fields
}

func (b *planBuilder) addSourceDeletes() {
	declared := make(map[string]struct{}, len(b.bundle.Sources))
	for _, spec := range b.bundle.Sources {
		declared[spec.Name] = struct{}{}
	}
	for i := range b.sourceList {
		source := &b.sourceList[i]
		if source.ManagedBy != b.own {
			continue
		}
		if _, ok := declared[source.Name]; ok {
			continue
		}
		if foreign := b.foreignBackupsForSource(source.ID); len(foreign) > 0 {
			b.addItem(PlanItem{
				EntityType:    string(declarative.EntitySources),
				Name:          source.Name,
				ResourceID:    source.ID,
				Action:        ActionConflict,
				Reason:        fmt.Sprintf("cannot delete source: referenced by foreign-managed backup(s) %s", foreignBackupSummary(foreign)),
				blockedDelete: true,
			})
			continue
		}
		b.addItem(PlanItem{
			EntityType: string(declarative.EntitySources),
			Name:       source.Name,
			ResourceID: source.ID,
			Action:     ActionDelete,
			Reason:     "source no longer declared in Git",
		})
	}
}

func (b *planBuilder) diffHook(spec declarative.HookSpec) error {
	existing := b.hooksByName[spec.Name]
	if existing != nil && existing.ManagedBy != b.own {
		fields, err := b.hookConflictFields(spec, existing)
		if err != nil {
			return err
		}
		b.conflictItemAt(string(declarative.EntityHooks), spec.Name, existing.ID, existing.ManagedBy, spec.SourceLocation, fields)
		return nil
	}
	desiredCfg, err := hookConfigFromSpec(spec)
	if err != nil {
		return err
	}
	if existing == nil {
		fields := []FieldDiff{{Field: "enabled", Old: nil, New: spec.Enabled}}
		for _, key := range []string{"url", "method", "headers", "body_template", "secret_header", "secret_prefix"} {
			if value, ok := desiredCfg[key]; ok {
				field := FieldDiff{Field: "http." + key, Old: nil, New: value}
				switch key {
				case "headers":
					field.New = maskHeadersValue(value)
					field.Secret = true
				case "body_template":
					field.New = maskBodyTemplateValue(value)
					field.Secret = true
				}
				fields = append(fields, field)
			}
		}
		if spec.HTTP.Secret != "" {
			fields = append(fields, FieldDiff{Field: "http.secret", Old: nil, New: "***", Secret: true})
		}
		fields = b.finalizeFields(spec.SourceLocation, fields)
		b.addItem(PlanItem{
			EntityType: string(declarative.EntityHooks),
			Name:       spec.Name,
			Action:     ActionCreate,
			Reason:     "new hook",
			Fields:     fields,
		})
		return nil
	}
	existingCfg, err := hookConfigFromStored(existing.Config)
	if err != nil {
		return err
	}
	fields := []FieldDiff{}
	if existing.Enabled != spec.Enabled {
		fields = append(fields, FieldDiff{Field: "enabled", Old: existing.Enabled, New: spec.Enabled})
	}
	for _, key := range []string{"url", "method", "headers", "body_template", "secret_header", "secret_prefix"} {
		oldValue, oldOK := existingCfg[key]
		newValue, newOK := desiredCfg[key]
		if oldOK != newOK || canonicalJSON(oldValue) != canonicalJSON(newValue) {
			field := FieldDiff{Field: "http." + key}
			if oldOK {
				field.Old = oldValue
			}
			if newOK {
				field.New = newValue
			}
			switch key {
			case "headers":
				field.Old = maskHeadersValue(field.Old)
				field.New = maskHeadersValue(field.New)
				field.Secret = true
			case "body_template":
				field.Old = maskBodyTemplateValue(field.Old)
				field.New = maskBodyTemplateValue(field.New)
				field.Secret = true
			}
			fields = append(fields, field)
		}
	}
	if spec.HTTP.Secret != "" {
		resolved, err := declarative.ResolveSecret(b.ctx, spec.HTTP.Secret, b.secretSource)
		if err != nil {
			return err
		}
		b.redactor.add(resolved)
		secretChanged := true
		if existing.HasSecret {
			oldSecret, err := b.engine.store.DecryptHookSecret(b.ctx, existing.ID)
			if err != nil {
				return fmt.Errorf("gitops sync: decrypt hook %q secret: %w", existing.Name, err)
			}
			secretChanged = string(oldSecret) != resolved
		}
		if secretChanged {
			fields = append(fields, FieldDiff{Field: "http.secret", Old: "***", New: "***", Secret: true})
		}
	}
	fields = b.finalizeFields(spec.SourceLocation, fields)
	if len(fields) == 0 {
		b.addUnchanged()
		return nil
	}
	b.addItem(PlanItem{
		EntityType: string(declarative.EntityHooks),
		Name:       spec.Name,
		ResourceID: existing.ID,
		Action:     ActionUpdate,
		Reason:     "hook fields changed",
		Fields:     fields,
	})
	return nil
}

func (b *planBuilder) hookConflictFields(spec declarative.HookSpec, existing *store.Hook) ([]FieldDiff, error) {
	desiredCfg, err := hookConfigFromSpec(spec)
	if err != nil {
		return nil, err
	}
	existingCfg, err := hookConfigFromStored(existing.Config)
	if err != nil {
		return nil, err
	}
	fields := []FieldDiff{managedByFieldDiff(existing.ManagedBy, b.own)}
	if existing.Enabled != spec.Enabled {
		fields = append(fields, FieldDiff{Field: "enabled", Old: existing.Enabled, New: spec.Enabled})
	}
	for _, key := range []string{"url", "method", "headers", "body_template", "secret_header", "secret_prefix"} {
		oldValue, oldOK := existingCfg[key]
		newValue, newOK := desiredCfg[key]
		if oldOK != newOK || canonicalJSON(oldValue) != canonicalJSON(newValue) {
			field := FieldDiff{Field: "http." + key}
			if oldOK {
				field.Old = oldValue
			}
			if newOK {
				field.New = newValue
			}
			switch key {
			case "headers":
				field.Old = maskHeadersValue(field.Old)
				field.New = maskHeadersValue(field.New)
				field.Secret = true
			case "body_template":
				field.Old = maskBodyTemplateValue(field.Old)
				field.New = maskBodyTemplateValue(field.New)
				field.Secret = true
			}
			fields = append(fields, field)
		}
	}
	if spec.HTTP.Secret != "" {
		if resolved, err := declarative.ResolveSecret(b.ctx, spec.HTTP.Secret, b.secretSource); err != nil {
			return nil, err
		} else {
			b.redactor.add(resolved)
		}
		fields = append(fields, FieldDiff{Field: "http.secret", Old: "***", New: "***", Secret: true})
	}
	return fields, nil
}

func (b *planBuilder) addHookDeletes() {
	declared := make(map[string]struct{}, len(b.bundle.Hooks))
	for _, spec := range b.bundle.Hooks {
		declared[spec.Name] = struct{}{}
	}
	for i := range b.hookList {
		hook := &b.hookList[i]
		if hook.ManagedBy != b.own {
			continue
		}
		if _, ok := declared[hook.Name]; ok {
			continue
		}
		b.addItem(PlanItem{
			EntityType: string(declarative.EntityHooks),
			Name:       hook.Name,
			ResourceID: hook.ID,
			Action:     ActionDelete,
			Reason:     "hook no longer declared in Git",
		})
	}
}

func (b *planBuilder) diffBackup(spec declarative.BackupSpec) error {
	existing := b.backsByName[spec.Name]
	desiredRetention := retentionMap(spec.Retention)
	if existing != nil && existing.ManagedBy != b.own {
		fields := append([]FieldDiff{managedByFieldDiff(existing.ManagedBy, b.own)}, b.backupUpdateFields(spec, existing, desiredRetention)...)
		b.conflictItemAt(string(declarative.EntityBackups), spec.Name, existing.ID, existing.ManagedBy, spec.SourceLocation, fields)
		return nil
	}
	if existing == nil {
		fields := []FieldDiff{{Field: "repo_name", Old: nil, New: spec.RepoName}}
		if spec.SourceName != "" {
			fields = append(fields, FieldDiff{Field: "source_name", Old: nil, New: spec.SourceName})
		} else {
			fields = append(fields, FieldDiff{Field: "paths", Old: nil, New: normalizeStrings(spec.Paths)})
		}
		if len(spec.Excludes) > 0 {
			fields = append(fields, FieldDiff{Field: "excludes", Old: nil, New: normalizeStrings(spec.Excludes)})
		}
		if len(spec.IExcludes) > 0 {
			fields = append(fields, FieldDiff{Field: "iexcludes", Old: nil, New: normalizeStrings(spec.IExcludes)})
		}
		if len(spec.ExcludeFiles) > 0 {
			fields = append(fields, FieldDiff{Field: "exclude_files", Old: nil, New: normalizeStrings(spec.ExcludeFiles)})
		}
		if spec.ExcludeCaches {
			fields = append(fields, FieldDiff{Field: "exclude_caches", Old: nil, New: true})
		}
		if len(spec.ExcludeIfPresent) > 0 {
			fields = append(fields, FieldDiff{Field: "exclude_if_present", Old: nil, New: normalizeStrings(spec.ExcludeIfPresent)})
		}
		if spec.ExcludeLargerThan != "" {
			fields = append(fields, FieldDiff{Field: "exclude_larger_than", Old: nil, New: spec.ExcludeLargerThan})
		}
		if spec.OneFileSystem {
			fields = append(fields, FieldDiff{Field: "one_file_system", Old: nil, New: true})
		}
		if spec.Host != "" {
			fields = append(fields, FieldDiff{Field: "host", Old: nil, New: spec.Host})
		}
		if comp := normalizedCompression(spec.Compression); comp != core.DefaultCompression {
			fields = append(fields, FieldDiff{Field: "compression", Old: nil, New: comp})
		}
		if spec.SkipIfUnchanged {
			fields = append(fields, FieldDiff{Field: "skip_if_unchanged", Old: nil, New: true})
		}
		if spec.LimitUpload > 0 {
			fields = append(fields, FieldDiff{Field: "limit_upload", Old: nil, New: spec.LimitUpload})
		}
		if spec.LimitDownload > 0 {
			fields = append(fields, FieldDiff{Field: "limit_download", Old: nil, New: spec.LimitDownload})
		}
		if spec.ReadConcurrency > 0 {
			fields = append(fields, FieldDiff{Field: "read_concurrency", Old: nil, New: spec.ReadConcurrency})
		}
		desiredAgentName := b.desiredBackupAgentName(spec)
		if desiredAgentName != "" {
			fields = append(fields, FieldDiff{Field: "agent_name", Old: nil, New: desiredAgentName})
		}
		if len(spec.Tags) > 0 {
			fields = append(fields, FieldDiff{Field: "tags", Old: nil, New: normalizeStrings(spec.Tags)})
		}
		if !spec.Retention.IsZero() {
			fields = append(fields, FieldDiff{Field: "retention", Old: nil, New: desiredRetention})
		}
		if spec.On != nil {
			fields = append(fields, FieldDiff{Field: "on", Old: nil, New: desiredScheduleConfig(spec.On)})
		}
		fields = b.finalizeFields(spec.SourceLocation, fields)
		b.addItem(PlanItem{
			EntityType: string(declarative.EntityBackups),
			Name:       spec.Name,
			Action:     ActionCreate,
			Reason:     "new backup",
			Fields:     fields,
		})
		if warning, err := b.backupGrantWarning(spec, nil); err != nil {
			return err
		} else if warning != nil {
			b.addItem(*warning)
		}
		return nil
	}

	fields := b.finalizeFields(spec.SourceLocation, b.backupUpdateFields(spec, existing, desiredRetention))
	if len(fields) == 0 {
		b.addUnchanged()
		if warning, err := b.backupGrantWarning(spec, existing); err != nil {
			return err
		} else if warning != nil {
			b.addItem(*warning)
		}
		return nil
	}
	b.addItem(PlanItem{
		EntityType: string(declarative.EntityBackups),
		Name:       spec.Name,
		ResourceID: existing.ID,
		Action:     ActionUpdate,
		Reason:     "backup fields changed",
		Fields:     fields,
	})
	if warning, err := b.backupGrantWarning(spec, existing); err != nil {
		return err
	} else if warning != nil {
		b.addItem(*warning)
	}
	return nil
}

func (b *planBuilder) backupUpdateFields(spec declarative.BackupSpec, existing *store.Backup, desiredRetention map[string]any) []FieldDiff {
	existingRepoName := b.repoNameByID[existing.RepoID]
	existingSourceName := ""
	if existing.SourceID != "" {
		existingSourceName = b.sourceNameID[existing.SourceID]
	}
	existingAgentName := ""
	if existing.AgentID != "" {
		existingAgentName = b.agentNameByID[existing.AgentID]
	}
	fields := []FieldDiff{}
	if existingRepoName != spec.RepoName {
		fields = append(fields, FieldDiff{Field: "repo_name", Old: existingRepoName, New: spec.RepoName})
	}
	if spec.SourceName != "" {
		if existingSourceName != spec.SourceName {
			fields = append(fields, FieldDiff{Field: "source_name", Old: existingSourceName, New: spec.SourceName})
		}
	} else {
		if existingSourceName != "" {
			fields = append(fields, FieldDiff{Field: "source_name", Old: existingSourceName, New: ""})
		}
		if existingSourceName != "" || !stringSlicesEqual(existing.Sources, spec.Paths) {
			fields = append(fields, FieldDiff{Field: "paths", Old: normalizeStrings(existing.Sources), New: normalizeStrings(spec.Paths)})
		}
	}
	if !stringSlicesEqual(existing.Excludes, spec.Excludes) {
		fields = append(fields, FieldDiff{Field: "excludes", Old: normalizeStrings(existing.Excludes), New: normalizeStrings(spec.Excludes)})
	}
	if !stringSlicesEqual(existing.IExcludes, spec.IExcludes) {
		fields = append(fields, FieldDiff{Field: "iexcludes", Old: normalizeStrings(existing.IExcludes), New: normalizeStrings(spec.IExcludes)})
	}
	if !stringSlicesEqual(existing.ExcludeFiles, spec.ExcludeFiles) {
		fields = append(fields, FieldDiff{Field: "exclude_files", Old: normalizeStrings(existing.ExcludeFiles), New: normalizeStrings(spec.ExcludeFiles)})
	}
	if existing.ExcludeCaches != spec.ExcludeCaches {
		fields = append(fields, FieldDiff{Field: "exclude_caches", Old: existing.ExcludeCaches, New: spec.ExcludeCaches})
	}
	if !stringSlicesEqual(existing.ExcludeIfPresent, spec.ExcludeIfPresent) {
		fields = append(fields, FieldDiff{Field: "exclude_if_present", Old: normalizeStrings(existing.ExcludeIfPresent), New: normalizeStrings(spec.ExcludeIfPresent)})
	}
	if strings.TrimSpace(existing.ExcludeLargerThan) != strings.TrimSpace(spec.ExcludeLargerThan) {
		fields = append(fields, FieldDiff{Field: "exclude_larger_than", Old: existing.ExcludeLargerThan, New: strings.TrimSpace(spec.ExcludeLargerThan)})
	}
	if existing.OneFileSystem != spec.OneFileSystem {
		fields = append(fields, FieldDiff{Field: "one_file_system", Old: existing.OneFileSystem, New: spec.OneFileSystem})
	}
	if strings.TrimSpace(existing.Host) != strings.TrimSpace(spec.Host) {
		fields = append(fields, FieldDiff{Field: "host", Old: existing.Host, New: strings.TrimSpace(spec.Host)})
	}
	if normalizedCompression(existing.Compression) != normalizedCompression(spec.Compression) {
		fields = append(fields, FieldDiff{Field: "compression", Old: normalizedCompression(existing.Compression), New: normalizedCompression(spec.Compression)})
	}
	if existing.SkipIfUnchanged != spec.SkipIfUnchanged {
		fields = append(fields, FieldDiff{Field: "skip_if_unchanged", Old: existing.SkipIfUnchanged, New: spec.SkipIfUnchanged})
	}
	if existing.LimitUpload != spec.LimitUpload {
		fields = append(fields, FieldDiff{Field: "limit_upload", Old: existing.LimitUpload, New: spec.LimitUpload})
	}
	if existing.LimitDownload != spec.LimitDownload {
		fields = append(fields, FieldDiff{Field: "limit_download", Old: existing.LimitDownload, New: spec.LimitDownload})
	}
	if existing.ReadConcurrency != spec.ReadConcurrency {
		fields = append(fields, FieldDiff{Field: "read_concurrency", Old: existing.ReadConcurrency, New: spec.ReadConcurrency})
	}
	desiredAgentName := b.desiredBackupAgentName(spec)
	if existingAgentName != desiredAgentName {
		fields = append(fields, FieldDiff{Field: "agent_name", Old: existingAgentName, New: desiredAgentName})
	}
	if !stringSlicesEqual(existing.Tags, spec.Tags) {
		fields = append(fields, FieldDiff{Field: "tags", Old: normalizeStrings(existing.Tags), New: normalizeStrings(spec.Tags)})
	}
	if canonicalJSON(existing.Retention) != canonicalJSON(desiredRetention) {
		fields = append(fields, FieldDiff{Field: "retention", Old: existing.Retention, New: desiredRetention})
	}
	if !scheduleEqual(existing.Schedule, spec.On) {
		fields = append(fields, FieldDiff{Field: "on", Old: scheduleConfig(existing.Schedule), New: desiredScheduleConfig(spec.On)})
	}
	return fields
}

func normalizedCompression(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return core.DefaultCompression
	}
	return trimmed
}

func (b *planBuilder) desiredBackupAgentName(spec declarative.BackupSpec) string {
	if name := strings.TrimSpace(spec.AgentName); name != "" {
		return name
	}
	if sourceName := strings.TrimSpace(spec.SourceName); sourceName != "" {
		if source := b.bundleSourceByName[sourceName]; source != nil {
			return strings.TrimSpace(source.AgentName)
		}
		if source := b.sourcesByName[sourceName]; source != nil && strings.TrimSpace(source.AgentID) != "" {
			return b.agentNameByID[strings.TrimSpace(source.AgentID)]
		}
	}
	return ""
}

func (b *planBuilder) backupGrantWarning(spec declarative.BackupSpec, existing *store.Backup) (*PlanItem, error) {
	agentName := b.desiredBackupAgentName(spec)
	if agentName == "" {
		return nil, nil
	}
	agentID := b.agentIDByName[agentName]
	if agentID == "" {
		return nil, nil
	}
	repo := b.reposByName[spec.RepoName]
	granted := false
	if repo != nil {
		if _, err := b.engine.store.GetGrant(b.ctx, agentID, repo.ID); err == nil {
			granted = true
		} else if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
	}
	if granted {
		return nil, nil
	}
	resourceID := ""
	if existing != nil {
		resourceID = existing.ID
	}
	item := PlanItem{
		EntityType:          string(declarative.EntityBackups),
		Name:                spec.Name,
		ResourceID:          resourceID,
		Action:              ActionWarning,
		Reason:              fmt.Sprintf("agent %q is not authorized for repository %q; grant append_only access before running", agentName, spec.RepoName),
		Fields:              []FieldDiff{},
		RequiresRepoConfirm: false,
	}
	if !spec.SourceLocation.IsZero() {
		item.File = spec.SourceLocation.File
		item.Line = spec.SourceLocation.Line
		item.Location = spec.SourceLocation.String()
	}
	return &item, nil
}

func (b *planBuilder) addBackupDeletes() {
	declared := make(map[string]struct{}, len(b.bundle.Backups))
	for _, spec := range b.bundle.Backups {
		declared[spec.Name] = struct{}{}
	}
	for i := range b.backupList {
		backup := &b.backupList[i]
		if backup.ManagedBy != b.own {
			continue
		}
		if _, ok := declared[backup.Name]; ok {
			continue
		}
		b.addItem(PlanItem{
			EntityType: string(declarative.EntityBackups),
			Name:       backup.Name,
			ResourceID: backup.ID,
			Action:     ActionDelete,
			Reason:     "backup no longer declared in Git",
		})
	}
}

func (b *planBuilder) diffJob(spec declarative.JobSpec) error {
	existing := b.jobsByName[spec.Name]
	compiled, err := job.CompileJobYAML(b.ctx, &spec.JobYAML, newBundleJobResolver(b.bundle, b.engine.store))
	if err != nil {
		return fmt.Errorf("%w: job %q: %v", ErrValidation, spec.Name, err)
	}
	desiredDefinition := compiled.DefinitionMap()
	desiredHooks := compiled.HooksMap()
	if existing != nil && existing.ManagedBy != b.own {
		fields := append([]FieldDiff{managedByFieldDiff(existing.ManagedBy, b.own)}, jobUpdateFields(compiled, desiredDefinition, desiredHooks, existing)...)
		b.conflictItemAt(string(declarative.EntityJobs), spec.Name, existing.ID, existing.ManagedBy, spec.SourceLocation, fields)
		return nil
	}
	if existing == nil {
		fields := []FieldDiff{{Field: "steps", Old: nil, New: desiredDefinition}}
		if len(desiredHooks) > 0 {
			fields = append(fields, FieldDiff{Field: "hooks", Old: nil, New: desiredHooks})
		}
		if compiled.On != nil {
			fields = append(fields, FieldDiff{Field: "on", Old: nil, New: desiredScheduleConfig(compiled.On)})
		}
		fields = b.finalizeFields(spec.SourceLocation, fields)
		b.addItem(PlanItem{
			EntityType: string(declarative.EntityJobs),
			Name:       spec.Name,
			Action:     ActionCreate,
			Reason:     "new job",
			Fields:     fields,
		})
		return nil
	}
	fields := b.finalizeFields(spec.SourceLocation, jobUpdateFields(compiled, desiredDefinition, desiredHooks, existing))
	if len(fields) == 0 {
		b.addUnchanged()
		return nil
	}
	b.addItem(PlanItem{
		EntityType: string(declarative.EntityJobs),
		Name:       spec.Name,
		ResourceID: existing.ID,
		Action:     ActionUpdate,
		Reason:     "job fields changed",
		Fields:     fields,
	})
	return nil
}

func jobUpdateFields(compiled *job.CompiledJob, desiredDefinition, desiredHooks map[string]any, existing *store.Job) []FieldDiff {
	fields := []FieldDiff{}
	if existing.Mode != store.JobModeGraph {
		fields = append(fields, FieldDiff{Field: "mode", Old: existing.Mode, New: store.JobModeGraph})
	}
	if !scheduleEqual(existing.Schedule, compiled.On) {
		fields = append(fields, FieldDiff{Field: "on", Old: scheduleConfig(existing.Schedule), New: desiredScheduleConfig(compiled.On)})
	}
	if canonicalJSON(existing.Hooks) != canonicalJSON(desiredHooks) {
		fields = append(fields, FieldDiff{Field: "hooks", Old: existing.Hooks, New: desiredHooks})
	}
	if canonicalJSON(existing.Definition) != canonicalJSON(desiredDefinition) {
		fields = append(fields, FieldDiff{Field: "steps", Old: existing.Definition, New: desiredDefinition})
	}
	return fields
}

func (b *planBuilder) addJobDeletes() {
	declared := make(map[string]struct{}, len(b.bundle.Jobs))
	for _, spec := range b.bundle.Jobs {
		declared[spec.Name] = struct{}{}
	}
	for i := range b.jobList {
		jobItem := &b.jobList[i]
		if jobItem.ManagedBy != b.own {
			continue
		}
		if _, ok := declared[jobItem.Name]; ok {
			continue
		}
		b.addItem(PlanItem{
			EntityType: string(declarative.EntityJobs),
			Name:       jobItem.Name,
			ResourceID: jobItem.ID,
			Action:     ActionDelete,
			Reason:     "job no longer declared in Git",
		})
	}
}

func (e *Engine) foreignBackupsForRepo(ctx context.Context, repoID, own string) ([]store.Backup, error) {
	backups, err := e.store.ListBackups(ctx)
	if err != nil {
		return nil, err
	}
	var foreign []store.Backup
	for i := range backups {
		backup := &backups[i]
		if backup.RepoID == repoID && backup.ManagedBy != own {
			foreign = append(foreign, *backup)
		}
	}
	return foreign, nil
}

func (e *Engine) foreignBackupsForSource(ctx context.Context, sourceID, own string) ([]store.Backup, error) {
	backups, err := e.store.ListBackups(ctx)
	if err != nil {
		return nil, err
	}
	var foreign []store.Backup
	for i := range backups {
		backup := &backups[i]
		if backup.SourceID == sourceID && backup.ManagedBy != own {
			foreign = append(foreign, *backup)
		}
	}
	return foreign, nil
}

func (e *Engine) blockedDeleteConflict(ctx context.Context, plan *SyncPlan, own string) error {
	for _, item := range plan.Items {
		if !item.blockedDelete {
			continue
		}
		var (
			foreign []store.Backup
			err     error
		)
		switch item.EntityType {
		case string(declarative.EntityRepositories):
			foreign, err = e.foreignBackupsForRepo(ctx, item.ResourceID, own)
		case string(declarative.EntitySources):
			foreign, err = e.foreignBackupsForSource(ctx, item.ResourceID, own)
		}
		if err != nil {
			return err
		}
		if len(foreign) > 0 {
			return fmt.Errorf("%w: %s %q is referenced by foreign-managed backup(s) %s",
				ErrManagedByConflict, item.EntityType, item.Name, foreignBackupSummary(foreign))
		}
		return fmt.Errorf("%w: %s", ErrManagedByConflict, item.Reason)
	}
	return nil
}

func (e *Engine) precheckDeletes(ctx context.Context, plan *SyncPlan, own string) error {
	for _, item := range plan.Items {
		if item.Action != ActionDelete {
			continue
		}
		managedBy, exists, err := e.lookupManagedBy(ctx, item.EntityType, item.ResourceID)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if managedBy != own {
			return fmt.Errorf("%w: %s %q is managed by %q", ErrManagedByConflict, item.EntityType, item.Name, managedBy)
		}
		switch item.EntityType {
		case string(declarative.EntityRepositories):
			foreign, err := e.foreignBackupsForRepo(ctx, item.ResourceID, own)
			if err != nil {
				return err
			}
			if len(foreign) > 0 {
				return fmt.Errorf("%w: repository %q is referenced by foreign-managed backup(s) %s",
					ErrManagedByConflict, item.Name, foreignBackupSummary(foreign))
			}
		case string(declarative.EntitySources):
			foreign, err := e.foreignBackupsForSource(ctx, item.ResourceID, own)
			if err != nil {
				return err
			}
			if len(foreign) > 0 {
				return fmt.Errorf("%w: source %q is referenced by foreign-managed backup(s) %s",
					ErrManagedByConflict, item.Name, foreignBackupSummary(foreign))
			}
		}
	}
	return nil
}

func (e *Engine) lookupManagedBy(ctx context.Context, entityType, id string) (string, bool, error) {
	switch entityType {
	case string(declarative.EntityRepositories):
		repo, err := e.store.GetRepository(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return "", false, nil
		}
		if err != nil {
			return "", false, err
		}
		return repo.ManagedBy, true, nil
	case string(declarative.EntitySources):
		source, err := e.store.GetSource(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return "", false, nil
		}
		if err != nil {
			return "", false, err
		}
		return source.ManagedBy, true, nil
	case string(declarative.EntityBackups):
		backup, err := e.store.GetBackup(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return "", false, nil
		}
		if err != nil {
			return "", false, err
		}
		return backup.ManagedBy, true, nil
	case string(declarative.EntityHooks):
		hook, err := e.store.GetHook(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return "", false, nil
		}
		if err != nil {
			return "", false, err
		}
		return hook.ManagedBy, true, nil
	case string(declarative.EntityJobs):
		jobItem, err := e.store.GetJob(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return "", false, nil
		}
		if err != nil {
			return "", false, err
		}
		return jobItem.ManagedBy, true, nil
	default:
		return "", false, fmt.Errorf("%w: unknown entity type %q", ErrValidation, entityType)
	}
}
