package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/agentproto"
	"github.com/haiquand/drey/internal/store"
)

func TestAgentCRUDReturnsTokenOnce(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)

	created := env.request(http.MethodPost, "/api/v1/agents", map[string]any{
		"name": "edge-agent", "hostname": "edge-1", "os": "linux", "arch": "amd64", "version": "1.2.3",
	})
	if created.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201: %s", created.Code, created.Body.String())
	}
	body := created.Body.String()
	if strings.Contains(body, "token_hash") {
		t.Fatalf("response exposes token_hash: %s", body)
	}
	var agent agentResponse
	decodeBody(t, created, &agent)
	if !strings.HasPrefix(agent.Token, "drey_ag_") || len(agent.Token) != len("drey_ag_")+43 {
		t.Fatalf("plaintext token = %q, want a drey_ag_ token", agent.Token)
	}
	if agent.Name != "edge-agent" || agent.Hostname != "edge-1" || agent.OS != "linux" ||
		agent.Arch != "amd64" || agent.Version != "1.2.3" || agent.Online || agent.GrantedRepoCount != 0 {
		t.Fatalf("agent response = %+v", agent)
	}
	if agent.TokenPrefix != agent.Token[:len("drey_ag_")+4] || agent.Masked == "" || agent.TokenFingerprint == "" {
		t.Fatalf("agent display metadata = %+v", agent)
	}
	if _, err := env.store.VerifyAgentToken(t.Context(), agent.Token); err != nil {
		t.Fatalf("VerifyAgentToken() error = %v", err)
	}

	list := env.request(http.MethodGet, "/api/v1/agents", nil)
	if list.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200", list.Code)
	}
	listBody := list.Body.String()
	if strings.Contains(listBody, agent.Token) {
		t.Fatalf("list leaks the plaintext token: %s", listBody)
	}
	stored, err := env.store.GetAgentByID(t.Context(), agent.ID)
	if err != nil {
		t.Fatalf("GetAgentByID() error = %v", err)
	}
	if strings.Contains(listBody, stored.TokenHash) {
		t.Fatalf("list leaks the token hash: %s", listBody)
	}
	var listed agentListResponse
	decodeBody(t, list, &listed)
	if len(listed.Agents) != 1 {
		t.Fatalf("agents = %+v, want one", listed.Agents)
	}
	if listed.Agents[0].ID != agent.ID || listed.Agents[0].Token != "" {
		t.Fatalf("listed agent = %+v", listed.Agents[0])
	}
	if listed.Agents[0].Online || listed.Agents[0].Masked != agent.Masked {
		t.Fatalf("listed agent metadata = %+v", listed.Agents[0])
	}

	got := env.request(http.MethodGet, "/api/v1/agents/"+agent.ID, nil)
	if got.Code != http.StatusOK {
		t.Fatalf("get status = %d, want 200", got.Code)
	}
	if strings.Contains(got.Body.String(), agent.Token) || strings.Contains(got.Body.String(), "token_hash") {
		t.Fatalf("get leaks token material: %s", got.Body.String())
	}

	// Duplicate name, blank name, unknown ids and invalid bodies.
	if rec := env.request(http.MethodPost, "/api/v1/agents", map[string]any{"name": "edge-agent"}); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate status = %d, want 409", rec.Code)
	}
	if rec := env.request(http.MethodPost, "/api/v1/agents", map[string]any{"name": " "}); rec.Code != http.StatusBadRequest {
		t.Fatalf("blank name status = %d, want 400", rec.Code)
	}
	if rec := env.request(http.MethodGet, "/api/v1/agents/missing", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("missing get status = %d, want 404", rec.Code)
	}
	if rec := env.request(http.MethodDelete, "/api/v1/agents/missing", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("missing delete status = %d, want 404", rec.Code)
	}
	if rec := env.request(http.MethodPost, "/api/v1/agents/missing/revoke", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("missing revoke status = %d, want 404", rec.Code)
	}

	revoked := env.request(http.MethodPost, "/api/v1/agents/"+agent.ID+"/revoke", nil)
	if revoked.Code != http.StatusOK {
		t.Fatalf("revoke status = %d, want 200: %s", revoked.Code, revoked.Body.String())
	}
	if strings.Contains(revoked.Body.String(), agent.Token) {
		t.Fatalf("revoke leaks plaintext token: %s", revoked.Body.String())
	}
	var revokedAgent agentResponse
	decodeBody(t, revoked, &revokedAgent)
	if revokedAgent.RevokedAt == nil {
		t.Fatalf("revoked agent = %+v, want revoked_at", revokedAgent)
	}
	if _, err := env.store.VerifyAgentToken(t.Context(), agent.Token); !errors.Is(err, store.ErrTokenRevoked) {
		t.Fatalf("VerifyAgentToken(revoked) error = %v, want ErrTokenRevoked", err)
	}
	// Revocation is idempotent.
	if rec := env.request(http.MethodPost, "/api/v1/agents/"+agent.ID+"/revoke", nil); rec.Code != http.StatusOK {
		t.Fatalf("second revoke status = %d, want 200", rec.Code)
	}

	if rec := env.request(http.MethodDelete, "/api/v1/agents/"+agent.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204: %s", rec.Code, rec.Body.String())
	}
	if rec := env.request(http.MethodGet, "/api/v1/agents/"+agent.ID, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("get after delete status = %d, want 404", rec.Code)
	}
}

func TestAgentDeleteConflictAndGrantCascade(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("agent-delete-repo", "/srv/restic/agent-delete", "p")

	boundRec := env.request(http.MethodPost, "/api/v1/agents", map[string]any{"name": "bound"})
	if boundRec.Code != http.StatusCreated {
		t.Fatalf("create bound agent status = %d: %s", boundRec.Code, boundRec.Body.String())
	}
	var bound agentResponse
	decodeBody(t, boundRec, &bound)
	if rec := env.request(http.MethodPut, "/api/v1/agents/"+bound.ID+"/grants/"+repository.ID, map[string]any{}); rec.Code != http.StatusOK {
		t.Fatalf("bound grant status = %d: %s", rec.Code, rec.Body.String())
	}
	backupRec := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "bound-backup", "repo_id": repository.ID, "agent_id": bound.ID, "sources": []string{"/data"},
	})
	if backupRec.Code != http.StatusCreated {
		t.Fatalf("create bound backup status = %d: %s", backupRec.Code, backupRec.Body.String())
	}

	conflict := env.request(http.MethodDelete, "/api/v1/agents/"+bound.ID, nil)
	if conflict.Code != http.StatusConflict {
		t.Fatalf("delete bound agent status = %d, want 409: %s", conflict.Code, conflict.Body.String())
	}
	if !strings.Contains(conflict.Body.String(), "bound") {
		t.Fatalf("conflict body = %s, want bound backup count", conflict.Body.String())
	}
	if _, err := env.store.GetAgentByID(t.Context(), bound.ID); err != nil {
		t.Fatalf("bound agent was deleted despite conflict: %v", err)
	}

	unboundRec := env.request(http.MethodPost, "/api/v1/agents", map[string]any{"name": "unbound"})
	if unboundRec.Code != http.StatusCreated {
		t.Fatalf("create unbound agent status = %d: %s", unboundRec.Code, unboundRec.Body.String())
	}
	var unbound agentResponse
	decodeBody(t, unboundRec, &unbound)
	if rec := env.request(http.MethodPut, "/api/v1/agents/"+unbound.ID+"/grants/"+repository.ID, map[string]any{}); rec.Code != http.StatusOK {
		t.Fatalf("unbound grant status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := env.request(http.MethodDelete, "/api/v1/agents/"+unbound.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete unbound agent status = %d, want 204: %s", rec.Code, rec.Body.String())
	}
	if _, err := env.store.GetGrant(t.Context(), unbound.ID, repository.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetGrant(after agent delete) error = %v, want ErrNotFound", err)
	}
}

func TestAgentGrantsAPI(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("agent-grant-repo", "/srv/restic/agent-grant", "p")
	other := env.createRepositoryViaStore("agent-grant-other", "/srv/restic/agent-grant-other", "p")

	agentRec := env.request(http.MethodPost, "/api/v1/agents", map[string]any{"name": "grant-agent"})
	if agentRec.Code != http.StatusCreated {
		t.Fatalf("create agent status = %d: %s", agentRec.Code, agentRec.Body.String())
	}
	var agent agentResponse
	decodeBody(t, agentRec, &agent)

	// Default permission is append_only.
	grantRec := env.request(http.MethodPut, "/api/v1/agents/"+agent.ID+"/grants/"+repository.ID, map[string]any{})
	if grantRec.Code != http.StatusOK {
		t.Fatalf("put grant status = %d, want 200: %s", grantRec.Code, grantRec.Body.String())
	}
	var grant grantResponse
	decodeBody(t, grantRec, &grant)
	if grant.AgentID != agent.ID || grant.RepoID != repository.ID || grant.Permission != "append_only" {
		t.Fatalf("grant = %+v, want append_only", grant)
	}

	// full is no longer accepted: the API is locked to append_only.
	if fullRec := env.request(http.MethodPut, "/api/v1/agents/"+agent.ID+"/grants/"+repository.ID, map[string]any{
		"permission": "full",
	}); fullRec.Code != http.StatusBadRequest {
		t.Fatalf("full grant status = %d, want 400: %s", fullRec.Code, fullRec.Body.String())
	}
	updatedRec := env.request(http.MethodPut, "/api/v1/agents/"+agent.ID+"/grants/"+repository.ID, map[string]any{
		"permission": "append_only",
	})
	if updatedRec.Code != http.StatusOK {
		t.Fatalf("update grant status = %d: %s", updatedRec.Code, updatedRec.Body.String())
	}
	var updated grantResponse
	decodeBody(t, updatedRec, &updated)
	if updated.ID != grant.ID || updated.Permission != "append_only" {
		t.Fatalf("updated grant = %+v, want same id and append_only", updated)
	}

	if rec := env.request(http.MethodPut, "/api/v1/agents/"+agent.ID+"/grants/"+other.ID, map[string]any{
		"permission": "invalid",
	}); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid permission status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if rec := env.request(http.MethodPut, "/api/v1/agents/missing/grants/"+repository.ID, map[string]any{}); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown agent grant status = %d, want 404", rec.Code)
	}
	if rec := env.request(http.MethodPut, "/api/v1/agents/"+agent.ID+"/grants/missing", map[string]any{}); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown repo grant status = %d, want 404", rec.Code)
	}

	list := env.request(http.MethodGet, "/api/v1/agents/"+agent.ID+"/grants", nil)
	if list.Code != http.StatusOK {
		t.Fatalf("list grants status = %d, want 200", list.Code)
	}
	var grants grantListResponse
	decodeBody(t, list, &grants)
	if len(grants.Grants) != 1 || grants.Grants[0].Permission != "append_only" {
		t.Fatalf("grants = %+v", grants.Grants)
	}
	agentGot := env.request(http.MethodGet, "/api/v1/agents/"+agent.ID, nil)
	var refreshed agentResponse
	decodeBody(t, agentGot, &refreshed)
	if refreshed.GrantedRepoCount != 1 {
		t.Fatalf("granted_repo_count = %d, want 1", refreshed.GrantedRepoCount)
	}
	if rec := env.request(http.MethodGet, "/api/v1/agents/missing/grants", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown agent grants list status = %d, want 404", rec.Code)
	}

	if rec := env.request(http.MethodDelete, "/api/v1/agents/"+agent.ID+"/grants/"+repository.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete grant status = %d, want 204: %s", rec.Code, rec.Body.String())
	}
	if rec := env.request(http.MethodDelete, "/api/v1/agents/"+agent.ID+"/grants/"+repository.ID, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("second delete grant status = %d, want 404", rec.Code)
	}
	if rec := env.request(http.MethodDelete, "/api/v1/agents/missing/grants/"+repository.ID, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown agent delete grant status = %d, want 404", rec.Code)
	}
}

func TestBackupAgentIDAndRemotePathSkip(t *testing.T) {
	t.Parallel()
	env := newAPIHubEnv(t)
	repository := env.createRepositoryViaStore("remote-backup-repo", "/srv/restic/remote-backup", "p")
	agent, token := env.createAgentViaAPI("remote-node")
	if rec := env.request(http.MethodPut, "/api/v1/agents/"+agent.ID+"/grants/"+repository.ID, map[string]any{}); rec.Code != http.StatusOK {
		t.Fatalf("grant status = %d: %s", rec.Code, rec.Body.String())
	}

	missingPath := filepath.Join(t.TempDir(), "remote-only-path")
	created := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "remote-backup", "repo_id": repository.ID, "agent_id": agent.ID,
		"sources": []string{missingPath},
	})
	if created.Code != http.StatusCreated {
		t.Fatalf("create remote backup status = %d, want 201: %s", created.Code, created.Body.String())
	}
	var backup backupResponse
	decodeBody(t, created, &backup)
	if backup.AgentID != agent.ID {
		t.Fatalf("backup agent_id = %q, want %q", backup.AgentID, agent.ID)
	}

	if rec := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "bad-agent", "repo_id": repository.ID, "agent_id": "missing", "sources": []string{"/data"},
	}); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown agent create status = %d, want 404", rec.Code)
	}

	conn := env.dialAgent(token)
	defer conn.CloseNow()

	// The Server does not stat remote paths: a backup bound to an Agent is
	// dispatched with its path untouched instead of executing locally.
	runRec := env.request(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil)
	if runRec.Code != http.StatusAccepted {
		t.Fatalf("start remote backup status = %d, want 202: %s", runRec.Code, runRec.Body.String())
	}
	var accepted runResponse
	decodeBody(t, runRec, &accepted)
	if accepted.AgentID != agent.ID {
		t.Fatalf("accepted run agent_id = %q, want %q", accepted.AgentID, agent.ID)
	}
	dispatchFrame := env.readAgentFrame(conn)
	if dispatchFrame.Type != agentproto.FrameRunDispatch {
		t.Fatalf("dispatch frame type = %q", dispatchFrame.Type)
	}
	dispatch, err := agentproto.DecodePayload[agentproto.RunDispatchPayload](dispatchFrame)
	if err != nil {
		t.Fatalf("decode dispatch: %v", err)
	}
	if len(dispatch.Sources) != 1 || dispatch.Sources[0] != missingPath {
		t.Fatalf("dispatch sources = %+v, want remote path passed through without local stat", dispatch.Sources)
	}
	env.writeAgentFrame(conn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: accepted.ID, Status: "completed", ExitCode: 0, SnapshotID: "snap-remote",
	})
	run := env.waitForRunStatus(accepted.ID, store.RunStatusCompleted, 5*time.Second)
	if run.AgentID != agent.ID {
		t.Fatalf("stored run agent_id = %q, want %q", run.AgentID, agent.ID)
	}
	env.restic.mu.Lock()
	localCalls := len(env.restic.backupCalls)
	env.restic.mu.Unlock()
	if localCalls != 0 {
		t.Fatalf("local restic backup calls = %d, want 0 for remote backup", localCalls)
	}

	gotRun := env.request(http.MethodGet, "/api/v1/runs/"+run.ID, nil)
	if gotRun.Code != http.StatusOK {
		t.Fatalf("get run status = %d, want 200", gotRun.Code)
	}
	var runBody map[string]any
	if err := json.Unmarshal(gotRun.Body.Bytes(), &runBody); err != nil {
		t.Fatalf("decode run: %v", err)
	}
	if runBody["agent_id"] != agent.ID {
		t.Fatalf("run response agent_id = %v, want %q", runBody["agent_id"], agent.ID)
	}

	// Clearing agent_id returns the backup to Server-local execution.
	patched := env.request(http.MethodPatch, "/api/v1/backups/"+backup.ID, map[string]any{"agent_id": ""})
	if patched.Code != http.StatusOK {
		t.Fatalf("clear agent status = %d, want 200: %s", patched.Code, patched.Body.String())
	}
	var cleared backupResponse
	decodeBody(t, patched, &cleared)
	if cleared.AgentID != "" {
		t.Fatalf("cleared backup agent_id = %q, want empty", cleared.AgentID)
	}
	if rec := env.request(http.MethodPatch, "/api/v1/backups/"+backup.ID, map[string]any{"agent_id": "missing"}); rec.Code != http.StatusNotFound {
		t.Fatalf("patch unknown agent status = %d, want 404", rec.Code)
	}
}

func TestBackupYAMLAgentNameResolvesAndRenders(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("yaml-agent-repo", "/srv/restic/yaml-agent", "p")
	sourceRec := env.request(http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "yaml-agent-source", "paths": []string{"/remote/data"},
	})
	if sourceRec.Code != http.StatusCreated {
		t.Fatalf("create source status = %d: %s", sourceRec.Code, sourceRec.Body.String())
	}
	agentRec := env.request(http.MethodPost, "/api/v1/agents", map[string]any{"name": "yaml-agent"})
	if agentRec.Code != http.StatusCreated {
		t.Fatalf("create agent status = %d: %s", agentRec.Code, agentRec.Body.String())
	}
	var agent agentResponse
	decodeBody(t, agentRec, &agent)

	yaml := "version: 1\nbackups:\n  - name: yaml-remote-backup\n    repo_name: " + repository.Name +
		"\n    source_name: yaml-agent-source\n    agent_name: yaml-agent\n"
	importRec := env.request(http.MethodPost, "/api/v1/backups/yaml", map[string]any{"yaml": yaml})
	if importRec.Code != http.StatusCreated {
		t.Fatalf("import backup YAML status = %d, want 201: %s", importRec.Code, importRec.Body.String())
	}
	var imported backupResponse
	decodeBody(t, importRec, &imported)
	if imported.AgentID != agent.ID {
		t.Fatalf("imported backup agent_id = %q, want %q", imported.AgentID, agent.ID)
	}
	renderRec := env.request(http.MethodGet, "/api/v1/backups/"+imported.ID+"/yaml", nil)
	if renderRec.Code != http.StatusOK {
		t.Fatalf("render backup YAML status = %d: %s", renderRec.Code, renderRec.Body.String())
	}
	var rendered yamlDocumentResponse
	decodeBody(t, renderRec, &rendered)
	if !strings.Contains(rendered.YAML, "agent_name: yaml-agent") {
		t.Fatalf("rendered YAML missing agent_name:\n%s", rendered.YAML)
	}

	missingYAML := "version: 1\nbackups:\n  - name: yaml-unknown-agent\n    repo_name: " + repository.Name +
		"\n    source_name: yaml-agent-source\n    agent_name: missing-agent\n"
	if rec := env.request(http.MethodPost, "/api/v1/backups/yaml", map[string]any{"yaml": missingYAML}); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown agent YAML status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	// Clearing agent_name via YAML update unbinds the agent.
	clearedYAML := "version: 1\nbackups:\n  - name: yaml-remote-backup\n    repo_name: " + repository.Name +
		"\n    source_name: yaml-agent-source\n"
	updateRec := env.request(http.MethodPut, "/api/v1/backups/"+imported.ID+"/yaml", map[string]any{"yaml": clearedYAML})
	if updateRec.Code != http.StatusOK {
		t.Fatalf("update backup YAML status = %d: %s", updateRec.Code, updateRec.Body.String())
	}
	var cleared backupResponse
	decodeBody(t, updateRec, &cleared)
	if cleared.AgentID != "" {
		t.Fatalf("cleared YAML backup agent_id = %q, want empty", cleared.AgentID)
	}
}

func TestBackupYAMLRemoteWindowsPathsAndManualRender(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("win-yaml-repo", "/srv/restic/win-yaml", "p")
	agentRec := env.request(http.MethodPost, "/api/v1/agents", map[string]any{"name": "win-agent"})
	if agentRec.Code != http.StatusCreated {
		t.Fatalf("create agent status = %d: %s", agentRec.Code, agentRec.Body.String())
	}
	var agent agentResponse
	decodeBody(t, agentRec, &agent)

	// Source YAML may target a remote Windows host from a POSIX Server.
	sourceYAML := "version: 1\nname: win-source\npaths:\n  - 'C:\\Users\\Alice\\Documents'\n  - D:/Data/photos\nexcludes:\n  - '*.tmp'\n"
	sourceRec := env.request(http.MethodPost, "/api/v1/sources/yaml", map[string]any{"yaml": sourceYAML})
	if sourceRec.Code != http.StatusCreated {
		t.Fatalf("import Windows source YAML status = %d: %s", sourceRec.Code, sourceRec.Body.String())
	}

	backupYAML := "version: 1\nname: win-backup\nrepo_name: " + repository.Name +
		"\nsource_name: win-source\nagent_name: win-agent\n"
	importRec := env.request(http.MethodPost, "/api/v1/backups/yaml", map[string]any{"yaml": backupYAML})
	if importRec.Code != http.StatusCreated {
		t.Fatalf("import remote Windows backup YAML status = %d: %s", importRec.Code, importRec.Body.String())
	}
	var imported backupResponse
	decodeBody(t, importRec, &imported)
	if imported.AgentID != agent.ID || imported.SourceID == "" {
		t.Fatalf("imported backup = %+v", imported)
	}
	if len(imported.Sources) != 2 || imported.Sources[0] != `C:\Users\Alice\Documents` || imported.Sources[1] != "D:/Data/photos" {
		t.Fatalf("imported sources = %v", imported.Sources)
	}
	renderRec := env.request(http.MethodGet, "/api/v1/backups/"+imported.ID+"/yaml", nil)
	if renderRec.Code != http.StatusOK {
		t.Fatalf("render bound remote backup status = %d: %s", renderRec.Code, renderRec.Body.String())
	}
	var rendered yamlDocumentResponse
	decodeBody(t, renderRec, &rendered)
	if !strings.Contains(rendered.YAML, "source_name: win-source") || !strings.Contains(rendered.YAML, "agent_name: win-agent") {
		t.Fatalf("rendered bound remote backup YAML =\n%s", rendered.YAML)
	}

	// Bundle apply resolves agent_name before validating Windows source paths.
	bundle := "version: 1\nsources:\n  - name: win-source-2\n    paths:\n      - 'E:\\Archive\\Data'\nbackups:\n  - name: win-backup-2\n    repo_name: " + repository.Name +
		"\n    source_name: win-source-2\n    agent_name: win-agent\n"
	applyRec := env.request(http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": bundle})
	if applyRec.Code != http.StatusOK {
		t.Fatalf("apply Windows source bundle status = %d: %s", applyRec.Code, applyRec.Body.String())
	}
	appliedBackup, err := env.store.GetBackupByName(t.Context(), "win-backup-2")
	if err != nil {
		t.Fatalf("GetBackupByName(win-backup-2) error = %v", err)
	}
	if appliedBackup.AgentID != agent.ID || len(appliedBackup.Sources) != 1 || appliedBackup.Sources[0] != `E:\Archive\Data` {
		t.Fatalf("applied bundle backup = %+v", appliedBackup)
	}

	// Manual remote paths (no bound source) render inline instead of 422.
	manualRec := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "win-manual", "repo_id": repository.ID, "agent_id": agent.ID,
		"sources": []string{`C:\Manual\Docs`, "E:/More/Data"}, "excludes": []string{"*.log"},
	})
	if manualRec.Code != http.StatusCreated {
		t.Fatalf("create manual remote backup status = %d: %s", manualRec.Code, manualRec.Body.String())
	}
	var manual backupResponse
	decodeBody(t, manualRec, &manual)
	if manual.SourceID != "" {
		t.Fatalf("manual remote backup source_id = %q, want empty", manual.SourceID)
	}
	manualYAMLRec := env.request(http.MethodGet, "/api/v1/backups/"+manual.ID+"/yaml", nil)
	if manualYAMLRec.Code != http.StatusOK {
		t.Fatalf("render manual remote backup YAML status = %d: %s", manualYAMLRec.Code, manualYAMLRec.Body.String())
	}
	var manualYAML yamlDocumentResponse
	decodeBody(t, manualYAMLRec, &manualYAML)
	for _, want := range []string{"paths:", `C:\Manual\Docs`, "E:/More/Data", "excludes:", "*.log", "agent_name: win-agent"} {
		if !strings.Contains(manualYAML.YAML, want) {
			t.Fatalf("manual remote backup YAML missing %q:\n%s", want, manualYAML.YAML)
		}
	}
	if strings.Contains(manualYAML.YAML, "source_name:") {
		t.Fatalf("manual remote backup YAML unexpectedly has source_name:\n%s", manualYAML.YAML)
	}
	issue96AssertFmtIdempotent(t, manualYAML.YAML)

	// The rendered inline-path YAML can be applied back to the same backup.
	updateRec := env.request(http.MethodPut, "/api/v1/backups/"+manual.ID+"/yaml", map[string]any{"yaml": manualYAML.YAML})
	if updateRec.Code != http.StatusOK {
		t.Fatalf("update manual remote backup from YAML status = %d: %s", updateRec.Code, updateRec.Body.String())
	}
	var updated backupResponse
	decodeBody(t, updateRec, &updated)
	if updated.SourceID != "" || len(updated.Sources) != len(manual.Sources) || updated.Sources[0] != manual.Sources[0] {
		t.Fatalf("updated manual remote backup = %+v", updated)
	}

	// Local backups without a bound source keep the historical 422 behavior.
	localManualRec := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "local-manual", "repo_id": repository.ID, "sources": []string{"/local/data"},
	})
	if localManualRec.Code != http.StatusCreated {
		t.Fatalf("create local manual backup status = %d: %s", localManualRec.Code, localManualRec.Body.String())
	}
	var localManual backupResponse
	decodeBody(t, localManualRec, &localManual)
	if rec := env.request(http.MethodGet, "/api/v1/backups/"+localManual.ID+"/yaml", nil); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("render local manual backup status = %d, want 422: %s", rec.Code, rec.Body.String())
	}
}

func TestRemoteBackupRejectedWithoutAgentHub(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("no-hub-repo", "/srv/restic/no-hub", "p")
	agentRec := env.request(http.MethodPost, "/api/v1/agents", map[string]any{"name": "no-hub-agent"})
	if agentRec.Code != http.StatusCreated {
		t.Fatalf("create agent status = %d: %s", agentRec.Code, agentRec.Body.String())
	}
	var agent agentResponse
	decodeBody(t, agentRec, &agent)
	missingPath := filepath.Join(t.TempDir(), "remote-only")
	created := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "no-hub-backup", "repo_id": repository.ID, "agent_id": agent.ID,
		"sources": []string{missingPath},
	})
	if created.Code != http.StatusCreated {
		t.Fatalf("create backup status = %d: %s", created.Code, created.Body.String())
	}
	var backup backupResponse
	decodeBody(t, created, &backup)

	runRec := env.request(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil)
	if runRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("start remote backup without hub status = %d, want 503: %s", runRec.Code, runRec.Body.String())
	}
	runs, err := env.store.ListRunsByBackup(t.Context(), backup.ID)
	if err != nil {
		t.Fatalf("ListRunsByBackup() error = %v", err)
	}
	if len(runs) != 0 {
		t.Fatalf("remote backup without hub created %d run rows", len(runs))
	}
	env.restic.mu.Lock()
	localCalls := len(env.restic.backupCalls)
	env.restic.mu.Unlock()
	if localCalls != 0 {
		t.Fatalf("remote backup without hub fell back to local restic: %d calls", localCalls)
	}
}

func TestBackupYAMLOmitsRedundantAgentNameAndRoundTripsAfterSourceSwitch(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("inherit-yaml-repo", "/srv/restic/inherit-yaml", "p")
	agentARec := env.request(http.MethodPost, "/api/v1/agents", map[string]any{"name": "inherit-agent-a"})
	if agentARec.Code != http.StatusCreated {
		t.Fatalf("create agent A status = %d: %s", agentARec.Code, agentARec.Body.String())
	}
	var agentA agentResponse
	decodeBody(t, agentARec, &agentA)
	agentBRec := env.request(http.MethodPost, "/api/v1/agents", map[string]any{"name": "inherit-agent-b"})
	if agentBRec.Code != http.StatusCreated {
		t.Fatalf("create agent B status = %d: %s", agentBRec.Code, agentBRec.Body.String())
	}
	var agentB agentResponse
	decodeBody(t, agentBRec, &agentB)

	sourceRec := env.request(http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "inherit-src", "paths": []string{"/srv/data"}, "agent_id": agentA.ID,
	})
	if sourceRec.Code != http.StatusCreated {
		t.Fatalf("create source status = %d: %s", sourceRec.Code, sourceRec.Body.String())
	}
	var source sourceResponse
	decodeBody(t, sourceRec, &source)

	backupRec := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "inherit-bk", "repo_id": repository.ID, "source_id": source.ID,
	})
	if backupRec.Code != http.StatusCreated {
		t.Fatalf("create backup status = %d: %s", backupRec.Code, backupRec.Body.String())
	}
	var backup backupResponse
	decodeBody(t, backupRec, &backup)
	if backup.AgentID != agentA.ID {
		t.Fatalf("backup agent_id = %q, want %q", backup.AgentID, agentA.ID)
	}

	// Export omits redundant agent_name because backup.AgentID == source.AgentID.
	renderRec := env.request(http.MethodGet, "/api/v1/backups/"+backup.ID+"/yaml", nil)
	if renderRec.Code != http.StatusOK {
		t.Fatalf("render backup YAML status = %d: %s", renderRec.Code, renderRec.Body.String())
	}
	var rendered yamlDocumentResponse
	decodeBody(t, renderRec, &rendered)
	if strings.Contains(rendered.YAML, "agent_name:") {
		t.Fatalf("rendered YAML should omit redundant agent_name:\n%s", rendered.YAML)
	}

	// Re-importing the exported YAML preserves the inherited agent.
	if delRec := env.request(http.MethodDelete, "/api/v1/backups/"+backup.ID, nil); delRec.Code != http.StatusNoContent {
		t.Fatalf("delete backup status = %d: %s", delRec.Code, delRec.Body.String())
	}
	reimportRec := env.request(http.MethodPost, "/api/v1/backups/yaml", map[string]any{"yaml": rendered.YAML})
	if reimportRec.Code != http.StatusCreated {
		t.Fatalf("reimport backup YAML status = %d: %s", reimportRec.Code, reimportRec.Body.String())
	}
	var reimported backupResponse
	decodeBody(t, reimportRec, &reimported)
	if reimported.AgentID != agentA.ID {
		t.Fatalf("reimported backup agent_id = %q, want %q", reimported.AgentID, agentA.ID)
	}

	// Switching source agent to B and re-importing old YAML inherits B without conflict.
	if patchRec := env.request(http.MethodPut, "/api/v1/sources/"+source.ID, map[string]any{"agent_id": agentB.ID}); patchRec.Code != http.StatusOK {
		t.Fatalf("put source agent status = %d: %s", patchRec.Code, patchRec.Body.String())
	}
	if delRec := env.request(http.MethodDelete, "/api/v1/backups/"+reimported.ID, nil); delRec.Code != http.StatusNoContent {
		t.Fatalf("delete reimported backup status = %d: %s", delRec.Code, delRec.Body.String())
	}
	afterSwitchRec := env.request(http.MethodPost, "/api/v1/backups/yaml", map[string]any{"yaml": rendered.YAML})
	if afterSwitchRec.Code != http.StatusCreated {
		t.Fatalf("reimport after source switch status = %d: %s", afterSwitchRec.Code, afterSwitchRec.Body.String())
	}
	var afterSwitch backupResponse
	decodeBody(t, afterSwitchRec, &afterSwitch)
	if afterSwitch.AgentID != agentB.ID {
		t.Fatalf("backup agent_id after source switch = %q, want %q", afterSwitch.AgentID, agentB.ID)
	}
}

func TestUpdateSourceAgentConflictReturns409ForGitOpsBackup(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := t.Context()
	repo := env.createRepositoryViaStore("src-409-repo", "/srv/restic/src-409", "pw")
	agentARec := env.request(http.MethodPost, "/api/v1/agents", map[string]any{"name": "src-409-a"})
	var agentA agentResponse
	decodeBody(t, agentARec, &agentA)
	agentBRec := env.request(http.MethodPost, "/api/v1/agents", map[string]any{"name": "src-409-b"})
	var agentB agentResponse
	decodeBody(t, agentBRec, &agentB)

	src, err := env.store.CreateSource(ctx, store.CreateSourceParams{
		Name: "src-409-ui", Paths: []string{"/data"}, AgentID: agentA.ID, ManagedBy: store.DefaultManagedBy,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreateBackup(ctx, store.CreateBackupParams{
		Name: "src-409-git-bk", RepoID: repo.ID, SourceID: src.ID, AgentID: agentA.ID,
		Sources: src.Paths, ManagedBy: "git:prod",
	}); err != nil {
		t.Fatal(err)
	}

	rec := env.request(http.MethodPut, "/api/v1/sources/"+src.ID, map[string]any{"agent_id": agentB.ID})
	if rec.Code != http.StatusConflict {
		t.Fatalf("put UI source agent with GitOps backup status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
}
