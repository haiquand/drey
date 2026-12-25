package api

import (
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/agentproto"
	"github.com/haiquand/drey/internal/store"
)

func TestRemoteSourcePathValidationDecouplingAndMissingPaths(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	localRepoPath := filepath.Join(t.TempDir(), "repo")
	env := newTestEnv(t, func(cfg *Config) {
		cfg.DataDir = dataDir
	})
	_ = env.createRepositoryViaStore("local-repo-guard", localRepoPath, "pw")
	agentRec := env.request(http.MethodPost, "/api/v1/agents", map[string]any{"name": "remote-src-agent"})
	if agentRec.Code != http.StatusCreated {
		t.Fatalf("create agent status = %d: %s", agentRec.Code, agentRec.Body.String())
	}
	var agent agentResponse
	decodeBody(t, agentRec, &agent)

	// Unknown agent_id is rejected with 404.
	if got := env.request(http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "unknown-agent-src", "paths": []string{"/data"}, "agent_id": "missing",
	}); got.Code != http.StatusNotFound {
		t.Fatalf("create source unknown agent status = %d, want 404: %s", got.Code, got.Body.String())
	}

	// Local source overlapping DREY_DATA_DIR or local repo is rejected.
	if got := env.request(http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "local-bad-data", "paths": []string{dataDir},
	}); got.Code != http.StatusBadRequest {
		t.Fatalf("local source with dataDir status = %d, want 400: %s", got.Code, got.Body.String())
	}
	if got := env.request(http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "local-bad-repo", "paths": []string{localRepoPath},
	}); got.Code != http.StatusBadRequest {
		t.Fatalf("local source with repoPath status = %d, want 400: %s", got.Code, got.Body.String())
	}

	// Remote source with the exact same path values is allowed and omits missing_paths.
	remoteMissing := filepath.Join(t.TempDir(), "remote-only")
	created := env.request(http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "remote-src", "paths": []string{dataDir, localRepoPath, remoteMissing}, "agent_id": agent.ID,
	})
	if created.Code != http.StatusCreated {
		t.Fatalf("create remote source status = %d, want 201: %s", created.Code, created.Body.String())
	}
	var remoteSource sourceResponse
	decodeBody(t, created, &remoteSource)
	if remoteSource.AgentID != agent.ID {
		t.Fatalf("remote source agent_id = %q, want %q", remoteSource.AgentID, agent.ID)
	}
	gotRemote := env.request(http.MethodGet, "/api/v1/sources/"+remoteSource.ID, nil)
	if gotRemote.Code != http.StatusOK {
		t.Fatalf("get remote source status = %d: %s", gotRemote.Code, gotRemote.Body.String())
	}
	if strings.Contains(gotRemote.Body.String(), "missing_paths") {
		t.Fatalf("remote source should omit missing_paths: %s", gotRemote.Body.String())
	}

	// Switching a remote source back to Local Server re-validates containment.
	if got := env.request(http.MethodPut, "/api/v1/sources/"+remoteSource.ID, map[string]any{
		"agent_id": "",
	}); got.Code != http.StatusBadRequest {
		t.Fatalf("switch remote protected source to local status = %d, want 400: %s", got.Code, got.Body.String())
	}

	// Local source still computes missing_paths on GET /api/v1/sources/{id}.
	localCreated := env.request(http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "local-missing-src", "paths": []string{remoteMissing},
	})
	if localCreated.Code != http.StatusCreated {
		t.Fatalf("create local source status = %d: %s", localCreated.Code, localCreated.Body.String())
	}
	var localSource sourceResponse
	decodeBody(t, localCreated, &localSource)
	gotLocal := env.request(http.MethodGet, "/api/v1/sources/"+localSource.ID, nil)
	var gotLocalBody sourceResponse
	decodeBody(t, gotLocal, &gotLocalBody)
	if len(gotLocalBody.MissingPaths) != 1 || gotLocalBody.MissingPaths[0] != remoteMissing {
		t.Fatalf("local source missing_paths = %v, want [%s]", gotLocalBody.MissingPaths, remoteMissing)
	}

	// Agent detail bound_sources shows source even with zero backups and omits missing_paths.
	detail := env.request(http.MethodGet, "/api/v1/agents/"+agent.ID, nil)
	if detail.Code != http.StatusOK {
		t.Fatalf("get agent detail status = %d: %s", detail.Code, detail.Body.String())
	}
	if strings.Contains(detail.Body.String(), "missing_paths") {
		t.Fatalf("agent detail bound_sources should omit missing_paths: %s", detail.Body.String())
	}
	var detailBody agentDetailResponse
	decodeBody(t, detail, &detailBody)
	if len(detailBody.BoundSources) != 1 || detailBody.BoundSources[0].ID != remoteSource.ID || len(detailBody.BoundBackups) != 0 {
		t.Fatalf("agent detail bound resources = %+v", detailBody)
	}

	// Deleting an agent bound only to a source returns 409 naming the source.
	del := env.request(http.MethodDelete, "/api/v1/agents/"+agent.ID, nil)
	if del.Code != http.StatusConflict || !strings.Contains(del.Body.String(), "remote-src") {
		t.Fatalf("delete source-bound agent = %d %s, want 409 naming remote-src", del.Code, del.Body.String())
	}
}

func TestBackupAutoInheritsSourceAgentAndRejectsConflict(t *testing.T) {
	t.Parallel()
	env := newAPIHubEnv(t)
	repo := env.createRepositoryViaStore("inherit-repo", "/srv/restic/inherit", "pw")
	agentA, tokenA := env.createAgentViaAPI("inherit-agent-a")
	agentB, _ := env.createAgentViaAPI("inherit-agent-b")
	if rec := env.request(http.MethodPut, "/api/v1/agents/"+agentA.ID+"/grants/"+repo.ID, map[string]any{}); rec.Code != http.StatusOK {
		t.Fatalf("grant status = %d: %s", rec.Code, rec.Body.String())
	}

	srcRec := env.request(http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "inherit-source", "paths": []string{"/srv/restic/inherit"}, "agent_id": agentA.ID,
	})
	if srcRec.Code != http.StatusCreated {
		t.Fatalf("create remote source status = %d: %s", srcRec.Code, srcRec.Body.String())
	}
	var src sourceResponse
	decodeBody(t, srcRec, &src)

	// Create backup without agent_id -> auto-inherits agentA and bypasses local repo containment.
	bkRec := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "inherit-backup", "repo_id": repo.ID, "source_id": src.ID,
	})
	if bkRec.Code != http.StatusCreated {
		t.Fatalf("create backup status = %d: %s", bkRec.Code, bkRec.Body.String())
	}
	var bk backupResponse
	decodeBody(t, bkRec, &bk)
	if bk.AgentID != agentA.ID {
		t.Fatalf("inherited backup agent_id = %q, want %q", bk.AgentID, agentA.ID)
	}

	// Explicit conflicting agent_id on create -> 400 Bad Request.
	if conflict := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "conflict-create", "repo_id": repo.ID, "source_id": src.ID, "agent_id": agentB.ID,
	}); conflict.Code != http.StatusBadRequest {
		t.Fatalf("conflicting create backup status = %d, want 400: %s", conflict.Code, conflict.Body.String())
	}

	// Explicit conflicting agent_id on update -> 400 Bad Request.
	if conflict := env.request(http.MethodPatch, "/api/v1/backups/"+bk.ID, map[string]any{
		"agent_id": agentB.ID,
	}); conflict.Code != http.StatusBadRequest {
		t.Fatalf("conflicting patch backup status = %d, want 400: %s", conflict.Code, conflict.Body.String())
	}

	// YAML import/apply referencing a remote source inherits agent_id and rejects conflicts.
	bundle := "version: 1\nbackups:\n  - name: yaml-inherit\n    repo_name: " + repo.Name + "\n    source_name: inherit-source\n"
	applyRec := env.request(http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": bundle})
	if applyRec.Code != http.StatusOK {
		t.Fatalf("yaml apply inherit status = %d: %s", applyRec.Code, applyRec.Body.String())
	}
	yamlBk, err := env.store.GetBackupByName(t.Context(), "yaml-inherit")
	if err != nil {
		t.Fatal(err)
	}
	if yamlBk.AgentID != agentA.ID {
		t.Fatalf("yaml-applied backup agent_id = %q, want %q", yamlBk.AgentID, agentA.ID)
	}
	conflictYAML := "version: 1\nname: yaml-conflict\nrepo_name: " + repo.Name +
		"\nsource_name: inherit-source\nagent_name: inherit-agent-b\n"
	if conflict := env.request(http.MethodPost, "/api/v1/backups/yaml", map[string]any{"yaml": conflictYAML}); conflict.Code != http.StatusBadRequest {
		t.Fatalf("yaml conflict backup status = %d, want 400: %s", conflict.Code, conflict.Body.String())
	}

	// Rebinding backup to a local source clears inherited agent_id.
	localSrcRec := env.request(http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "local-rebind-src", "paths": []string{"/local/rebind"},
	})
	var localSrc sourceResponse
	decodeBody(t, localSrcRec, &localSrc)
	reboundRec := env.request(http.MethodPatch, "/api/v1/backups/"+bk.ID, map[string]any{
		"source_id": localSrc.ID,
	})
	if reboundRec.Code != http.StatusOK {
		t.Fatalf("rebind to local source status = %d: %s", reboundRec.Code, reboundRec.Body.String())
	}
	var rebound backupResponse
	decodeBody(t, reboundRec, &rebound)
	if rebound.AgentID != "" {
		t.Fatalf("rebound local backup agent_id = %q, want empty", rebound.AgentID)
	}

	// Updating source.agent_id keeps bound backup synced and StartBackup uses agentA.
	conn := env.dialAgent(tokenA)
	defer conn.CloseNow()
	runRec := env.request(http.MethodPost, "/api/v1/backups/"+yamlBk.ID+"/backup", nil)
	if runRec.Code != http.StatusAccepted {
		t.Fatalf("start inherited remote backup status = %d: %s", runRec.Code, runRec.Body.String())
	}
	var accepted runResponse
	decodeBody(t, runRec, &accepted)
	if accepted.AgentID != agentA.ID {
		t.Fatalf("run agent_id = %q, want %q", accepted.AgentID, agentA.ID)
	}
	frame := env.readAgentFrame(conn)
	if frame.Type != agentproto.FrameRunDispatch {
		t.Fatalf("expected run.dispatch, got %s", frame.Type)
	}
	env.writeAgentFrame(conn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: accepted.ID, Status: "completed", ExitCode: 0, SnapshotID: "snap-inherit",
	})
	env.waitForRunStatus(accepted.ID, store.RunStatusCompleted, 5*time.Second)
}

func TestAgentFSTreeEndpoint(t *testing.T) {
	t.Parallel()
	env := newAPIHubEnv(t)
	agent, token := env.createAgentViaAPI("fs-tree-agent")

	// Missing agent -> 404.
	if rec := env.request(http.MethodGet, "/api/v1/agents/missing/fs/tree?path=/", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("missing agent fs/tree status = %d, want 404", rec.Code)
	}

	// Offline agent -> 503 with agent_offline code.
	offline := env.request(http.MethodGet, "/api/v1/agents/"+agent.ID+"/fs/tree?path=/data", nil)
	if offline.Code != http.StatusServiceUnavailable || !strings.Contains(offline.Body.String(), "agent_offline") {
		t.Fatalf("offline agent fs/tree = %d %s, want 503 agent_offline", offline.Code, offline.Body.String())
	}

	// Invalid paths -> 400.
	for _, bad := range []string{"relative", "/data/../etc", "/data\x01x"} {
		rec := env.request(http.MethodGet, "/api/v1/agents/"+agent.ID+"/fs/tree?path="+url.QueryEscape(bad), nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("bad path %q status = %d, want 400: %s", bad, rec.Code, rec.Body.String())
		}
	}

	conn := env.dialAgent(token)
	defer conn.CloseNow()

	// Success case returns fsTreeResponse-compatible JSON.
	done := make(chan struct{})
	go func() {
		defer close(done)
		frame := env.readAgentFrame(conn)
		if frame.Type != agentproto.FrameListDirRequest {
			t.Errorf("expected fs.list_dir, got %s", frame.Type)
			return
		}
		req, err := agentproto.DecodePayload[agentproto.ListDirRequestPayload](frame)
		if err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		if req.Path != "/data" || !req.IncludeFiles {
			t.Errorf("unexpected req = %+v", req)
		}
		sz := int64(123)
		env.writeAgentFrame(conn, agentproto.FrameListDirResponse, agentproto.ListDirResponsePayload{
			ReqID: req.ReqID,
			Path:  "/data",
			Entries: []agentproto.DirEntry{
				{Name: "sub", Path: "/data/sub", IsDir: true, HasChildren: true},
				{Name: "a.txt", Path: "/data/a.txt", IsDir: false, Size: &sz},
			},
			Truncated: true,
		})
	}()

	okRec := env.request(http.MethodGet, "/api/v1/agents/"+agent.ID+"/fs/tree?path=/data&include_files=true", nil)
	<-done
	if okRec.Code != http.StatusOK {
		t.Fatalf("agent fs/tree status = %d, want 200: %s", okRec.Code, okRec.Body.String())
	}
	var tree fsTreeResponse
	decodeBody(t, okRec, &tree)
	if tree.Path != "/data" || !tree.Truncated || len(tree.Entries) != 2 {
		t.Fatalf("tree = %+v", tree)
	}
	if !tree.Entries[0].IsDir || !tree.Entries[0].HasChildren || tree.Entries[1].Size == nil || *tree.Entries[1].Size != 123 {
		t.Fatalf("tree entries = %+v", tree.Entries)
	}

	// Agent error code mapping.
	errCases := []struct {
		code       string
		wantStatus int
	}{
		{"not_found", http.StatusNotFound},
		{"permission_denied", http.StatusForbidden},
		{"not_directory", http.StatusBadRequest},
		{"timeout", http.StatusGatewayTimeout},
	}
	for _, tc := range errCases {
		done := make(chan struct{})
		go func() {
			defer close(done)
			frame := env.readAgentFrame(conn)
			req, _ := agentproto.DecodePayload[agentproto.ListDirRequestPayload](frame)
			env.writeAgentFrame(conn, agentproto.FrameListDirResponse, agentproto.ListDirResponsePayload{
				ReqID: req.ReqID, ErrorCode: tc.code, Error: "agent error for /secret/path",
			})
		}()
		rec := env.request(http.MethodGet, "/api/v1/agents/"+agent.ID+"/fs/tree?path=/secret", nil)
		<-done
		if rec.Code != tc.wantStatus {
			t.Fatalf("error code %q status = %d, want %d: %s", tc.code, rec.Code, tc.wantStatus, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "/secret/path") {
			t.Fatalf("error response leaked raw path: %s", rec.Body.String())
		}
	}
}
