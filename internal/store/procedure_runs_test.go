package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestProcedureRunCRUDAndTransitions(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	procedure := createTestProcedure(t, s, "run-procedure")
	schedule := createTestSchedule(t, s, procedure, "run-schedule")

	startManual := time.Date(2026, 4, 1, 1, 2, 3, 0, time.UTC)
	manual, err := s.CreateProcedureRun(ctx, CreateProcedureRunParams{
		ProcedureID: &procedure.ID,
		Trigger:     ProcedureTriggerManual,
		StartedAt:   startManual,
	})
	if err != nil {
		t.Fatalf("CreateProcedureRun(manual) error = %v", err)
	}
	if manual.Status != ProcedureRunRunning || manual.FinishedAt != nil ||
		manual.ProcedureID == nil || *manual.ProcedureID != procedure.ID {
		t.Fatalf("manual run = %+v", manual)
	}
	startScheduled := startManual.Add(time.Hour)
	scheduled, err := s.CreateProcedureRun(ctx, CreateProcedureRunParams{
		ProcedureID: &procedure.ID,
		ScheduleID:  &schedule.ID,
		Trigger:     ProcedureTriggerSchedule,
		StartedAt:   startScheduled,
	})
	if err != nil {
		t.Fatalf("CreateProcedureRun(scheduled) error = %v", err)
	}
	if scheduled.Trigger != ProcedureTriggerSchedule || scheduled.ScheduleID == nil ||
		*scheduled.ScheduleID != schedule.ID {
		t.Fatalf("scheduled run = %+v", scheduled)
	}

	got, err := s.GetProcedureRun(ctx, manual.ID)
	if err != nil || got.ID != manual.ID {
		t.Fatalf("GetProcedureRun() = %+v, %v", got, err)
	}
	all, err := s.ListProcedureRuns(ctx)
	if err != nil || len(all) != 2 || all[0].ID != scheduled.ID {
		t.Fatalf("ListProcedureRuns() = %+v, %v", all, err)
	}
	limited, err := s.ListProcedureRuns(ctx, 1)
	if err != nil || len(limited) != 1 || limited[0].ID != scheduled.ID {
		t.Fatalf("ListProcedureRuns(limit) = %+v, %v", limited, err)
	}
	byProcedure, err := s.ListProcedureRunsByProcedure(ctx, procedure.ID)
	if err != nil || len(byProcedure) != 2 {
		t.Fatalf("ListProcedureRunsByProcedure() = %+v, %v", byProcedure, err)
	}
	bySchedule, err := s.ListProcedureRunsBySchedule(ctx, schedule.ID)
	if err != nil || len(bySchedule) != 1 || bySchedule[0].ID != scheduled.ID {
		t.Fatalf("ListProcedureRunsBySchedule() = %+v, %v", bySchedule, err)
	}
	byStatus, err := s.ListProcedureRunsByStatus(ctx, ProcedureRunRunning)
	if err != nil || len(byStatus) != 2 {
		t.Fatalf("ListProcedureRunsByStatus() = %+v, %v", byStatus, err)
	}
	if _, err := s.ListProcedureRunsByStatus(ctx, "bogus"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ListProcedureRunsByStatus(bogus) error = %v, want ErrInvalid", err)
	}

	waiting := ProcedureRunWaitingApproval
	message := "waiting for operator approval"
	updated, err := s.UpdateProcedureRun(ctx, manual.ID, UpdateProcedureRunParams{
		Status:   &waiting,
		ErrorMsg: &message,
	})
	if err != nil {
		t.Fatalf("UpdateProcedureRun(waiting) error = %v", err)
	}
	if updated.Status != waiting || updated.ErrorMsg != message || updated.FinishedAt != nil {
		t.Fatalf("waiting run = %+v", updated)
	}

	finished, err := s.FinishProcedureRun(ctx, manual.ID, FinishProcedureRunParams{
		Status:   ProcedureRunCompletedWithWarnings,
		ErrorMsg: "some files were unreadable",
	})
	if err != nil {
		t.Fatalf("FinishProcedureRun() error = %v", err)
	}
	if finished.Status != ProcedureRunCompletedWithWarnings || finished.FinishedAt == nil {
		t.Fatalf("finished run = %+v", finished)
	}
	if got := finished.FinishedAt.UnixMilli(); got == 0 {
		t.Fatal("FinishedAt was not persisted")
	}

	if _, err := s.FinishProcedureRun(ctx, manual.ID, FinishProcedureRunParams{
		Status: ProcedureRunRunning,
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("FinishProcedureRun(non-terminal) error = %v, want ErrInvalid", err)
	}
	if _, err := s.CreateProcedureRun(ctx, CreateProcedureRunParams{
		Trigger: ProcedureRunTrigger("bogus"),
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateProcedureRun(bad trigger) error = %v, want ErrInvalid", err)
	}
	if _, err := s.CreateProcedureRun(ctx, CreateProcedureRunParams{
		Trigger: ProcedureTriggerManual, Status: ProcedureRunStatus("bogus"),
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateProcedureRun(bad status) error = %v, want ErrInvalid", err)
	}
	blank := " "
	if _, err := s.CreateProcedureRun(ctx, CreateProcedureRunParams{
		ProcedureID: &blank, Trigger: ProcedureTriggerManual,
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateProcedureRun(blank procedure id) error = %v, want ErrInvalid", err)
	}

	if err := s.DeleteProcedureRun(ctx, manual.ID); err != nil {
		t.Fatalf("DeleteProcedureRun() error = %v", err)
	}
	if _, err := s.GetProcedureRun(ctx, manual.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetProcedureRun(deleted) error = %v, want ErrNotFound", err)
	}
	if err := s.DeleteProcedureRun(ctx, manual.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteProcedureRun(deleted) error = %v, want ErrNotFound", err)
	}
}

func TestProcedureRunTerminalStatusCannotBeReopened(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	procedure := createTestProcedure(t, s, "terminal-guard")
	run, err := s.CreateProcedureRun(ctx, CreateProcedureRunParams{
		ProcedureID: &procedure.ID, Trigger: ProcedureTriggerManual, Status: ProcedureRunCompleted,
	})
	if err != nil {
		t.Fatalf("CreateProcedureRun(completed) error = %v", err)
	}
	for _, active := range []ProcedureRunStatus{ProcedureRunRunning, ProcedureRunWaitingApproval} {
		status := active
		if _, err := s.UpdateProcedureRun(ctx, run.ID, UpdateProcedureRunParams{Status: &status}); !errors.Is(err, ErrConflict) {
			t.Fatalf("UpdateProcedureRun(%q) error = %v, want ErrConflict", active, err)
		}
	}
	stored, err := s.GetProcedureRun(ctx, run.ID)
	if err != nil || stored.Status != ProcedureRunCompleted {
		t.Fatalf("terminal run after rejected reopen = %+v, %v", stored, err)
	}
	// Terminal-to-terminal corrections remain possible.
	failed := ProcedureRunFailed
	if _, err := s.UpdateProcedureRun(ctx, run.ID, UpdateProcedureRunParams{Status: &failed}); err != nil {
		t.Fatalf("terminal-to-terminal update error = %v", err)
	}
}

func TestProcedureStepRunCRUDAndTransitions(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	procedure := createTestProcedure(t, s, "step-procedure")
	procedureRun := createTestProcedureRun(t, s, procedure, nil, ProcedureTriggerManual)
	repository := createTestRepo(t, s, "step-repo")
	legacyRun, err := s.CreateRun(ctx, CreateRunParams{RepoID: repository.ID, Operation: "backup"})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}

	step, err := s.CreateProcedureStepRun(ctx, CreateProcedureStepRunParams{
		ProcedureRunID: procedureRun.ID,
		StepID:         "backup",
		Action:         ProcedureStepBackup,
	})
	if err != nil {
		t.Fatalf("CreateProcedureStepRun() error = %v", err)
	}
	if step.Status != ProcedureStepPending || step.Attempt != 1 || step.Output == nil ||
		step.StartedAt != nil || step.FinishedAt != nil {
		t.Fatalf("default step = %+v", step)
	}
	second, err := s.CreateProcedureStepRun(ctx, CreateProcedureStepRunParams{
		ProcedureRunID: procedureRun.ID,
		StepID:         "check",
		Action:         ProcedureStepCheck,
		Status:         ProcedureStepRunning,
	})
	if err != nil {
		t.Fatalf("CreateProcedureStepRun(second) error = %v", err)
	}
	if _, err := s.CreateProcedureStepRun(ctx, CreateProcedureStepRunParams{
		ProcedureRunID: procedureRun.ID, StepID: "backup", Action: ProcedureStepBackup,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateProcedureStepRun(duplicate step) error = %v, want ErrConflict", err)
	}
	for name, params := range map[string]CreateProcedureStepRunParams{
		"bad action": {ProcedureRunID: procedureRun.ID, StepID: "a", Action: "restore"},
		"bad status": {ProcedureRunID: procedureRun.ID, StepID: "b", Action: ProcedureStepBackup, Status: "bogus"},
		"attempt":    {ProcedureRunID: procedureRun.ID, StepID: "c", Action: ProcedureStepBackup, Attempt: -1},
	} {
		if _, err := s.CreateProcedureStepRun(ctx, params); !errors.Is(err, ErrInvalid) {
			t.Fatalf("CreateProcedureStepRun(%s) error = %v, want ErrInvalid", name, err)
		}
	}
	if _, err := s.CreateProcedureStepRun(ctx, CreateProcedureStepRunParams{
		ProcedureRunID: "missing", StepID: "x", Action: ProcedureStepBackup,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateProcedureStepRun(dangling run) error = %v, want ErrConflict", err)
	}

	byStep, err := s.GetProcedureStepRunByStep(ctx, procedureRun.ID, "backup")
	if err != nil || byStep.ID != step.ID {
		t.Fatalf("GetProcedureStepRunByStep() = %+v, %v", byStep, err)
	}
	steps, err := s.ListProcedureStepRuns(ctx, procedureRun.ID)
	if err != nil || len(steps) != 2 || steps[0].ID != step.ID || steps[1].ID != second.ID {
		t.Fatalf("ListProcedureStepRuns() = %+v, %v", steps, err)
	}
	alias, err := s.ListProcedureStepRunsByRun(ctx, procedureRun.ID, 1)
	if err != nil || len(alias) != 1 || alias[0].ID != step.ID {
		t.Fatalf("ListProcedureStepRunsByRun() = %+v, %v", alias, err)
	}
	running, err := s.ListProcedureStepRunsByStatus(ctx, ProcedureStepRunning)
	if err != nil || len(running) != 1 || running[0].ID != second.ID {
		t.Fatalf("ListProcedureStepRunsByStatus() = %+v, %v", running, err)
	}

	runningStatus := ProcedureStepRunning
	attempt := 2
	output := map[string]any{"snapshot_id": "snap-1"}
	deadline := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)
	approvedBy := "operator"
	startedAt := deadline.Add(-time.Minute)
	errorMessage := "retrying"
	updated, err := s.UpdateProcedureStepRun(ctx, step.ID, UpdateProcedureStepRunParams{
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
		t.Fatalf("UpdateProcedureStepRun() error = %v", err)
	}
	if updated.Status != ProcedureStepRunning || updated.Attempt != 2 || updated.RunID == nil ||
		*updated.RunID != legacyRun.ID || updated.Output["snapshot_id"] != "snap-1" ||
		updated.ApprovalDeadline == nil || updated.ApprovedBy != approvedBy ||
		updated.ErrorMsg != errorMessage || updated.StartedAt == nil || updated.FinishedAt != nil {
		t.Fatalf("updated step = %+v", updated)
	}

	finished, err := s.FinishProcedureStepRun(ctx, step.ID, FinishProcedureStepRunParams{
		Status:   ProcedureStepCompletedWithWarnings,
		ErrorMsg: "exit code 3",
	})
	if err != nil {
		t.Fatalf("FinishProcedureStepRun() error = %v", err)
	}
	if finished.Status != ProcedureStepCompletedWithWarnings || finished.FinishedAt == nil {
		t.Fatalf("finished step = %+v", finished)
	}
	finishedAt := *finished.FinishedAt
	outputOnly := map[string]any{"summary": "kept"}
	updated, err = s.UpdateProcedureStepRun(ctx, step.ID, UpdateProcedureStepRunParams{Output: &outputOnly})
	if err != nil {
		t.Fatalf("UpdateProcedureStepRun(output only) error = %v", err)
	}
	if updated.FinishedAt == nil || !updated.FinishedAt.Equal(finishedAt) {
		t.Fatalf("output-only update changed FinishedAt from %v to %v", finishedAt, updated.FinishedAt)
	}

	if _, err := s.FinishProcedureStepRun(ctx, step.ID, FinishProcedureStepRunParams{
		Status: ProcedureStepRunning,
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("FinishProcedureStepRun(non-terminal) error = %v, want ErrInvalid", err)
	}
	zero := 0
	if _, err := s.UpdateProcedureStepRun(ctx, step.ID, UpdateProcedureStepRunParams{
		Attempt: &zero,
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpdateProcedureStepRun(attempt=0) error = %v, want ErrInvalid", err)
	}

	if err := s.DeleteProcedureStepRun(ctx, second.ID); err != nil {
		t.Fatalf("DeleteProcedureStepRun() error = %v", err)
	}
	if _, err := s.GetProcedureStepRun(ctx, second.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetProcedureStepRun(deleted) error = %v, want ErrNotFound", err)
	}
	if err := s.DeleteProcedureStepRun(ctx, second.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteProcedureStepRun(deleted) error = %v, want ErrNotFound", err)
	}
}

func TestProcedureRunForeignKeysPreserveHistory(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	procedure := createTestProcedure(t, s, "fk-procedure")
	schedule := createTestSchedule(t, s, procedure, "fk-schedule")
	procedureRun := createTestProcedureRun(t, s, procedure, schedule, ProcedureTriggerSchedule)
	step, err := s.CreateProcedureStepRun(ctx, CreateProcedureStepRunParams{
		ProcedureRunID: procedureRun.ID, StepID: "backup", Action: ProcedureStepBackup,
	})
	if err != nil {
		t.Fatalf("CreateProcedureStepRun() error = %v", err)
	}

	if err := s.DeleteProcedure(ctx, procedure.ID); err != nil {
		t.Fatalf("DeleteProcedure() error = %v", err)
	}
	if _, err := s.GetSchedule(ctx, schedule.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("schedule after procedure delete = %v, want ErrNotFound", err)
	}
	preserved, err := s.GetProcedureRun(ctx, procedureRun.ID)
	if err != nil {
		t.Fatalf("GetProcedureRun() after procedure delete error = %v", err)
	}
	if preserved.ProcedureID != nil || preserved.ScheduleID != nil {
		t.Fatalf("preserved run associations = procedure %v schedule %v, want nil/nil",
			preserved.ProcedureID, preserved.ScheduleID)
	}
	if _, err := s.GetProcedureStepRun(ctx, step.ID); err != nil {
		t.Fatalf("step should survive procedure delete: %v", err)
	}

	// Deleting a schedule keeps the run and only clears schedule_id.
	procedure2 := createTestProcedure(t, s, "fk-procedure-2")
	schedule2 := createTestSchedule(t, s, procedure2, "fk-schedule-2")
	run2 := createTestProcedureRun(t, s, procedure2, schedule2, ProcedureTriggerSchedule)
	if err := s.DeleteSchedule(ctx, schedule2.ID); err != nil {
		t.Fatalf("DeleteSchedule() error = %v", err)
	}
	preserved2, err := s.GetProcedureRun(ctx, run2.ID)
	if err != nil || preserved2.ScheduleID != nil || preserved2.ProcedureID == nil {
		t.Fatalf("run after schedule delete = %+v, %v", preserved2, err)
	}

	// Deleting a procedure run cascades its step runs.
	if err := s.DeleteProcedureRun(ctx, procedureRun.ID); err != nil {
		t.Fatalf("DeleteProcedureRun() error = %v", err)
	}
	if _, err := s.GetProcedureStepRun(ctx, step.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("step after procedure run delete = %v, want ErrNotFound", err)
	}

	// Deleting the underlying restic run only clears the step's run_id.
	repository := createTestRepo(t, s, "fk-repo")
	legacyRun, err := s.CreateRun(ctx, CreateRunParams{RepoID: repository.ID, Operation: "backup"})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}
	procedure3 := createTestProcedure(t, s, "fk-procedure-3")
	run3 := createTestProcedureRun(t, s, procedure3, nil, ProcedureTriggerManual)
	step3, err := s.CreateProcedureStepRun(ctx, CreateProcedureStepRunParams{
		ProcedureRunID: run3.ID, StepID: "backup", Action: ProcedureStepBackup, RunID: &legacyRun.ID,
	})
	if err != nil {
		t.Fatalf("CreateProcedureStepRun(link) error = %v", err)
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM runs WHERE id = ?`, legacyRun.ID); err != nil {
		t.Fatalf("delete legacy run error = %v", err)
	}
	preservedStep, err := s.GetProcedureStepRun(ctx, step3.ID)
	if err != nil || preservedStep.RunID != nil {
		t.Fatalf("step after legacy run delete = %+v, %v", preservedStep, err)
	}
}

func TestMarkInterruptedProcedureRuns(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	procedure := createTestProcedure(t, s, "recovery")

	running := createTestProcedureRun(t, s, procedure, nil, ProcedureTriggerManual)
	waiting, err := s.CreateProcedureRun(ctx, CreateProcedureRunParams{
		ProcedureID: &procedure.ID, Trigger: ProcedureTriggerManual, Status: ProcedureRunWaitingApproval,
	})
	if err != nil {
		t.Fatalf("CreateProcedureRun(waiting) error = %v", err)
	}
	completed, err := s.CreateProcedureRun(ctx, CreateProcedureRunParams{
		ProcedureID: &procedure.ID, Trigger: ProcedureTriggerManual, Status: ProcedureRunCompleted,
	})
	if err != nil {
		t.Fatalf("CreateProcedureRun(completed) error = %v", err)
	}

	activeRuns, err := s.ListActiveProcedureRuns(ctx)
	if err != nil || len(activeRuns) != 2 {
		t.Fatalf("ListActiveProcedureRuns() = %+v, %v, want 2", activeRuns, err)
	}
	runningRuns, err := s.ListRunningProcedureRuns(ctx)
	if err != nil || len(runningRuns) != 1 || runningRuns[0].ID != running.ID {
		t.Fatalf("ListRunningProcedureRuns() = %+v, %v, want only %s", runningRuns, err, running.ID)
	}

	activeStep, err := s.CreateProcedureStepRun(ctx, CreateProcedureStepRunParams{
		ProcedureRunID: running.ID, StepID: "running", Action: ProcedureStepBackup,
		Status: ProcedureStepRunning,
	})
	if err != nil {
		t.Fatalf("CreateProcedureStepRun(running) error = %v", err)
	}
	pendingStep, err := s.CreateProcedureStepRun(ctx, CreateProcedureStepRunParams{
		ProcedureRunID: running.ID, StepID: "pending", Action: ProcedureStepCheck,
	})
	if err != nil {
		t.Fatalf("CreateProcedureStepRun(pending) error = %v", err)
	}
	waitingStep, err := s.CreateProcedureStepRun(ctx, CreateProcedureStepRunParams{
		ProcedureRunID: waiting.ID, StepID: "approval", Action: ProcedureStepApproval,
		Status: ProcedureStepWaitingApproval,
	})
	if err != nil {
		t.Fatalf("CreateProcedureStepRun(waiting) error = %v", err)
	}
	completedStep, err := s.CreateProcedureStepRun(ctx, CreateProcedureStepRunParams{
		ProcedureRunID: running.ID, StepID: "completed", Action: ProcedureStepBackup,
		Status: ProcedureStepCompleted,
	})
	if err != nil {
		t.Fatalf("CreateProcedureStepRun(completed) error = %v", err)
	}

	affected, err := s.MarkInterruptedProcedureRuns(ctx)
	if err != nil {
		t.Fatalf("MarkInterruptedProcedureRuns() error = %v", err)
	}
	if affected != 2 {
		t.Fatalf("MarkInterruptedProcedureRuns() affected = %d, want 2", affected)
	}
	for _, id := range []string{running.ID, waiting.ID} {
		run, err := s.GetProcedureRun(ctx, id)
		if err != nil || run.Status != ProcedureRunInterrupted || run.FinishedAt == nil || run.ErrorMsg == "" {
			t.Fatalf("run %s after recovery = %+v, %v", id, run, err)
		}
	}
	terminal, err := s.GetProcedureRun(ctx, completed.ID)
	if err != nil || terminal.Status != ProcedureRunCompleted {
		t.Fatalf("completed run changed by recovery = %+v, %v", terminal, err)
	}
	for _, id := range []string{activeStep.ID, pendingStep.ID, waitingStep.ID} {
		step, err := s.GetProcedureStepRun(ctx, id)
		if err != nil || step.Status != ProcedureStepInterrupted || step.FinishedAt == nil || step.ErrorMsg == "" {
			t.Fatalf("step %s after recovery = %+v, %v", id, step, err)
		}
	}
	kept, err := s.GetProcedureStepRun(ctx, completedStep.ID)
	if err != nil || kept.Status != ProcedureStepCompleted {
		t.Fatalf("completed step changed by recovery = %+v, %v", kept, err)
	}
	again, err := s.MarkInterruptedProcedureRuns(ctx)
	if err != nil || again != 0 {
		t.Fatalf("MarkInterruptedProcedureRuns(second) = %d, %v, want 0, nil", again, err)
	}
}

func TestConcurrentProcedureWrites(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	procedure := createTestProcedure(t, s, "concurrent-procedure")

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
				run, err := s.CreateProcedureRun(ctx, CreateProcedureRunParams{
					ProcedureID: &procedure.ID,
					Trigger:     ProcedureTriggerManual,
				})
				if err != nil {
					record(err)
					continue
				}
				waiting := ProcedureRunWaitingApproval
				if _, err := s.UpdateProcedureRun(ctx, run.ID, UpdateProcedureRunParams{Status: &waiting}); err != nil {
					record(err)
					continue
				}
				step, err := s.CreateProcedureStepRun(ctx, CreateProcedureStepRunParams{
					ProcedureRunID: run.ID,
					StepID:         fmt.Sprintf("step-%d-%d", w, i),
					Action:         ProcedureStepBackup,
				})
				if err != nil {
					record(err)
					continue
				}
				running := ProcedureStepRunning
				if _, err := s.UpdateProcedureStepRun(ctx, step.ID, UpdateProcedureStepRunParams{Status: &running}); err != nil {
					record(err)
					continue
				}
				completedStep := ProcedureStepCompleted
				if _, err := s.UpdateProcedureStepRun(ctx, step.ID, UpdateProcedureStepRunParams{Status: &completedStep}); err != nil {
					record(err)
					continue
				}
				completed := ProcedureRunCompletedWithWarnings
				if _, err := s.UpdateProcedureRun(ctx, run.ID, UpdateProcedureRunParams{Status: &completed}); err != nil {
					record(err)
				}
			}
		}(w)
	}
	wg.Wait()
	if len(errs) > 0 {
		t.Fatalf("%d concurrent procedure operation(s) failed, first error: %v", len(errs), errs[0])
	}
	runs, err := s.ListProcedureRunsByProcedure(ctx, procedure.ID)
	if err != nil {
		t.Fatalf("ListProcedureRunsByProcedure() error = %v", err)
	}
	if want := writers * iterations; len(runs) != want {
		t.Fatalf("procedure runs = %d, want %d", len(runs), want)
	}
	for _, run := range runs {
		if run.Status != ProcedureRunCompletedWithWarnings || run.FinishedAt == nil {
			t.Fatalf("run %q left unfinished: %+v", run.ID, run)
		}
		steps, err := s.ListProcedureStepRuns(ctx, run.ID)
		if err != nil || len(steps) != 1 || steps[0].Status != ProcedureStepCompleted ||
			steps[0].FinishedAt == nil {
			t.Fatalf("run %q steps = %+v, %v", run.ID, steps, err)
		}
	}
}
