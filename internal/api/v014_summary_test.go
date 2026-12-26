package api

import (
	"encoding/json"
	"testing"

	"github.com/haiquand/drey/internal/core"
)

func TestBackupSummaryPersistsSkippedNoChanges(t *testing.T) {
	t.Parallel()
	raw := backupSummary(&core.BackupResult{
		CommandResult: core.CommandResult{
			Status:   core.StatusCompleted,
			ExitCode: 0,
		},
		SkippedNoChanges: true,
		Summary:          &core.BackupSummary{FilesUnmodified: 5},
	})
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal backupSummary error = %v (raw=%s)", err, raw)
	}
	if skipped, ok := doc["skipped_no_changes"].(bool); !ok || !skipped {
		t.Fatalf("backupSummary skipped_no_changes = %v, want true (raw=%s)", doc["skipped_no_changes"], raw)
	}

	normal := backupSummary(&core.BackupResult{
		CommandResult: core.CommandResult{Status: core.StatusCompleted, ExitCode: 0},
		SnapshotID:    "snap-123",
		Summary:       &core.BackupSummary{SnapshotID: "snap-123", FilesNew: 1},
	})
	var normalDoc map[string]any
	if err := json.Unmarshal(normal, &normalDoc); err != nil {
		t.Fatal(err)
	}
	if _, exists := normalDoc["skipped_no_changes"]; exists {
		t.Fatalf("normal backupSummary unexpectedly contains skipped_no_changes: %s", normal)
	}
}
