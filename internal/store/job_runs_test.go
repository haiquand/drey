package store

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"
)

func TestJobRunCRUDAndTransitions(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	job := createTestJob(t, s, "run-job")
	schedule := createTestSchedule(t, s, job, "run-schedule")

	startManual := time.Date(2026, 4, 1, 1, 2, 3, 0, time.UTC)
	manual, err := s.CreateJobRun(ctx, CreateJobRunParams{
		JobID:     &job.ID,
		Trigger:   JobTriggerManual,
		StartedAt: startManual,
	})
	if err != nil {
		t.Fatalf("CreateJobRun(manual) error = %v", err)
	}
	if manual.Status != JobRunRunning || manual.FinishedAt != nil ||
		manual.JobID == nil || *manual.JobID != job.ID {
		t.Fatalf("manual run = %+v", manual)
	}
	startScheduled := startManual.Add(time.Hour)
	scheduled, err := s.CreateJobRun(ctx, CreateJobRunParams{
		JobID:      &job.ID,
		ScheduleID: &schedule.ID,
		Trigger:    JobTriggerSchedule,
		StartedAt:  startScheduled,
	})
	if err != nil {
		t.Fatalf("CreateJobRun(scheduled) error = %v", err)
	}
	if scheduled.Trigger != JobTriggerSchedule || scheduled.ScheduleID == nil ||
		*scheduled.ScheduleID != schedule.ID {
		t.Fatalf("scheduled run = %+v", scheduled)
	}

	got, err := s.GetJobRun(ctx, manual.ID)
	if err != nil || got.ID != manual.ID {
		t.Fatalf("GetJobRun() = %+v, %v", got, err)
	}
	all, err := s.ListJobRuns(ctx)
	if err != nil || len(all) != 2 || all[0].ID != scheduled.ID {
		t.Fatalf("ListJobRuns() = %+v, %v", all, err)
	}
	limited, err := s.ListJobRuns(ctx, 1)
	if err != nil || len(limited) != 1 || limited[0].ID != scheduled.ID {
		t.Fatalf("ListJobRuns(limit) = %+v, %v", limited, err)
	}
	byJob, err := s.ListJobRunsByJob(ctx, job.ID)
	if err != nil || len(byJob) != 2 {
		t.Fatalf("ListJobRunsByJob() = %+v, %v", byJob, err)
	}
	bySchedule, err := s.ListJobRunsBySchedule(ctx, schedule.ID)
	if err != nil || len(bySchedule) != 1 || bySchedule[0].ID != scheduled.ID {
		t.Fatalf("ListJobRunsBySchedule() = %+v, %v", bySchedule, err)
	}
	byStatus, err := s.ListJobRunsByStatus(ctx, JobRunRunning)
	if err != nil || len(byStatus) != 2 {
		t.Fatalf("ListJobRunsByStatus() = %+v, %v", byStatus, err)
	}
	if _, err := s.ListJobRunsByStatus(ctx, "bogus"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ListJobRunsByStatus(bogus) error = %v, want ErrInvalid", err)
	}

	waiting := JobRunWaitingApproval
	message := "waiting for operator approval"
	updated, err := s.UpdateJobRun(ctx, manual.ID, UpdateJobRunParams{
		Status:   &waiting,
		ErrorMsg: &message,
	})
	if err != nil {
		t.Fatalf("UpdateJobRun(waiting) error = %v", err)
	}
	if updated.Status != waiting || updated.ErrorMsg != message || updated.FinishedAt != nil {
		t.Fatalf("waiting run = %+v", updated)
	}

	finished, err := s.FinishJobRun(ctx, manual.ID, FinishJobRunParams{
		Status:   JobRunCompletedWithWarnings,
		ErrorMsg: "some files were unreadable",
	})
	if err != nil {
		t.Fatalf("FinishJobRun() error = %v", err)
	}
	if finished.Status != JobRunCompletedWithWarnings || finished.FinishedAt == nil {
		t.Fatalf("finished run = %+v", finished)
	}
	if got := finished.FinishedAt.UnixMilli(); got == 0 {
		t.Fatal("FinishedAt was not persisted")
	}

	if _, err := s.FinishJobRun(ctx, manual.ID, FinishJobRunParams{
		Status: JobRunRunning,
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("FinishJobRun(non-terminal) error = %v, want ErrInvalid", err)
	}
	if _, err := s.CreateJobRun(ctx, CreateJobRunParams{
		Trigger: JobRunTrigger("bogus"),
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateJobRun(bad trigger) error = %v, want ErrInvalid", err)
	}
	if _, err := s.CreateJobRun(ctx, CreateJobRunParams{
		Trigger: JobTriggerManual, Status: JobRunStatus("bogus"),
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateJobRun(bad status) error = %v, want ErrInvalid", err)
	}
	blank := " "
	if _, err := s.CreateJobRun(ctx, CreateJobRunParams{
		JobID: &blank, Trigger: JobTriggerManual,
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateJobRun(blank job id) error = %v, want ErrInvalid", err)
	}

	if err := s.DeleteJobRun(ctx, manual.ID); err != nil {
		t.Fatalf("DeleteJobRun() error = %v", err)
	}
	if _, err := s.GetJobRun(ctx, manual.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetJobRun(deleted) error = %v, want ErrNotFound", err)
	}
	if err := s.DeleteJobRun(ctx, manual.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteJobRun(deleted) error = %v, want ErrNotFound", err)
	}
}

func TestJobRunTerminalStatusCannotBeReopened(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	job := createTestJob(t, s, "terminal-guard")
	run, err := s.CreateJobRun(ctx, CreateJobRunParams{
		JobID: &job.ID, Trigger: JobTriggerManual, Status: JobRunCompleted,
	})
	if err != nil {
		t.Fatalf("CreateJobRun(completed) error = %v", err)
	}
	for _, active := range []JobRunStatus{JobRunRunning, JobRunWaitingApproval} {
		status := active
		if _, err := s.UpdateJobRun(ctx, run.ID, UpdateJobRunParams{Status: &status}); !errors.Is(err, ErrConflict) {
			t.Fatalf("UpdateJobRun(%q) error = %v, want ErrConflict", active, err)
		}
	}
	stored, err := s.GetJobRun(ctx, run.ID)
	if err != nil || stored.Status != JobRunCompleted {
		t.Fatalf("terminal run after rejected reopen = %+v, %v", stored, err)
	}
	// Terminal-to-terminal corrections remain possible.
	failed := JobRunFailed
	if _, err := s.UpdateJobRun(ctx, run.ID, UpdateJobRunParams{Status: &failed}); err != nil {
		t.Fatalf("terminal-to-terminal update error = %v", err)
	}
}

func TestUpdateJobRunStatusUnlessTerminalIsIdempotentForFinishedRuns(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	job := createTestJob(t, s, "status-conditional")
	run := createTestJobRun(t, s, job, nil, JobTriggerManual)

	waiting := JobRunWaitingApproval
	waitingMsg := "waiting for approval"
	if _, err := s.UpdateJobRun(ctx, run.ID, UpdateJobRunParams{
		Status: &waiting, ErrorMsg: &waitingMsg,
	}); err != nil {
		t.Fatalf("UpdateJobRun(waiting) error = %v", err)
	}
	running := JobRunRunning
	empty := ""
	updated, applied, err := s.UpdateJobRunStatusUnlessTerminal(ctx, run.ID, running, &empty)
	if err != nil || !applied {
		t.Fatalf("UpdateJobRunStatusUnlessTerminal(waiting->running) = (%+v, %v, %v)", updated, applied, err)
	}
	if updated.Status != JobRunRunning || updated.ErrorMsg != "" || updated.FinishedAt != nil {
		t.Fatalf("updated active run = %+v", updated)
	}

	finished, err := s.FinishJobRun(ctx, run.ID, FinishJobRunParams{
		Status: JobRunCompleted, ErrorMsg: "done",
	})
	if err != nil {
		t.Fatalf("FinishJobRun() error = %v", err)
	}
	late, applied, err := s.UpdateJobRunStatusUnlessTerminal(ctx, run.ID, JobRunRunning, &empty)
	if err != nil {
		t.Fatalf("late UpdateJobRunStatusUnlessTerminal() error = %v", err)
	}
	if applied {
		t.Fatal("late update applied to terminal run")
	}
	if late.Status != JobRunCompleted || late.ErrorMsg != "done" ||
		late.FinishedAt == nil || !late.FinishedAt.Equal(*finished.FinishedAt) {
		t.Fatalf("terminal run mutated by late update: %+v, want %+v", late, finished)
	}
}

func TestJobStepTerminalStatusCannotBeReopened(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	job := createTestJob(t, s, "step-terminal-guard")
	run := createTestJobRun(t, s, job, nil, JobTriggerManual)

	for _, terminal := range []JobStepStatus{
		JobStepCompleted, JobStepCompletedWithWarnings, JobStepFailed,
		JobStepSkipped, JobStepTimedOut, JobStepCanceled, JobStepInterrupted,
	} {
		t.Run(string(terminal), func(t *testing.T) {
			step, err := s.CreateJobStepRun(ctx, CreateJobStepRunParams{
				JobRunID: run.ID, StepID: "step-" + string(terminal),
				Action: JobStepApproval, Status: terminal, ApprovedBy: "alice",
			})
			if err != nil {
				t.Fatalf("CreateJobStepRun(%q) error = %v", terminal, err)
			}
			for _, active := range []JobStepStatus{JobStepPending, JobStepRunning, JobStepWaitingApproval} {
				status := active
				if _, err := s.UpdateJobStepRun(ctx, step.ID, UpdateJobStepRunParams{Status: &status}); !errors.Is(err, ErrConflict) {
					t.Fatalf("UpdateJobStepRun(%q) error = %v, want ErrConflict", active, err)
				}
			}
			stored, err := s.GetJobStepRun(ctx, step.ID)
			if err != nil || stored.Status != terminal || stored.ApprovedBy != "alice" {
				t.Fatalf("terminal step after rejected reopen = %+v, %v", stored, err)
			}
			// Terminal-to-terminal corrections remain possible.
			failed := JobStepFailed
			if _, err := s.UpdateJobStepRun(ctx, step.ID, UpdateJobStepRunParams{Status: &failed}); err != nil {
				t.Fatalf("terminal-to-terminal update error = %v", err)
			}
		})
	}
}

func TestMarkWaitingApprovalTransitions(t *testing.T) {
	t.Parallel()
	deadline := time.Date(2026, 6, 1, 12, 30, 0, 0, time.UTC)
	for _, tc := range []struct {
		name          string
		initialStatus JobStepStatus
	}{
		{name: "pending step", initialStatus: JobStepPending},
		{name: "running step", initialStatus: JobStepRunning},
		{name: "missing step", initialStatus: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := openTestStore(t)
			ctx := context.Background()
			job := createTestJob(t, s, "waiting-"+tc.name)
			run := createTestJobRun(t, s, job, nil, JobTriggerManual)
			var step *JobStepRun
			if tc.initialStatus != "" {
				var err error
				step, err = s.CreateJobStepRun(ctx, CreateJobStepRunParams{
					JobRunID: run.ID, StepID: "approve", Action: JobStepApproval,
					Status: tc.initialStatus,
				})
				if err != nil {
					t.Fatalf("CreateJobStepRun() error = %v", err)
				}
			}

			applied, err := s.MarkWaitingApproval(ctx, run.ID, "approve", deadline)
			if err != nil || !applied {
				t.Fatalf("MarkWaitingApproval() = (%v, %v), want (true, nil)", applied, err)
			}
			storedStep, err := s.GetJobStepRunByStep(ctx, run.ID, "approve")
			if err != nil {
				t.Fatalf("GetJobStepRunByStep() error = %v", err)
			}
			if storedStep.Status != JobStepWaitingApproval {
				t.Fatalf("step status = %q, want waiting_approval", storedStep.Status)
			}
			if storedStep.ApprovalDeadline == nil || !storedStep.ApprovalDeadline.Equal(deadline) {
				t.Fatalf("step deadline = %v, want %v", storedStep.ApprovalDeadline, deadline)
			}
			if step == nil && storedStep.Action != JobStepApproval {
				t.Fatalf("inserted step action = %q, want approval", storedStep.Action)
			}
			storedRun, err := s.GetJobRun(ctx, run.ID)
			if err != nil || storedRun.Status != JobRunWaitingApproval || storedRun.FinishedAt != nil {
				t.Fatalf("run after MarkWaitingApproval = %+v, %v", storedRun, err)
			}
		})
	}

	t.Run("missing run", func(t *testing.T) {
		s := openTestStore(t)
		applied, err := s.MarkWaitingApproval(context.Background(), "missing-run", "approve", deadline)
		if !errors.Is(err, ErrNotFound) || applied {
			t.Fatalf("MarkWaitingApproval(missing) = (%v, %v), want (false, ErrNotFound)", applied, err)
		}
	})
}

func TestMarkWaitingApprovalDoesNotRegressNonRunningStep(t *testing.T) {
	t.Parallel()
	oldDeadline := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	newDeadline := time.Date(2026, 6, 1, 12, 30, 0, 0, time.UTC)
	for _, tc := range []struct {
		status     JobStepStatus
		approvedBy string
	}{
		{status: JobStepWaitingApproval},
		{status: JobStepCompleted, approvedBy: "alice"},
		{status: JobStepCompletedWithWarnings, approvedBy: "alice"},
		{status: JobStepFailed},
		{status: JobStepCanceled},
		{status: JobStepTimedOut},
		{status: JobStepInterrupted},
		{status: JobStepSkipped},
	} {
		t.Run(string(tc.status), func(t *testing.T) {
			s := openTestStore(t)
			ctx := context.Background()
			job := createTestJob(t, s, "no-regress-step-"+string(tc.status))
			run := createTestJobRun(t, s, job, nil, JobTriggerManual)
			step, err := s.CreateJobStepRun(ctx, CreateJobStepRunParams{
				JobRunID: run.ID, StepID: "approve", Action: JobStepApproval,
				Status: tc.status, ApprovedBy: tc.approvedBy, ApprovalDeadline: &oldDeadline,
			})
			if err != nil {
				t.Fatalf("CreateJobStepRun() error = %v", err)
			}
			beforeRun, err := s.GetJobRun(ctx, run.ID)
			if err != nil {
				t.Fatalf("GetJobRun() error = %v", err)
			}
			beforeStep, err := s.GetJobStepRun(ctx, step.ID)
			if err != nil {
				t.Fatalf("GetJobStepRun() error = %v", err)
			}

			applied, err := s.MarkWaitingApproval(ctx, run.ID, "approve", newDeadline)
			if err != nil || applied {
				t.Fatalf("MarkWaitingApproval() = (%v, %v), want (false, nil)", applied, err)
			}
			afterRun, err := s.GetJobRun(ctx, run.ID)
			if err != nil {
				t.Fatalf("GetJobRun() after error = %v", err)
			}
			afterStep, err := s.GetJobStepRun(ctx, step.ID)
			if err != nil {
				t.Fatalf("GetJobStepRun() after error = %v", err)
			}
			if !reflect.DeepEqual(beforeRun, afterRun) {
				t.Fatalf("run changed from %+v to %+v", beforeRun, afterRun)
			}
			if !reflect.DeepEqual(beforeStep, afterStep) {
				t.Fatalf("step changed from %+v to %+v", beforeStep, afterStep)
			}
		})
	}
}

func TestMarkWaitingApprovalDoesNotModifyNonRunningRun(t *testing.T) {
	t.Parallel()
	deadline := time.Date(2026, 6, 1, 12, 30, 0, 0, time.UTC)
	for _, status := range []JobRunStatus{
		JobRunWaitingApproval, JobRunCompleted, JobRunFailed, JobRunCanceled,
	} {
		t.Run(string(status), func(t *testing.T) {
			s := openTestStore(t)
			ctx := context.Background()
			job := createTestJob(t, s, "no-regress-run-"+string(status))
			run, err := s.CreateJobRun(ctx, CreateJobRunParams{
				JobID: &job.ID, Trigger: JobTriggerManual, Status: status,
			})
			if err != nil {
				t.Fatalf("CreateJobRun(%q) error = %v", status, err)
			}
			step, err := s.CreateJobStepRun(ctx, CreateJobStepRunParams{
				JobRunID: run.ID, StepID: "approve", Action: JobStepApproval,
				Status: JobStepPending,
			})
			if err != nil {
				t.Fatalf("CreateJobStepRun() error = %v", err)
			}
			beforeRun, err := s.GetJobRun(ctx, run.ID)
			if err != nil {
				t.Fatalf("GetJobRun() error = %v", err)
			}
			beforeStep, err := s.GetJobStepRun(ctx, step.ID)
			if err != nil {
				t.Fatalf("GetJobStepRun() error = %v", err)
			}

			applied, err := s.MarkWaitingApproval(ctx, run.ID, "approve", deadline)
			if err != nil || applied {
				t.Fatalf("MarkWaitingApproval() = (%v, %v), want (false, nil)", applied, err)
			}
			afterRun, err := s.GetJobRun(ctx, run.ID)
			if err != nil {
				t.Fatalf("GetJobRun() after error = %v", err)
			}
			afterStep, err := s.GetJobStepRun(ctx, step.ID)
			if err != nil {
				t.Fatalf("GetJobStepRun() after error = %v", err)
			}
			if !reflect.DeepEqual(beforeRun, afterRun) {
				t.Fatalf("run changed from %+v to %+v", beforeRun, afterRun)
			}
			if !reflect.DeepEqual(beforeStep, afterStep) {
				t.Fatalf("step changed from %+v to %+v", beforeStep, afterStep)
			}
		})
	}
}

func TestJobStepRunCRUDAndTransitions(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	job := createTestJob(t, s, "step-job")
	jobRun := createTestJobRun(t, s, job, nil, JobTriggerManual)
	repository := createTestRepo(t, s, "step-repo")
	legacyRun, err := s.CreateRun(ctx, CreateRunParams{RepoID: repository.ID, Operation: "backup"})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}

	step, err := s.CreateJobStepRun(ctx, CreateJobStepRunParams{
		JobRunID: jobRun.ID,
		StepID:   "backup",
		Action:   JobStepBackup,
	})
	if err != nil {
		t.Fatalf("CreateJobStepRun() error = %v", err)
	}
	if step.Status != JobStepPending || step.Attempt != 1 || step.Output == nil ||
		step.StartedAt != nil || step.FinishedAt != nil {
		t.Fatalf("default step = %+v", step)
	}
	second, err := s.CreateJobStepRun(ctx, CreateJobStepRunParams{
		JobRunID: jobRun.ID,
		StepID:   "check",
		Action:   JobStepCheck,
		Status:   JobStepRunning,
	})
	if err != nil {
		t.Fatalf("CreateJobStepRun(second) error = %v", err)
	}
	if _, err := s.CreateJobStepRun(ctx, CreateJobStepRunParams{
		JobRunID: jobRun.ID, StepID: "backup", Action: JobStepBackup,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateJobStepRun(duplicate step) error = %v, want ErrConflict", err)
	}
	for name, params := range map[string]CreateJobStepRunParams{
		"bad action": {JobRunID: jobRun.ID, StepID: "a", Action: "restore"},
		"bad status": {JobRunID: jobRun.ID, StepID: "b", Action: JobStepBackup, Status: "bogus"},
		"attempt":    {JobRunID: jobRun.ID, StepID: "c", Action: JobStepBackup, Attempt: -1},
	} {
		if _, err := s.CreateJobStepRun(ctx, params); !errors.Is(err, ErrInvalid) {
			t.Fatalf("CreateJobStepRun(%s) error = %v, want ErrInvalid", name, err)
		}
	}
	if _, err := s.CreateJobStepRun(ctx, CreateJobStepRunParams{
		JobRunID: "missing", StepID: "x", Action: JobStepBackup,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateJobStepRun(dangling run) error = %v, want ErrConflict", err)
	}

	byStep, err := s.GetJobStepRunByStep(ctx, jobRun.ID, "backup")
	if err != nil || byStep.ID != step.ID {
		t.Fatalf("GetJobStepRunByStep() = %+v, %v", byStep, err)
	}
	steps, err := s.ListJobStepRuns(ctx, jobRun.ID)
	if err != nil || len(steps) != 2 || steps[0].ID != step.ID || steps[1].ID != second.ID {
		t.Fatalf("ListJobStepRuns() = %+v, %v", steps, err)
	}
	alias, err := s.ListJobStepRunsByRun(ctx, jobRun.ID, 1)
	if err != nil || len(alias) != 1 || alias[0].ID != step.ID {
		t.Fatalf("ListJobStepRunsByRun() = %+v, %v", alias, err)
	}
	running, err := s.ListJobStepRunsByStatus(ctx, JobStepRunning)
	if err != nil || len(running) != 1 || running[0].ID != second.ID {
		t.Fatalf("ListJobStepRunsByStatus() = %+v, %v", running, err)
	}

	runningStatus := JobStepRunning
	attempt := 2
	output := map[string]any{"snapshot_id": "snap-1"}
	deadline := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)
	approvedBy := "operator"
	startedAt := deadline.Add(-time.Minute)
	errorMessage := "retrying"
	updated, err := s.UpdateJobStepRun(ctx, step.ID, UpdateJobStepRunParams{
		Status:           &runningStatus,
		Attempt:          &attempt,
		RunID:            &legacyRun.ID,
		Output:           &output,
		ApprovalDeadline: &deadline,
		ApprovedBy:       &approvedBy,
		ErrorMsg:         &errorMessage,
		StartedAt:        &startedAt,
	})
	if err != nil {
		t.Fatalf("UpdateJobStepRun() error = %v", err)
	}
	if updated.Status != JobStepRunning || updated.Attempt != 2 || updated.RunID == nil ||
		*updated.RunID != legacyRun.ID || updated.Output["snapshot_id"] != "snap-1" ||
		updated.ApprovalDeadline == nil || updated.ApprovedBy != approvedBy ||
		updated.ErrorMsg != errorMessage || updated.StartedAt == nil || updated.FinishedAt != nil {
		t.Fatalf("updated step = %+v", updated)
	}

	finished, err := s.FinishJobStepRun(ctx, step.ID, FinishJobStepRunParams{
		Status:   JobStepCompletedWithWarnings,
		ErrorMsg: "exit code 3",
	})
	if err != nil {
		t.Fatalf("FinishJobStepRun() error = %v", err)
	}
	if finished.Status != JobStepCompletedWithWarnings || finished.FinishedAt == nil {
		t.Fatalf("finished step = %+v", finished)
	}
	finishedAt := *finished.FinishedAt
	outputOnly := map[string]any{"summary": "kept"}
	updated, err = s.UpdateJobStepRun(ctx, step.ID, UpdateJobStepRunParams{Output: &outputOnly})
	if err != nil {
		t.Fatalf("UpdateJobStepRun(output only) error = %v", err)
	}
	if updated.FinishedAt == nil || !updated.FinishedAt.Equal(finishedAt) {
		t.Fatalf("output-only update changed FinishedAt from %v to %v", finishedAt, updated.FinishedAt)
	}

	if _, err := s.FinishJobStepRun(ctx, step.ID, FinishJobStepRunParams{
		Status: JobStepRunning,
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("FinishJobStepRun(non-terminal) error = %v, want ErrInvalid", err)
	}
	zero := 0
	if _, err := s.UpdateJobStepRun(ctx, step.ID, UpdateJobStepRunParams{
		Attempt: &zero,
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpdateJobStepRun(attempt=0) error = %v, want ErrInvalid", err)
	}

	if err := s.DeleteJobStepRun(ctx, second.ID); err != nil {
		t.Fatalf("DeleteJobStepRun() error = %v", err)
	}
	if _, err := s.GetJobStepRun(ctx, second.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetJobStepRun(deleted) error = %v, want ErrNotFound", err)
	}
	if err := s.DeleteJobStepRun(ctx, second.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteJobStepRun(deleted) error = %v, want ErrNotFound", err)
	}
}

func TestJobRunForeignKeysPreserveHistory(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	job := createTestJob(t, s, "fk-job")
	schedule := createTestSchedule(t, s, job, "fk-schedule")
	jobRun := createTestJobRun(t, s, job, schedule, JobTriggerSchedule)
	step, err := s.CreateJobStepRun(ctx, CreateJobStepRunParams{
		JobRunID: jobRun.ID, StepID: "backup", Action: JobStepBackup,
	})
	if err != nil {
		t.Fatalf("CreateJobStepRun() error = %v", err)
	}

	if err := s.DeleteJob(ctx, job.ID); err != nil {
		t.Fatalf("DeleteJob() error = %v", err)
	}
	if _, err := s.GetJob(ctx, job.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("job after delete = %v, want ErrNotFound", err)
	}
	preserved, err := s.GetJobRun(ctx, jobRun.ID)
	if err != nil {
		t.Fatalf("GetJobRun() after job delete error = %v", err)
	}
	if preserved.JobID != nil {
		t.Fatalf("preserved run job = %v, want nil", preserved.JobID)
	}
	if preserved.ScheduleID == nil || *preserved.ScheduleID != schedule.ID {
		t.Fatalf("historical schedule id = %v, want %s", preserved.ScheduleID, schedule.ID)
	}
	if _, err := s.GetJobStepRun(ctx, step.ID); err != nil {
		t.Fatalf("step should survive job delete: %v", err)
	}

	// Deleting a job run cascades its step runs.
	if err := s.DeleteJobRun(ctx, jobRun.ID); err != nil {
		t.Fatalf("DeleteJobRun() error = %v", err)
	}
	if _, err := s.GetJobStepRun(ctx, step.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("step after job run delete = %v, want ErrNotFound", err)
	}

	// Deleting the underlying restic run only clears the step's run_id.
	repository := createTestRepo(t, s, "fk-repo")
	legacyRun, err := s.CreateRun(ctx, CreateRunParams{RepoID: repository.ID, Operation: "backup"})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}
	job3 := createTestJob(t, s, "fk-job-3")
	run3 := createTestJobRun(t, s, job3, nil, JobTriggerManual)
	step3, err := s.CreateJobStepRun(ctx, CreateJobStepRunParams{
		JobRunID: run3.ID, StepID: "backup", Action: JobStepBackup, RunID: &legacyRun.ID,
	})
	if err != nil {
		t.Fatalf("CreateJobStepRun(link) error = %v", err)
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM runs WHERE id = ?`, legacyRun.ID); err != nil {
		t.Fatalf("delete legacy run error = %v", err)
	}
	preservedStep, err := s.GetJobStepRun(ctx, step3.ID)
	if err != nil || preservedStep.RunID != nil {
		t.Fatalf("step after legacy run delete = %+v, %v", preservedStep, err)
	}
}

func TestMarkInterruptedJobRuns(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	job := createTestJob(t, s, "recovery")

	running := createTestJobRun(t, s, job, nil, JobTriggerManual)
	waiting, err := s.CreateJobRun(ctx, CreateJobRunParams{
		JobID: &job.ID, Trigger: JobTriggerManual, Status: JobRunWaitingApproval,
	})
	if err != nil {
		t.Fatalf("CreateJobRun(waiting) error = %v", err)
	}
	completed, err := s.CreateJobRun(ctx, CreateJobRunParams{
		JobID: &job.ID, Trigger: JobTriggerManual, Status: JobRunCompleted,
	})
	if err != nil {
		t.Fatalf("CreateJobRun(completed) error = %v", err)
	}

	activeRuns, err := s.ListActiveJobRuns(ctx)
	if err != nil || len(activeRuns) != 2 {
		t.Fatalf("ListActiveJobRuns() = %+v, %v, want 2", activeRuns, err)
	}
	runningRuns, err := s.ListRunningJobRuns(ctx)
	if err != nil || len(runningRuns) != 1 || runningRuns[0].ID != running.ID {
		t.Fatalf("ListRunningJobRuns() = %+v, %v, want only %s", runningRuns, err, running.ID)
	}

	activeStep, err := s.CreateJobStepRun(ctx, CreateJobStepRunParams{
		JobRunID: running.ID, StepID: "running", Action: JobStepBackup,
		Status: JobStepRunning,
	})
	if err != nil {
		t.Fatalf("CreateJobStepRun(running) error = %v", err)
	}
	pendingStep, err := s.CreateJobStepRun(ctx, CreateJobStepRunParams{
		JobRunID: running.ID, StepID: "pending", Action: JobStepCheck,
	})
	if err != nil {
		t.Fatalf("CreateJobStepRun(pending) error = %v", err)
	}
	waitingStep, err := s.CreateJobStepRun(ctx, CreateJobStepRunParams{
		JobRunID: waiting.ID, StepID: "approval", Action: JobStepApproval,
		Status: JobStepWaitingApproval,
	})
	if err != nil {
		t.Fatalf("CreateJobStepRun(waiting) error = %v", err)
	}
	completedStep, err := s.CreateJobStepRun(ctx, CreateJobStepRunParams{
		JobRunID: running.ID, StepID: "completed", Action: JobStepBackup,
		Status: JobStepCompleted,
	})
	if err != nil {
		t.Fatalf("CreateJobStepRun(completed) error = %v", err)
	}

	affected, err := s.MarkInterruptedJobRuns(ctx)
	if err != nil {
		t.Fatalf("MarkInterruptedJobRuns() error = %v", err)
	}
	if affected != 2 {
		t.Fatalf("MarkInterruptedJobRuns() affected = %d, want 2", affected)
	}
	for _, id := range []string{running.ID, waiting.ID} {
		run, err := s.GetJobRun(ctx, id)
		if err != nil || run.Status != JobRunInterrupted || run.FinishedAt == nil || run.ErrorMsg == "" {
			t.Fatalf("run %s after recovery = %+v, %v", id, run, err)
		}
	}
	terminal, err := s.GetJobRun(ctx, completed.ID)
	if err != nil || terminal.Status != JobRunCompleted {
		t.Fatalf("completed run changed by recovery = %+v, %v", terminal, err)
	}
	for _, id := range []string{activeStep.ID, pendingStep.ID, waitingStep.ID} {
		step, err := s.GetJobStepRun(ctx, id)
		if err != nil || step.Status != JobStepInterrupted || step.FinishedAt == nil || step.ErrorMsg == "" {
			t.Fatalf("step %s after recovery = %+v, %v", id, step, err)
		}
	}
	kept, err := s.GetJobStepRun(ctx, completedStep.ID)
	if err != nil || kept.Status != JobStepCompleted {
		t.Fatalf("completed step changed by recovery = %+v, %v", kept, err)
	}
	again, err := s.MarkInterruptedJobRuns(ctx)
	if err != nil || again != 0 {
		t.Fatalf("MarkInterruptedJobRuns(second) = %d, %v, want 0, nil", again, err)
	}
}

func TestConcurrentJobWrites(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	job := createTestJob(t, s, "concurrent-job")

	const writers = 4
	const iterations = 5
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	record := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		errs = append(errs, err)
	}
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				run, err := s.CreateJobRun(ctx, CreateJobRunParams{
					JobID:   &job.ID,
					Trigger: JobTriggerManual,
				})
				if err != nil {
					record(err)
					continue
				}
				waiting := JobRunWaitingApproval
				if _, err := s.UpdateJobRun(ctx, run.ID, UpdateJobRunParams{Status: &waiting}); err != nil {
					record(err)
					continue
				}
				step, err := s.CreateJobStepRun(ctx, CreateJobStepRunParams{
					JobRunID: run.ID,
					StepID:   fmt.Sprintf("step-%d-%d", w, i),
					Action:   JobStepBackup,
				})
				if err != nil {
					record(err)
					continue
				}
				running := JobStepRunning
				if _, err := s.UpdateJobStepRun(ctx, step.ID, UpdateJobStepRunParams{Status: &running}); err != nil {
					record(err)
					continue
				}
				completedStep := JobStepCompleted
				if _, err := s.UpdateJobStepRun(ctx, step.ID, UpdateJobStepRunParams{Status: &completedStep}); err != nil {
					record(err)
					continue
				}
				completed := JobRunCompletedWithWarnings
				if _, err := s.UpdateJobRun(ctx, run.ID, UpdateJobRunParams{Status: &completed}); err != nil {
					record(err)
				}
			}
		}(w)
	}
	wg.Wait()
	if len(errs) > 0 {
		t.Fatalf("%d concurrent job operation(s) failed, first error: %v", len(errs), errs[0])
	}
	runs, err := s.ListJobRunsByJob(ctx, job.ID)
	if err != nil {
		t.Fatalf("ListJobRunsByJob() error = %v", err)
	}
	if want := writers * iterations; len(runs) != want {
		t.Fatalf("job runs = %d, want %d", len(runs), want)
	}
	for _, run := range runs {
		if run.Status != JobRunCompletedWithWarnings || run.FinishedAt == nil {
			t.Fatalf("run %q left unfinished: %+v", run.ID, run)
		}
		steps, err := s.ListJobStepRuns(ctx, run.ID)
		if err != nil || len(steps) != 1 || steps[0].Status != JobStepCompleted ||
			steps[0].FinishedAt == nil {
			t.Fatalf("run %q steps = %+v, %v", run.ID, steps, err)
		}
	}
}
