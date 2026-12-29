package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/haiquand/drey/internal/agenthub"
	"github.com/haiquand/drey/internal/api"
	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/core/declarative"
	"github.com/haiquand/drey/internal/core/job"
	"github.com/haiquand/drey/internal/gitops/git"
	gitopssync "github.com/haiquand/drey/internal/gitops/sync"
	"github.com/haiquand/drey/internal/hooks"
	"github.com/haiquand/drey/internal/redact"
	"github.com/haiquand/drey/internal/scheduler"
	"github.com/haiquand/drey/internal/store"
	"github.com/haiquand/drey/internal/version"
)

type m3Dependencies struct {
	runtime    *jobRuntime
	approvals  *job.ApprovalManager
	hooks      *hooks.Dispatcher
	scheduler  *scheduler.Scheduler
	syncPoller *scheduler.SyncPoller
	apiServer  *api.Server
}

// gitOpsRepoChangedHandler invalidates request and snapshot caches after a
// GitOps repository mutation. It uses the repository ID carried by the
// callback so deletions still evict the snapshot cache after the row is gone.
func gitOpsRepoChangedHandler(st *store.Store, restHandler interface{ InvalidateRepository(string) }, snapshotCache *core.SnapshotCache) gitopssync.RepoChangedFunc {
	return func(ctx context.Context, name, id string) {
		if restHandler != nil {
			restHandler.InvalidateRepository(name)
		}
		if snapshotCache == nil {
			return
		}
		repoID := strings.TrimSpace(id)
		if repoID == "" && st != nil {
			if repository, err := st.GetRepositoryByName(ctx, name); err == nil {
				repoID = repository.ID
			}
		}
		if repoID != "" {
			snapshotCache.Delete(repoID)
		}
	}
}

func newM3Dependencies(st *store.Store, runner *core.Runner, bus *core.EventBus, restHandler interface{ InvalidateRepository(string) }, setupToken string, logger *slog.Logger) (*m3Dependencies, error) {
	return newM3DependenciesWithRepoDir(st, runner, bus, restHandler, setupToken, "", logger)
}

func newM3DependenciesWithRepoDir(st *store.Store, runner *core.Runner, bus *core.EventBus, restHandler interface{ InvalidateRepository(string) }, setupToken, repoDir string, logger *slog.Logger, browseRoots ...string) (*m3Dependencies, error) {
	return newM3DependenciesWithOptions(st, runner, bus, restHandler, setupToken, repoDir, false, logger, browseRoots...)
}

func newM3DependenciesWithOptions(st *store.Store, runner *core.Runner, bus *core.EventBus, restHandler interface{ InvalidateRepository(string) }, setupToken, repoDir string, allowInitNonemptyDir bool, logger *slog.Logger, browseRoots ...string) (*m3Dependencies, error) {
	return newM3DependenciesWithAgentHub(st, runner, bus, restHandler, setupToken, repoDir, allowInitNonemptyDir, logger, nil, nil, browseRoots...)
}

func newM3DependenciesWithAgentHub(st *store.Store, runner *core.Runner, bus *core.EventBus, restHandler interface{ InvalidateRepository(string) }, setupToken, repoDir string, allowInitNonemptyDir bool, logger *slog.Logger, hub *agenthub.Hub, snapshotCache *core.SnapshotCache, browseRoots ...string) (*m3Dependencies, error) {
	return newM3DependenciesWithGitOps(st, runner, bus, restHandler, setupToken, repoDir, allowInitNonemptyDir, logger, hub, snapshotCache, "", "", browseRoots...)
}

func newM3DependenciesWithGitOps(st *store.Store, runner *core.Runner, bus *core.EventBus, restHandler interface{ InvalidateRepository(string) }, setupToken, repoDir string, allowInitNonemptyDir bool, logger *slog.Logger, hub *agenthub.Hub, snapshotCache *core.SnapshotCache, dataDir, publicURL string, browseRoots ...string) (*m3Dependencies, error) {
	return newM3DependenciesWithGitOpsSecurity(st, runner, bus, restHandler, setupToken, repoDir, allowInitNonemptyDir, logger, hub, snapshotCache, dataDir, publicURL, hooks.AllowedHostsExternal, browseRoots...)
}

func newM3DependenciesWithGitOpsSecurity(st *store.Store, runner *core.Runner, bus *core.EventBus, restHandler interface{ InvalidateRepository(string) }, setupToken, repoDir string, allowInitNonemptyDir bool, logger *slog.Logger, hub *agenthub.Hub, snapshotCache *core.SnapshotCache, dataDir, publicURL string, hookAllowedHosts hooks.AllowedHosts, browseRoots ...string) (*m3Dependencies, error) {
	return newM3DependenciesWithGitOpsSecurityAndProxies(st, runner, bus, restHandler, setupToken, repoDir, allowInitNonemptyDir, logger, hub, snapshotCache, dataDir, publicURL, hookAllowedHosts, nil, browseRoots...)
}

func newM3DependenciesWithGitOpsSecurityAndProxies(st *store.Store, runner *core.Runner, bus *core.EventBus, restHandler interface{ InvalidateRepository(string) }, setupToken, repoDir string, allowInitNonemptyDir bool, logger *slog.Logger, hub *agenthub.Hub, snapshotCache *core.SnapshotCache, dataDir, publicURL string, hookAllowedHosts hooks.AllowedHosts, trustedProxies []netip.Prefix, browseRoots ...string) (*m3Dependencies, error) {
	return newM3DependenciesWithRuntimeConfig(st, runner, bus, restHandler, setupToken, repoDir, allowInitNonemptyDir, false, false, "", "", nil, nil, logger, hub, snapshotCache, dataDir, publicURL, hookAllowedHosts, trustedProxies, "", nil, 0, browseRoots...)
}

func newM3DependenciesWithRuntimeConfig(st *store.Store, runner *core.Runner, bus *core.EventBus, restHandler interface{ InvalidateRepository(string) }, setupToken, repoDir string, allowInitNonemptyDir, gitopsOnly, gitopsAllowLocalRepos bool, defaultSourceDir, hostName string, restoreUID, restoreGID *int, logger *slog.Logger, hub *agenthub.Hub, snapshotCache *core.SnapshotCache, dataDir, publicURL string, hookAllowedHosts hooks.AllowedHosts, trustedProxies []netip.Prefix, resticVersion string, maxConcurrentEnv *int, schedulerTestTick time.Duration, browseRoots ...string) (*m3Dependencies, error) {
	if snapshotCache == nil {
		snapshotCache = core.NewSnapshotCache(core.DefaultSnapshotCacheTTL, time.Now)
	}
	hookFailureSink := recordHookFailure(st, bus, logger)
	dispatcher := hooks.NewDispatcher(st,
		hooks.WithLogger(logger),
		hooks.WithAllowedHosts(hookAllowedHosts),
		hooks.WithAuditSink(hookFailureSink),
	)
	state := &jobStateAdapter{st: st}
	approvals := job.NewApprovalManager(job.ApprovalManagerConfig{Events: bus, State: &approvalStateAdapter{st: st}})
	localStepRunner := &jobStepRunner{st: st, runner: runner, snapshotCache: snapshotCache, logger: logger, dataDir: dataDir, repoDir: repoDir, hostName: hostName, hooks: dispatcher}
	var stepRunner job.StepRunner = localStepRunner
	var remoteRunner *remoteJobStepRunner
	if hub != nil {
		remoteRunner = &remoteJobStepRunner{st: st, hub: hub, snapshotCache: snapshotCache, logger: logger}
		stepRunner = &job.StepRouter{
			Local:   localStepRunner,
			Remote:  remoteRunner,
			Targets: &backupAgentResolver{st: st},
		}
	}
	engine := job.NewEngine(job.EngineConfig{
		Runner:    stepRunner,
		State:     state,
		Approvals: approvals,
		Hooks:     &jobHookAdapter{st: st, dispatcher: dispatcher, logger: logger, failureSink: hookFailureSink},
	})
	runtime := newJobRuntime(st, engine, approvals)
	runtime.logger = logger
	schedOpts := []scheduler.Option{scheduler.WithLogger(logger)}
	if schedulerTestTick > 0 {
		schedOpts = append(schedOpts, scheduler.WithTestTickInterval(schedulerTestTick))
	}
	sched, err := scheduler.New(st, runtime, schedOpts...)
	if err != nil {
		_ = dispatcher.Close()
		return nil, err
	}
	engineOpts := []gitopssync.Option{
		gitopssync.WithAllowInitNonEmptyDir(allowInitNonemptyDir),
		gitopssync.WithGitOpsOnly(gitopsOnly),
		gitopssync.WithAllowLocalRepos(gitopsAllowLocalRepos),
		gitopssync.WithRepoInitializer(func(ctx context.Context, repo core.Repository) error {
			_, err := runner.Init(ctx, repo, core.InitOptions{})
			return err
		}),
		gitopssync.WithRepoInitializerWithOptions(func(ctx context.Context, repo core.Repository, opts core.InitOptions) error {
			_, err := runner.Init(ctx, repo, opts)
			return err
		}),
		gitopssync.WithRepoVerifier(func(ctx context.Context, repo core.Repository) error {
			_, err := runner.VerifyExisting(ctx, repo)
			return err
		}),
		gitopssync.WithOnRepoChanged(gitOpsRepoChangedHandler(st, restHandler, snapshotCache)),
		gitopssync.WithOnScheduleChanged(func(ctx context.Context) {
			if err := sched.Reload(ctx); err != nil && !errors.Is(err, scheduler.ErrNotStarted) {
				logger.Error("scheduler: reload schedules failed", "error", err)
			}
		}),
	}
	engineOpts = append(engineOpts, gitopssync.WithLogger(logger))
	var puller *git.Puller
	if strings.TrimSpace(dataDir) != "" {
		puller = git.NewPuller(dataDir, git.WithLogger(logger), git.WithAllowLocalRepos(gitopsAllowLocalRepos))
		engineOpts = append(engineOpts, gitopssync.WithPuller(puller), gitopssync.WithDataDir(dataDir))
	}
	syncEngine, err := gitopssync.New(st, engineOpts...)
	if err != nil {
		_ = dispatcher.Close()
		return nil, err
	}
	syncPoller, err := scheduler.NewSyncPoller(st, syncEngine,
		scheduler.WithSyncPollerLogger(logger),
		scheduler.WithSyncPollerGitOpsOnly(gitopsOnly),
	)
	if err != nil {
		_ = dispatcher.Close()
		return nil, err
	}
	var syncCleaner api.SyncWorkspaceCleaner
	if puller != nil {
		syncCleaner = puller
	}
	apiServer, err := api.New(api.Config{
		Store:                   st,
		Restic:                  runner,
		Events:                  bus,
		InvalidateRepository:    restHandler.InvalidateRepository,
		Jobs:                    runtime,
		Schedules:               sched,
		Hooks:                   dispatcher,
		GitSyncs:                syncEngine,
		SyncWorkspaceCleaner:    syncCleaner,
		Syncs:                   syncPoller,
		PublicURL:               publicURL,
		AgentHub:                hub,
		SnapshotCache:           snapshotCache,
		RepoDir:                 repoDir,
		DataDir:                 dataDir,
		AllowInitNonemptyDir:    allowInitNonemptyDir,
		GitOpsOnly:              gitopsOnly,
		GitOpsAllowLocalRepos:   gitopsAllowLocalRepos,
		BrowseRoots:             browseRoots,
		DefaultSourceDir:        defaultSourceDir,
		HostName:                hostName,
		RestoreUID:              restoreUID,
		RestoreGID:              restoreGID,
		Version:                 versionString(),
		SetupToken:              setupToken,
		TrustedProxies:          trustedProxies,
		Logger:                  logger,
		SnapshotRefreshInterval: api.DefaultSnapshotRefreshInterval,
		MaxConcurrentBackupsEnv: maxConcurrentEnv,
		ResticVersion:           resticVersion,
		HookAllowedHosts:        hookAllowedHosts,
	})
	if err != nil {
		_ = dispatcher.Close()
		return nil, err
	}
	runtime.backupStarter = apiServer
	if apiServer.BackupLimiter() != nil {
		localStepRunner.limiter = apiServer.BackupLimiter()
		if remoteRunner != nil {
			remoteRunner.limiter = apiServer.BackupLimiter()
		}
	}
	runtime.onJobRunFinalized = func(run *store.JobRun) {
		if apiServer == nil || run == nil {
			return
		}
		notifyCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		apiServer.NotifyJobRunOutcome(notifyCtx, run)
		cancel()
	}
	notifyFinalized := func(run *store.Run) {
		if apiServer == nil || run == nil {
			return
		}
		notifyCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		apiServer.NotifyRunFinalized(notifyCtx, run)
		cancel()
	}
	localStepRunner.onRunFinalized = notifyFinalized
	if remoteRunner != nil {
		remoteRunner.onRunFinalized = notifyFinalized
	}
	return &m3Dependencies{
		runtime: runtime, approvals: approvals,
		hooks: dispatcher, scheduler: sched, syncPoller: syncPoller, apiServer: apiServer,
	}, nil
}

// backupAgentResolver maps a backup id to its execution node for the pure job
// StepRouter.
type backupAgentResolver struct{ st *store.Store }

func (r *backupAgentResolver) BackupAgentID(ctx context.Context, backupID string) (string, error) {
	backup, err := r.st.GetBackup(ctx, backupID)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(backup.SourceID) != "" {
		source, err := r.st.GetSource(ctx, backup.SourceID)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(source.AgentID) != "" {
			return strings.TrimSpace(source.AgentID), nil
		}
	}
	return backup.AgentID, nil
}

// remoteJobStepRunner executes backup job steps through the agenthub when the
// target backup is bound to a remote Agent. check/forget never use this runner.
type remoteJobStepRunner struct {
	st             *store.Store
	hub            *agenthub.Hub
	snapshotCache  *core.SnapshotCache
	limiter        *core.BackupLimiter
	logger         *slog.Logger
	onRunFinalized func(*store.Run)
}

func (r *remoteJobStepRunner) log() *slog.Logger {
	if r.logger != nil {
		return r.logger
	}
	return slog.Default()
}

func (r *remoteJobStepRunner) RunStep(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
	if invocation.Action != job.ActionBackup {
		err := fmt.Errorf("job: remote runner does not support action %q", invocation.Action)
		return job.StepResult{Status: job.StepFailed, Error: err.Error(), Err: err}, err
	}
	backupID := paramString(invocation.Params, "backup_id")
	if backupID == "" {
		err := errors.New("job: backup step requires backup_id")
		return job.StepResult{Status: job.StepFailed, Error: err.Error(), Err: err}, err
	}
	backup, err := r.st.GetBackup(ctx, backupID)
	if err != nil {
		return job.StepResult{Status: job.StepFailed, Error: err.Error(), Err: err}, err
	}
	sources := backup.Sources
	excludes := backup.Excludes
	sourceName := ""
	agentID := strings.TrimSpace(backup.AgentID)
	if backup.SourceID != "" {
		source, err := r.st.GetSource(ctx, backup.SourceID)
		if err != nil {
			return job.StepResult{Status: job.StepFailed, Error: err.Error(), Err: err}, err
		}
		sourceName = source.Name
		sources = source.Paths
		if strings.TrimSpace(source.AgentID) != "" {
			agentID = strings.TrimSpace(source.AgentID)
		}
	}
	if agentID == "" {
		err := errors.New("job: backup is not bound to a remote agent")
		return job.StepResult{Status: job.StepFailed, Error: err.Error(), Err: err}, err
	}
	if len(sources) == 0 {
		err := errors.New("job: backup has no sources to back up")
		return job.StepResult{Status: job.StepFailed, Error: err.Error(), Err: err}, err
	}
	releaseSlot, acquireErr := acquireBackupSlot(ctx, r.limiter)
	if acquireErr != nil {
		return job.StepResult{Status: job.StepCanceled, Error: "run canceled", Err: acquireErr}, acquireErr
	}
	defer releaseSlot()
	legacyRun, err := r.st.CreateRun(ctx, store.CreateRunParams{
		BackupID:   &backup.ID,
		RepoID:     backup.RepoID,
		AgentID:    agentID,
		SourceName: sourceName,
		Operation:  string(core.OperationBackup),
	})
	if err != nil {
		return job.StepResult{Status: job.StepFailed, Error: err.Error(), Err: err}, err
	}
	linkJobStepLegacyRun(ctx, r.st, r.log(), invocation, legacyRun.ID)
	outcome, runErr := r.hub.RunBackup(ctx, agenthub.RunRequest{
		RunID:             legacyRun.ID,
		BackupID:          backup.ID,
		BackupName:        backup.Name,
		AgentID:           agentID,
		RepoID:            backup.RepoID,
		Operation:         string(core.OperationBackup),
		Sources:           sources,
		Excludes:          excludes,
		IExcludes:         backup.IExcludes,
		ExcludeFiles:      backup.ExcludeFiles,
		ExcludeCaches:     backup.ExcludeCaches,
		ExcludeIfPresent:  backup.ExcludeIfPresent,
		ExcludeLargerThan: backup.ExcludeLargerThan,
		OneFileSystem:     backup.OneFileSystem,
		Host:              backup.Host,
		Compression:       backup.Compression,
		SkipIfUnchanged:   backup.SkipIfUnchanged,
		LimitUpload:       backup.LimitUpload,
		LimitDownload:     backup.LimitDownload,
		ReadConcurrency:   backup.ReadConcurrency,
		Tags:              backup.Tags,
	})
	// The Hub persists the sanitized log atomically with the terminal run row
	// (falling back to the sanitized terminal error for older agents), so no
	// post-return log write is needed here.
	output := map[string]any{"run_id": legacyRun.ID}
	if outcome.SnapshotID != "" {
		output["snapshot_id"] = outcome.SnapshotID
	}
	if outcome.PersistFailed {
		// The run row is still running for startup recovery. Never mark the
		// job step completed from an unpersisted outcome.
		message := strings.TrimSpace(outcome.ErrorMsg)
		if message == "" {
			message = "run log persistence failed"
		} else if !strings.Contains(message, "run log persistence failed") {
			message = "run log persistence failed: " + message
		}
		message = fmt.Sprintf("%s (run_id %s)", message, legacyRun.ID)
		persistErr := fmt.Errorf("job: run log persistence failed for run %s", legacyRun.ID)
		r.log().Error("job: remote run log persistence failed",
			"run_id", legacyRun.ID, "error", outcome.ErrorMsg)
		return job.StepResult{Status: job.StepFailed, Error: message, Err: persistErr, Output: output}, persistErr
	}
	// Invalidate snapshots before invoking onRunFinalized as a server-side
	// safeguard alongside the Hub's pre-terminal invalidation.
	if outcome.Status == store.RunStatusCompleted || outcome.Status == store.RunStatusCompletedWithWarnings {
		if r.snapshotCache != nil {
			r.snapshotCache.Delete(backup.RepoID)
		}
	}
	if r.onRunFinalized != nil {
		if stored, err := r.st.GetRun(ctx, legacyRun.ID); err == nil {
			r.onRunFinalized(stored)
		}
	}
	message := strings.TrimSpace(outcome.ErrorMsg)
	if runErr != nil && message == "" {
		message = runErr.Error()
	}
	switch outcome.Status {
	case store.RunStatusCompleted:
		return job.StepResult{Status: job.StepCompleted, Output: output}, nil
	case store.RunStatusCompletedWithWarnings:
		return job.StepResult{Status: job.StepCompletedWithWarnings, Output: output}, nil
	case store.RunStatusCanceled:
		return job.StepResult{Status: job.StepCanceled, Error: message, Output: output}, nil
	case store.RunStatusInterrupted:
		return job.StepResult{Status: job.StepInterrupted, Error: message, Output: output}, nil
	default:
		return job.StepResult{Status: job.StepFailed, Error: message, Output: output}, nil
	}
}

// recordHookFailure persists failed lifecycle hook deliveries as non-fatal
// warnings and republishes them on the event bus. Hook failures never change a
// job run's terminal status.
func recordHookFailure(st *store.Store, bus *core.EventBus, logger *slog.Logger) func(hooks.Event) {
	return func(event hooks.Event) {
		if !event.Failed() || strings.TrimSpace(event.RunID) == "" {
			return
		}
		message := strings.TrimSpace(event.Err.Error())
		warning := store.JobRunWarning{
			HookID:     event.HookID,
			HookName:   event.HookName,
			Trigger:    string(event.Trigger),
			StatusCode: event.StatusCode,
			Message:    message,
			At:         event.Time,
		}
		if _, err := st.AppendJobRunWarnings(context.Background(), event.RunID, warning); err != nil {
			logger.Warn("persist hook warning failed",
				"run_id", event.RunID, "hook_id", event.HookID, "error", err)
		}
		if bus != nil {
			bus.Publish(core.Event{
				Type:    core.EventRunWarning,
				RunID:   event.RunID,
				Message: message,
				Warnings: []core.Warning{{
					Message: message,
					Item:    event.HookID,
					Source:  "hook",
				}},
			})
		}
	}
}

func versionString() string { return version.Version }

// jobRuntime adapts the pure job engine to API/scheduler calls and
// owns the cancel registry for active job runs.
type jobRuntime struct {
	st                *store.Store
	engine            *job.Engine
	approvals         *job.ApprovalManager
	backupStarter     backupRunStarter
	onJobRunFinalized func(*store.JobRun)
	logger            *slog.Logger

	baseCtx context.Context
	cancel  context.CancelFunc

	mu      sync.Mutex
	closed  bool
	cancels map[string]context.CancelFunc
	wg      sync.WaitGroup
}

// backupRunStarter starts a backup through the same path as the HTTP API.
type backupRunStarter interface {
	StartBackup(ctx context.Context, backupID string) (*store.Run, error)
}

func newJobRuntime(st *store.Store, engine *job.Engine, approvals *job.ApprovalManager) *jobRuntime {
	ctx, cancel := context.WithCancel(context.Background())
	return &jobRuntime{
		st: st, engine: engine, approvals: approvals,
		baseCtx: ctx, cancel: cancel, cancels: make(map[string]context.CancelFunc),
	}
}

func (r *jobRuntime) StartJobRun(ctx context.Context, run *store.JobRun, proc *store.Job) error {
	if r == nil || r.engine == nil {
		return errors.New("job runtime is not configured")
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return errors.New("job runtime is shutting down")
	}
	runCtx, cancel := context.WithCancel(r.baseCtx)
	r.cancels[run.ID] = cancel
	r.wg.Add(1)
	r.mu.Unlock()

	go func() {
		defer r.wg.Done()
		defer r.unregister(run.ID)
		if r.logger != nil {
			r.logger.Info("job run started", "job_run_id", run.ID, "job_id", proc.ID, "job_name", proc.Name, "trigger", string(run.Trigger))
		}
		_, err := r.engine.Run(runCtx, job.RunRequest{
			RunID: run.ID, JobName: proc.Name,
			Mode: job.Mode(proc.Mode), Definition: proc.Definition,
		})
		if err != nil {
			status := store.JobRunFailed
			message := "job engine failed to start"
			if errors.Is(err, context.Canceled) {
				status = store.JobRunCanceled
				message = "job run canceled"
			} else if err != nil {
				message = err.Error()
			}
			_, _ = r.st.FinishJobRun(context.Background(), run.ID, store.FinishJobRunParams{
				Status: status, ErrorMsg: message,
			})
		}
		stored, getErr := r.st.GetJobRun(context.Background(), run.ID)
		if r.logger != nil {
			status := ""
			if getErr == nil && stored != nil {
				status = string(stored.Status)
			} else if err != nil {
				status = string(store.JobRunFailed)
			}
			level := slog.LevelInfo
			switch status {
			case string(store.JobRunCompletedWithWarnings), string(store.JobRunCanceled):
				level = slog.LevelWarn
			case string(store.JobRunFailed), string(store.JobRunInterrupted):
				level = slog.LevelError
			}
			r.logger.Log(context.Background(), level, "job run finished", "job_run_id", run.ID, "job_id", proc.ID, "job_name", proc.Name, "status", status)
		}
		if r.onJobRunFinalized != nil && getErr == nil {
			r.onJobRunFinalized(stored)
		}
	}()
	return nil
}

func (r *jobRuntime) unregister(runID string) {
	r.mu.Lock()
	delete(r.cancels, runID)
	r.mu.Unlock()
}

func (r *jobRuntime) CancelJobRun(ctx context.Context, runID string) error {
	r.mu.Lock()
	cancel, ok := r.cancels[runID]
	r.mu.Unlock()
	if !ok {
		return errors.New("job run is not managed by this server")
	}
	cancel()
	return nil
}

func (r *jobRuntime) ApproveJobStep(ctx context.Context, runID, stepID, actor string) error {
	if r.approvals == nil {
		return job.ErrApprovalUnavailable
	}
	return r.approvals.ApproveContext(ctx, runID, stepID, actor)
}

func (r *jobRuntime) RejectJobStep(ctx context.Context, runID, stepID, actor, reason string) error {
	if r.approvals == nil {
		return job.ErrApprovalUnavailable
	}
	return r.approvals.RejectContext(ctx, runID, stepID, actor, reason)
}

// TriggerBackup implements scheduler.Trigger. The run row is persisted
// synchronously before returning so the scheduler can observe it immediately.
func (r *jobRuntime) TriggerBackup(ctx context.Context, backup store.Backup) error {
	if r.backupStarter == nil {
		return errors.New("backup run starter is not configured")
	}
	_, err := r.backupStarter.StartBackup(ctx, backup.ID)
	return err
}

// TriggerJob implements scheduler.Trigger. The job run row is
// persisted synchronously before the engine is launched.
func (r *jobRuntime) TriggerJob(ctx context.Context, proc store.Job) error {
	run, err := r.st.CreateJobRun(ctx, store.CreateJobRunParams{
		JobID: &proc.ID, Trigger: store.JobTriggerSchedule,
	})
	if err != nil {
		return err
	}
	return r.StartJobRun(ctx, run, &proc)
}

func (r *jobRuntime) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	r.cancel()
	cancels := make([]context.CancelFunc, 0, len(r.cancels))
	for _, cancel := range r.cancels {
		cancels = append(cancels, cancel)
	}
	r.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	done := make(chan struct{})
	go func() { r.wg.Wait(); close(done) }()
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type jobStateAdapter struct{ st *store.Store }

func (a *jobStateAdapter) StartRun(ctx context.Context, request job.RunRequest) error {
	status := store.JobRunRunning
	if _, err := a.st.UpdateJobRun(ctx, request.RunID, store.UpdateJobRunParams{Status: &status}); err != nil {
		return err
	}
	backup, err := job.Compile(request.Mode, request.Definition)
	if err != nil {
		return err
	}
	for _, stepID := range backup.Order {
		node := backup.Node(stepID)
		if node == nil {
			continue
		}
		_, err := a.st.CreateJobStepRun(ctx, store.CreateJobStepRunParams{
			JobRunID: request.RunID, StepID: stepID,
			Action: store.JobStepAction(node.Step.Action), Status: store.JobStepPending,
		})
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (a *jobStateAdapter) StartStep(ctx context.Context, runID string, step job.Step) error {
	status := store.JobStepRunning
	started := time.Now().UTC()
	if existing, err := a.st.GetJobStepRunByStep(ctx, runID, step.ID); err == nil {
		_, err = a.st.UpdateJobStepRun(ctx, existing.ID, store.UpdateJobStepRunParams{
			Status: &status, StartedAt: &started,
		})
		return err
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	_, err := a.st.CreateJobStepRun(ctx, store.CreateJobStepRunParams{
		JobRunID: runID, StepID: step.ID, Action: store.JobStepAction(step.Action),
		Status: status, StartedAt: &started,
	})
	return err
}

func (a *jobStateAdapter) FinishStep(ctx context.Context, runID, stepID string, result job.StepResult) error {
	status := mapJobStepStatus(result.Status)
	errorMessage := strings.TrimSpace(result.Error)
	output := result.Output
	if output == nil {
		output = map[string]any{}
	}
	var linkedRunID *string
	if text, ok := output["run_id"].(string); ok && strings.TrimSpace(text) != "" {
		value := strings.TrimSpace(text)
		linkedRunID = &value
	}
	if existing, err := a.st.GetJobStepRunByStep(ctx, runID, stepID); err == nil {
		params := store.UpdateJobStepRunParams{
			Status: &status, Output: &output, ErrorMsg: &errorMessage,
		}
		if linkedRunID != nil {
			params.RunID = linkedRunID
		}
		_, err = a.st.UpdateJobStepRun(ctx, existing.ID, params)
		return err
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	created, err := a.st.CreateJobStepRun(ctx, store.CreateJobStepRunParams{
		JobRunID: runID, StepID: stepID, Action: store.JobStepBackup,
		Status: status, Output: output, RunID: linkedRunID,
	})
	if err != nil {
		return err
	}
	if errorMessage != "" {
		_, err = a.st.UpdateJobStepRun(ctx, created.ID, store.UpdateJobStepRunParams{ErrorMsg: &errorMessage})
	}
	return err
}

func (a *jobStateAdapter) FinishRun(ctx context.Context, runID string, result job.RunResult) error {
	status := mapJobRunStatus(result.Status)
	errorMessage := strings.TrimSpace(result.Error)
	_, err := a.st.FinishJobRun(ctx, runID, store.FinishJobRunParams{Status: status, ErrorMsg: errorMessage})
	return err
}

type approvalStateAdapter struct{ st *store.Store }

func (a *approvalStateAdapter) MarkWaitingApproval(ctx context.Context, request job.ApprovalRequest) error {
	_, err := a.st.MarkWaitingApproval(ctx, request.RunID, request.StepID, request.Deadline)
	return err
}

func (a *approvalStateAdapter) MarkApprovalOutcome(ctx context.Context, request job.ApprovalRequest, outcome job.ApprovalOutcome) error {
	stepStatus := store.JobStepFailed
	runStatus := store.JobRunFailed
	message := outcome.Reason
	if message == "" && outcome.Err != nil {
		message = outcome.Err.Error()
	}
	if outcome.Decision == job.ApprovalApproved && !outcome.TimedOut && !outcome.Canceled {
		stepStatus = store.JobStepCompleted
		runStatus = store.JobRunRunning
	} else if outcome.TimedOut {
		stepStatus = store.JobStepTimedOut
		message = "approval timed out"
	} else if outcome.Canceled {
		stepStatus = store.JobStepCanceled
		runStatus = store.JobRunCanceled
		message = "approval canceled"
	}
	existing, err := a.st.GetJobStepRunByStep(ctx, request.RunID, request.StepID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		created, createErr := a.st.CreateJobStepRun(ctx, store.CreateJobStepRunParams{
			JobRunID: request.RunID, StepID: request.StepID, Action: store.JobStepApproval,
			Status: stepStatus, ApprovedBy: outcome.Actor,
		})
		if createErr != nil {
			return createErr
		}
		if message != "" {
			if _, updateErr := a.st.UpdateJobStepRun(ctx, created.ID, store.UpdateJobStepRunParams{ErrorMsg: &message}); updateErr != nil {
				return updateErr
			}
		}
	case err != nil:
		return err
	default:
		approvedBy := outcome.Actor
		params := store.UpdateJobStepRunParams{ApprovedBy: &approvedBy}
		if !existing.Status.Terminal() {
			params.Status = &stepStatus
			params.ErrorMsg = &message
		} else if strings.TrimSpace(existing.ErrorMsg) == "" && message != "" {
			// The engine may have finished the run or step while an external
			// decision was being persisted (or in tests/older orderings). Preserve
			// the engine's terminal status and detailed error; only fill metadata.
			params.ErrorMsg = &message
		}
		if _, updateErr := a.st.UpdateJobStepRun(ctx, existing.ID, params); updateErr != nil {
			return updateErr
		}
	}
	// Only transition an active run. If the engine already finished the run,
	// this conditional update is an idempotent no-op rather than a terminal ->
	// non-terminal ErrConflict that would surface as HTTP 500.
	_, _, runErr := a.st.UpdateJobRunStatusUnlessTerminal(ctx, request.RunID, runStatus, &message)
	return runErr
}

type jobHookAdapter struct {
	st          *store.Store
	dispatcher  *hooks.Dispatcher
	logger      *slog.Logger
	failureSink func(hooks.Event)
}

func inlineHookRuntimeConfig(ctx context.Context, http job.HookHTTP) (hooks.Config, []byte, error) {
	cfg := hooks.Config{
		Method:       strings.ToUpper(strings.TrimSpace(http.Method)),
		URL:          http.URL,
		Headers:      http.Headers,
		BodyTemplate: http.BodyTemplate,
		SecretHeader: http.SecretHeader,
		SecretPrefix: http.SecretPrefix,
	}
	normalized, err := cfg.Validate()
	if err != nil {
		return hooks.Config{}, nil, fmt.Errorf("inline hook config: %w", err)
	}
	var secret []byte
	if strings.TrimSpace(http.Secret) != "" {
		if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(http.Secret)), "env://") {
			return hooks.Config{}, nil, errors.New("inline hook secret must be an env:// reference")
		}
		resolved, err := declarative.ResolveSecret(ctx, http.Secret, nil)
		if err != nil {
			return hooks.Config{}, nil, fmt.Errorf("resolve inline hook secret: %w", err)
		}
		secret = []byte(resolved)
	}
	return normalized, secret, nil
}

func (a *jobHookAdapter) Dispatch(ctx context.Context, event job.HookEvent) error {
	trigger, ok := hookTriggerFor(event.Trigger)
	if !ok {
		return nil
	}
	proc, err := a.st.GetJobByName(ctx, event.JobName)
	if err != nil {
		return nil
	}
	items := job.HooksFromMap(proc.Hooks).Items(string(event.Trigger))
	if len(items) == 0 {
		return nil
	}
	payload := hooks.Payload{
		JobName: event.JobName, RunID: event.RunID,
		Status: string(event.Status), ErrorMsg: event.Error,
	}
	var (
		namedIDs []string
		errs     []error
	)
	for _, item := range items {
		if item.Inline == nil {
			if ref := strings.TrimSpace(item.Ref); ref != "" {
				namedIDs = append(namedIDs, ref)
			}
			continue
		}
		if item.Inline.Enabled != nil && !*item.Inline.Enabled {
			continue
		}
		name := inlineHookDisplayName(item.Inline.Name, item.Inline.HTTP)
		cfg, secret, err := inlineHookRuntimeConfig(ctx, item.Inline.HTTP)
		if err != nil {
			safeErr := sanitizeInlineHookError(err, item.Inline.HTTP.URL)
			a.recordInlineFailure(trigger, name, event, safeErr)
			errs = append(errs, safeErr)
			continue
		}
		if err := a.dispatcher.DispatchConfig(ctx, trigger, name, cfg, secret, payload); err != nil {
			safeErr := sanitizeInlineHookError(err, item.Inline.HTTP.URL)
			a.recordInlineFailure(trigger, name, event, safeErr)
			errs = append(errs, safeErr)
		}
	}
	if len(namedIDs) > 0 {
		if err := a.dispatcher.Dispatch(ctx, trigger, namedIDs, payload); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// recordInlineFailure routes inline hook config/resolve errors through the same
// warning sink as async dispatcher failures so they are persisted on the job
// run and published as run warnings instead of being silently dropped by
// StartJobRun.
func (a *jobHookAdapter) recordInlineFailure(trigger hooks.Trigger, name string, event job.HookEvent, err error) {
	if err == nil {
		return
	}
	wrapped := fmt.Errorf("inline hook %q: %w", name, err)
	failure := hooks.Event{
		Time:     time.Now().UTC(),
		HookID:   "inline",
		HookName: name,
		Trigger:  trigger,
		RunID:    event.RunID,
		Status:   string(event.Status),
		Err:      wrapped,
	}
	if a.failureSink != nil {
		a.failureSink(failure)
		return
	}
	if a.logger != nil {
		a.logger.Warn("inline hook failed",
			"hook_name", name, "trigger", string(trigger), "run_id", event.RunID, "error", wrapped)
	}
}

func inlineHookDisplayName(name string, http job.HookHTTP) string {
	if trimmed := strings.TrimSpace(name); trimmed != "" {
		return trimmed
	}
	method := strings.ToUpper(strings.TrimSpace(http.Method))
	if method == "" {
		method = "POST"
	}
	host := ""
	if parsed, err := url.Parse(strings.TrimSpace(http.URL)); err == nil {
		host = parsed.Host
	}
	if host == "" {
		return method
	}
	return method + " " + host
}

func sanitizeInlineHookURL(raw string) string {
	return redact.URLOrigin(raw)
}

func sanitizeInlineHookError(err error, rawURL string) error {
	if err == nil {
		return nil
	}
	return errors.New(redact.SanitizeURLError(err.Error(), rawURL))
}

func acquireBackupSlot(ctx context.Context, limiter *core.BackupLimiter) (func(), error) {
	if limiter == nil {
		return func() {}, nil
	}
	return limiter.Acquire(ctx)
}

func hookTriggerFor(trigger job.HookTrigger) (hooks.Trigger, bool) {
	switch trigger {
	case job.HookOnStart:
		return hooks.TriggerStart, true
	case job.HookOnSuccess:
		return hooks.TriggerSuccess, true
	case job.HookOnFailure:
		return hooks.TriggerFailure, true
	default:
		return hooks.TriggerNone, false
	}
}

type jobStepRunner struct {
	st             *store.Store
	runner         *core.Runner
	snapshotCache  *core.SnapshotCache
	limiter        *core.BackupLimiter
	hooks          *hooks.Dispatcher
	logger         *slog.Logger
	dataDir        string
	repoDir        string
	hostName       string
	onRunFinalized func(*store.Run)
}

// validateBackupSourcesNotSelf applies the execution-boundary self-backup
// guard for local job backup steps. It protects DREY_DATA_DIR, the managed
// repository root and the target local repository path.
func (r *jobStepRunner) validateBackupSourcesNotSelf(repo *store.Repository, paths []string) error {
	protected := make([]string, 0, 3)
	if strings.TrimSpace(r.dataDir) != "" {
		protected = append(protected, r.dataDir)
	}
	if strings.TrimSpace(r.repoDir) != "" {
		protected = append(protected, r.repoDir)
	}
	if repo != nil && repo.Type == store.RepoTypeLocal && strings.TrimSpace(repo.Location) != "" {
		protected = append(protected, repo.Location)
	}
	return core.ValidateSourceContainment(paths, protected)
}

func (r *jobStepRunner) log() *slog.Logger {
	if r.logger != nil {
		return r.logger
	}
	return slog.Default()
}

func sanitizeJobSecrets(text string, secrets ...[]byte) string {
	return replaceSecretsLongestFirst(text, secrets...)
}

func replaceSecretsLongestFirst(text string, secrets ...[]byte) string {
	return redact.SecretsBytes(text, secrets...)
}

func (r *jobStepRunner) persistRunLog(runID, backupID, content string, secrets ...string) {
	persistJobRunLog(r.st, r.log(), runID, backupID, content, secrets...)
}

// persistJobRunLog stores a complete backup process log for a job step. It is
// shared by the local and remote job runners so secret redaction, the timeout
// bound and the >256KB warning never diverge. Content is never truncated.
func persistJobRunLog(st *store.Store, logger *slog.Logger, runID, backupID, content string, secrets ...string) {
	if content == "" {
		return
	}
	byteSecrets := make([][]byte, 0, len(secrets))
	for _, secret := range secrets {
		if secret != "" {
			byteSecrets = append(byteSecrets, []byte(secret))
		}
	}
	content = replaceSecretsLongestFirst(content, byteSecrets...)
	if logger == nil {
		logger = slog.Default()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := st.PutRunLog(ctx, runID, content); err != nil {
		logger.Error("persist run log", "run_id", runID, "error", err)
		return
	}
	if size := len([]byte(content)); size > store.RunLogSizeWarnThreshold {
		logger.Warn("run log exceeds 256KB threshold",
			"run_id", runID, "backup_id", backupID, "bytes", size)
	}
}

// cleanupRunLogsAfterForget reconciles run_logs with the repository's live
// snapshot set after a successful forget/prune.
func (r *jobStepRunner) cleanupRunLogsAfterForget(ctx context.Context, repo *store.Repository, password []byte) {
	if repo == nil || r.runner == nil {
		return
	}
	target, restSecret, err := api.BuildResticRepository(r.st, repo, password)
	if err != nil {
		r.log().Warn("cleanup run logs: build repository target failed", "repo_id", repo.ID, "error", err)
		return
	}
	result, err := r.runner.Snapshots(context.WithoutCancel(ctx), target, core.SnapshotsOptions{})
	if err != nil {
		r.log().Warn("cleanup run logs: list snapshots failed", "repo_id", repo.ID,
			"error", sanitizeJobSecrets(err.Error(), password, restSecret))
		return
	}
	if result == nil || result.Status == core.StatusFailed || result.Status == core.StatusCompletedWithWarnings || result.ExitCode != 0 {
		r.log().Warn("cleanup run logs skipped: direct restic snapshots was not successful", "repo_id", repo.ID)
		return
	}
	live := make([]string, 0, len(result.Snapshots))
	for i := range result.Snapshots {
		if id := result.Snapshots[i].ID; id != "" {
			live = append(live, id)
		}
	}
	deleted, err := r.st.CleanupRunLogsForRepo(context.WithoutCancel(ctx), repo.ID, live, store.DefaultNoSnapshotRunLogRetention)
	if err != nil {
		r.log().Warn("cleanup run logs failed", "repo_id", repo.ID, "error", err)
		return
	}
	if deleted > 0 {
		r.log().Debug("cleaned up stale run logs", "repo_id", repo.ID, "deleted", deleted)
	}
}

// linkJobStepLegacyRun associates a legacy runs row with its executing job
// step immediately after creation so top-level Activity/state queries never
// double-count an in-flight child run. FinishStep keeps the same link as an
// idempotent fallback.
func linkJobStepLegacyRun(ctx context.Context, st *store.Store, logger *slog.Logger, invocation job.StepInvocation, legacyRunID string) {
	if st == nil {
		return
	}
	jobRunID := strings.TrimSpace(invocation.RunID)
	stepID := strings.TrimSpace(invocation.StepID)
	legacyRunID = strings.TrimSpace(legacyRunID)
	if jobRunID == "" || stepID == "" || legacyRunID == "" {
		return
	}
	step, err := st.GetJobStepRunByStep(ctx, jobRunID, stepID)
	if err != nil {
		if logger != nil {
			logger.Warn("link job step legacy run failed",
				"job_run_id", jobRunID, "step_id", stepID, "run_id", legacyRunID, "error", err)
		}
		return
	}
	if step.RunID != nil && strings.TrimSpace(*step.RunID) == legacyRunID {
		return
	}
	runID := legacyRunID
	if _, err := st.UpdateJobStepRun(ctx, step.ID, store.UpdateJobStepRunParams{RunID: &runID}); err != nil && logger != nil {
		logger.Warn("link job step legacy run failed",
			"job_run_id", jobRunID, "step_id", stepID, "run_id", legacyRunID, "error", err)
	}
}

func (r *jobStepRunner) RunStep(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
	params := invocation.Params
	switch invocation.Action {
	case job.ActionPlan:
		return job.StepResult{Status: job.StepCompleted, Output: map[string]any{"plan": params}}, nil
	case job.ActionApproval:
		return job.StepResult{Status: job.StepCompleted}, nil
	case job.ActionBackup:
		repoID := paramString(params, "repo_id")
		backupID := paramString(params, "backup_id")
		var repo *store.Repository
		var backup *store.Backup
		var err error
		if backupID != "" {
			backup, err = r.st.GetBackup(ctx, backupID)
			if err != nil {
				return job.StepResult{Status: job.StepFailed, Error: err.Error()}, err
			}
			repoID = backup.RepoID
		}
		repo, err = r.st.GetRepository(ctx, repoID)
		if err != nil {
			return job.StepResult{Status: job.StepFailed, Error: err.Error()}, err
		}
		password, err := r.st.DecryptRepositoryPassword(repo)
		if err != nil {
			return job.StepResult{Status: job.StepFailed, Error: err.Error()}, err
		}
		target, restSecret, err := api.BuildResticRepository(r.st, repo, password)
		if err != nil {
			return job.StepResult{Status: job.StepFailed, Error: "repository REST credentials are unavailable", Err: err}, err
		}
		opts := core.BackupOptions{}
		sourceName := ""
		if backup != nil {
			opts.Paths = backup.Sources
			opts.Tags = backup.Tags
			opts.Excludes = backup.Excludes
			opts.IExcludes = backup.IExcludes
			opts.ExcludeFiles = backup.ExcludeFiles
			opts.ExcludeCaches = backup.ExcludeCaches
			opts.ExcludeIfPresent = backup.ExcludeIfPresent
			opts.ExcludeLargerThan = backup.ExcludeLargerThan
			opts.OneFileSystem = backup.OneFileSystem
			opts.Host = core.ResolveHost(backup.Host, "", r.hostName)
			opts.Compression = backup.Compression
			opts.SkipIfUnchanged = backup.SkipIfUnchanged
			opts.LimitUpload = backup.LimitUpload
			opts.LimitDownload = backup.LimitDownload
			opts.ReadConcurrency = backup.ReadConcurrency
			if backup.SourceID != "" {
				source, err := r.st.GetSource(ctx, backup.SourceID)
				if err != nil {
					return job.StepResult{Status: job.StepFailed, Error: err.Error(), Err: err}, err
				}
				sourceName = source.Name
				opts.Paths = source.Paths
			}
		} else {
			opts.Paths = paramStrings(params, "paths")
			opts.Host = core.ResolveHost("", "", r.hostName)
		}
		if err := r.validateBackupSourcesNotSelf(repo, opts.Paths); err != nil {
			return job.StepResult{Status: job.StepFailed, Error: err.Error(), Err: err}, err
		}
		releaseSlot, acquireErr := acquireBackupSlot(ctx, r.limiter)
		if acquireErr != nil {
			return job.StepResult{Status: job.StepCanceled, Error: "run canceled", Err: acquireErr}, acquireErr
		}
		defer releaseSlot()
		var legacyBackupID *string
		if backup != nil {
			legacyBackupID = &backup.ID
		}
		legacyRun, err := r.st.CreateRun(ctx, store.CreateRunParams{
			BackupID: legacyBackupID, RepoID: repo.ID, SourceName: sourceName, Operation: string(core.OperationBackup),
		})
		if err != nil {
			return job.StepResult{Status: job.StepFailed, Error: err.Error(), Err: err}, err
		}
		linkJobStepLegacyRun(ctx, r.st, r.log(), invocation, legacyRun.ID)
		opts.RunID = legacyRun.ID
		pathStatus := core.CheckBackupPaths(opts.Paths)
		missingWarnings := core.MissingPathWarnings(pathStatus.Missing)
		if len(pathStatus.Existing) == 0 {
			err := core.NoExistingPathsError(pathStatus.Missing)
			failed := &core.BackupResult{CommandResult: core.CommandResult{
				RunID: legacyRun.ID, Operation: core.OperationBackup,
				Status: core.StatusFailed, ExitCode: -1, Warnings: missingWarnings,
			}}
			r.finishLegacyRun(ctx, legacyRun.ID, repo.ID, true, failed, err, password, restSecret)
			return job.StepResult{Status: job.StepFailed, Error: sanitizeJobSecrets(err.Error(), password, restSecret), Err: err,
				Output: map[string]any{"run_id": legacyRun.ID}}, err
		}
		opts.Paths = pathStatus.Existing
		result, err := r.runner.Backup(ctx, target, opts)
		if len(missingWarnings) > 0 {
			if result == nil {
				result = &core.BackupResult{CommandResult: core.CommandResult{
					RunID: legacyRun.ID, Operation: core.OperationBackup,
					Status: core.StatusFailed, ExitCode: -1,
				}}
			}
			result.Warnings = append(missingWarnings, result.Warnings...)
			if err == nil && result.Status == core.StatusCompleted {
				result.Status = core.StatusCompletedWithWarnings
			}
		}
		logContent := ""
		if result != nil {
			logContent = result.Output
		}
		if logContent == "" && err != nil {
			logContent = err.Error()
		}
		logBackupID := backupID
		if backup != nil {
			logBackupID = backup.ID
		}
		r.persistRunLog(legacyRun.ID, logBackupID, logContent, string(password), string(restSecret))
		r.finishLegacyRun(ctx, legacyRun.ID, repo.ID, true, result, err, password, restSecret)
		if err != nil {
			return job.StepResult{Status: job.StepFailed, Error: sanitizeJobSecrets(err.Error(), password, restSecret), Err: err,
				Output: map[string]any{"run_id": legacyRun.ID}}, err
		}
		status := job.StepCompleted
		if result.Status == core.StatusCompletedWithWarnings {
			status = job.StepCompletedWithWarnings
		}
		return job.StepResult{Status: status, Output: map[string]any{
			"run_id": legacyRun.ID, "snapshot_id": result.SnapshotID,
		}}, nil
	case job.ActionCopy:
		return r.runCopyStep(ctx, invocation, params)
	case job.ActionCheck:
		repoID := paramString(params, "repo_id")
		repo, err := r.st.GetRepository(ctx, repoID)
		if err != nil {
			return job.StepResult{Status: job.StepFailed, Error: err.Error()}, err
		}
		password, err := r.st.DecryptRepositoryPassword(repo)
		if err != nil {
			return job.StepResult{Status: job.StepFailed, Error: err.Error()}, err
		}
		target, restSecret, err := api.BuildResticRepository(r.st, repo, password)
		if err != nil {
			return job.StepResult{Status: job.StepFailed, Error: "repository REST credentials are unavailable", Err: err}, err
		}
		legacyRun, err := r.st.CreateRun(ctx, store.CreateRunParams{
			RepoID: repo.ID, Operation: string(core.OperationCheck),
		})
		if err != nil {
			return job.StepResult{Status: job.StepFailed, Error: err.Error(), Err: err}, err
		}
		linkJobStepLegacyRun(ctx, r.st, r.log(), invocation, legacyRun.ID)
		result, err := r.runner.Check(ctx, target, core.CheckOptions{
			RunID:          legacyRun.ID,
			ReadDataSubset: paramString(params, "read_data_subset"),
		})
		logContent := ""
		if result != nil {
			logContent = result.Output
		}
		if logContent == "" && err != nil {
			logContent = err.Error()
		}
		r.persistRunLog(legacyRun.ID, "", logContent, string(password), string(restSecret))
		r.finishLegacyRun(ctx, legacyRun.ID, repo.ID, false, result, err, password, restSecret)
		if err != nil {
			return job.StepResult{Status: job.StepFailed, Error: sanitizeJobSecrets(err.Error(), password, restSecret), Err: err,
				Output: map[string]any{"run_id": legacyRun.ID}}, err
		}
		return job.StepResult{Status: job.StepCompleted, Output: map[string]any{"run_id": legacyRun.ID}}, nil
	case job.ActionHTTP:
		rawHTTP, ok := params["http"]
		if !ok {
			err := errors.New("job: http step requires params.http")
			return job.StepResult{Status: job.StepFailed, Error: err.Error(), Err: err}, err
		}
		httpSpec, err := job.ParseHookHTTP(rawHTTP)
		if err != nil {
			return job.StepResult{Status: job.StepFailed, Error: err.Error(), Err: err}, err
		}
		cfg, secret, err := inlineHookRuntimeConfig(ctx, httpSpec)
		if err != nil {
			safeErr := sanitizeInlineHookError(err, httpSpec.URL)
			return job.StepResult{Status: job.StepFailed, Error: safeErr.Error(), Err: safeErr}, safeErr
		}
		if r.hooks == nil {
			err := errors.New("job: hook dispatcher is not configured")
			return job.StepResult{Status: job.StepFailed, Error: err.Error(), Err: err}, err
		}
		result, err := r.hooks.SendConfig(ctx, cfg, secret, hooks.Payload{
			JobName: invocation.JobName,
			RunID:   invocation.RunID,
			Status:  string(job.StepRunning),
		})
		if err != nil {
			safeErr := sanitizeInlineHookError(err, httpSpec.URL)
			return job.StepResult{Status: job.StepFailed, Error: safeErr.Error(), Err: safeErr}, safeErr
		}
		return job.StepResult{
			Status: job.StepCompleted,
			Output: map[string]any{
				"status_code": result.StatusCode,
				"duration_ms": result.Duration.Milliseconds(),
			},
		}, nil
	case job.ActionForget:
		repoID := paramString(params, "repo_id")
		backupID := paramString(params, "backup_id")
		var backup *store.Backup
		if backupID != "" {
			var err error
			backup, err = r.st.GetBackup(ctx, backupID)
			if err != nil {
				return job.StepResult{Status: job.StepFailed, Error: err.Error(), Err: err}, err
			}
			repoID = backup.RepoID
		}
		repo, err := r.st.GetRepository(ctx, repoID)
		if err != nil {
			return job.StepResult{Status: job.StepFailed, Error: err.Error(), Err: err}, err
		}
		password, err := r.st.DecryptRepositoryPassword(repo)
		if err != nil {
			return job.StepResult{Status: job.StepFailed, Error: err.Error(), Err: err}, err
		}
		target, restSecret, err := api.BuildResticRepository(r.st, repo, password)
		if err != nil {
			return job.StepResult{Status: job.StepFailed, Error: "repository REST credentials are unavailable", Err: err}, err
		}
		var legacyBackupID *string
		if backup != nil {
			legacyBackupID = &backup.ID
		}
		legacyRun, err := r.st.CreateRun(ctx, store.CreateRunParams{
			BackupID: legacyBackupID, RepoID: repo.ID, Operation: string(core.OperationForget),
		})
		if err != nil {
			return job.StepResult{Status: job.StepFailed, Error: err.Error(), Err: err}, err
		}
		linkJobStepLegacyRun(ctx, r.st, r.log(), invocation, legacyRun.ID)
		opts := core.ForgetOptions{
			RunID:  legacyRun.ID,
			Host:   paramString(params, "host"),
			Prune:  paramBool(params, "prune"),
			DryRun: paramBool(params, "dry_run"),
		}
		if backup != nil {
			applyForgetRetention(&opts, backup.Retention)
			opts.Tags = backup.Tags
		}
		applyForgetRetention(&opts, paramMap(params, "retention"))
		applyForgetRetention(&opts, params)
		if tags := paramStrings(params, "tags"); len(tags) > 0 {
			opts.Tags = tags
		}
		result, err := r.runner.Forget(ctx, target, opts)
		logContent := ""
		if result != nil {
			logContent = result.Output
		}
		if logContent == "" && err != nil {
			logContent = err.Error()
		}
		logBackupID := ""
		if backup != nil {
			logBackupID = backup.ID
		}
		r.persistRunLog(legacyRun.ID, logBackupID, logContent, string(password), string(restSecret))
		r.finishLegacyRun(ctx, legacyRun.ID, repo.ID, true, result, err, password, restSecret)
		if err != nil {
			return job.StepResult{Status: job.StepFailed, Error: sanitizeJobSecrets(err.Error(), password, restSecret), Err: err,
				Output: map[string]any{"run_id": legacyRun.ID}}, err
		}
		if !opts.DryRun {
			r.cleanupRunLogsAfterForget(ctx, repo, password)
		}
		status := job.StepCompleted
		if result.Status == core.StatusCompletedWithWarnings {
			status = job.StepCompletedWithWarnings
		}
		return job.StepResult{Status: status, Output: map[string]any{"run_id": legacyRun.ID}}, nil
	default:
		return job.StepResult{Status: job.StepFailed, Error: "unsupported job action"}, fmt.Errorf("unsupported job action %q", invocation.Action)
	}
}

func (r *jobStepRunner) runCopyStep(ctx context.Context, invocation job.StepInvocation, params map[string]any) (job.StepResult, error) {
	fromRepoID := paramString(params, "from_repo_id")
	toRepoID := paramString(params, "to_repo_id")
	if fromRepoID == "" || toRepoID == "" {
		err := errors.New("job: copy step requires from_repo_id and to_repo_id")
		return job.StepResult{Status: job.StepFailed, Error: err.Error(), Err: err}, err
	}
	if fromRepoID == toRepoID {
		err := errors.New("job: copy step source and destination repositories must differ")
		return job.StepResult{Status: job.StepFailed, Error: err.Error(), Err: err}, err
	}
	fromRepo, err := r.st.GetRepository(ctx, fromRepoID)
	if err != nil {
		return job.StepResult{Status: job.StepFailed, Error: err.Error(), Err: err}, err
	}
	toRepo, err := r.st.GetRepository(ctx, toRepoID)
	if err != nil {
		return job.StepResult{Status: job.StepFailed, Error: err.Error(), Err: err}, err
	}
	fromPassword, err := r.st.DecryptRepositoryPassword(fromRepo)
	if err != nil {
		return job.StepResult{Status: job.StepFailed, Error: err.Error(), Err: err}, err
	}
	fromTarget, fromRestSecret, err := api.BuildResticRepository(r.st, fromRepo, fromPassword)
	if err != nil {
		return job.StepResult{Status: job.StepFailed, Error: "source repository REST credentials are unavailable", Err: err}, err
	}
	toPassword, err := r.st.DecryptRepositoryPassword(toRepo)
	if err != nil {
		return job.StepResult{Status: job.StepFailed, Error: err.Error(), Err: err}, err
	}
	toTarget, toRestSecret, err := api.BuildResticRepository(r.st, toRepo, toPassword)
	if err != nil {
		return job.StepResult{Status: job.StepFailed, Error: "destination repository REST credentials are unavailable", Err: err}, err
	}
	legacyRun, err := r.st.CreateRun(ctx, store.CreateRunParams{
		RepoID: toRepo.ID, Operation: string(core.OperationCopy),
	})
	if err != nil {
		return job.StepResult{Status: job.StepFailed, Error: err.Error(), Err: err}, err
	}
	linkJobStepLegacyRun(ctx, r.st, r.log(), invocation, legacyRun.ID)

	result, err := r.runner.Copy(ctx, core.CopyOptions{
		RunID:       legacyRun.ID,
		From:        fromTarget,
		To:          toTarget,
		Tags:        paramStrings(params, "tags"),
		Hosts:       paramStrings(params, "hosts"),
		Paths:       paramStrings(params, "paths"),
		SnapshotIDs: paramStrings(params, "snapshot_ids"),
	})
	logContent := ""
	if result != nil {
		logContent = result.Output
	}
	if logContent == "" && err != nil {
		logContent = err.Error()
	}
	if logContent == "" {
		logContent = "restic copy completed"
	}
	r.persistRunLog(legacyRun.ID, "", logContent, string(toPassword), string(toRestSecret), string(fromPassword), string(fromRestSecret))
	r.finishLegacyRun(ctx, legacyRun.ID, toRepo.ID, true, result, err, toPassword, toRestSecret, fromPassword, fromRestSecret)
	if err != nil {
		return job.StepResult{
			Status: job.StepFailed,
			Error:  sanitizeJobSecrets(err.Error(), toPassword, toRestSecret, fromPassword, fromRestSecret),
			Err:    err,
			Output: map[string]any{"run_id": legacyRun.ID},
		}, err
	}
	copiedCount := 0
	var copiedIDs []string
	if result != nil && result.Summary != nil {
		copiedCount = result.Summary.CopiedSnapshots
		copiedIDs = append([]string(nil), result.Summary.SnapshotIDs...)
	}
	status := job.StepCompleted
	if result != nil && result.Status == core.StatusCompletedWithWarnings {
		status = job.StepCompletedWithWarnings
	}
	output := map[string]any{
		"run_id":           legacyRun.ID,
		"from_repo_id":     fromRepo.ID,
		"from_repo":        fromRepo.Name,
		"to_repo_id":       toRepo.ID,
		"to_repo":          toRepo.Name,
		"copied_snapshots": copiedCount,
	}
	if len(copiedIDs) > 0 {
		output["snapshot_ids"] = copiedIDs
	}
	return job.StepResult{Status: status, Output: output}, nil
}

func (r *jobStepRunner) finishLegacyRun(ctx context.Context, runID, repoID string, invalidateSnapshots bool, result any, runErr error, secrets ...[]byte) {
	params := store.FinishRunParams{Status: store.RunStatusFailed}
	completedStatus := store.RunStatusCompleted
	switch typed := result.(type) {
	case *core.BackupResult:
		if typed != nil {
			if typed.ExitCode >= 0 {
				exitCode := typed.ExitCode
				params.ExitCode = &exitCode
			}
			params.SnapshotID = typed.SnapshotID
			summary := map[string]any{}
			if typed.Summary != nil {
				summary["restic"] = typed.Summary
			}
			if typed.SnapshotID != "" {
				summary["snapshot_id"] = typed.SnapshotID
			}
			if typed.SkippedNoChanges {
				summary["skipped_no_changes"] = true
			}
			if len(typed.Warnings) > 0 {
				summary["warnings"] = typed.Warnings
			}
			if len(summary) > 0 {
				if encoded, err := json.Marshal(summary); err == nil {
					params.Summary = json.RawMessage(sanitizeJobSecrets(string(encoded), secrets...))
				}
			}
			if typed.Status == core.StatusCompletedWithWarnings {
				completedStatus = store.RunStatusCompletedWithWarnings
			}
		}
	case *core.CopyResult:
		if typed != nil {
			if typed.ExitCode >= 0 {
				exitCode := typed.ExitCode
				params.ExitCode = &exitCode
			}
			summary := map[string]any{}
			if typed.Summary != nil {
				summary["copied_snapshots"] = typed.Summary.CopiedSnapshots
				if len(typed.Summary.SnapshotIDs) > 0 {
					summary["snapshot_ids"] = typed.Summary.SnapshotIDs
				}
			}
			if len(typed.Warnings) > 0 {
				summary["warnings"] = typed.Warnings
			}
			if len(summary) > 0 {
				if encoded, err := json.Marshal(summary); err == nil {
					params.Summary = json.RawMessage(sanitizeJobSecrets(string(encoded), secrets...))
				}
			}
			if typed.Status == core.StatusCompletedWithWarnings {
				completedStatus = store.RunStatusCompletedWithWarnings
			}
		}
	case *core.CheckResult:
		if typed != nil {
			if typed.ExitCode >= 0 {
				exitCode := typed.ExitCode
				params.ExitCode = &exitCode
			}
		}
	case *core.ForgetResult:
		if typed != nil {
			if typed.ExitCode >= 0 {
				exitCode := typed.ExitCode
				params.ExitCode = &exitCode
			}
			if typed.Status == core.StatusCompletedWithWarnings {
				completedStatus = store.RunStatusCompletedWithWarnings
			}
		}
	}
	if runErr != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			params.Status = store.RunStatusCanceled
			params.ErrorMsg = "run canceled"
		} else {
			params.ErrorMsg = sanitizeJobSecrets(runErr.Error(), secrets...)
		}
	} else {
		params.Status = completedStatus
	}
	// Invalidate snapshots before persisting the terminal status so observers
	// that see the completed run (including onRunFinalized) cannot read a stale
	// cached snapshot list.
	if invalidateSnapshots && r.snapshotCache != nil && repoID != "" {
		r.snapshotCache.Delete(repoID)
	}
	storedRun, finishErr := r.st.FinishRun(context.WithoutCancel(ctx), runID, params)
	if finishErr == nil && storedRun != nil && r.onRunFinalized != nil {
		r.onRunFinalized(storedRun)
	}
}

func paramBool(params map[string]any, key string) bool {
	if params == nil {
		return false
	}
	if value, ok := params[key].(bool); ok {
		return value
	}
	return false
}

func paramMap(params map[string]any, key string) map[string]any {
	if params == nil {
		return nil
	}
	if value, ok := params[key].(map[string]any); ok {
		return value
	}
	return nil
}

func applyForgetRetention(opts *core.ForgetOptions, retention map[string]any) {
	if opts == nil || retention == nil {
		return
	}
	if value, ok := retentionInt(retention, "keep_last"); ok {
		opts.KeepLast = value
	}
	if value, ok := retentionInt(retention, "keep_hourly"); ok {
		opts.KeepHourly = value
	}
	if value, ok := retentionInt(retention, "keep_daily"); ok {
		opts.KeepDaily = value
	}
	if value, ok := retentionInt(retention, "keep_weekly"); ok {
		opts.KeepWeekly = value
	}
	if value, ok := retentionInt(retention, "keep_monthly"); ok {
		opts.KeepMonthly = value
	}
	if value, ok := retentionInt(retention, "keep_yearly"); ok {
		opts.KeepYearly = value
	}
	if value, ok := retention["keep_within"].(string); ok && strings.TrimSpace(value) != "" {
		opts.KeepWithin = strings.TrimSpace(value)
	}
}

func retentionInt(retention map[string]any, key string) (int, bool) {
	value, ok := retention[key]
	if !ok {
		return 0, false
	}
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		return int(typed), true
	case float32:
		return int(typed), true
	case json.Number:
		parsed, err := typed.Int64()
		return int(parsed), err == nil
	default:
		return 0, false
	}
}

func paramString(params map[string]any, key string) string {
	if params == nil {
		return ""
	}
	if value, ok := params[key].(string); ok {
		return strings.TrimSpace(value)
	}
	return ""
}

func paramStrings(params map[string]any, key string) []string {
	if params == nil {
		return nil
	}
	switch typed := params[key].(type) {
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
				out = append(out, strings.TrimSpace(text))
			}
		}
		return out
	case []string:
		return typed
	}
	return nil
}

func mapJobStepStatus(status job.StepStatus) store.JobStepStatus {
	switch status {
	case job.StepRunning:
		return store.JobStepRunning
	case job.StepWaitingApproval:
		return store.JobStepWaitingApproval
	case job.StepCompleted:
		return store.JobStepCompleted
	case job.StepCompletedWithWarnings:
		return store.JobStepCompletedWithWarnings
	case job.StepSkipped:
		return store.JobStepSkipped
	case job.StepTimedOut:
		return store.JobStepTimedOut
	case job.StepCanceled:
		return store.JobStepCanceled
	case job.StepInterrupted:
		return store.JobStepInterrupted
	default:
		return store.JobStepFailed
	}
}

func mapJobRunStatus(status job.RunStatus) store.JobRunStatus {
	switch status {
	case job.RunCompleted:
		return store.JobRunCompleted
	case job.RunCompletedWithWarnings:
		return store.JobRunCompletedWithWarnings
	case job.RunFailed:
		return store.JobRunFailed
	case job.RunCanceled:
		return store.JobRunCanceled
	case job.RunInterrupted:
		return store.JobRunInterrupted
	default:
		return store.JobRunFailed
	}
}
