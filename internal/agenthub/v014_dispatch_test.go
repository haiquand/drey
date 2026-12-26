package agenthub

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/haiquand/drey/internal/agentproto"
	"github.com/haiquand/drey/internal/store"
)

// legacyV013RunDispatchPayload mirrors the exact 12-field wire schema shipped
// in Drey v0.1.3 so strict decoding (DisallowUnknownFields) proves older agents
// still accept run.dispatch frames sent by this server.
type legacyV013RunDispatchPayload struct {
	RunID          string               `json:"run_id"`
	BackupID       string               `json:"backup_id,omitempty"`
	BackupName     string               `json:"backup_name,omitempty"`
	Operation      string               `json:"operation"`
	RepoURL        string               `json:"repo_url"`
	RepoAuth       *agentproto.RepoAuth `json:"repo_auth,omitempty"`
	RestUsername   string               `json:"rest_username,omitempty"`
	RestPassword   string               `json:"rest_password,omitempty"`
	ResticPassword string               `json:"restic_password"`
	Sources        []string             `json:"sources"`
	Excludes       []string             `json:"excludes,omitempty"`
	Tags           []string             `json:"tags,omitempty"`
}

func (e *hubEnv) connectAgentWithCaps(token string, caps []string) *websocket.Conn {
	e.t.Helper()
	conn, _, err := websocket.Dial(context.Background(), e.wsURL(), &websocket.DialOptions{
		HTTPHeader: map[string][]string{"Authorization": {"Bearer " + token}},
	})
	if err != nil {
		e.t.Fatalf("Dial() error = %v", err)
	}
	e.write(conn, agentproto.FrameHello, agentproto.HelloPayload{
		Hostname: "host-a", OS: "linux", Arch: "amd64", Version: "0.1.4",
		Capabilities: caps,
	})
	ack := e.read(conn, 2*time.Second)
	if ack.Type != agentproto.FrameHelloAck {
		_ = conn.CloseNow()
		e.t.Fatalf("expected hello_ack, got %s", ack.Type)
	}
	return conn
}

func decodeLegacyStrict(t *testing.T, raw json.RawMessage) legacyV013RunDispatchPayload {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var out legacyV013RunDispatchPayload
	if err := dec.Decode(&out); err != nil {
		t.Fatalf("legacy v0.1.3 strict decode failed: %v\npayload: %s", err, raw)
	}
	return out
}

func TestRunBackupForwardsV014OptionsAndSkippedNoChanges(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t)
	conn := env.connectAgentWithCaps(env.token, []string{"restic.backup", "fs.list_dir", agentproto.CapBackupOptionsV1})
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

func TestRunBackupLegacyAgentOmitsV014FieldsAndRefreshesOnReconnect(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t)

	// 1. Connect as legacy v0.1.3 Agent (no CapBackupOptionsV1).
	legacyConn := env.connectAgentWithCaps(env.token, []string{"restic.backup"})
	run1 := env.createRun(env.agent.ID)
	req := RunRequest{
		RunID:             run1.ID,
		AgentID:           env.agent.ID,
		RepoID:            env.repo.ID,
		Operation:         "backup",
		Sources:           []string{"/data"},
		Excludes:          []string{"*.tmp"},
		IExcludes:         []string{"*.jpg"},
		ExcludeFiles:      []string{"/etc/exclude"},
		ExcludeCaches:     true,
		ExcludeIfPresent:  []string{".nobackup"},
		ExcludeLargerThan: "100M",
		OneFileSystem:     true,
		Host:              "explicit-host",
		Compression:       "auto", // default on all Backup rows!
		SkipIfUnchanged:   true,
		LimitUpload:       512,
		LimitDownload:     1024,
		ReadConcurrency:   4,
		Tags:              []string{"daily"},
	}
	done1 := make(chan RunOutcome, 1)
	go func() {
		out, _ := env.hub.RunBackup(context.Background(), req)
		done1 <- out
	}()
	frame1 := env.read(legacyConn, 3*time.Second)
	// Strict v0.1.3 decoder MUST accept the frame with zero unknown fields.
	legacyDecoded := decodeLegacyStrict(t, frame1.Payload)
	if legacyDecoded.RunID != run1.ID ||
		!slices.Equal(legacyDecoded.Sources, []string{"/data"}) ||
		!slices.Equal(legacyDecoded.Excludes, []string{"*.tmp"}) ||
		!slices.Equal(legacyDecoded.Tags, []string{"daily"}) {
		t.Fatalf("legacy decoded fields mismatch: %+v", legacyDecoded)
	}
	env.write(legacyConn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: run1.ID, Status: "completed", ExitCode: 0,
	})
	select {
	case <-done1:
	case <-time.After(3 * time.Second):
		t.Fatal("legacy run did not finish")
	}

	// 2. Reconnect as v0.1.4 Agent declaring CapBackupOptionsV1: capabilities
	// refresh cleanly and all new fields are delivered.
	newConn := env.connectAgentWithCaps(env.token, []string{"restic.backup", agentproto.CapBackupOptionsV1})
	defer newConn.CloseNow()
	_ = legacyConn.CloseNow()

	run2 := env.createRun(env.agent.ID)
	req.RunID = run2.ID
	done2 := make(chan RunOutcome, 1)
	go func() {
		out, _ := env.hub.RunBackup(context.Background(), req)
		done2 <- out
	}()
	frame2 := env.read(newConn, 3*time.Second)
	newDecoded, err := agentproto.DecodePayload[agentproto.RunDispatchPayload](frame2)
	if err != nil {
		t.Fatalf("DecodePayload(new) error = %v", err)
	}
	if newDecoded.Compression != "auto" || newDecoded.Host != "explicit-host" || !newDecoded.SkipIfUnchanged || newDecoded.ReadConcurrency != 4 {
		t.Fatalf("reconnected v0.1.4 agent missing fields: %+v", newDecoded)
	}
	env.write(newConn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: run2.ID, Status: "completed", ExitCode: 0,
	})
	select {
	case <-done2:
	case <-time.After(3 * time.Second):
		t.Fatal("v0.1.4 run did not finish")
	}
}
