package store

import (
	"strings"
	"time"
)

// ProcedureMode selects the representation of a procedure definition.
type ProcedureMode string

const (
	// ProcedureModeGraph is a node/edge workflow definition.
	ProcedureModeGraph ProcedureMode = "graph"
	// ProcedureModeStages is an ordered stage definition.
	ProcedureModeStages ProcedureMode = "stages"
)

func (m ProcedureMode) valid() bool {
	return m == ProcedureModeGraph || m == ProcedureModeStages
}

// Procedure is a reusable workflow definition. Definition and Hooks are JSON
// objects validated by the store before they are persisted. Schedule is the
// optional embedded cron trigger; it is stored in the schedule_json column.
type Procedure struct {
	ID         string
	Name       string
	Mode       ProcedureMode
	Definition map[string]any
	Hooks      map[string]any
	Schedule   Schedule
	ManagedBy  string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// CreateProcedureParams describes a new procedure.
type CreateProcedureParams struct {
	Name       string
	Mode       ProcedureMode
	Definition map[string]any
	Hooks      map[string]any
	Schedule   *Schedule
	ManagedBy  string
}

// UpdateProcedureParams applies the non-nil fields.
type UpdateProcedureParams struct {
	Name       *string
	Mode       *ProcedureMode
	Definition *map[string]any
	Hooks      *map[string]any
	Schedule   *Schedule
	ManagedBy  *string
}

// ProcedureRunTrigger records how a procedure run was started.
type ProcedureRunTrigger string

const (
	// ProcedureTriggerManual is an operator-triggered procedure run.
	ProcedureTriggerManual ProcedureRunTrigger = "manual"
	// ProcedureTriggerSchedule is a scheduler-triggered procedure run.
	ProcedureTriggerSchedule ProcedureRunTrigger = "schedule"

	// ProcedureRunTriggerManual is an alias matching the ProcedureRun type name.
	ProcedureRunTriggerManual = ProcedureTriggerManual
	// ProcedureRunTriggerSchedule is an alias matching the ProcedureRun type name.
	ProcedureRunTriggerSchedule = ProcedureTriggerSchedule
)

func (t ProcedureRunTrigger) valid() bool {
	return t == ProcedureTriggerManual || t == ProcedureTriggerSchedule
}

// ProcedureRunStatus enumerates the lifecycle of a procedure run.
type ProcedureRunStatus string

const (
	ProcedureRunRunning               ProcedureRunStatus = "running"
	ProcedureRunWaitingApproval       ProcedureRunStatus = "waiting_approval"
	ProcedureRunCompleted             ProcedureRunStatus = "completed"
	ProcedureRunCompletedWithWarnings ProcedureRunStatus = "completed_with_warnings"
	ProcedureRunFailed                ProcedureRunStatus = "failed"
	ProcedureRunCanceled              ProcedureRunStatus = "canceled"
	ProcedureRunInterrupted           ProcedureRunStatus = "interrupted"

	// Aliases matching the ProcedureRunStatus type name.
	ProcedureRunStatusRunning               = ProcedureRunRunning
	ProcedureRunStatusWaitingApproval       = ProcedureRunWaitingApproval
	ProcedureRunStatusCompleted             = ProcedureRunCompleted
	ProcedureRunStatusCompletedWithWarnings = ProcedureRunCompletedWithWarnings
	ProcedureRunStatusFailed                = ProcedureRunFailed
	ProcedureRunStatusCanceled              = ProcedureRunCanceled
	ProcedureRunStatusInterrupted           = ProcedureRunInterrupted
)

func (s ProcedureRunStatus) valid() bool {
	switch s {
	case ProcedureRunRunning, ProcedureRunWaitingApproval, ProcedureRunCompleted,
		ProcedureRunCompletedWithWarnings, ProcedureRunFailed, ProcedureRunCanceled,
		ProcedureRunInterrupted:
		return true
	}
	return false
}

// Terminal reports whether no further progress is expected for the status.
func (s ProcedureRunStatus) Terminal() bool {
	switch s {
	case ProcedureRunCompleted, ProcedureRunCompletedWithWarnings, ProcedureRunFailed,
		ProcedureRunCanceled, ProcedureRunInterrupted:
		return true
	}
	return false
}

// ProcedureRunWarning records a non-fatal problem (for example a failed hook
// delivery) attached to a procedure run. Warnings never make a run fail.
type ProcedureRunWarning struct {
	HookID     string         `json:"hook_id,omitempty"`
	HookName   string         `json:"hook_name,omitempty"`
	Trigger    string         `json:"trigger,omitempty"`
	StatusCode int            `json:"status_code,omitempty"`
	Message    string         `json:"message"`
	Details    map[string]any `json:"details,omitempty"`
	At         time.Time      `json:"at"`
}

// ProcedureWarning is an alias for ProcedureRunWarning.
type ProcedureWarning = ProcedureRunWarning

// ProcedureRun records one execution of a procedure. ProcedureID and
// ScheduleID become NULL when their source row is deleted; the historical run
// itself is kept. Warnings is the decoded warnings_json document.
type ProcedureRun struct {
	ID          string
	ProcedureID *string
	ScheduleID  *string
	Trigger     ProcedureRunTrigger
	Status      ProcedureRunStatus
	ErrorMsg    string
	Warnings    []ProcedureRunWarning
	StartedAt   time.Time
	FinishedAt  *time.Time
}

// CreateProcedureRunParams starts a procedure run. Status defaults to running.
type CreateProcedureRunParams struct {
	ProcedureID *string
	ScheduleID  *string
	Trigger     ProcedureRunTrigger
	Status      ProcedureRunStatus
	StartedAt   time.Time
}

// UpdateProcedureRunParams applies the non-nil fields. An empty ProcedureID or
// ScheduleID clears the corresponding association. Warnings replaces the whole
// warning list when non-nil; use AppendProcedureRunWarnings to add entries.
type UpdateProcedureRunParams struct {
	ProcedureID *string
	ScheduleID  *string
	Trigger     *ProcedureRunTrigger
	Status      *ProcedureRunStatus
	ErrorMsg    *string
	Warnings    *[]ProcedureRunWarning
	FinishedAt  *time.Time
}

// FinishProcedureRunParams closes a procedure run with a terminal status.
type FinishProcedureRunParams struct {
	Status   ProcedureRunStatus
	ErrorMsg string
}

// ProcedureStepAction is the action a procedure step performs.
type ProcedureStepAction string

const (
	ProcedureStepPlan     ProcedureStepAction = "plan"
	ProcedureStepBackup   ProcedureStepAction = "backup"
	ProcedureStepCheck    ProcedureStepAction = "check"
	ProcedureStepForget   ProcedureStepAction = "forget"
	ProcedureStepApproval ProcedureStepAction = "approval"

	// Aliases matching the ProcedureStepAction type name.
	ProcedureStepActionPlan     = ProcedureStepPlan
	ProcedureStepActionBackup   = ProcedureStepBackup
	ProcedureStepActionCheck    = ProcedureStepCheck
	ProcedureStepActionForget   = ProcedureStepForget
	ProcedureStepActionApproval = ProcedureStepApproval
)

func (a ProcedureStepAction) valid() bool {
	switch a {
	case ProcedureStepPlan, ProcedureStepBackup, ProcedureStepCheck,
		ProcedureStepForget, ProcedureStepApproval:
		return true
	}
	return false
}

// ProcedureStepStatus enumerates the lifecycle of a single procedure step.
type ProcedureStepStatus string

const (
	ProcedureStepPending               ProcedureStepStatus = "pending"
	ProcedureStepRunning               ProcedureStepStatus = "running"
	ProcedureStepWaitingApproval       ProcedureStepStatus = "waiting_approval"
	ProcedureStepCompleted             ProcedureStepStatus = "completed"
	ProcedureStepCompletedWithWarnings ProcedureStepStatus = "completed_with_warnings"
	ProcedureStepFailed                ProcedureStepStatus = "failed"
	ProcedureStepSkipped               ProcedureStepStatus = "skipped"
	ProcedureStepTimedOut              ProcedureStepStatus = "timed_out"
	ProcedureStepCanceled              ProcedureStepStatus = "canceled"
	ProcedureStepInterrupted           ProcedureStepStatus = "interrupted"

	// Aliases matching the ProcedureStepStatus type name.
	ProcedureStepStatusPending               = ProcedureStepPending
	ProcedureStepStatusRunning               = ProcedureStepRunning
	ProcedureStepStatusWaitingApproval       = ProcedureStepWaitingApproval
	ProcedureStepStatusCompleted             = ProcedureStepCompleted
	ProcedureStepStatusCompletedWithWarnings = ProcedureStepCompletedWithWarnings
	ProcedureStepStatusFailed                = ProcedureStepFailed
	ProcedureStepStatusSkipped               = ProcedureStepSkipped
	ProcedureStepStatusTimedOut              = ProcedureStepTimedOut
	ProcedureStepStatusCanceled              = ProcedureStepCanceled
	ProcedureStepStatusInterrupted           = ProcedureStepInterrupted
)

func (s ProcedureStepStatus) valid() bool {
	switch s {
	case ProcedureStepPending, ProcedureStepRunning, ProcedureStepWaitingApproval,
		ProcedureStepCompleted, ProcedureStepCompletedWithWarnings, ProcedureStepFailed,
		ProcedureStepSkipped, ProcedureStepTimedOut, ProcedureStepCanceled,
		ProcedureStepInterrupted:
		return true
	}
	return false
}

// Terminal reports whether no further progress is expected for the step status.
func (s ProcedureStepStatus) Terminal() bool {
	switch s {
	case ProcedureStepCompleted, ProcedureStepCompletedWithWarnings, ProcedureStepFailed,
		ProcedureStepSkipped, ProcedureStepTimedOut, ProcedureStepCanceled,
		ProcedureStepInterrupted:
		return true
	}
	return false
}

// ProcedureStepRun records one step of a procedure run.
type ProcedureStepRun struct {
	ID               string
	ProcedureRunID   string
	StepID           string
	Action           ProcedureStepAction
	Status           ProcedureStepStatus
	Attempt          int
	RunID            *string
	Output           map[string]any
	ApprovalDeadline *time.Time
	ApprovedBy       string
	ErrorMsg         string
	StartedAt        *time.Time
	FinishedAt       *time.Time
}

// CreateProcedureStepRunParams describes a new step run.
type CreateProcedureStepRunParams struct {
	ProcedureRunID   string
	StepID           string
	Action           ProcedureStepAction
	Status           ProcedureStepStatus
	Attempt          int
	RunID            *string
	Output           map[string]any
	ApprovalDeadline *time.Time
	ApprovedBy       string
	StartedAt        *time.Time
	FinishedAt       *time.Time
}

// UpdateProcedureStepRunParams applies the non-nil fields. An empty RunID
// clears the link to the underlying restic run.
type UpdateProcedureStepRunParams struct {
	Status           *ProcedureStepStatus
	Attempt          *int
	RunID            *string
	Output           *map[string]any
	ApprovalDeadline *time.Time
	ApprovedBy       *string
	ErrorMsg         *string
	StartedAt        *time.Time
	FinishedAt       *time.Time
}

// FinishProcedureStepRunParams closes a step run with a terminal status.
type FinishProcedureStepRunParams struct {
	Status   ProcedureStepStatus
	RunID    *string
	ErrorMsg string
}

// ScheduleOverlapPolicy controls what happens when a schedule fires while its
// previous run is still active.
type ScheduleOverlapPolicy string

const (
	ScheduleOverlapSkip  ScheduleOverlapPolicy = "skip"
	ScheduleOverlapQueue ScheduleOverlapPolicy = "queue"

	// Aliases matching the ScheduleOverlapPolicy type name.
	ScheduleOverlapPolicySkip  = ScheduleOverlapSkip
	ScheduleOverlapPolicyQueue = ScheduleOverlapQueue
)

func (p ScheduleOverlapPolicy) valid() bool {
	return p == ScheduleOverlapSkip || p == ScheduleOverlapQueue
}

// Schedule is an embedded cron trigger. It is serialised as schedule_json on
// plans and procedures; a schedule without cron_expr is inactive.
type Schedule struct {
	Enabled       bool                  `json:"enabled"`
	CronExpr      string                `json:"cron_expr"`
	Timezone      string                `json:"timezone"`
	OverlapPolicy ScheduleOverlapPolicy `json:"overlap_policy"`
	LastRunAt     *time.Time            `json:"last_run_at,omitempty"`
	NextRunAt     *time.Time            `json:"next_run_at,omitempty"`
}

// Active reports whether the schedule should be registered with the cron
// engine: it must be enabled and carry a cron expression.
func (s Schedule) Active() bool {
	return s.Enabled && strings.TrimSpace(s.CronExpr) != ""
}

// HookType enumerates supported hook transports.
type HookType string

const (
	// HookTypeHTTP posts a JSON payload to an HTTP endpoint.
	HookTypeHTTP HookType = "http"
)

func (t HookType) valid() bool {
	return t == HookTypeHTTP
}

// Hook is an HTTP webhook attached to a procedure. The plaintext secret and
// sealed ciphertext are deliberately absent from the read model; use
// DecryptHookSecret from internal callers when the secret is needed.
type Hook struct {
	ID        string
	Name      string
	Type      HookType
	Config    map[string]any
	HasSecret bool
	Enabled   bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

// CreateHookParams describes a new hook. Secret is plaintext and may be empty.
type CreateHookParams struct {
	Name    string
	Type    HookType
	Config  map[string]any
	Secret  []byte
	Enabled bool
}

// UpdateHookParams applies the non-nil fields. A non-nil Secret replaces the
// sealed secret; an empty non-nil Secret removes it.
type UpdateHookParams struct {
	Name    *string
	Type    *HookType
	Config  *map[string]any
	Secret  []byte
	Enabled *bool
}
