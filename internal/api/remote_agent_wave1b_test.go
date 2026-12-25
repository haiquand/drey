package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/hooks"
	"github.com/haiquand/drey/internal/store"
)

func TestSourceYAMLAgentNameRoundTripAndValidation(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	env := newAPIHubEnv(t, func(cfg *Config) {
		cfg.DataDir = dataDir
	})
	repoPath := filepath.Join(t.TempDir(), "repo")
	repo := env.createRepositoryViaStore("src-yaml-repo", repoPath, "pw")
	agentA, tokenA := env.createAgentViaAPI("src-yaml-agent-a")
	agentB, tokenB := env.createAgentViaAPI("src-yaml-agent-b")
	revokedAgent, tokenRevoked := env.createAgentViaAPI("src-yaml-revoked")
	if rec := env.request(http.MethodPost, "/api/v1/agents/"+revokedAgent.ID+"/revoke", nil); rec.Code != http.StatusOK {
		t.Fatalf("revoke agent status = %d: %s", rec.Code, rec.Body.String())
	}
	assertNoSecrets := func(text string) {
		t.Helper()
		for _, secret := range []string{tokenA, tokenB, tokenRevoked} {
			if secret != "" && strings.Contains(text, secret) {
				t.Fatalf("response leaked agent token: %s", text)
			}
		}
	}

	// Unknown / revoked agent_name rejected with 400.
	badUnknown := "version: 1\nname: bad-src\npaths: [/remote/docs]\nagent_name: missing-agent\n"
	rec := env.request(http.MethodPost, "/api/v1/sources/yaml", map[string]any{"yaml": badUnknown})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "bad-src") || !strings.Contains(rec.Body.String(), "missing-agent") {
		t.Fatalf("import unknown agent = %d %s", rec.Code, rec.Body.String())
	}
	assertNoSecrets(rec.Body.String())

	badRevoked := "version: 1\nname: rev-src\npaths: [/remote/docs]\nagent_name: src-yaml-revoked\n"
	rec = env.request(http.MethodPost, "/api/v1/sources/yaml", map[string]any{"yaml": badRevoked})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "rev-src") || !strings.Contains(rec.Body.String(), "src-yaml-revoked") {
		t.Fatalf("import revoked agent = %d %s", rec.Code, rec.Body.String())
	}
	assertNoSecrets(rec.Body.String())

	// Remote source YAML skips local DREY_DATA_DIR / repo overlap checks and persists agent_id.
	createYAML := "version: 1\nname: yaml-remote-src\npaths:\n  - " + dataDir + "\n  - " + repoPath + "\nagent_name: src-yaml-agent-a\n"
	rec = env.request(http.MethodPost, "/api/v1/sources/yaml", map[string]any{"yaml": createYAML})
	if rec.Code != http.StatusCreated {
		t.Fatalf("import remote source YAML = %d %s", rec.Code, rec.Body.String())
	}
	var src sourceResponse
	decodeBody(t, rec, &src)
	if src.AgentID != agentA.ID {
		t.Fatalf("source agent_id = %q, want %q", src.AgentID, agentA.ID)
	}
	// GET omits missing_paths for remote sources.
	getRec := env.request(http.MethodGet, "/api/v1/sources/"+src.ID, nil)
	if strings.Contains(getRec.Body.String(), "missing_paths") {
		t.Fatalf("remote source unexpectedly included missing_paths: %s", getRec.Body.String())
	}
	// GET /sources/{id}/yaml emits agent_name and is idempotent.
	yamlRec := env.request(http.MethodGet, "/api/v1/sources/"+src.ID+"/yaml", nil)
	if yamlRec.Code != http.StatusOK {
		t.Fatalf("get source YAML = %d %s", yamlRec.Code, yamlRec.Body.String())
	}
	var rendered yamlDocumentResponse
	decodeBody(t, yamlRec, &rendered)
	if !strings.Contains(rendered.YAML, "agent_name: src-yaml-agent-a") {
		t.Fatalf("rendered source YAML missing agent_name:\n%s", rendered.YAML)
	}
	issue96AssertFmtIdempotent(t, rendered.YAML)

	// Bind a backup (inherits agentA).
	bkRec := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "yaml-bound-bk", "repo_id": repo.ID, "source_id": src.ID,
	})
	if bkRec.Code != http.StatusCreated {
		t.Fatalf("create bound backup = %d %s", bkRec.Code, bkRec.Body.String())
	}
	var bk backupResponse
	decodeBody(t, bkRec, &bk)
	if bk.AgentID != agentA.ID {
		t.Fatalf("backup agent_id = %q, want %q", bk.AgentID, agentA.ID)
	}

	// Updating source YAML A -> B syncs bound backup agent_id atomically.
	switchYAML := "version: 1\nname: yaml-remote-src\npaths:\n  - /remote/safe\nagent_name: src-yaml-agent-b\n"
	rec = env.request(http.MethodPut, "/api/v1/sources/"+src.ID+"/yaml", map[string]any{"yaml": switchYAML})
	if rec.Code != http.StatusOK {
		t.Fatalf("update source YAML A->B = %d %s", rec.Code, rec.Body.String())
	}
	var afterSwitch backupResponse
	decodeBody(t, env.request(http.MethodGet, "/api/v1/backups/"+bk.ID, nil), &afterSwitch)
	if afterSwitch.AgentID != agentB.ID {
		t.Fatalf("bound backup agent_id after A->B = %q, want %q", afterSwitch.AgentID, agentB.ID)
	}

	// Clearing agent_name with overlapping local path fails containment and leaves
	// both source and bound backup untouched.
	badClearYAML := "version: 1\nname: yaml-remote-src\npaths:\n  - " + dataDir + "\n"
	if rec := env.request(http.MethodPut, "/api/v1/sources/"+src.ID+"/yaml", map[string]any{"yaml": badClearYAML}); rec.Code != http.StatusBadRequest {
		t.Fatalf("clear to overlapping local path = %d %s, want 400", rec.Code, rec.Body.String())
	}
	var unchangedSrc sourceResponse
	decodeBody(t, env.request(http.MethodGet, "/api/v1/sources/"+src.ID, nil), &unchangedSrc)
	var unchangedBk backupResponse
	decodeBody(t, env.request(http.MethodGet, "/api/v1/backups/"+bk.ID, nil), &unchangedBk)
	if unchangedSrc.AgentID != agentB.ID || unchangedBk.AgentID != agentB.ID {
		t.Fatalf("after 400 clear failure: src.agent_id=%q bk.agent_id=%q, want both %q", unchangedSrc.AgentID, unchangedBk.AgentID, agentB.ID)
	}

	// Clearing agent_name with safe path clears source and bound backup agent_id.
	clearYAML := "version: 1\nname: yaml-remote-src\npaths:\n  - /local/safe\n"
	rec = env.request(http.MethodPut, "/api/v1/sources/"+src.ID+"/yaml", map[string]any{"yaml": clearYAML})
	if rec.Code != http.StatusOK {
		t.Fatalf("clear source YAML = %d %s", rec.Code, rec.Body.String())
	}
	var clearedSrc sourceResponse
	decodeBody(t, rec, &clearedSrc)
	var afterClear backupResponse
	decodeBody(t, env.request(http.MethodGet, "/api/v1/backups/"+bk.ID, nil), &afterClear)
	if clearedSrc.AgentID != "" || afterClear.AgentID != "" {
		t.Fatalf("after clear: src=%q bk=%q, want empty", clearedSrc.AgentID, afterClear.AgentID)
	}
}

func TestBundleYAMLSourceAgentNamePlanApplyLayered(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	env := newAPIHubEnv(t, func(cfg *Config) {
		cfg.DataDir = dataDir
	})
	repo := env.createRepositoryViaStore("bundle-layer-repo", filepath.Join(t.TempDir(), "repo"), "pw")
	agentA, _ := env.createAgentViaAPI("bundle-agent-a")
	_, _ = env.createAgentViaAPI("bundle-agent-b")
	revoked, _ := env.createAgentViaAPI("bundle-agent-revoked")
	if rec := env.request(http.MethodPost, "/api/v1/agents/"+revoked.ID+"/revoke", nil); rec.Code != http.StatusOK {
		t.Fatalf("revoke agent status = %d: %s", rec.Code, rec.Body.String())
	}

	// Source + backup declared in same bundle with conflicting agent_name -> 400 on Format, Plan & Apply.
	conflictSecret := "format-conflict-secret-259"
	conflictBundle := "version: 1\nrepositories:\n  - name: " + repo.Name + "\n    type: local\n    location: " + repo.Location + "\n    password: " + conflictSecret + "\nsources:\n  - name: b-src\n    agent_name: bundle-agent-a\n    paths: [" + dataDir + "]\nbackups:\n  - name: b-bk\n    repo_name: " + repo.Name + "\n    source_name: b-src\n    agent_name: bundle-agent-b\n"
	if rec := env.request(http.MethodPost, "/api/v1/yaml/format", map[string]any{"yaml": conflictBundle}); rec.Code != http.StatusBadRequest {
		t.Fatalf("format conflict = %d %s, want 400", rec.Code, rec.Body.String())
	} else {
		body := rec.Body.String()
		for _, want := range []string{"conflicts", "b-bk", "b-src", "bundle-agent-a", "bundle-agent-b"} {
			if !strings.Contains(body, want) {
				t.Fatalf("format conflict body = %q, want substring %q", body, want)
			}
		}
		if strings.Contains(body, conflictSecret) {
			t.Fatalf("format conflict body leaked secret")
		}
	}
	if rec := env.request(http.MethodPost, "/api/v1/yaml/plan", map[string]any{"yaml": conflictBundle}); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "conflicts") {
		t.Fatalf("plan conflict = %d %s, want 400 conflict", rec.Code, rec.Body.String())
	}
	if rec := env.request(http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": conflictBundle}); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "conflicts") {
		t.Fatalf("apply conflict = %d %s, want 400 conflict", rec.Code, rec.Body.String())
	}
	if _, err := env.store.GetSourceByName(t.Context(), "b-src"); err == nil {
		t.Fatal("apply conflict left partial source")
	}

	// Matching and single-side agent_name bundles still format cleanly.
	for _, tc := range []struct {
		name string
		yaml string
	}{
		{
			name: "matching",
			yaml: "version: 1\nrepositories:\n  - name: " + repo.Name + "\n    type: local\n    location: " + repo.Location + "\nsources:\n  - name: ok-src\n    agent_name: bundle-agent-a\n    paths: [" + dataDir + "]\nbackups:\n  - name: ok-bk\n    repo_name: " + repo.Name + "\n    source_name: ok-src\n    agent_name: bundle-agent-a\n",
		},
		{
			name: "source-only",
			yaml: "version: 1\nrepositories:\n  - name: " + repo.Name + "\n    type: local\n    location: " + repo.Location + "\nsources:\n  - name: ok-src\n    agent_name: bundle-agent-a\n    paths: [" + dataDir + "]\nbackups:\n  - name: ok-bk\n    repo_name: " + repo.Name + "\n    source_name: ok-src\n",
		},
		{
			name: "backup-only",
			yaml: "version: 1\nrepositories:\n  - name: " + repo.Name + "\n    type: local\n    location: " + repo.Location + "\nsources:\n  - name: ok-src\n    paths: [" + dataDir + "]\nbackups:\n  - name: ok-bk\n    repo_name: " + repo.Name + "\n    source_name: ok-src\n    agent_name: bundle-agent-b\n",
		},
	} {
		if rec := env.request(http.MethodPost, "/api/v1/yaml/format", map[string]any{"yaml": tc.yaml}); rec.Code != http.StatusOK {
			t.Fatalf("format %s = %d %s, want 200", tc.name, rec.Code, rec.Body.String())
		}
	}

	// Revoked agent on sources[] -> 400 on Plan & Apply.
	revokedBundle := "version: 1\nsources:\n  - name: r-src\n    agent_name: bundle-agent-revoked\n    paths: [/remote/r]\n"
	if rec := env.request(http.MethodPost, "/api/v1/yaml/plan", map[string]any{"yaml": revokedBundle}); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "revoked") {
		t.Fatalf("plan revoked = %d %s, want 400 revoked", rec.Code, rec.Body.String())
	}

	// Valid remote bundle (offline agent, ungranted repo) -> Plan warns (non-blocking), Apply succeeds!
	validBundle := "version: 1\nsources:\n  - name: b-src\n    agent_name: bundle-agent-a\n    paths: [" + dataDir + "]\nbackups:\n  - name: b-bk\n    repo_name: " + repo.Name + "\n    source_name: b-src\n"
	planRec := env.request(http.MethodPost, "/api/v1/yaml/plan", map[string]any{"yaml": validBundle})
	if planRec.Code != http.StatusOK {
		t.Fatalf("plan valid = %d %s", planRec.Code, planRec.Body.String())
	}
	var plan yamlPlanResponse
	decodeBody(t, planRec, &plan)
	if plan.RequiresConfirmation {
		t.Fatalf("plan unexpectedly requires confirmation: %+v", plan)
	}
	if len(plan.Warnings) != 1 || plan.Warnings[0].Kind != "agent_repo_grant_missing" || plan.Warnings[0].RequiresConfirmation {
		t.Fatalf("plan warnings = %+v, want single non-blocking agent_repo_grant_missing", plan.Warnings)
	}

	applyRec := env.request(http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": validBundle})
	if applyRec.Code != http.StatusOK {
		t.Fatalf("apply valid = %d %s", applyRec.Code, applyRec.Body.String())
	}
	var applied yamlApplyResponse
	decodeBody(t, applyRec, &applied)
	if len(applied.Created) != 2 || len(applied.Warnings) != 1 || applied.Warnings[0].Kind != "agent_repo_grant_missing" {
		t.Fatalf("apply response = %+v", applied)
	}
	storedSrc, err := env.store.GetSourceByName(t.Context(), "b-src")
	if err != nil {
		t.Fatal(err)
	}
	storedBk, err := env.store.GetBackupByName(t.Context(), "b-bk")
	if err != nil {
		t.Fatal(err)
	}
	if storedSrc.AgentID != agentA.ID || storedBk.AgentID != agentA.ID {
		t.Fatalf("stored src.AgentID=%q bk.AgentID=%q, want both %q", storedSrc.AgentID, storedBk.AgentID, agentA.ID)
	}

	// Remote inline backup with invalid relative path or bad exclude must fail
	// BOTH Plan and Apply with 400 BEFORE any Stage 1 writes (zero partial repo/source).
	badInlineRepoPath := filepath.Join(t.TempDir(), "inline-atomic-repo")
	badInlineBundle := "version: 1\n" +
		"repositories:\n  - name: inline-atomic-repo\n    type: local\n    location: " + badInlineRepoPath + "\n    password: pw\n" +
		"sources:\n  - name: inline-atomic-src\n    paths: [/tmp/safe-inline]\n" +
		"backups:\n  - name: inline-bad-path\n    repo_name: " + repo.Name + "\n    agent_name: bundle-agent-a\n    paths: [relative]\n"
	if rec := env.request(http.MethodPost, "/api/v1/yaml/plan", map[string]any{"yaml": badInlineBundle}); rec.Code != http.StatusBadRequest {
		t.Fatalf("plan remote inline relative path = %d %s, want 400", rec.Code, rec.Body.String())
	}
	if rec := env.request(http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": badInlineBundle}); rec.Code != http.StatusBadRequest {
		t.Fatalf("apply remote inline relative path = %d %s, want 400", rec.Code, rec.Body.String())
	}
	if _, err := env.store.GetRepositoryByName(t.Context(), "inline-atomic-repo"); err == nil {
		t.Fatal("apply remote inline relative path left partial repository")
	}
	if _, err := env.store.GetSourceByName(t.Context(), "inline-atomic-src"); err == nil {
		t.Fatal("apply remote inline relative path left partial source")
	}

	badExcludeBundle := "version: 1\n" +
		"sources:\n  - name: inline-excl-src\n    paths: [/tmp/safe-excl]\n" +
		"backups:\n  - name: inline-bad-excl\n    repo_name: " + repo.Name + "\n    agent_name: bundle-agent-a\n    paths: [/remote/ok]\n    excludes: ['../bad']\n"
	if rec := env.request(http.MethodPost, "/api/v1/yaml/plan", map[string]any{"yaml": badExcludeBundle}); rec.Code != http.StatusBadRequest {
		t.Fatalf("plan remote inline bad exclude = %d %s, want 400", rec.Code, rec.Body.String())
	}
	if rec := env.request(http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": badExcludeBundle}); rec.Code != http.StatusBadRequest {
		t.Fatalf("apply remote inline bad exclude = %d %s, want 400", rec.Code, rec.Body.String())
	}
	if _, err := env.store.GetSourceByName(t.Context(), "inline-excl-src"); err == nil {
		t.Fatal("apply remote inline bad exclude left partial source")
	}

	// Backup inheriting from a stored source whose agent_id points to a revoked
	// agent must fail Plan, Apply, and single-entity backup YAML with 400 and zero partial writes.
	storedRevAgent, storedRevToken := env.createAgentViaAPI("stored-src-revoked-agent")
	if _, err := env.store.CreateSource(t.Context(), store.CreateSourceParams{
		Name: "stored-src-revoked", Paths: []string{"/remote/rev"}, AgentID: storedRevAgent.ID,
	}); err != nil {
		t.Fatal(err)
	}
	if rec := env.request(http.MethodPost, "/api/v1/agents/"+storedRevAgent.ID+"/revoke", nil); rec.Code != http.StatusOK {
		t.Fatalf("revoke stored source agent = %d %s", rec.Code, rec.Body.String())
	}
	inheritRevBundle := "version: 1\n" +
		"sources:\n  - name: rev-atomic-src\n    paths: [/tmp/safe-rev]\n" +
		"backups:\n  - name: rev-inherited-bk\n    repo_name: " + repo.Name + "\n    source_name: stored-src-revoked\n"
	planRev := env.request(http.MethodPost, "/api/v1/yaml/plan", map[string]any{"yaml": inheritRevBundle})
	if planRev.Code != http.StatusBadRequest || !strings.Contains(planRev.Body.String(), "revoked") || !strings.Contains(planRev.Body.String(), "stored-src-revoked-agent") {
		t.Fatalf("plan inherited revoked source = %d %s, want 400 revoked", planRev.Code, planRev.Body.String())
	}
	if strings.Contains(planRev.Body.String(), storedRevToken) {
		t.Fatal("plan inherited revoked source leaked agent token")
	}
	applyRev := env.request(http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": inheritRevBundle})
	if applyRev.Code != http.StatusBadRequest || !strings.Contains(applyRev.Body.String(), "revoked") {
		t.Fatalf("apply inherited revoked source = %d %s, want 400 revoked", applyRev.Code, applyRev.Body.String())
	}
	if _, err := env.store.GetSourceByName(t.Context(), "rev-atomic-src"); err == nil {
		t.Fatal("apply inherited revoked source left partial source")
	}
	singleRev := "version: 1\nname: rev-single-bk\nrepo_name: " + repo.Name + "\nsource_name: stored-src-revoked\n"
	singleRevRec := env.request(http.MethodPost, "/api/v1/backups/yaml", map[string]any{"yaml": singleRev})
	if singleRevRec.Code != http.StatusBadRequest || !strings.Contains(singleRevRec.Body.String(), "revoked") {
		t.Fatalf("single backup YAML inherited revoked source = %d %s, want 400 revoked", singleRevRec.Code, singleRevRec.Body.String())
	}
}

func TestRuntimePreflightFailurePersistsRunIssueAndNotifies(t *testing.T) {
	t.Parallel()
	var (
		mu       sync.Mutex
		payloads []string
	)
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		payloads = append(payloads, string(body))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer webhook.Close()

	env := newAPIHubEnv(t, func(cfg *Config) {
		cfg.HookAllowedHosts = hooks.AllowedHostsLoopback
	})
	if rec := env.request(http.MethodPut, "/api/v1/settings/notifications", map[string]any{
		"enabled": true,
		"url":     webhook.URL,
		"events":  []string{"on_error"},
	}); rec.Code != http.StatusOK {
		t.Fatalf("configure notifications = %d %s", rec.Code, rec.Body.String())
	}

	repo := env.createRepositoryViaStore("preflight-repo", "/srv/restic/preflight", "super-secret-pw")
	offlineAgent, offlineToken := env.createAgentViaAPI("preflight-offline-agent")
	if rec := env.request(http.MethodPut, "/api/v1/agents/"+offlineAgent.ID+"/grants/"+repo.ID, map[string]any{}); rec.Code != http.StatusOK {
		t.Fatalf("grant offline agent = %d %s", rec.Code, rec.Body.String())
	}
	src := env.request(http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "preflight-src", "paths": []string{"/remote/data"}, "agent_id": offlineAgent.ID,
	})
	var srcResp sourceResponse
	decodeBody(t, src, &srcResp)
	bkRec := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "preflight-offline-bk", "repo_id": repo.ID, "source_id": srcResp.ID,
	})
	var offlineBk backupResponse
	decodeBody(t, bkRec, &offlineBk)

	// Offline agent -> manual trigger fails fast (409), persists failed run, surfaces in /state recent_issues, sends webhook.
	rec := env.request(http.MethodPost, "/api/v1/backups/"+offlineBk.ID+"/backup", nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("offline manual trigger = %d %s, want 409", rec.Code, rec.Body.String())
	}
	runs, err := env.store.ListRunsByBackup(t.Context(), offlineBk.ID)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs = %+v err=%v, want 1", runs, err)
	}
	if runs[0].Status != store.RunStatusFailed || !strings.Contains(runs[0].ErrorMsg, "offline") || !strings.Contains(runs[0].ErrorMsg, "preflight-offline-agent") {
		t.Fatalf("offline run = %+v", runs[0])
	}
	if strings.Contains(runs[0].ErrorMsg, offlineToken) || strings.Contains(runs[0].ErrorMsg, "super-secret-pw") {
		t.Fatalf("offline run error leaked secret: %s", runs[0].ErrorMsg)
	}

	// Revoked agent via direct StartBackup (scheduler Cron trigger path).
	revokedAgent, revokedToken := env.createAgentViaAPI("preflight-revoked-agent")
	if rec := env.request(http.MethodPost, "/api/v1/agents/"+revokedAgent.ID+"/revoke", nil); rec.Code != http.StatusOK {
		t.Fatalf("revoke agent = %d %s", rec.Code, rec.Body.String())
	}
	revBkRec := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "preflight-revoked-bk", "repo_id": repo.ID, "agent_id": revokedAgent.ID, "sources": []string{"/remote/data"},
	})
	var revBk backupResponse
	decodeBody(t, revBkRec, &revBk)
	if _, err := env.server.StartBackup(t.Context(), revBk.ID); err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("StartBackup(revoked) err = %v, want revoked error", err)
	}
	revRuns, _ := env.store.ListRunsByBackup(t.Context(), revBk.ID)
	if len(revRuns) != 1 || revRuns[0].Status != store.RunStatusFailed || strings.Contains(revRuns[0].ErrorMsg, revokedToken) {
		t.Fatalf("revoked run = %+v", revRuns)
	}

	// Verify /api/v1/state recent_issues exposes both preflight failures.
	stateRec := env.request(http.MethodGet, "/api/v1/state", nil)
	if stateRec.Code != http.StatusOK {
		t.Fatalf("GET /state = %d %s", stateRec.Code, stateRec.Body.String())
	}
	var state stateResponse
	decodeBody(t, stateRec, &state)
	foundOffline, foundRevoked := false, false
	for _, issue := range state.RecentIssues {
		if issue.Name == "preflight-offline-bk" && issue.Status == "failed" && strings.Contains(issue.Message, "offline") {
			foundOffline = true
		}
		if issue.Name == "preflight-revoked-bk" && issue.Status == "failed" && strings.Contains(issue.Message, "revoked") {
			foundRevoked = true
		}
	}
	if !foundOffline || !foundRevoked {
		t.Fatalf("recent_issues missing preflight failures: %+v", state.RecentIssues)
	}

	// Wait for async global notification webhooks.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(payloads)
		mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	mu.Lock()
	gotPayloads := append([]string(nil), payloads...)
	mu.Unlock()
	if len(gotPayloads) < 2 {
		t.Fatalf("received %d global failure webhooks, want >= 2: %v", len(gotPayloads), gotPayloads)
	}
	joined := strings.Join(gotPayloads, "\n")
	if !strings.Contains(joined, "preflight-offline-bk") || !strings.Contains(joined, "preflight-revoked-bk") || !strings.Contains(joined, `"event":"backup.failed"`) {
		t.Fatalf("unexpected webhook payloads:\n%s", joined)
	}
	if strings.Contains(joined, offlineToken) || strings.Contains(joined, revokedToken) || strings.Contains(joined, "super-secret-pw") {
		t.Fatalf("webhook payload leaked secret:\n%s", joined)
	}
}
