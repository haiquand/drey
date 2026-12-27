package store

import (
	"strings"
	"time"
)

// JobMode selects the representation of a job definition.
type JobMode string

const (
	// JobModeGraph is a node/edge workflow definition.
	JobModeGraph JobMode = "graph"
	// JobModeStages is an ordered stage definition.
	JobModeStages JobMode = "stages"
)

func (m JobMode) valid() bool {
	return m == JobModeGraph || m == JobModeStages
}

// Job is a reusable workflow definition. Definition and Hooks are JSON
// objects validated by the store before they are persisted. Schedule is the
// optional embedded cron trigger; it is stored in the schedule_json column.
type Job struct {
	ID         string
	Name       string
	Mode       JobMode
	Definition map[string]any
	Hooks      map[string]any
	Schedule   Schedule
	ManagedBy  string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// CreateJobParams describes a new job.
type CreateJobParams struct {
	Name       string
	Mode       JobMode
	Definition map[string]any
	Hooks      map[string]any
	Schedule   *Schedule
	ManagedBy  string
}

// UpdateJobParams applies the non-nil fields.
type UpdateJobParams struct {
	Name       *string
	Mode       *JobMode
	Definition *map[string]any
	Hooks      *map[string]any
	Schedule   *Schedule
	ManagedBy  *string
}

// JobRunTrigger records how a job run was started.
type JobRunTrigger string

const (
	// JobTriggerManual is an operator-triggered job run.
	JobTriggerManual JobRunTrigger = "manual"
	// JobTriggerSchedule is a scheduler-triggered job run.
	JobTriggerSchedule JobRunTrigger = "schedule"

	// JobRunTriggerManual is an alias matching the JobRun type name.
	JobRunTriggerManual = JobTriggerManual
	// JobRunTriggerSchedule is an alias matching the JobRun type name.
	JobRunTriggerSchedule = JobTriggerSchedule
)

func (t JobRunTrigger) valid() bool {
	return t == JobTriggerManual || t == JobTriggerSchedule
}

// JobRunStatus enumerates the lifecycle of a job run.
type JobRunStatus string

const (
	JobRunRunning               JobRunStatus = "running"
	JobRunWaitingApproval       JobRunStatus = "waiting_approval"
	JobRunCompleted             JobRunStatus = "completed"
	JobRunCompletedWithWarnings JobRunStatus = "completed_with_warnings"
	JobRunFailed                JobRunStatus = "failed"
	JobRunCanceled              JobRunStatus = "canceled"
	JobRunInterrupted           JobRunStatus = "interrupted"

	// Aliases matching the JobRunStatus type name.
	JobRunStatusRunning               = JobRunRunning
	JobRunStatusWaitingApproval       = JobRunWaitingApproval
	JobRunStatusCompleted             = JobRunCompleted
	JobRunStatusCompletedWithWarnings = JobRunCompletedWithWarnings
	JobRunStatusFailed                = JobRunFailed
	JobRunStatusCanceled              = JobRunCanceled
	JobRunStatusInterrupted           = JobRunInterrupted
)

func (s JobRunStatus) valid() bool {
	switch s {
	case JobRunRunning, JobRunWaitingApproval, JobRunCompleted,
		JobRunCompletedWithWarnings, JobRunFailed, JobRunCanceled,
		JobRunInterrupted:
		return true
	}
	return false
}

// Terminal reports whether no further progress is expected for the status.
func (s JobRunStatus) Terminal() bool {
	switch s {
	case JobRunCompleted, JobRunCompletedWithWarnings, JobRunFailed,
		JobRunCanceled, JobRunInterrupted:
		return true
	}
	return false
}

// JobRunWarning records a non-fatal problem (for example a failed hook
// delivery) attached to a job run. Warnings never make a run fail.
type JobRunWarning struct {
	HookID     string         `json:"hook_id,omitempty"`
	HookName   string         `json:"hook_name,omitempty"`
	Trigger    string         `json:"trigger,omitempty"`
	StatusCode int            `json:"status_code,omitempty"`
	Message    string         `json:"message"`
	Details    map[string]any `json:"details,omitempty"`
	At         time.Time      `json:"at"`
}

// JobWarning is an alias for JobRunWarning.
type JobWarning = JobRunWarning

// JobRun records one execution of a job. JobID and
// ScheduleID become NULL when their source row is deleted; the historical run
// itself is kept. Warnings is the decoded warnings_json document.
type JobRun struct {
	ID         string
	JobID      *string
	ScheduleID *string
	Trigger    JobRunTrigger
	Status     JobRunStatus
	ErrorMsg   string
	Warnings   []JobRunWarning
	RunNumber  int
	StartedAt  time.Time
	FinishedAt *time.Time
}

// CreateJobRunParams starts a job run. Status defaults to running.
type CreateJobRunParams struct {
	JobID      *string
	ScheduleID *string
	Trigger    JobRunTrigger
	Status     JobRunStatus
	StartedAt  time.Time
}

// UpdateJobRunParams applies the non-nil fields. An empty JobID or
// ScheduleID clears the corresponding association. Warnings replaces the whole
// warning list when non-nil; use AppendJobRunWarnings to add entries.
type UpdateJobRunParams struct {
	JobID      *string
	ScheduleID *string
	Trigger    *JobRunTrigger
	Status     *JobRunStatus
	ErrorMsg   *string
	Warnings   *[]JobRunWarning
	FinishedAt *time.Time
}

// FinishJobRunParams closes a job run with a terminal status.
type FinishJobRunParams struct {
	Status   JobRunStatus
	ErrorMsg string
}

// JobStepAction is the action a job step performs.
type JobStepAction string

const (
	JobStepPlan     JobStepAction = "plan"
	JobStepBackup   JobStepAction = "backup"
	JobStepCheck    JobStepAction = "check"
	JobStepForget   JobStepAction = "forget"
	JobStepApproval JobStepAction = "approval"
	JobStepHTTP     JobStepAction = "http"
	JobStepCopy     JobStepAction = "copy"

	// Aliases matching the JobStepAction type name.
	JobStepActionPlan     = JobStepPlan
	JobStepActionBackup   = JobStepBackup
	JobStepActionCheck    = JobStepCheck
	JobStepActionForget   = JobStepForget
	JobStepActionApproval = JobStepApproval
	JobStepActionHTTP     = JobStepHTTP
	JobStepActionCopy     = JobStepCopy
)

func (a JobStepAction) valid() bool {
	switch a {
	case JobStepPlan, JobStepBackup, JobStepCheck,
		JobStepForget, JobStepApproval, JobStepHTTP, JobStepCopy:
		return true
	}
	return false
}

// JobStepStatus enumerates the lifecycle of a single job step.
type JobStepStatus string

const (
	JobStepPending               JobStepStatus = "pending"
	JobStepRunning               JobStepStatus = "running"
	JobStepWaitingApproval       JobStepStatus = "waiting_approval"
	JobStepCompleted             JobStepStatus = "completed"
	JobStepCompletedWithWarnings JobStepStatus = "completed_with_warnings"
	JobStepFailed                JobStepStatus = "failed"
	JobStepSkipped               JobStepStatus = "skipped"
	JobStepTimedOut              JobStepStatus = "timed_out"
	JobStepCanceled              JobStepStatus = "canceled"
	JobStepInterrupted           JobStepStatus = "interrupted"

	// Aliases matching the JobStepStatus type name.
	JobStepStatusPending               = JobStepPending
	JobStepStatusRunning               = JobStepRunning
	JobStepStatusWaitingApproval       = JobStepWaitingApproval
	JobStepStatusCompleted             = JobStepCompleted
	JobStepStatusCompletedWithWarnings = JobStepCompletedWithWarnings
	JobStepStatusFailed                = JobStepFailed
	JobStepStatusSkipped               = JobStepSkipped
	JobStepStatusTimedOut              = JobStepTimedOut
	JobStepStatusCanceled              = JobStepCanceled
	JobStepStatusInterrupted           = JobStepInterrupted
)

func (s JobStepStatus) valid() bool {
	switch s {
	case JobStepPending, JobStepRunning, JobStepWaitingApproval,
		JobStepCompleted, JobStepCompletedWithWarnings, JobStepFailed,
		JobStepSkipped, JobStepTimedOut, JobStepCanceled,
		JobStepInterrupted:
		return true
	}
	return false
}

// Terminal reports whether no further progress is expected for the step status.
func (s JobStepStatus) Terminal() bool {
	switch s {
	case JobStepCompleted, JobStepCompletedWithWarnings, JobStepFailed,
		JobStepSkipped, JobStepTimedOut, JobStepCanceled,
		JobStepInterrupted:
		return true
	}
	return false
}

// JobStepRun records one step of a job run.
type JobStepRun struct {
	ID               string
	JobRunID         string
	StepID           string
	Action           JobStepAction
	Status           JobStepStatus
	Attempt          int
	RunID            *string
	Output           map[string]any
	ApprovalDeadline *time.Time
	ApprovedBy       string
	ErrorMsg         string
	StartedAt        *time.Time
	FinishedAt       *time.Time
}

// CreateJobStepRunParams describes a new step run.
type CreateJobStepRunParams struct {
	JobRunID         string
	StepID           string
	Action           JobStepAction
	Status           JobStepStatus
	Attempt          int
	RunID            *string
	Output           map[string]any
	ApprovalDeadline *time.Time
	ApprovedBy       string
	StartedAt        *time.Time
	FinishedAt       *time.Time
}

// UpdateJobStepRunParams applies the non-nil fields. An empty RunID
// clears the link to the underlying restic run.
type UpdateJobStepRunParams struct {
	Status           *JobStepStatus
	Attempt          *int
	RunID            *string
	Output           *map[string]any
	ApprovalDeadline *time.Time
	ApprovedBy       *string
	ErrorMsg         *string
	StartedAt        *time.Time
	FinishedAt       *time.Time
}

// FinishJobStepRunParams closes a step run with a terminal status.
type FinishJobStepRunParams struct {
	Status   JobStepStatus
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
// backups and jobs; a schedule without cron_expr is inactive.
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

// Hook is an HTTP webhook attached to a job. The plaintext secret and
// sealed ciphertext are deliberately absent from the read model; use
// DecryptHookSecret from internal callers when the secret is needed.
type Hook struct {
	ID        string
	Name      string
	Type      HookType
	Config    map[string]any
	ManagedBy string
	HasSecret bool
	Enabled   bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

// CreateHookParams describes a new hook. Secret is plaintext and may be empty.
type CreateHookParams struct {
	Name      string
	Type      HookType
	Config    map[string]any
	Secret    []byte
	Enabled   bool
	ManagedBy string
}

// UpdateHookParams applies the non-nil fields. A non-nil Secret replaces the
// sealed secret; an empty non-nil Secret removes it.
type UpdateHookParams struct {
	Name      *string
	Type      *HookType
	Config    *map[string]any
	Secret    []byte
	Enabled   *bool
	ManagedBy *string
}
