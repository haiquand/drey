package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
)

func TestClassifyBackupOutcomeLateCancelDoesNotOverrideCompleted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // simulate a cancel arriving after (or racing with) completion

	completed := &core.BackupResult{
		CommandResult: core.CommandResult{Status: core.StatusCompleted, ExitCode: 0},
		SnapshotID:    "snap-complete",
	}
	status, exitCode, snapshotID, _, errMsg := classifyBackupOutcome(ctx, completed, nil, "late cancel")
	if status != "completed" || exitCode != 0 || snapshotID != "snap-complete" || errMsg != "" {
		t.Fatalf("completed classification = status=%q exit=%d snapshot=%q err=%q", status, exitCode, snapshotID, errMsg)
	}

	warnings := &core.BackupResult{
		CommandResult: core.CommandResult{Status: core.StatusCompletedWithWarnings, ExitCode: 3},
		SnapshotID:    "snap-warn",
		Summary:       &core.BackupSummary{SnapshotID: "snap-warn", FilesNew: 1},
	}
	status, exitCode, snapshotID, summary, errMsg := classifyBackupOutcome(ctx, warnings, nil, "late cancel")
	if status != "completed_with_warnings" || exitCode != 3 || snapshotID != "snap-warn" || errMsg != "" {
		t.Fatalf("warnings classification = status=%q exit=%d snapshot=%q err=%q", status, exitCode, snapshotID, errMsg)
	}
	if !strings.Contains(string(summary), "snap-warn") || !json.Valid(summary) {
		t.Fatalf("warnings summary = %s, want valid JSON with snapshot", summary)
	}

	failed := &core.BackupResult{
		CommandResult: core.CommandResult{Status: core.StatusFailed, ExitCode: -1},
	}
	status, _, _, _, errMsg = classifyBackupOutcome(ctx, failed, context.Canceled, "operator cancel")
	if status != "canceled" || errMsg != "operator cancel" {
		t.Fatalf("failed/canceled classification = status=%q err=%q", status, errMsg)
	}
}

func TestShouldForwardEventFiltersTerminalEvents(t *testing.T) {
	for _, typ := range []core.EventType{
		core.EventRunStarted,
		core.EventRunProgress,
		core.EventRunSummary,
		core.EventRunWarning,
		core.EventType("run.log"),
	} {
		if !shouldForwardEvent(typ) {
			t.Fatalf("shouldForwardEvent(%q) = false, want true", typ)
		}
	}
	for _, typ := range []core.EventType{
		core.EventRunCompleted,
		core.EventRunFailed,
		core.EventType("run.canceled"),
		core.EventType("run.interrupted"),
	} {
		if shouldForwardEvent(typ) {
			t.Fatalf("shouldForwardEvent(%q) = true, want false", typ)
		}
	}
}

func TestSessionWaitRunsUsesIdleChannelWithoutLeakingWaiter(t *testing.T) {
	handle := &activeRunHandle{cancel: func() {}}
	s := &session{
		active:   map[string]*activeRunHandle{"run-1": handle},
		runsIdle: make(chan struct{}),
	}
	if s.waitRuns(20 * time.Millisecond) {
		t.Fatal("waitRuns() = true while run still active")
	}
	s.removeRun("run-1", handle)
	if !s.waitRuns(20 * time.Millisecond) {
		t.Fatal("waitRuns() = false after run finished")
	}
}
