package job

import (
	"context"
	"strings"
)

// BackupTargetResolver reports which execution node owns a backup. An empty
// agent id means the backup runs on the Server host.
type BackupTargetResolver interface {
	BackupAgentID(ctx context.Context, backupID string) (string, error)
}

// StepRouter is a pure routing StepRunner: backup steps bound to a remote
// Agent are dispatched to Remote, while unbound backups and check/forget steps
// always stay on the Server-local runner (Decision D3).
type StepRouter struct {
	Local   StepRunner
	Remote  StepRunner
	Targets BackupTargetResolver
}

// RunStep implements StepRunner.
func (r *StepRouter) RunStep(ctx context.Context, invocation StepInvocation) (StepResult, error) {
	if r == nil {
		return StepResult{Status: StepFailed, Error: ErrRunnerRequired.Error()}, ErrRunnerRequired
	}
	if invocation.Action == ActionBackup && r.Remote != nil && r.Targets != nil {
		backupID, _, _ := stringParam(invocation.Params, "backup_id")
		if backupID == "" {
			backupID, _, _ = stringParam(invocation.Params, "backup_name")
		}
		if backupID != "" {
			agentID, err := r.Targets.BackupAgentID(ctx, backupID)
			if err != nil {
				return StepResult{Status: StepFailed, Error: err.Error(), Err: err}, err
			}
			if strings.TrimSpace(agentID) != "" {
				return r.Remote.RunStep(ctx, invocation)
			}
		}
	}
	if r.Local == nil {
		return StepResult{Status: StepFailed, Error: ErrRunnerRequired.Error()}, ErrRunnerRequired
	}
	return r.Local.RunStep(ctx, invocation)
}
