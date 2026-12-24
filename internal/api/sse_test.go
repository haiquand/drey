package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

type sseFrame struct {
	event string
	data  map[string]any
}

func parseSSE(t *testing.T, body string) []sseFrame {
	t.Helper()
	var (
		frames  []sseFrame
		current sseFrame
	)
	for _, line := range strings.Split(body, "\n") {
		switch {
		case line == "":
			if current.event != "" || current.data != nil {
				frames = append(frames, current)
			}
			current = sseFrame{}
		case strings.HasPrefix(line, "event: "):
			current.event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			payload := strings.TrimPrefix(line, "data: ")
			decoded := map[string]any{}
			if err := json.Unmarshal([]byte(payload), &decoded); err != nil {
				t.Fatalf("SSE data is not JSON %q: %v", payload, err)
			}
			current.data = decoded
		}
	}
	if current.event != "" || current.data != nil {
		frames = append(frames, current)
	}
	return frames
}

// startBackup starts a backup through the router and returns the run id.
func startBackup(t *testing.T, env *testEnv, backupID string) string {
	t.Helper()
	rec := env.request(http.MethodPost, "/api/v1/backups/"+backupID+"/backup", nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("backup status = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	var run runResponse
	decodeBody(t, rec, &run)
	return run.ID
}

func TestSSEStreamsProgressToTerminalEvent(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("sse-repo", "/srv/restic/sse", "p")
	backup := env.createBackupViaStore("sse-backup", repository, t.TempDir())

	started := make(chan struct{})
	release := make(chan struct{})
	env.restic.backupFn = func(ctx context.Context, _ core.Repository, opts core.BackupOptions) (*core.BackupResult, error) {
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		env.events.Publish(core.Event{
			RunID:     opts.RunID,
			Operation: core.OperationBackup,
			Type:      core.EventRunProgress,
			Progress:  &core.Progress{PercentDone: 0.5, FilesDone: 1},
		})
		env.events.Publish(core.Event{
			RunID:      opts.RunID,
			Operation:  core.OperationBackup,
			Type:       core.EventRunCompleted,
			Status:     core.StatusCompleted,
			SnapshotID: "snap-sse",
		})
		return &core.BackupResult{
			CommandResult: core.CommandResult{
				RunID:     opts.RunID,
				Operation: core.OperationBackup,
				Status:    core.StatusCompleted,
			},
			SnapshotID: "snap-sse",
		}, nil
	}

	runID := startBackup(t, env, backup.ID)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("backup did not start")
	}

	server := httptest.NewServer(env.server.Router())
	defer server.Close()

	resp, err := http.Get(server.URL + "/api/v1/runs/" + runID + "/events")
	if err != nil {
		t.Fatalf("GET events error = %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/event-stream" {
		t.Fatalf("Content-Type = %q, want text/event-stream", got)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("Cache-Control = %q, want no-cache", got)
	}

	// The SSE response headers arrive only after the handler subscribed, so
	// publishing now cannot be missed.
	close(release)
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading stream error = %v", err)
	}
	frames := parseSSE(t, string(body))
	if len(frames) < 2 {
		t.Fatalf("frames = %d, want a progress and a terminal frame: %s", len(frames), body)
	}
	var sawProgress, sawTerminal bool
	for _, frame := range frames {
		if frame.data["run_id"] != runID {
			t.Fatalf("frame run_id = %v, want %q", frame.data["run_id"], runID)
		}
		switch frame.event {
		case string(core.EventRunProgress):
			sawProgress = true
		case string(core.EventRunCompleted):
			sawTerminal = true
			if frame.data["snapshot_id"] != "snap-sse" {
				t.Fatalf("terminal frame snapshot = %v", frame.data["snapshot_id"])
			}
		}
	}
	if !sawProgress || !sawTerminal {
		t.Fatalf("frames = %+v, want progress and run.completed", frames)
	}
	if frames[len(frames)-1].event != string(core.EventRunCompleted) {
		t.Fatalf("last frame = %q, want the terminal event", frames[len(frames)-1].event)
	}
}

func TestSSELateSubscriberReceivesTerminalEvent(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("sse-late", "/srv/restic/late", "p")
	run, err := env.store.CreateRun(t.Context(), store.CreateRunParams{RepoID: repository.ID, Operation: "backup"})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}
	if _, err := env.store.FinishRun(t.Context(), run.ID, store.FinishRunParams{
		Status:     store.RunStatusCompleted,
		SnapshotID: "snap-late",
	}); err != nil {
		t.Fatalf("FinishRun() error = %v", err)
	}

	rec := env.request(http.MethodGet, "/api/v1/runs/"+run.ID+"/events", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	frames := parseSSE(t, rec.Body.String())
	if len(frames) != 1 {
		t.Fatalf("frames = %d, want exactly one synthetic terminal frame: %s", len(frames), rec.Body.String())
	}
	if frames[0].event != string(core.EventRunCompleted) || frames[0].data["snapshot_id"] != "snap-late" {
		t.Fatalf("terminal frame = %+v", frames[0])
	}
}

func TestSSEFailedRunTerminalEvent(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("sse-failed", "/srv/restic/failed", "p")
	run, err := env.store.CreateRun(t.Context(), store.CreateRunParams{RepoID: repository.ID, Operation: "backup"})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}
	if _, err := env.store.FinishRun(t.Context(), run.ID, store.FinishRunParams{
		Status:   store.RunStatusFailed,
		ErrorMsg: "boom",
	}); err != nil {
		t.Fatalf("FinishRun() error = %v", err)
	}

	rec := env.request(http.MethodGet, "/api/v1/runs/"+run.ID+"/events", nil)
	frames := parseSSE(t, rec.Body.String())
	if len(frames) != 1 || frames[0].event != string(core.EventRunFailed) {
		t.Fatalf("frames = %+v, want a single run.failed frame", frames)
	}
	if frames[0].data["message"] != "boom" {
		t.Fatalf("message = %v, want boom", frames[0].data["message"])
	}
}

func TestSSEClientDisconnectStopsTheHandler(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("sse-disconnect", "/srv/restic/dc", "p")
	run, err := env.store.CreateRun(t.Context(), store.CreateRunParams{RepoID: repository.ID, Operation: "backup"})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		env.requestContext(ctx, http.MethodGet, "/api/v1/runs/"+run.ID+"/events")
	}()
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("SSE handler did not return after the client disconnected")
	}
}

func TestSSEUnknownRun(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	if got := env.request(http.MethodGet, "/api/v1/runs/missing/events", nil).Code; got != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", got)
	}
}
