package job

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Mode selects the job definition representation.
type Mode string

const (
	ModeGraph  Mode = "graph"
	ModeStages Mode = "stages"
)

func (m Mode) valid() bool { return m == ModeGraph || m == ModeStages }

// Action is the operation performed by a job step.
type Action string

const (
	ActionPlan     Action = "plan"
	ActionBackup   Action = "backup"
	ActionCheck    Action = "check"
	ActionForget   Action = "forget"
	ActionApproval Action = "approval"
	ActionHTTP     Action = "http"
	ActionCopy     Action = "copy"
)

func (a Action) valid() bool {
	switch a {
	case ActionPlan, ActionBackup, ActionCheck, ActionForget, ActionApproval, ActionHTTP, ActionCopy:
		return true
	}
	return false
}

// StepStatus is the lifecycle state of a single step execution.
type StepStatus string

const (
	StepPending               StepStatus = "pending"
	StepRunning               StepStatus = "running"
	StepWaitingApproval       StepStatus = "waiting_approval"
	StepCompleted             StepStatus = "completed"
	StepCompletedWithWarnings StepStatus = "completed_with_warnings"
	StepFailed                StepStatus = "failed"
	StepSkipped               StepStatus = "skipped"
	StepTimedOut              StepStatus = "timed_out"
	StepCanceled              StepStatus = "canceled"
	StepInterrupted           StepStatus = "interrupted"

	// Aliases matching the StepStatus type name.
	StepStatusPending               = StepPending
	StepStatusRunning               = StepRunning
	StepStatusWaitingApproval       = StepWaitingApproval
	StepStatusCompleted             = StepCompleted
	StepStatusCompletedWithWarnings = StepCompletedWithWarnings
	StepStatusFailed                = StepFailed
	StepStatusSkipped               = StepSkipped
	StepStatusTimedOut              = StepTimedOut
	StepStatusCanceled              = StepCanceled
	StepStatusInterrupted           = StepInterrupted
)

func (s StepStatus) terminal() bool {
	switch s {
	case StepCompleted, StepCompletedWithWarnings, StepFailed, StepSkipped,
		StepTimedOut, StepCanceled, StepInterrupted:
		return true
	}
	return false
}

func (s StepStatus) successful() bool {
	return s == StepCompleted || s == StepCompletedWithWarnings
}

// RunStatus is the terminal state of a job run.
type RunStatus string

const (
	RunRunning               RunStatus = "running"
	RunWaitingApproval       RunStatus = "waiting_approval"
	RunCompleted             RunStatus = "completed"
	RunCompletedWithWarnings RunStatus = "completed_with_warnings"
	RunFailed                RunStatus = "failed"
	RunCanceled              RunStatus = "canceled"
	RunInterrupted           RunStatus = "interrupted"

	// Aliases matching the RunStatus type name.
	RunStatusRunning               = RunRunning
	RunStatusWaitingApproval       = RunWaitingApproval
	RunStatusCompleted             = RunCompleted
	RunStatusCompletedWithWarnings = RunCompletedWithWarnings
	RunStatusFailed                = RunFailed
	RunStatusCanceled              = RunCanceled
	RunStatusInterrupted           = RunInterrupted
)

// Backoff selects the retry delay growth.
type Backoff string

const (
	BackoffFixed       Backoff = "fixed"
	BackoffExponential Backoff = "exponential"
)

// ContinueCondition names a non-successful upstream outcome that still allows
// a downstream step to execute.
type ContinueCondition string

const (
	ContinueOnFailure  ContinueCondition = "failure"
	ContinueOnError    ContinueCondition = "error"
	ContinueOnSkipped  ContinueCondition = "skipped"
	ContinueOnCanceled ContinueCondition = "canceled"
	ContinueOnAlways   ContinueCondition = "always"
)

// NormalizeContinueCondition maps accepted input aliases ("failed" -> "failure",
// "cancelled" -> "canceled") to their canonical ContinueCondition value.
func NormalizeContinueCondition(raw string) (ContinueCondition, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(ContinueOnFailure), "failed":
		return ContinueOnFailure, true
	case string(ContinueOnError):
		return ContinueOnError, true
	case string(ContinueOnSkipped):
		return ContinueOnSkipped, true
	case string(ContinueOnCanceled), "cancelled":
		return ContinueOnCanceled, true
	case string(ContinueOnAlways):
		return ContinueOnAlways, true
	default:
		return "", false
	}
}

// NormalizeContinueConditions canonicalizes, deduplicates, and sorts a slice
// of continue_on conditions for deterministic storage and rendering.
func NormalizeContinueConditions(values []ContinueCondition) ([]ContinueCondition, error) {
	if len(values) == 0 {
		return nil, nil
	}
	seen := make(map[ContinueCondition]struct{}, len(values))
	out := make([]ContinueCondition, 0, len(values))
	for _, raw := range values {
		canon, ok := NormalizeContinueCondition(string(raw))
		if !ok {
			return nil, fmt.Errorf("%w: %q", ErrInvalidContinueOn, string(raw))
		}
		if _, dup := seen[canon]; dup {
			continue
		}
		seen[canon] = struct{}{}
		out = append(out, canon)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}

func (c ContinueCondition) valid() bool {
	switch c {
	case ContinueOnFailure, ContinueOnError, ContinueOnSkipped, ContinueOnCanceled, ContinueOnAlways:
		return true
	}
	return false
}

// RetryPolicy controls retries for a step. Limit is the number of retries after
// the first attempt. IntervalSec is the base delay between attempts.
type RetryPolicy struct {
	Limit       int     `json:"limit"`
	IntervalSec int     `json:"interval_sec"`
	Backoff     Backoff `json:"backoff,omitempty"`
}

func validRetryPolicy(policy *RetryPolicy) error {
	if policy == nil {
		return nil
	}
	if policy.Limit < 0 {
		return fmt.Errorf("%w: retry limit must not be negative", ErrInvalidRetryPolicy)
	}
	if policy.IntervalSec < 0 {
		return fmt.Errorf("%w: retry interval_sec must not be negative", ErrInvalidRetryPolicy)
	}
	switch policy.Backoff {
	case "", BackoffFixed, BackoffExponential:
	default:
		return fmt.Errorf("%w: backoff %q must be %q or %q",
			ErrInvalidRetryPolicy, string(policy.Backoff), BackoffFixed, BackoffExponential)
	}
	return nil
}

// Step is one node of a job definition.
//
// Timeout is an in-memory duration override used by tests and internal callers;
// TimeoutSec is the JSON representation accepted from the API. Likewise
// ApprovalTimeout can override ApprovalTimeoutSec.
type Step struct {
	ID                 string              `json:"id"`
	Action             Action              `json:"action"`
	Depends            []string            `json:"depends,omitempty"`
	Params             map[string]any      `json:"params,omitempty"`
	When               string              `json:"when,omitempty"`
	ContinueOn         []ContinueCondition `json:"continue_on,omitempty"`
	Timeout            time.Duration       `json:"-"`
	TimeoutSec         int                 `json:"timeout_sec,omitempty"`
	RetryPolicy        *RetryPolicy        `json:"retry_policy,omitempty"`
	ApprovalTimeout    time.Duration       `json:"-"`
	ApprovalTimeoutSec int                 `json:"approval_timeout_sec,omitempty"`
}

// Stage groups steps that may run in parallel. Steps in later stages wait for
// every step in earlier stages.
type Stage struct {
	Name  string `json:"name,omitempty"`
	Steps []Step `json:"steps"`
}

// Definition is the parsed job document. Encoding/json accepts both
// object stages (`{"stages":[{"steps":[...]}]}`) and array stages
// (`{"stages":[[...],[...]]}`).
type Definition struct {
	Steps  []Step  `json:"steps,omitempty"`
	Stages []Stage `json:"stages,omitempty"`
}

type stageWire struct {
	Name  string          `json:"name,omitempty"`
	Steps json.RawMessage `json:"steps"`
}

// UnmarshalJSON accepts both stage layouts and the graph layout.
func (d *Definition) UnmarshalJSON(data []byte) error {
	var wire struct {
		Steps  []Step          `json:"steps"`
		Stages json.RawMessage `json:"stages"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return fmt.Errorf("%w: decode definition: %v", ErrInvalidDefinition, err)
	}
	d.Steps = wire.Steps
	d.Stages = nil
	raw := bytes.TrimSpace(wire.Stages)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil
	}
	var objectStages []stageWire
	if err := json.Unmarshal(raw, &objectStages); err == nil {
		d.Stages = make([]Stage, 0, len(objectStages))
		for i, stage := range objectStages {
			var steps []Step
			if len(stage.Steps) > 0 && !bytes.Equal(bytes.TrimSpace(stage.Steps), []byte("null")) {
				if err := json.Unmarshal(stage.Steps, &steps); err != nil {
					return fmt.Errorf("%w: decode stage %d steps: %v", ErrInvalidDefinition, i, err)
				}
			}
			d.Stages = append(d.Stages, Stage{Name: stage.Name, Steps: steps})
		}
		return nil
	}
	var arrayStages [][]Step
	if err := json.Unmarshal(raw, &arrayStages); err != nil {
		return fmt.Errorf("%w: decode stages: %v", ErrInvalidDefinition, err)
	}
	d.Stages = make([]Stage, 0, len(arrayStages))
	for _, steps := range arrayStages {
		d.Stages = append(d.Stages, Stage{Steps: steps})
	}
	return nil
}

// UnmarshalJSON accepts step_id as an alias for id, timeout as an alias for
// timeout_sec, and a handful of JSON-friendly condition forms.
func (s *Step) UnmarshalJSON(data []byte) error {
	var wire struct {
		ID                 string          `json:"id"`
		StepID             string          `json:"step_id"`
		Action             Action          `json:"action"`
		Depends            json.RawMessage `json:"depends"`
		Params             map[string]any  `json:"params"`
		When               json.RawMessage `json:"when"`
		ContinueOn         json.RawMessage `json:"continue_on"`
		Timeout            json.RawMessage `json:"timeout"`
		TimeoutSec         int             `json:"timeout_sec"`
		RetryPolicy        *RetryPolicy    `json:"retry_policy"`
		ApprovalTimeout    json.RawMessage `json:"approval_timeout"`
		ApprovalTimeoutSec int             `json:"approval_timeout_sec"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	s.ID = wire.ID
	if s.ID == "" {
		s.ID = wire.StepID
	}
	s.Action = wire.Action
	s.Depends = nil
	if raw := bytes.TrimSpace(wire.Depends); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		if err := json.Unmarshal(raw, &s.Depends); err != nil {
			var single string
			if singleErr := json.Unmarshal(raw, &single); singleErr != nil {
				return fmt.Errorf("job: decode depends: %v", err)
			}
			s.Depends = []string{single}
		}
	}
	s.Params = wire.Params
	s.ContinueOn = nil
	if raw := bytes.TrimSpace(wire.ContinueOn); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		var list []ContinueCondition
		if err := json.Unmarshal(raw, &list); err != nil {
			var single ContinueCondition
			if singleErr := json.Unmarshal(raw, &single); singleErr != nil {
				return fmt.Errorf("job: decode continue_on: %v", err)
			}
			list = []ContinueCondition{single}
		}
		normalized, err := NormalizeContinueConditions(list)
		if err != nil {
			return err
		}
		s.ContinueOn = normalized
	}
	if len(bytes.TrimSpace(wire.When)) > 0 {
		var asString string
		if err := json.Unmarshal(wire.When, &asString); err == nil {
			s.When = asString
		} else {
			var asBool bool
			if err := json.Unmarshal(wire.When, &asBool); err == nil {
				if asBool {
					s.When = "true"
				} else {
					s.When = "false"
				}
			} else {
				s.When = string(bytes.TrimSpace(wire.When))
			}
		}
	}
	s.TimeoutSec = wire.TimeoutSec
	if s.TimeoutSec == 0 {
		if seconds, duration, err := parseJSONTimeout(wire.Timeout); err != nil {
			return err
		} else {
			s.TimeoutSec = seconds
			s.Timeout = duration
		}
	}
	s.RetryPolicy = wire.RetryPolicy
	s.ApprovalTimeoutSec = wire.ApprovalTimeoutSec
	if s.ApprovalTimeoutSec == 0 {
		if seconds, duration, err := parseJSONTimeout(wire.ApprovalTimeout); err != nil {
			return err
		} else {
			s.ApprovalTimeoutSec = seconds
			s.ApprovalTimeout = duration
		}
	}
	return nil
}

func parseJSONTimeout(raw json.RawMessage) (int, time.Duration, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, 0, nil
	}
	var number float64
	if err := json.Unmarshal(trimmed, &number); err == nil {
		return int(number), time.Duration(number * float64(time.Second)), nil
	}
	var text string
	if err := json.Unmarshal(trimmed, &text); err != nil {
		return 0, 0, fmt.Errorf("%w: timeout must be seconds or a duration string", ErrInvalidTimeout)
	}
	duration, err := time.ParseDuration(text)
	if err != nil {
		return 0, 0, fmt.Errorf("%w: %q", ErrInvalidTimeout, text)
	}
	return int(duration / time.Second), duration, nil
}

// Node is a compiled step together with its resolved dependencies.
type Node struct {
	Step    Step
	Depends []string
	Stage   int
	Index   int
}

// Plan is a validated, deterministically ordered DAG.
type Plan struct {
	Mode  Mode
	Nodes []*Node
	Order []string
	index map[string]*Node
}

// Node returns the compiled node with the given step id.
func (p *Plan) Node(id string) *Node {
	if p == nil || p.index == nil {
		return nil
	}
	return p.index[id]
}

// StepInvocation is passed to a StepRunner for every attempt.
type StepInvocation struct {
	RunID           string
	JobName         string
	Step            Step
	StepID          string
	Action          Action
	Params          map[string]any
	Attempt         int
	ResolvedOutputs map[string]map[string]any
}

// StepResult is the runner outcome. Status defaults to completed when empty.
type StepResult struct {
	Status   StepStatus
	Output   map[string]any
	Warnings []string
	Error    string
	Err      error `json:"-"`
}

// StepRun is the final execution record of one compiled node.
type StepRun struct {
	StepID        string
	Action        Action
	Status        StepStatus
	Attempts      int
	StartedAt     time.Time
	FinishedAt    time.Time
	Output        map[string]any
	Warnings      []string
	Error         string
	SkippedReason string
}

// RunResult is the final outcome of one job execution.
type RunResult struct {
	RunID         string
	JobName       string
	Status        RunStatus
	StartedAt     time.Time
	FinishedAt    time.Time
	Steps         []StepRun
	Error         string
	HookErrors    []string
	CompiledOrder []string
}

// StepRunner executes one step attempt. It must honour ctx cancellation.
type StepRunner interface {
	RunStep(ctx context.Context, invocation StepInvocation) (StepResult, error)
}

// RunRequest starts an engine execution. Definition may be Definition,
// *Definition, json.RawMessage, []byte, a JSON string, or a map.
type RunRequest struct {
	RunID      string
	JobName    string
	Mode       Mode
	Definition any
}

// StateStore persists run and step state transitions. It must be safe for
// concurrent step calls when the engine runs parallel nodes.
type StateStore interface {
	StartRun(ctx context.Context, request RunRequest) error
	StartStep(ctx context.Context, runID string, step Step) error
	FinishStep(ctx context.Context, runID string, stepID string, result StepResult) error
	FinishRun(ctx context.Context, runID string, result RunResult) error
}

// ApprovalDecision is the operator response to an approval step.
type ApprovalDecision string

const (
	ApprovalApproved ApprovalDecision = "approved"
	ApprovalRejected ApprovalDecision = "rejected"
)

// ApprovalRequest describes a pending approval gate.
type ApprovalRequest struct {
	RunID    string
	JobName  string
	StepID   string
	Deadline time.Time
}

// ApprovalAwaiter blocks until an approval is decided or the context ends.
type ApprovalAwaiter interface {
	AwaitApproval(ctx context.Context, request ApprovalRequest) (ApprovalDecision, error)
}

// HookTrigger identifies a hook lifecycle event.
type HookTrigger string

const (
	HookOnStart   HookTrigger = "on_start"
	HookOnSuccess HookTrigger = "on_success"
	HookOnFailure HookTrigger = "on_failure"
)

// HookEvent is dispatched at job lifecycle boundaries.
type HookEvent struct {
	Trigger HookTrigger
	RunID   string
	JobName string
	Status  RunStatus
	Error   string
	Result  *RunResult
}

// HookDispatcher fires lifecycle hooks. Hook failures must never flip a
// job result; the engine records them in RunResult.HookErrors.
type HookDispatcher interface {
	Dispatch(ctx context.Context, event HookEvent) error
}
