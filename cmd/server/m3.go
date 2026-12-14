package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/haiquand/drey/internal/api"
	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/core/procedure"
	"github.com/haiquand/drey/internal/hooks"
	"github.com/haiquand/drey/internal/scheduler"
	"github.com/haiquand/drey/internal/store"
	"github.com/haiquand/drey/internal/version"
)

type m3Dependencies struct {
	runtime   *procedureRuntime
	approvals *procedure.ApprovalManager
	hooks     *hooks.Dispatcher
	scheduler *scheduler.Scheduler
	apiServer *api.Server
}

func newM3Dependencies(st *store.Store, runner *core.Runner, bus *core.EventBus, restHandler interface{ InvalidateRepository(string) }, adminToken string, logger *slog.Logger) (*m3Dependencies, error) {
	return newM3DependenciesWithRepoDir(st, runner, bus, restHandler, adminToken, "", logger)
}

func newM3DependenciesWithRepoDir(st *store.Store, runner *core.Runner, bus *core.EventBus, restHandler interface{ InvalidateRepository(string) }, adminToken, repoDir string, logger *slog.Logger) (*m3Dependencies, error) {
	dispatcher := hooks.NewDispatcher(st,
		hooks.WithLogger(logger),
		hooks.WithAuditSink(recordHookFailure(st, bus, logger)),
	)
	state := &procedureStateAdapter{st: st}
	approvals := procedure.NewApprovalManager(procedure.ApprovalManagerConfig{Events: bus, State: &approvalStateAdapter{st: st}})
	engine := procedure.NewEngine(procedure.EngineConfig{
		Runner:    &procedureStepRunner{st: st, runner: runner},
		State:     state,
		Approvals: approvals,
		Hooks:     &procedureHookAdapter{st: st, dispatcher: dispatcher, logger: logger},
	})
	runtime := newProcedureRuntime(st, engine, approvals)
	sched, err := scheduler.New(st, runtime, scheduler.WithLogger(logger))
	if err != nil {
		_ = dispatcher.Close()
		return nil, err
	}
	apiServer, err := api.New(api.Config{
		Store:                st,
		Restic:               runner,
		Events:               bus,
		InvalidateRepository: restHandler.InvalidateRepository,
		Procedures:           runtime,
		Schedules:            sched,
		Hooks:                dispatcher,
		RepoDir:              repoDir,
		Version:              versionString(),
		AdminToken:           adminToken,
		Logger:               logger,
	})
	if err != nil {
		_ = dispatcher.Close()
		return nil, err
	}
	runtime.planStarter = apiServer
	return &m3Dependencies{
		runtime: runtime, approvals: approvals,
		hooks: dispatcher, scheduler: sched, apiServer: apiServer,
	}, nil
}

// recordHookFailure persists failed lifecycle hook deliveries as non-fatal
// warnings and republishes them on the event bus. Hook failures never change a
// procedure run's terminal status.
func recordHookFailure(st *store.Store, bus *core.EventBus, logger *slog.Logger) func(hooks.Event) {
	return func(event hooks.Event) {
		if !event.Failed() || strings.TrimSpace(event.RunID) == "" {
			return
		}
		message := strings.TrimSpace(event.Err.Error())
		warning := store.ProcedureRunWarning{
			HookID:     event.HookID,
			HookName:   event.HookName,
			Trigger:    string(event.Trigger),
			StatusCode: event.StatusCode,
			Message:    message,
			At:         event.Time,
		}
		if _, err := st.AppendProcedureRunWarnings(context.Background(), event.RunID, warning); err != nil {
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

// procedureRuntime adapts the pure procedure engine to API/scheduler calls and
// owns the cancel registry for active procedure runs.
type procedureRuntime struct {
	st          *store.Store
	engine      *procedure.Engine
	approvals   *procedure.ApprovalManager
	planStarter planRunStarter

	baseCtx context.Context
	cancel  context.CancelFunc

	mu      sync.Mutex
	closed  bool
	cancels map[string]context.CancelFunc
	wg      sync.WaitGroup
}

// planRunStarter starts a plan backup through the same path as the HTTP API.
type planRunStarter interface {
	StartPlanBackup(ctx context.Context, planID string) (*store.Run, error)
}

func newProcedureRuntime(st *store.Store, engine *procedure.Engine, approvals *procedure.ApprovalManager) *procedureRuntime {
	ctx, cancel := context.WithCancel(context.Background())
	return &procedureRuntime{
		st: st, engine: engine, approvals: approvals,
		baseCtx: ctx, cancel: cancel, cancels: make(map[string]context.CancelFunc),
	}
}

func (r *procedureRuntime) StartProcedureRun(ctx context.Context, run *store.ProcedureRun, proc *store.Procedure) error {
	if r == nil || r.engine == nil {
		return errors.New("procedure runtime is not configured")
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return errors.New("procedure runtime is shutting down")
	}
	runCtx, cancel := context.WithCancel(r.baseCtx)
	r.cancels[run.ID] = cancel
	r.wg.Add(1)
	r.mu.Unlock()

	go func() {
		defer r.wg.Done()
		defer r.unregister(run.ID)
		_, err := r.engine.Run(runCtx, procedure.RunRequest{
			RunID: run.ID, ProcedureName: proc.Name,
			Mode: procedure.Mode(proc.Mode), Definition: proc.Definition,
		})
		if err != nil {
			status := store.ProcedureRunFailed
			message := "procedure engine failed to start"
			if errors.Is(err, context.Canceled) {
				status = store.ProcedureRunCanceled
				message = "procedure run canceled"
			} else if err != nil {
				message = err.Error()
			}
			_, _ = r.st.FinishProcedureRun(context.Background(), run.ID, store.FinishProcedureRunParams{
				Status: status, ErrorMsg: message,
			})
		}
	}()
	return nil
}

func (r *procedureRuntime) unregister(runID string) {
	r.mu.Lock()
	delete(r.cancels, runID)
	r.mu.Unlock()
}

func (r *procedureRuntime) CancelProcedureRun(ctx context.Context, runID string) error {
	r.mu.Lock()
	cancel, ok := r.cancels[runID]
	r.mu.Unlock()
	if !ok {
		return errors.New("procedure run is not managed by this server")
	}
	cancel()
	return nil
}

func (r *procedureRuntime) ApproveProcedureStep(ctx context.Context, runID, stepID, actor string) error {
	if r.approvals == nil {
		return procedure.ErrApprovalUnavailable
	}
	return r.approvals.ApproveContext(ctx, runID, stepID, actor)
}

func (r *procedureRuntime) RejectProcedureStep(ctx context.Context, runID, stepID, actor, reason string) error {
	if r.approvals == nil {
		return procedure.ErrApprovalUnavailable
	}
	return r.approvals.RejectContext(ctx, runID, stepID, actor, reason)
}

// TriggerPlan implements scheduler.Trigger. The run row is persisted
// synchronously before returning so the scheduler can observe it immediately.
func (r *procedureRuntime) TriggerPlan(ctx context.Context, plan store.Plan) error {
	if r.planStarter == nil {
		return errors.New("plan run starter is not configured")
	}
	_, err := r.planStarter.StartPlanBackup(ctx, plan.ID)
	return err
}

// TriggerProcedure implements scheduler.Trigger. The procedure run row is
// persisted synchronously before the engine is launched.
func (r *procedureRuntime) TriggerProcedure(ctx context.Context, proc store.Procedure) error {
	run, err := r.st.CreateProcedureRun(ctx, store.CreateProcedureRunParams{
		ProcedureID: &proc.ID, Trigger: store.ProcedureTriggerSchedule,
	})
	if err != nil {
		return err
	}
	return r.StartProcedureRun(ctx, run, &proc)
}

func (r *procedureRuntime) Close(ctx context.Context) error {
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

type procedureStateAdapter struct{ st *store.Store }

func (a *procedureStateAdapter) StartRun(ctx context.Context, request procedure.RunRequest) error {
	status := store.ProcedureRunRunning
	if _, err := a.st.UpdateProcedureRun(ctx, request.RunID, store.UpdateProcedureRunParams{Status: &status}); err != nil {
		return err
	}
	plan, err := procedure.Compile(request.Mode, request.Definition)
	if err != nil {
		return err
	}
	for _, stepID := range plan.Order {
		node := plan.Node(stepID)
		if node == nil {
			continue
		}
		_, err := a.st.CreateProcedureStepRun(ctx, store.CreateProcedureStepRunParams{
			ProcedureRunID: request.RunID, StepID: stepID,
			Action: store.ProcedureStepAction(node.Step.Action), Status: store.ProcedureStepPending,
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

func (a *procedureStateAdapter) StartStep(ctx context.Context, runID string, step procedure.Step) error {
	status := store.ProcedureStepRunning
	started := time.Now().UTC()
	if existing, err := a.st.GetProcedureStepRunByStep(ctx, runID, step.ID); err == nil {
		_, err = a.st.UpdateProcedureStepRun(ctx, existing.ID, store.UpdateProcedureStepRunParams{
			Status: &status, StartedAt: &started,
		})
		return err
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	_, err := a.st.CreateProcedureStepRun(ctx, store.CreateProcedureStepRunParams{
		ProcedureRunID: runID, StepID: step.ID, Action: store.ProcedureStepAction(step.Action),
		Status: status, StartedAt: &started,
	})
	return err
}

func (a *procedureStateAdapter) FinishStep(ctx context.Context, runID, stepID string, result procedure.StepResult) error {
	status := mapProcedureStepStatus(result.Status)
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
	if existing, err := a.st.GetProcedureStepRunByStep(ctx, runID, stepID); err == nil {
		params := store.UpdateProcedureStepRunParams{
			Status: &status, Output: &output, ErrorMsg: &errorMessage,
		}
		if linkedRunID != nil {
			params.RunID = linkedRunID
		}
		_, err = a.st.UpdateProcedureStepRun(ctx, existing.ID, params)
		return err
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	created, err := a.st.CreateProcedureStepRun(ctx, store.CreateProcedureStepRunParams{
		ProcedureRunID: runID, StepID: stepID, Action: store.ProcedureStepBackup,
		Status: status, Output: output, RunID: linkedRunID,
	})
	if err != nil {
		return err
	}
	if errorMessage != "" {
		_, err = a.st.UpdateProcedureStepRun(ctx, created.ID, store.UpdateProcedureStepRunParams{ErrorMsg: &errorMessage})
	}
	return err
}

func (a *procedureStateAdapter) FinishRun(ctx context.Context, runID string, result procedure.RunResult) error {
	status := mapProcedureRunStatus(result.Status)
	errorMessage := strings.TrimSpace(result.Error)
	_, err := a.st.FinishProcedureRun(ctx, runID, store.FinishProcedureRunParams{Status: status, ErrorMsg: errorMessage})
	return err
}

type approvalStateAdapter struct{ st *store.Store }

func (a *approvalStateAdapter) MarkWaitingApproval(ctx context.Context, request procedure.ApprovalRequest) error {
	runStatus := store.ProcedureRunWaitingApproval
	if _, err := a.st.UpdateProcedureRun(ctx, request.RunID, store.UpdateProcedureRunParams{Status: &runStatus}); err != nil {
		return err
	}
	stepStatus := store.ProcedureStepWaitingApproval
	deadline := request.Deadline
	if existing, err := a.st.GetProcedureStepRunByStep(ctx, request.RunID, request.StepID); err == nil {
		_, err = a.st.UpdateProcedureStepRun(ctx, existing.ID, store.UpdateProcedureStepRunParams{
			Status: &stepStatus, ApprovalDeadline: &deadline,
		})
		return err
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	_, err := a.st.CreateProcedureStepRun(ctx, store.CreateProcedureStepRunParams{
		ProcedureRunID: request.RunID, StepID: request.StepID, Action: store.ProcedureStepApproval,
		Status: stepStatus, ApprovalDeadline: &deadline,
	})
	return err
}

func (a *approvalStateAdapter) MarkApprovalOutcome(ctx context.Context, request procedure.ApprovalRequest, outcome procedure.ApprovalOutcome) error {
	stepStatus := store.ProcedureStepFailed
	runStatus := store.ProcedureRunFailed
	message := outcome.Reason
	if message == "" && outcome.Err != nil {
		message = outcome.Err.Error()
	}
	if outcome.Decision == procedure.ApprovalApproved && !outcome.TimedOut && !outcome.Canceled {
		stepStatus = store.ProcedureStepCompleted
		runStatus = store.ProcedureRunRunning
	} else if outcome.TimedOut {
		stepStatus = store.ProcedureStepTimedOut
		message = "approval timed out"
	} else if outcome.Canceled {
		stepStatus = store.ProcedureStepCanceled
		runStatus = store.ProcedureRunCanceled
		message = "approval canceled"
	}
	step := &store.ProcedureStepRun{}
	if existing, err := a.st.GetProcedureStepRunByStep(ctx, request.RunID, request.StepID); err == nil {
		step = existing
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if step.ID == "" {
		created, err := a.st.CreateProcedureStepRun(ctx, store.CreateProcedureStepRunParams{
			ProcedureRunID: request.RunID, StepID: request.StepID, Action: store.ProcedureStepApproval,
			Status: stepStatus, ApprovedBy: outcome.Actor,
		})
		if err != nil {
			return err
		}
		if message != "" {
			created, err = a.st.UpdateProcedureStepRun(ctx, created.ID, store.UpdateProcedureStepRunParams{ErrorMsg: &message})
			if err != nil {
				return err
			}
		}
		step = created
	} else {
		updated, err := a.st.UpdateProcedureStepRun(ctx, step.ID, store.UpdateProcedureStepRunParams{
			Status: &stepStatus, ApprovedBy: &outcome.Actor, ErrorMsg: &message,
		})
		if err != nil {
			return err
		}
		step = updated
	}
	_, err := a.st.UpdateProcedureRun(ctx, request.RunID, store.UpdateProcedureRunParams{
		Status: &runStatus, ErrorMsg: &message,
	})
	return err
}

type procedureHookAdapter struct {
	st         *store.Store
	dispatcher *hooks.Dispatcher
	logger     *slog.Logger
}

func (a *procedureHookAdapter) Dispatch(ctx context.Context, event procedure.HookEvent) error {
	trigger, ok := hookTriggerFor(event.Trigger)
	if !ok {
		return nil
	}
	proc, err := a.st.GetProcedureByName(ctx, event.ProcedureName)
	if err != nil {
		return nil
	}
	ids := hookIDs(proc.Hooks, string(event.Trigger))
	if len(ids) == 0 {
		return nil
	}
	return a.dispatcher.Dispatch(ctx, trigger, ids, hooks.Payload{
		ProcedureName: event.ProcedureName, RunID: event.RunID,
		Status: string(event.Status), ErrorMsg: event.Error,
	})
}

func hookTriggerFor(trigger procedure.HookTrigger) (hooks.Trigger, bool) {
	switch trigger {
	case procedure.HookOnStart:
		return hooks.TriggerStart, true
	case procedure.HookOnSuccess:
		return hooks.TriggerSuccess, true
	case procedure.HookOnFailure:
		return hooks.TriggerFailure, true
	default:
		return hooks.TriggerNone, false
	}
}

func hookIDs(hookMap map[string]any, trigger string) []string {
	value := hookMap[trigger]
	var ids []string
	switch typed := value.(type) {
	case []any:
		for _, item := range typed {
			if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
				ids = append(ids, strings.TrimSpace(text))
			}
		}
	case []string:
		for _, text := range typed {
			if strings.TrimSpace(text) != "" {
				ids = append(ids, strings.TrimSpace(text))
			}
		}
	case string:
		if strings.TrimSpace(typed) != "" {
			ids = append(ids, strings.TrimSpace(typed))
		}
	}
	return ids
}

type procedureStepRunner struct {
	st     *store.Store
	runner *core.Runner
}

func (r *procedureStepRunner) RunStep(ctx context.Context, invocation procedure.StepInvocation) (procedure.StepResult, error) {
	params := invocation.Params
	switch invocation.Action {
	case procedure.ActionPlan:
		return procedure.StepResult{Status: procedure.StepCompleted, Output: map[string]any{"plan": params}}, nil
	case procedure.ActionApproval:
		return procedure.StepResult{Status: procedure.StepCompleted}, nil
	case procedure.ActionBackup:
		repoID := paramString(params, "repo_id")
		planID := paramString(params, "plan_id")
		var repo *store.Repository
		var plan *store.Plan
		var err error
		if planID != "" {
			plan, err = r.st.GetPlan(ctx, planID)
			if err != nil {
				return procedure.StepResult{Status: procedure.StepFailed, Error: err.Error()}, err
			}
			repoID = plan.RepoID
		}
		repo, err = r.st.GetRepository(ctx, repoID)
		if err != nil {
			return procedure.StepResult{Status: procedure.StepFailed, Error: err.Error()}, err
		}
		password, err := r.st.DecryptRepositoryPassword(repo)
		if err != nil {
			return procedure.StepResult{Status: procedure.StepFailed, Error: err.Error()}, err
		}
		var legacyPlanID *string
		if plan != nil {
			legacyPlanID = &plan.ID
		}
		legacyRun, err := r.st.CreateRun(ctx, store.CreateRunParams{
			PlanID: legacyPlanID, RepoID: repo.ID, Operation: string(core.OperationBackup),
		})
		if err != nil {
			return procedure.StepResult{Status: procedure.StepFailed, Error: err.Error(), Err: err}, err
		}
		opts := core.BackupOptions{RunID: legacyRun.ID}
		if plan != nil {
			opts.Paths = plan.Sources
			opts.Tags = plan.Tags
			opts.Excludes = plan.Excludes
		} else {
			opts.Paths = paramStrings(params, "paths")
		}
		result, err := r.runner.Backup(ctx, core.Repository{Location: repo.Location, Password: string(password)}, opts)
		r.finishLegacyRun(ctx, legacyRun.ID, result, err)
		if err != nil {
			return procedure.StepResult{Status: procedure.StepFailed, Error: err.Error(), Err: err,
				Output: map[string]any{"run_id": legacyRun.ID}}, err
		}
		status := procedure.StepCompleted
		if result.Status == core.StatusCompletedWithWarnings {
			status = procedure.StepCompletedWithWarnings
		}
		return procedure.StepResult{Status: status, Output: map[string]any{
			"run_id": legacyRun.ID, "snapshot_id": result.SnapshotID,
		}}, nil
	case procedure.ActionCheck:
		repoID := paramString(params, "repo_id")
		repo, err := r.st.GetRepository(ctx, repoID)
		if err != nil {
			return procedure.StepResult{Status: procedure.StepFailed, Error: err.Error()}, err
		}
		password, err := r.st.DecryptRepositoryPassword(repo)
		if err != nil {
			return procedure.StepResult{Status: procedure.StepFailed, Error: err.Error()}, err
		}
		legacyRun, err := r.st.CreateRun(ctx, store.CreateRunParams{
			RepoID: repo.ID, Operation: string(core.OperationCheck),
		})
		if err != nil {
			return procedure.StepResult{Status: procedure.StepFailed, Error: err.Error(), Err: err}, err
		}
		result, err := r.runner.Check(ctx, core.Repository{Location: repo.Location, Password: string(password)}, core.CheckOptions{RunID: legacyRun.ID})
		r.finishLegacyRun(ctx, legacyRun.ID, result, err)
		if err != nil {
			return procedure.StepResult{Status: procedure.StepFailed, Error: err.Error(), Err: err,
				Output: map[string]any{"run_id": legacyRun.ID}}, err
		}
		return procedure.StepResult{Status: procedure.StepCompleted, Output: map[string]any{"run_id": legacyRun.ID}}, nil
	case procedure.ActionForget:
		repoID := paramString(params, "repo_id")
		planID := paramString(params, "plan_id")
		var plan *store.Plan
		if planID != "" {
			var err error
			plan, err = r.st.GetPlan(ctx, planID)
			if err != nil {
				return procedure.StepResult{Status: procedure.StepFailed, Error: err.Error(), Err: err}, err
			}
			repoID = plan.RepoID
		}
		repo, err := r.st.GetRepository(ctx, repoID)
		if err != nil {
			return procedure.StepResult{Status: procedure.StepFailed, Error: err.Error(), Err: err}, err
		}
		password, err := r.st.DecryptRepositoryPassword(repo)
		if err != nil {
			return procedure.StepResult{Status: procedure.StepFailed, Error: err.Error(), Err: err}, err
		}
		var legacyPlanID *string
		if plan != nil {
			legacyPlanID = &plan.ID
		}
		legacyRun, err := r.st.CreateRun(ctx, store.CreateRunParams{
			PlanID: legacyPlanID, RepoID: repo.ID, Operation: string(core.OperationForget),
		})
		if err != nil {
			return procedure.StepResult{Status: procedure.StepFailed, Error: err.Error(), Err: err}, err
		}
		opts := core.ForgetOptions{
			RunID:  legacyRun.ID,
			Host:   paramString(params, "host"),
			Prune:  paramBool(params, "prune"),
			DryRun: paramBool(params, "dry_run"),
		}
		if plan != nil {
			applyForgetRetention(&opts, plan.Retention)
			opts.Tags = plan.Tags
		}
		applyForgetRetention(&opts, paramMap(params, "retention"))
		applyForgetRetention(&opts, params)
		if tags := paramStrings(params, "tags"); len(tags) > 0 {
			opts.Tags = tags
		}
		result, err := r.runner.Forget(ctx, core.Repository{Location: repo.Location, Password: string(password)}, opts)
		r.finishLegacyRun(ctx, legacyRun.ID, result, err)
		if err != nil {
			return procedure.StepResult{Status: procedure.StepFailed, Error: err.Error(), Err: err,
				Output: map[string]any{"run_id": legacyRun.ID}}, err
		}
		status := procedure.StepCompleted
		if result.Status == core.StatusCompletedWithWarnings {
			status = procedure.StepCompletedWithWarnings
		}
		return procedure.StepResult{Status: status, Output: map[string]any{"run_id": legacyRun.ID}}, nil
	default:
		return procedure.StepResult{Status: procedure.StepFailed, Error: "unsupported procedure action"}, fmt.Errorf("unsupported procedure action %q", invocation.Action)
	}
}

func (r *procedureStepRunner) finishLegacyRun(ctx context.Context, runID string, result any, runErr error) {
	params := store.FinishRunParams{Status: store.RunStatusFailed}
	if runErr != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			params.Status = store.RunStatusCanceled
			params.ErrorMsg = "run canceled"
		} else {
			params.ErrorMsg = runErr.Error()
		}
	} else {
		switch typed := result.(type) {
		case *core.BackupResult:
			params.Status = store.RunStatusCompleted
			if typed.Status == core.StatusCompletedWithWarnings {
				params.Status = store.RunStatusCompletedWithWarnings
			}
			params.SnapshotID = typed.SnapshotID
			params.ExitCode = &typed.ExitCode
		case *core.CheckResult:
			params.Status = store.RunStatusCompleted
			params.ExitCode = &typed.ExitCode
		case *core.ForgetResult:
			params.Status = store.RunStatusCompleted
			if typed.Status == core.StatusCompletedWithWarnings {
				params.Status = store.RunStatusCompletedWithWarnings
			}
			params.ExitCode = &typed.ExitCode
		}
	}
	_, _ = r.st.FinishRun(context.WithoutCancel(ctx), runID, params)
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

func mapProcedureStepStatus(status procedure.StepStatus) store.ProcedureStepStatus {
	switch status {
	case procedure.StepRunning:
		return store.ProcedureStepRunning
	case procedure.StepWaitingApproval:
		return store.ProcedureStepWaitingApproval
	case procedure.StepCompleted:
		return store.ProcedureStepCompleted
	case procedure.StepCompletedWithWarnings:
		return store.ProcedureStepCompletedWithWarnings
	case procedure.StepSkipped:
		return store.ProcedureStepSkipped
	case procedure.StepTimedOut:
		return store.ProcedureStepTimedOut
	case procedure.StepCanceled:
		return store.ProcedureStepCanceled
	case procedure.StepInterrupted:
		return store.ProcedureStepInterrupted
	default:
		return store.ProcedureStepFailed
	}
}

func mapProcedureRunStatus(status procedure.RunStatus) store.ProcedureRunStatus {
	switch status {
	case procedure.RunCompleted:
		return store.ProcedureRunCompleted
	case procedure.RunCompletedWithWarnings:
		return store.ProcedureRunCompletedWithWarnings
	case procedure.RunFailed:
		return store.ProcedureRunFailed
	case procedure.RunCanceled:
		return store.ProcedureRunCanceled
	case procedure.RunInterrupted:
		return store.ProcedureRunInterrupted
	default:
		return store.ProcedureRunFailed
	}
}
