package agenthub

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/agentproto"
	"github.com/haiquand/drey/internal/store"
)

func TestRunBackupForwardsV014OptionsAndSkippedNoChanges(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t)
	conn := env.connectAgent(env.token)
	defer conn.CloseNow()

	run := env.createRun(env.agent.ID)
	req := RunRequest{
		RunID:             run.ID,
		AgentID:           env.agent.ID,
		RepoID:            env.repo.ID,
		Operation:         "backup",
		Sources:           []string{"/data"},
		Excludes:          []string{"*.tmp"},
		IExcludes:         []string{"*.jpg"},
		ExcludeFiles:      []string{"/etc/restic.exclude"},
		ExcludeCaches:     true,
		ExcludeIfPresent:  []string{".nobackup"},
		ExcludeLargerThan: "250M",
		OneFileSystem:     true,
		Host:              "explicit-backup-host",
		Compression:       "max",
		SkipIfUnchanged:   true,
		LimitUpload:       512,
		LimitDownload:     1024,
		ReadConcurrency:   4,
		Tags:              []string{"nightly"},
	}
	done := make(chan RunOutcome, 1)
	go func() {
		out, _ := env.hub.RunBackup(context.Background(), req)
		done <- out
	}()

	frame := env.read(conn, 3*time.Second)
	dispatch, err := agentproto.DecodePayload[agentproto.RunDispatchPayload](frame)
	if err != nil {
		t.Fatalf("DecodePayload() error = %v", err)
	}
	if !slices.Equal(dispatch.Excludes, req.Excludes) ||
		!slices.Equal(dispatch.IExcludes, req.IExcludes) ||
		!slices.Equal(dispatch.ExcludeFiles, req.ExcludeFiles) ||
		!dispatch.ExcludeCaches ||
		!slices.Equal(dispatch.ExcludeIfPresent, req.ExcludeIfPresent) ||
		dispatch.ExcludeLargerThan != req.ExcludeLargerThan ||
		!dispatch.OneFileSystem ||
		dispatch.Host != req.Host ||
		dispatch.Compression != req.Compression ||
		!dispatch.SkipIfUnchanged ||
		dispatch.LimitUpload != req.LimitUpload ||
		dispatch.LimitDownload != req.LimitDownload ||
		dispatch.ReadConcurrency != req.ReadConcurrency ||
		!slices.Equal(dispatch.Tags, req.Tags) {
		t.Fatalf("dispatched options mismatch: got=%+v want=%+v", dispatch, req)
	}

	summaryRaw := json.RawMessage(`{"files_unmodified":3,"skipped_no_changes":true}`)
	env.write(conn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID:    run.ID,
		Status:   "completed",
		ExitCode: 0,
		Summary:  summaryRaw,
	})
	select {
	case out := <-done:
		if out.Status != store.RunStatusCompleted {
			t.Fatalf("outcome status = %s, want completed", out.Status)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("run did not finish")
	}
	stored, err := env.store.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(stored.Summary, &doc); err != nil {
		t.Fatalf("unmarshal stored summary error = %v", err)
	}
	if skipped, ok := doc["skipped_no_changes"].(bool); !ok || !skipped {
		t.Fatalf("stored summary skipped_no_changes = %v, want true (raw=%s)", doc["skipped_no_changes"], stored.Summary)
	}
}
