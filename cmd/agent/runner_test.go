package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/haiquand/drey/internal/agentproto"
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

func TestSessionDispatchListDirBoundsConcurrency(t *testing.T) {
	responses := make(chan agentproto.ListDirResponsePayload, maxConcurrentListDir+4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		for {
			_, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			frame, err := agentproto.Decode(data)
			if err != nil {
				return
			}
			resp, err := agentproto.DecodePayload[agentproto.ListDirResponsePayload](frame)
			if err != nil {
				return
			}
			responses <- resp
		}
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.Dial(context.Background(), wsURL, nil)
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	defer func() { _ = conn.CloseNow() }()

	sctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	entered := make(chan string, maxConcurrentListDir+2)
	release := make(chan struct{})
	var inFlight atomic.Int64
	var maxSeen atomic.Int64

	s := &session{
		client: &agentClient{
			logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
			opts:   agentOptions{WriteTimeout: time.Second, CloseTimeout: time.Second},
		},
		conn:       conn,
		ctx:        sctx,
		cancel:     cancel,
		listDirSem: make(chan struct{}, maxConcurrentListDir),
		listDirFn: func(ctx context.Context, req agentproto.ListDirRequestPayload) agentproto.ListDirResponsePayload {
			cur := inFlight.Add(1)
			defer inFlight.Add(-1)
			for {
				prev := maxSeen.Load()
				if cur <= prev || maxSeen.CompareAndSwap(prev, cur) {
					break
				}
			}
			entered <- req.ReqID
			select {
			case <-release:
			case <-ctx.Done():
			}
			return agentproto.ListDirResponsePayload{ReqID: req.ReqID, Path: req.Path}
		},
	}

	// Fill all concurrency slots.
	for i := 0; i < maxConcurrentListDir; i++ {
		s.dispatchListDir(agentproto.ListDirRequestPayload{ReqID: fmt.Sprintf("slot-%d", i), Path: "/"})
	}
	for i := 0; i < maxConcurrentListDir; i++ {
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for slot %d to enter listDir", i)
		}
	}

	// Dispatch two extra requests while all slots are occupied; both must return busy immediately.
	s.dispatchListDir(agentproto.ListDirRequestPayload{ReqID: "overflow-1", Path: "/"})
	s.dispatchListDir(agentproto.ListDirRequestPayload{ReqID: "overflow-2", Path: "/"})
	busySeen := map[string]bool{}
	for i := 0; i < 2; i++ {
		select {
		case resp := <-responses:
			if resp.ErrorCode != "busy" {
				t.Fatalf("overflow response = %+v, want error_code=busy", resp)
			}
			busySeen[resp.ReqID] = true
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for busy response")
		}
	}
	if !busySeen["overflow-1"] || !busySeen["overflow-2"] {
		t.Fatalf("busy responses = %v, want overflow-1 and overflow-2", busySeen)
	}

	// Release blocked workers and confirm all slots complete and drain cleanly.
	close(release)
	if !s.waitListDir(2 * time.Second) {
		t.Fatal("waitListDir timed out")
	}
	if got := maxSeen.Load(); got != maxConcurrentListDir {
		t.Fatalf("max concurrent listDir = %d, want %d", got, maxConcurrentListDir)
	}
	for i := 0; i < maxConcurrentListDir; i++ {
		select {
		case resp := <-responses:
			if resp.ErrorCode != "" {
				t.Fatalf("slot response error = %+v", resp)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for slot response %d", i)
		}
	}
}
