package job

import (
	"context"
	"testing"
)

type resolverFunc func(ctx context.Context, backupID string) (string, error)

func (f resolverFunc) BackupAgentID(ctx context.Context, backupID string) (string, error) {
	return f(ctx, backupID)
}

type recordingRunner struct {
	name string
	got  *[]string
}

func (r recordingRunner) RunStep(_ context.Context, invocation StepInvocation) (StepResult, error) {
	*r.got = append(*r.got, r.name+":"+string(invocation.Action))
	return StepResult{Status: StepCompleted, Output: map[string]any{"runner": r.name}}, nil
}

func TestStepRouterBackupRoutesRemotelyWhenAgentBound(t *testing.T) {
	var calls []string
	router := &StepRouter{
		Local:  recordingRunner{name: "local", got: &calls},
		Remote: recordingRunner{name: "remote", got: &calls},
		Targets: resolverFunc(func(_ context.Context, backupID string) (string, error) {
			if backupID == "remote-backup" {
				return "agent-1", nil
			}
			return "", nil
		}),
	}

	// Bound backup -> remote runner.
	if _, err := router.RunStep(t.Context(), StepInvocation{
		Action: ActionBackup, Params: map[string]any{"backup_id": "remote-backup"},
	}); err != nil {
		t.Fatalf("RunStep(remote backup) error = %v", err)
	}
	// Local backup -> local runner.
	if _, err := router.RunStep(t.Context(), StepInvocation{
		Action: ActionBackup, Params: map[string]any{"backup_id": "local-backup"},
	}); err != nil {
		t.Fatalf("RunStep(local backup) error = %v", err)
	}
	// check and forget always stay local even if the repo is bound to an agent.
	for _, action := range []Action{ActionCheck, ActionForget} {
		if _, err := router.RunStep(t.Context(), StepInvocation{
			Action: action, Params: map[string]any{"backup_id": "remote-backup", "repo_id": "repo-1"},
		}); err != nil {
			t.Fatalf("RunStep(%s) error = %v", action, err)
		}
	}

	want := []string{"remote:backup", "local:backup", "local:check", "local:forget"}
	if len(calls) != len(want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("calls = %v, want %v", calls, want)
		}
	}
}

func TestStepRouterWithoutRemoteRunsLocal(t *testing.T) {
	var calls []string
	router := &StepRouter{
		Local: recordingRunner{name: "local", got: &calls},
		Targets: resolverFunc(func(context.Context, string) (string, error) {
			return "agent-1", nil
		}),
	}
	if _, err := router.RunStep(t.Context(), StepInvocation{
		Action: ActionBackup, Params: map[string]any{"backup_id": "remote-backup"},
	}); err != nil {
		t.Fatalf("RunStep() error = %v", err)
	}
	if len(calls) != 1 || calls[0] != "local:backup" {
		t.Fatalf("calls = %v, want [local:backup]", calls)
	}
}
