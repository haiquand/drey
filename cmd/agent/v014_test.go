package main

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/haiquand/drey/internal/agentproto"
	"github.com/haiquand/drey/internal/core"
)

func TestDispatchToBackupOptionsAndHostPrecedence(t *testing.T) {
	t.Parallel()
	dispatch := agentproto.RunDispatchPayload{
		RunID:             "run-1",
		Sources:           []string{"/data"},
		Excludes:          []string{"*.tmp"},
		IExcludes:         []string{"*.jpg"},
		ExcludeFiles:      []string{"/etc/exclude"},
		ExcludeCaches:     true,
		ExcludeIfPresent:  []string{".nobackup"},
		ExcludeLargerThan: "100M",
		OneFileSystem:     true,
		Host:              "explicit-backup-host",
		Compression:       "max",
		SkipIfUnchanged:   true,
		LimitUpload:       512,
		LimitDownload:     1024,
		ReadConcurrency:   4,
		Tags:              []string{"nightly"},
	}

	opts := dispatchToBackupOptions(dispatch, "remote-agent-01")
	if opts.Host != "explicit-backup-host" {
		t.Fatalf("Host = %q, want explicit-backup-host", opts.Host)
	}
	if !slices.Equal(opts.IExcludes, dispatch.IExcludes) ||
		!slices.Equal(opts.ExcludeFiles, dispatch.ExcludeFiles) ||
		!opts.ExcludeCaches ||
		!slices.Equal(opts.ExcludeIfPresent, dispatch.ExcludeIfPresent) ||
		opts.ExcludeLargerThan != "100M" ||
		!opts.OneFileSystem ||
		opts.Compression != "max" ||
		!opts.SkipIfUnchanged ||
		opts.LimitUpload != 512 ||
		opts.LimitDownload != 1024 ||
		opts.ReadConcurrency != 4 ||
		!slices.Equal(opts.Tags, dispatch.Tags) {
		t.Fatalf("mapped options mismatch: %+v", opts)
	}

	// Empty explicit Host falls back to agent name.
	dispatch.Host = ""
	optsNoHost := dispatchToBackupOptions(dispatch, "remote-agent-01")
	if optsNoHost.Host != "remote-agent-01" {
		t.Fatalf("Host fallback = %q, want remote-agent-01", optsNoHost.Host)
	}
}

func TestAgentHelloAdvertisesBackupOptionsCapability(t *testing.T) {
	t.Parallel()
	caps := agentCapabilities()
	if !slices.Contains(caps, agentproto.CapBackupOptionsV1) {
		t.Fatalf("agentCapabilities() = %v, missing %q", caps, agentproto.CapBackupOptionsV1)
	}
}

func TestClassifyBackupOutcomeIncludesSkippedNoChanges(t *testing.T) {
	t.Parallel()
	status, exitCode, snapID, summary, errMsg := classifyBackupOutcome(
		context.Background(),
		&core.BackupResult{
			CommandResult: core.CommandResult{
				Status:   core.StatusCompleted,
				ExitCode: 0,
			},
			SkippedNoChanges: true,
			Summary: &core.BackupSummary{
				FilesUnmodified: 12,
			},
		},
		nil,
		"",
	)
	if status != "completed" || exitCode != 0 || snapID != "" || errMsg != "" {
		t.Fatalf("unexpected outcome: status=%q exit=%d snap=%q err=%q", status, exitCode, snapID, errMsg)
	}
	var doc map[string]any
	if err := json.Unmarshal(summary, &doc); err != nil {
		t.Fatalf("unmarshal summary error = %v (raw=%s)", err, summary)
	}
	if skipped, ok := doc["skipped_no_changes"].(bool); !ok || !skipped {
		t.Fatalf("summary skipped_no_changes = %v, want true (raw=%s)", doc["skipped_no_changes"], summary)
	}
	if got := doc["files_unmodified"]; got != float64(12) {
		t.Fatalf("summary files_unmodified = %v, want 12 (raw=%s)", got, summary)
	}

	// Normal completed backup without SkippedNoChanges omits skipped_no_changes.
	_, _, _, normalSummary, _ := classifyBackupOutcome(
		context.Background(),
		&core.BackupResult{
			CommandResult: core.CommandResult{Status: core.StatusCompleted, ExitCode: 0},
			SnapshotID:    "snap-abc",
			Summary:       &core.BackupSummary{SnapshotID: "snap-abc", FilesNew: 1},
		},
		nil,
		"",
	)
	var normalDoc map[string]any
	if err := json.Unmarshal(normalSummary, &normalDoc); err != nil {
		t.Fatal(err)
	}
	if _, exists := normalDoc["skipped_no_changes"]; exists {
		t.Fatalf("normal summary unexpectedly contains skipped_no_changes: %s", normalSummary)
	}
}
