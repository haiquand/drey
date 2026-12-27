package job

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// EngineConfig wires the lightweight DAG executor to its adapters. All fields
// are optional in tests; a nil Runner makes Run return ErrRunnerRequired.
type EngineConfig struct {
	Runner    StepRunner
	State     StateStore
	Approvals ApprovalAwaiter
	Hooks     HookDispatcher
	Now       func() time.Time
	Sleep     func(context.Context, time.Duration) error
}

// Engine executes compiled job definitions.
type Engine struct {
	runner    StepRunner
	state     StateStore
	approvals ApprovalAwaiter
	hooks     HookDispatcher
	now       func() time.Time
	sleep     func(context.Context, time.Duration) error
}

// NewEngine builds an Engine from narrow adapter interfaces.
func NewEngine(config EngineConfig) *Engine {
	engine := &Engine{
		runner:    config.Runner,
		state:     config.State,
		approvals: config.Approvals,
		hooks:     config.Hooks,
		now:       config.Now,
		sleep:     config.Sleep,
	}
	if engine.now == nil {
		engine.now = time.Now
	}
	if engine.sleep == nil {
		engine.sleep = sleepContext
	}
	return engine
}

type execution struct {
	node         *Node
	status       StepStatus
	attempts     int
	startedAt    time.Time
	finishedAt   time.Time
	output       map[string]any
	warnings     []string
	errorMessage string
	err          error
	errored      bool
	skipped      string
}

// Run compiles and executes a job. Step failures are represented in the
// returned RunResult; the error return is reserved for invalid definitions,
// missing runners and state-store setup failures.
func (e *Engine) Run(ctx context.Context, request RunRequest) (*RunResult, error) {
	if e == nil || e.runner == nil {
		return nil, ErrRunnerRequired
	}
	plan, err := Compile(request.Mode, request.Definition)
	if err != nil {
		return nil, err
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	startedAt := e.now()
	result := &RunResult{
		RunID:         request.RunID,
		JobName:       request.JobName,
		Status:        RunRunning,
		StartedAt:     startedAt,
		CompiledOrder: append([]string(nil), plan.Order...),
	}
	hookErrors := make([]string, 0, 2)
	if e.state != nil {
		if err := e.state.StartRun(runCtx, request); err != nil {
			return nil, fmt.Errorf("job: start run: %w", err)
		}
	}
	if err := e.dispatchHook(runCtx, HookEvent{
		Trigger: HookOnStart,
		RunID:   request.RunID,
		JobName: request.JobName,
		Status:  RunRunning,
		Result:  result,
	}); err != nil {
		hookErrors = append(hookErrors, err.Error())
	}

	executions, runErr := e.executePlan(runCtx, request, plan)
	result.FinishedAt = e.now()
	result.Steps = orderedSteps(plan, executions)
	result.Status, result.Error = finalRunStatus(ctx, result.Steps, runErr)
	result.HookErrors = hookErrors

	if e.state != nil {
		if err := e.state.FinishRun(context.WithoutCancel(ctx), request.RunID, *result); err != nil && result.Error == "" {
			result.Error = "job: finish run: " + err.Error()
		}
	}

	hookCtx := context.WithoutCancel(ctx)
	var trigger HookTrigger
	switch result.Status {
	case RunCompleted, RunCompletedWithWarnings:
		trigger = HookOnSuccess
	case RunFailed:
		trigger = HookOnFailure
	}
	if trigger != "" {
		if err := e.dispatchHook(hookCtx, HookEvent{
			Trigger: trigger,
			RunID:   request.RunID,
			JobName: request.JobName,
			Status:  result.Status,
			Error:   result.Error,
			Result:  result,
		}); err != nil {
			result.HookErrors = append(result.HookErrors, err.Error())
		}
	}
	return result, nil
}

// Execute is an alias for Run.
func (e *Engine) Execute(ctx context.Context, request RunRequest) (*RunResult, error) {
	return e.Run(ctx, request)
}

func (e *Engine) executePlan(ctx context.Context, request RunRequest, plan *Plan) ([]*execution, error) {
	count := len(plan.Nodes)
	executions := make([]*execution, count)
	launched := make([]bool, count)
	resolved := make([]bool, count)
	outputs := make(map[string]map[string]any, count)
	statuses := make(map[string]StepStatus, count)
	done := make(chan int, count)
	var inflight int
	var resolvedCount int

	markFinished := func(index int, exec *execution) {
		executions[index] = exec
		launched[index] = true
		resolved[index] = true
		resolvedCount++
		if exec.output != nil {
			outputs[exec.node.Step.ID] = exec.output
		}
		statuses[exec.node.Step.ID] = exec.status
		if e.state != nil {
			_ = e.state.FinishStep(context.WithoutCancel(ctx), request.RunID, exec.node.Step.ID, StepResult{
				Status:   exec.status,
				Output:   exec.output,
				Warnings: exec.warnings,
				Error:    exec.errorMessage,
				Err:      exec.err,
			})
		}
	}

	var launchReady func()
	launchReady = func() {
		for {
			progress := false
			for index, node := range plan.Nodes {
				if launched[index] || !dependenciesResolved(node, resolved, plan) {
					continue
				}
				launched[index] = true
				cleanupAfterCancel := false
				if ctx.Err() != nil {
					if !shouldRunAfterCancel(node, executions, plan) {
						now := e.now()
						markFinished(index, &execution{
							node:         node,
							status:       StepCanceled,
							startedAt:    now,
							finishedAt:   now,
							errorMessage: "run canceled",
						})
						progress = true
						continue
					}
					cleanupAfterCancel = true
				} else if reason := dependencyBlockReason(node, executions, plan); reason != "" {
					now := e.now()
					markFinished(index, &execution{
						node:       node,
						status:     StepSkipped,
						startedAt:  now,
						finishedAt: now,
						skipped:    reason,
					})
					progress = true
					continue
				}

				condition := conditionContext{outputs: outputs, statuses: statuses}
				ok, err := evaluateCondition(node.Step.When, condition)
				if err != nil {
					now := e.now()
					markFinished(index, &execution{
						node:         node,
						status:       StepFailed,
						startedAt:    now,
						finishedAt:   now,
						errorMessage: err.Error(),
						err:          err,
						errored:      true,
					})
					progress = true
					continue
				}
				if !ok {
					now := e.now()
					markFinished(index, &execution{
						node:       node,
						status:     StepSkipped,
						startedAt:  now,
						finishedAt: now,
						skipped:    "condition evaluated to false",
					})
					progress = true
					continue
				}

				params, err := interpolateParams(node.Step.Params, outputs)
				if err != nil {
					now := e.now()
					markFinished(index, &execution{
						node:         node,
						status:       StepFailed,
						startedAt:    now,
						finishedAt:   now,
						errorMessage: err.Error(),
						err:          err,
						errored:      true,
					})
					progress = true
					continue
				}
				step := node.Step
				step.Params = params
				inflight++
				go func(index int, node *Node, step Step, cleanup bool) {
					stepCtx := ctx
					cancelStep := func() {}
					if cleanup {
						stepCtx, cancelStep = cleanupStepContext(ctx, step)
					}
					defer cancelStep()
					exec := e.executeStep(stepCtx, request, step)
					exec.node = node
					executions[index] = exec
					done <- index
				}(index, node, step, cleanupAfterCancel)
			}
			if !progress {
				return
			}
		}
	}

	launchReady()
	for resolvedCount < count {
		if inflight == 0 {
			return executions, fmt.Errorf("job: scheduler stalled with %d unresolved steps", count-resolvedCount)
		}
		index := <-done
		inflight--
		exec := executions[index]
		executions[index] = nil
		if exec == nil {
			return executions, fmt.Errorf("job: step %d returned no execution", index)
		}
		markFinished(index, exec)
		launchReady()
	}
	return executions, nil
}

func dependenciesResolved(node *Node, resolved []bool, plan *Plan) bool {
	for _, dependency := range node.Depends {
		dep := plan.Node(dependency)
		if dep == nil || !resolved[dep.Index] {
			return false
		}
	}
	return true
}

func dependencyBlockReason(node *Node, executions []*execution, plan *Plan) string {
	for _, dependency := range node.Depends {
		dep := plan.Node(dependency)
		if dep == nil {
			return fmt.Sprintf("dependency %q is missing", dependency)
		}
		exec := executions[dep.Index]
		if exec == nil {
			return fmt.Sprintf("dependency %q has no result", dependency)
		}
		if containsContinue(node.Step.ContinueOn, ContinueOnAlways) {
			continue
		}
		switch exec.status {
		case StepCompleted, StepCompletedWithWarnings:
			continue
		case StepFailed, StepTimedOut:
			if containsContinue(node.Step.ContinueOn, ContinueOnFailure) {
				continue
			}
			if exec.errored && containsContinue(node.Step.ContinueOn, ContinueOnError) {
				continue
			}
		case StepCanceled, StepInterrupted:
			if containsContinue(node.Step.ContinueOn, ContinueOnCanceled) {
				continue
			}
		case StepSkipped:
			if containsContinue(node.Step.ContinueOn, ContinueOnSkipped) {
				continue
			}
		}
		return fmt.Sprintf("dependency %q finished with %s", dependency, exec.status)
	}
	return ""
}

const defaultCleanupTimeout = 2 * time.Minute

func cleanupStepContext(parent context.Context, step Step) (context.Context, context.CancelFunc) {
	timeout := defaultCleanupTimeout
	if st := stepTimeout(step); st > 0 {
		timeout = st
	}
	return context.WithTimeout(context.WithoutCancel(parent), timeout)
}

func shouldRunAfterCancel(node *Node, executions []*execution, plan *Plan) bool {
	if len(node.Depends) == 0 {
		return false
	}
	if dependencyBlockReason(node, executions, plan) != "" {
		return false
	}
	if containsContinue(node.Step.ContinueOn, ContinueOnAlways) {
		return true
	}
	if containsContinue(node.Step.ContinueOn, ContinueOnCanceled) {
		for _, dependency := range node.Depends {
			dep := plan.Node(dependency)
			if dep == nil {
				continue
			}
			exec := executions[dep.Index]
			if exec != nil && (exec.status == StepCanceled || exec.status == StepInterrupted) {
				return true
			}
		}
	}
	return false
}

func containsContinue(values []ContinueCondition, want ContinueCondition) bool {
	for _, value := range values {
		canon, ok := NormalizeContinueCondition(string(value))
		if ok && canon == want {
			return true
		}
	}
	return false
}

func (e *Engine) executeStep(ctx context.Context, request RunRequest, step Step) *execution {
	if step.Action == ActionApproval {
		return e.executeApproval(ctx, request, step)
	}
	maxAttempts := 1
	if step.RetryPolicy != nil {
		maxAttempts += step.RetryPolicy.Limit
	}
	var last *execution
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		exec := e.runAttempt(ctx, request, step, attempt)
		last = exec
		if exec.status == StepCompleted || exec.status == StepCompletedWithWarnings ||
			exec.status == StepCanceled || exec.status == StepTimedOut ||
			exec.status == StepSkipped || exec.status == StepInterrupted {
			break
		}
		if !shouldRetry(step.RetryPolicy, exec, attempt, maxAttempts) {
			break
		}
		if err := e.retryDelay(ctx, step.RetryPolicy, attempt); err != nil {
			now := e.now()
			last = &execution{
				node:         nil,
				status:       StepCanceled,
				attempts:     attempt,
				startedAt:    exec.startedAt,
				finishedAt:   now,
				errorMessage: "run canceled during retry backoff",
			}
			break
		}
	}
	if last == nil {
		now := e.now()
		last = &execution{status: StepFailed, startedAt: now, finishedAt: now, errorMessage: "step did not run"}
	}
	return last
}

func (e *Engine) runAttempt(ctx context.Context, request RunRequest, step Step, attempt int) *execution {
	startedAt := e.now()
	if e.state != nil && attempt == 1 {
		if err := e.state.StartStep(ctx, request.RunID, step); err != nil {
			return &execution{
				status:       StepFailed,
				attempts:     attempt,
				startedAt:    startedAt,
				finishedAt:   e.now(),
				errorMessage: "job: start step: " + err.Error(),
				err:          err,
				errored:      true,
			}
		}
	}

	attemptCtx := ctx
	cancel := func() {}
	if timeout := stepTimeout(step); timeout > 0 {
		attemptCtx, cancel = context.WithTimeout(ctx, timeout)
	} else {
		attemptCtx, cancel = context.WithCancel(ctx)
	}
	result, runErr := e.runner.RunStep(attemptCtx, StepInvocation{
		RunID:   request.RunID,
		JobName: request.JobName,
		Step:    step,
		StepID:  step.ID,
		Action:  step.Action,
		Params:  step.Params,
		Attempt: attempt,
	})
	finishedAt := e.now()
	deadlineExceeded := attemptCtx.Err() == context.DeadlineExceeded && ctx.Err() == nil
	parentCanceled := ctx.Err() != nil
	cancel()

	exec := &execution{
		status:       result.Status,
		attempts:     attempt,
		startedAt:    startedAt,
		finishedAt:   finishedAt,
		output:       result.Output,
		warnings:     append([]string(nil), result.Warnings...),
		errorMessage: result.Error,
		err:          runErr,
	}
	if result.Err != nil {
		exec.err = result.Err
	}
	if deadlineExceeded {
		exec.status = StepTimedOut
		exec.err = context.DeadlineExceeded
		if exec.errorMessage == "" {
			exec.errorMessage = fmt.Sprintf("step timed out after %s", stepTimeout(step))
		}
		return exec
	}
	if parentCanceled {
		exec.status = StepCanceled
		exec.err = ctx.Err()
		if exec.errorMessage == "" {
			exec.errorMessage = "run canceled"
		}
		return exec
	}
	if exec.status == StepCanceled || exec.status == StepTimedOut || exec.status == StepInterrupted {
		return exec
	}
	if runErr != nil {
		switch {
		case errors.Is(runErr, context.Canceled):
			exec.status = StepCanceled
			if exec.errorMessage == "" {
				exec.errorMessage = "step canceled"
			}
		case errors.Is(runErr, context.DeadlineExceeded):
			exec.status = StepTimedOut
			if exec.errorMessage == "" {
				exec.errorMessage = "step deadline exceeded"
			}
		default:
			exec.status = StepFailed
			exec.errored = true
			if exec.errorMessage == "" {
				exec.errorMessage = runErr.Error()
			}
		}
		return exec
	}
	if exec.status == "" {
		switch {
		case exec.err != nil:
			exec.status = StepFailed
			exec.errored = true
			if exec.errorMessage == "" {
				exec.errorMessage = exec.err.Error()
			}
		case exec.errorMessage != "":
			exec.status = StepFailed
		default:
			exec.status = StepCompleted
		}
	}
	if !exec.status.terminal() {
		exec.status = StepFailed
		exec.errored = true
		exec.err = fmt.Errorf("job: step %q returned non-terminal status %q", step.ID, string(exec.status))
		if exec.errorMessage == "" {
			exec.errorMessage = exec.err.Error()
		}
	}
	return exec
}

func (e *Engine) executeApproval(ctx context.Context, request RunRequest, step Step) *execution {
	startedAt := e.now()
	if e.approvals == nil {
		return &execution{
			status:       StepFailed,
			startedAt:    startedAt,
			finishedAt:   e.now(),
			errorMessage: ErrApprovalUnavailable.Error(),
			err:          ErrApprovalUnavailable,
			errored:      true,
		}
	}
	timeout := step.ApprovalTimeout
	if timeout <= 0 && step.ApprovalTimeoutSec > 0 {
		timeout = time.Duration(step.ApprovalTimeoutSec) * time.Second
	}
	if timeout <= 0 {
		timeout = 24 * time.Hour
	}
	approvalCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	deadline := startedAt.Add(timeout)
	decision, err := e.approvals.AwaitApproval(approvalCtx, ApprovalRequest{
		RunID:    request.RunID,
		JobName:  request.JobName,
		StepID:   step.ID,
		Deadline: deadline,
	})
	finishedAt := e.now()
	exec := &execution{
		attempts:   1,
		startedAt:  startedAt,
		finishedAt: finishedAt,
	}
	switch {
	case approvalCtx.Err() == context.DeadlineExceeded && ctx.Err() == nil:
		exec.status = StepTimedOut
		exec.err = context.DeadlineExceeded
		exec.errorMessage = "approval timed out"
	case ctx.Err() != nil:
		exec.status = StepCanceled
		exec.err = ctx.Err()
		exec.errorMessage = "run canceled"
	case errors.Is(err, ErrApprovalTimedOut):
		exec.status = StepTimedOut
		exec.err = ErrApprovalTimedOut
		exec.errorMessage = err.Error()
	case errors.Is(err, ErrApprovalCanceled) || errors.Is(err, context.Canceled):
		exec.status = StepCanceled
		exec.err = err
		exec.errorMessage = err.Error()
	case errors.Is(err, ErrApprovalRejected):
		exec.status = StepFailed
		exec.err = err
		exec.errorMessage = err.Error()
	case err != nil:
		exec.status = StepFailed
		exec.err = err
		exec.errored = true
		exec.errorMessage = err.Error()
	case decision == ApprovalApproved:
		exec.status = StepCompleted
	case decision == ApprovalRejected:
		exec.status = StepFailed
		exec.err = ErrApprovalRejected
		exec.errorMessage = ErrApprovalRejected.Error()
	default:
		exec.status = StepFailed
		exec.errored = true
		exec.err = fmt.Errorf("job: unknown approval decision %q", string(decision))
		exec.errorMessage = exec.err.Error()
	}
	return exec
}

func stepTimeout(step Step) time.Duration {
	if step.Timeout > 0 {
		return step.Timeout
	}
	if step.TimeoutSec > 0 {
		return time.Duration(step.TimeoutSec) * time.Second
	}
	return 0
}

func shouldRetry(policy *RetryPolicy, exec *execution, attempt, maxAttempts int) bool {
	if policy == nil || policy.Limit <= 0 || attempt >= maxAttempts || exec == nil {
		return false
	}
	if exec.status == StepCanceled || exec.status == StepTimedOut ||
		exec.status == StepSkipped || exec.status == StepInterrupted {
		return false
	}
	if isExternalLock(exec.err) {
		return false
	}
	return exec.errored || exec.status == StepFailed
}

func (e *Engine) retryDelay(ctx context.Context, policy *RetryPolicy, attempt int) error {
	if policy == nil || policy.IntervalSec <= 0 {
		return ctx.Err()
	}
	delay := time.Duration(policy.IntervalSec) * time.Second
	if policy.Backoff == BackoffExponential && attempt > 1 {
		delay *= time.Duration(1 << (attempt - 1))
	}
	return e.sleep(ctx, delay)
}

func isExternalLock(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrExternalLock) {
		return true
	}
	var lockErr ExternalLockError
	return errors.As(err, &lockErr) && lockErr.ExternalLock()
}

func orderedSteps(plan *Plan, executions []*execution) []StepRun {
	steps := make([]StepRun, 0, len(plan.Order))
	for _, id := range plan.Order {
		node := plan.Node(id)
		if node == nil {
			continue
		}
		exec := executions[node.Index]
		if exec == nil {
			continue
		}
		steps = append(steps, StepRun{
			StepID:        id,
			Action:        node.Step.Action,
			Status:        exec.status,
			Attempts:      exec.attempts,
			StartedAt:     exec.startedAt,
			FinishedAt:    exec.finishedAt,
			Output:        exec.output,
			Warnings:      append([]string(nil), exec.warnings...),
			Error:         exec.errorMessage,
			SkippedReason: exec.skipped,
		})
	}
	return steps
}

func finalRunStatus(parent context.Context, steps []StepRun, runErr error) (RunStatus, string) {
	if parent.Err() != nil {
		return RunCanceled, "run canceled"
	}
	var (
		canceled   bool
		failed     bool
		warnings   bool
		firstError string
	)
	for _, step := range steps {
		switch step.Status {
		case StepCanceled:
			canceled = true
		case StepFailed, StepTimedOut, StepInterrupted:
			failed = true
			if firstError == "" {
				firstError = step.Error
				if firstError == "" {
					firstError = string(step.Status)
				}
			}
		case StepCompletedWithWarnings:
			warnings = true
		}
		if len(step.Warnings) > 0 {
			warnings = true
		}
	}
	if runErr != nil && firstError == "" {
		firstError = runErr.Error()
	}
	switch {
	case canceled:
		return RunCanceled, "run canceled"
	case failed:
		return RunFailed, firstError
	case runErr != nil:
		return RunFailed, firstError
	case warnings:
		return RunCompletedWithWarnings, ""
	default:
		return RunCompleted, ""
	}
}

func (e *Engine) dispatchHook(ctx context.Context, event HookEvent) error {
	if e.hooks == nil {
		return nil
	}
	return e.hooks.Dispatch(ctx, event)
}

func sleepContext(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
