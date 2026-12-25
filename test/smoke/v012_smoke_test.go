//go:build smoke

package smoke

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func parseJSONLogLines(t *testing.T, raw string) []map[string]any {
	t.Helper()
	var entries []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("expected JSON log line, got parse error %v for line: %q", err, line)
		}
		entries = append(entries, entry)
	}
	return entries
}

func assertStatusOneOf(t *testing.T, res *httpResult, wants ...int) {
	t.Helper()
	for _, want := range wants {
		if res.Status == want {
			return
		}
	}
	t.Fatalf("%s %s status = %d, want one of %v\nbody: %s",
		res.Method, res.Path, res.Status, wants, truncateBody(res.Body))
}

func TestV012APISubtractionSmoke(t *testing.T) {
	resticBin := requireRestic(t)
	server := startDreyServer(t, resticBin)

	// Retired Job CRUD / YAML write endpoints and duplicate backup PUT alias
	// must return 404 or 405.
	retired := []struct {
		method  string
		path    string
		payload any
	}{
		{http.MethodPost, "/api/v1/jobs", map[string]any{"name": "retired-job"}},
		{http.MethodPut, "/api/v1/jobs/retired-id", map[string]any{"name": "retired-job"}},
		{http.MethodDelete, "/api/v1/jobs/retired-id", nil},
		{http.MethodPost, "/api/v1/jobs/import-yaml", map[string]any{"yaml": "name: retired\n"}},
		{http.MethodPut, "/api/v1/jobs/retired-id/yaml", map[string]any{"yaml": "name: retired\n"}},
		{http.MethodPost, "/api/v1/jobs/format-yaml", map[string]any{"yaml": "name: retired\n"}},
		{http.MethodPut, "/api/v1/backups/retired-id", map[string]any{"name": "retired-backup"}},
	}
	for _, tc := range retired {
		res := server.api(t, tc.method, tc.path, tc.payload)
		assertStatusOneOf(t, res, http.StatusNotFound, http.StatusMethodNotAllowed)
	}

	// Retained endpoints remain usable: apply a minimal approval job via YAML,
	// list/inspect it, trigger a run, and reject it.
	jobYAML := `version: 1
name: v012-retained-job
steps:
  - id: gate
    uses: approval
    with:
      timeout: 1h
      message: Approve v012 smoke job
`
	applyRes := server.api(t, http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": jobYAML})
	requireStatus(t, applyRes, http.StatusOK)

	listRes := server.api(t, http.MethodGet, "/api/v1/jobs", nil)
	requireStatus(t, listRes, http.StatusOK)
	var listBody struct {
		Jobs []job `json:"jobs"`
	}
	listRes.decode(t, &listBody)
	var createdJob job
	for _, item := range listBody.Jobs {
		if item.Name == "v012-retained-job" {
			createdJob = item
			break
		}
	}
	if createdJob.ID == "" {
		t.Fatalf("applied job missing from GET /api/v1/jobs: %+v", listBody.Jobs)
	}

	getRes := server.api(t, http.MethodGet, "/api/v1/jobs/"+createdJob.ID, nil)
	requireStatus(t, getRes, http.StatusOK)

	runRes := server.api(t, http.MethodPost, "/api/v1/jobs/"+createdJob.ID+"/run", nil)
	requireStatus(t, runRes, http.StatusAccepted)
	var trigger jobRunTrigger
	runRes.decode(t, &trigger)
	if trigger.JobRunID == "" {
		t.Fatalf("POST /api/v1/jobs/%s/run returned empty job_run_id", createdJob.ID)
	}

	runsRes := server.api(t, http.MethodGet, "/api/v1/job-runs?job_id="+createdJob.ID, nil)
	requireStatus(t, runsRes, http.StatusOK)
	jobRunRes := server.api(t, http.MethodGet, "/api/v1/job-runs/"+trigger.JobRunID, nil)
	requireStatus(t, jobRunRes, http.StatusOK)

	// Clean up the pending run so teardown finishes promptly.
	_ = server.api(t, http.MethodPost, "/api/v1/job-runs/"+trigger.JobRunID+"/cancel", nil)
}

func TestV012GitOpsOnlyModeSmoke(t *testing.T) {
	resticBin := requireRestic(t)
	server := startDreyServerWithEnv(t, resticBin, "DREY_GITOPS_ONLY=true")

	// /api/v1/state exposes gitops_only=true.
	stateRes := server.api(t, http.MethodGet, "/api/v1/state", nil)
	requireStatus(t, stateRes, http.StatusOK)
	var state struct {
		GitOpsOnly bool `json:"gitops_only"`
	}
	stateRes.decode(t, &state)
	if !state.GitOpsOnly {
		t.Fatalf("GET /api/v1/state gitops_only = false, want true")
	}

	// Direct writes to declarative resources return 403 + gitops_only_mode.
	blocked := []struct {
		name    string
		method  string
		path    string
		payload any
	}{
		{
			name:   "create repository",
			method: http.MethodPost,
			path:   "/api/v1/repos",
			payload: map[string]any{
				"name":     "blocked-repo",
				"type":     "local",
				"origin":   "init",
				"location": filepath.Join(t.TempDir(), "repo"),
				"password": smokeRepoPassword,
			},
		},
		{
			name:   "create source",
			method: http.MethodPost,
			path:   "/api/v1/sources",
			payload: map[string]any{
				"name":  "blocked-source",
				"paths": []string{"/data"},
			},
		},
		{
			name:   "create backup",
			method: http.MethodPost,
			path:   "/api/v1/backups",
			payload: map[string]any{
				"name":      "blocked-backup",
				"repo_id":   "nonexistent-repo",
				"source_id": "nonexistent-source",
			},
		},
		{
			name:   "yaml apply declarative source",
			method: http.MethodPost,
			path:   "/api/v1/yaml/apply",
			payload: map[string]any{
				"yaml": "version: 1\nsources:\n  - name: blocked-yaml-source\n    paths:\n      - /data\n",
			},
		},
		{
			name:   "yaml apply declarative job",
			method: http.MethodPost,
			path:   "/api/v1/yaml/apply",
			payload: map[string]any{
				"yaml": "version: 1\nname: blocked-yaml-job\nsteps:\n  - id: gate\n    uses: approval\n    with:\n      timeout: 1h\n",
			},
		},
	}
	for _, tc := range blocked {
		t.Run(tc.name, func(t *testing.T) {
			res := server.api(t, tc.method, tc.path, tc.payload)
			requireStatus(t, res, http.StatusForbidden)
			requireBodyContains(t, res, "gitops_only_mode")
		})
	}

	// Read-only GETs and operational endpoints remain allowed.
	for _, path := range []string{
		"/api/v1/repos",
		"/api/v1/sources",
		"/api/v1/backups",
		"/api/v1/jobs",
		"/api/v1/agents",
		"/api/v1/syncs",
	} {
		requireStatus(t, server.api(t, http.MethodGet, path, nil), http.StatusOK)
	}
	requireStatus(t, server.api(t, http.MethodPost, "/api/v1/backups/pause-all", nil), http.StatusOK)
	requireStatus(t, server.api(t, http.MethodPost, "/api/v1/backups/resume-all", nil), http.StatusOK)
	agentRes := server.api(t, http.MethodPost, "/api/v1/agents", map[string]any{"name": "gitops-only-agent"})
	requireStatus(t, agentRes, http.StatusCreated)
}

func TestV012LoggingGovernanceSmoke(t *testing.T) {
	resticBin := requireRestic(t)

	t.Run("default info suppresses normal http and healthz spam", func(t *testing.T) {
		server := startDreyServerWithEnv(t, resticBin, "DREY_LOG_LEVEL=info", "DREY_LOG_FORMAT=json")
		requireStatus(t, server.request(t, http.MethodGet, "/healthz", nil, false), http.StatusOK)
		requireStatus(t, server.api(t, http.MethodGet, "/api/v1/state", nil), http.StatusOK)
		requireStatus(t, server.api(t, http.MethodGet, "/api/v1/repos", nil), http.StatusOK)
		requireStatus(t, server.api(t, http.MethodGet, "/api/v1/jobs", nil), http.StatusOK)

		entries := parseJSONLogLines(t, server.logs.String())
		for _, entry := range entries {
			if entry["msg"] == "http request" {
				t.Fatalf("INFO level emitted http request access log: %+v", entry)
			}
		}
		if strings.Contains(server.logs.String(), smokeMasterKey) || strings.Contains(server.logs.String(), smokeOwnerPassword) {
			t.Fatal("server logs leaked secret material")
		}
	})

	t.Run("debug logs api requests without healthz", func(t *testing.T) {
		server := startDreyServerWithEnv(t, resticBin, "DREY_LOG_LEVEL=debug", "DREY_LOG_FORMAT=json")
		requireStatus(t, server.request(t, http.MethodGet, "/healthz", nil, false), http.StatusOK)
		requireStatus(t, server.api(t, http.MethodGet, "/api/v1/state", nil), http.StatusOK)

		entries := parseJSONLogLines(t, server.logs.String())
		sawStateDebug := false
		for _, entry := range entries {
			if entry["msg"] != "http request" {
				continue
			}
			if entry["path"] == "/healthz" {
				t.Fatalf("DEBUG level emitted /healthz access log: %+v", entry)
			}
			if entry["path"] == "/api/v1/state" && entry["level"] == "DEBUG" {
				sawStateDebug = true
			}
		}
		if !sawStateDebug {
			t.Fatalf("DEBUG level did not emit /api/v1/state access log; logs:\n%s", server.logs.String())
		}
		if strings.Contains(server.logs.String(), smokeMasterKey) || strings.Contains(server.logs.String(), smokeOwnerPassword) {
			t.Fatal("DEBUG logs leaked secret material")
		}
	})

	t.Run("verb alias enables TRACE healthz logs", func(t *testing.T) {
		server := startDreyServerWithEnv(t, resticBin, "DREY_LOG_LEVEL=verb", "DREY_LOG_FORMAT=json")
		requireStatus(t, server.request(t, http.MethodGet, "/healthz", nil, false), http.StatusOK)

		entries := parseJSONLogLines(t, server.logs.String())
		sawHealthzTrace := false
		for _, entry := range entries {
			if entry["msg"] == "http request" && entry["path"] == "/healthz" && entry["level"] == "TRACE" {
				sawHealthzTrace = true
				break
			}
		}
		if !sawHealthzTrace {
			t.Fatalf("verb/trace level did not emit TRACE /healthz access log; logs:\n%s", server.logs.String())
		}
	})
}

func TestV012DefaultSourceDirAndRemotePathSmoke(t *testing.T) {
	resticBin := requireRestic(t)

	t.Run("default_source_dir inside browse root", func(t *testing.T) {
		root := t.TempDir()
		defaultDir := filepath.Join(root, "sources")
		if err := os.MkdirAll(filepath.Join(defaultDir, "photos"), 0o750); err != nil {
			t.Fatalf("mkdir default source dir: %v", err)
		}
		server := startDreyServerWithEnv(t, resticBin,
			"DREY_BROWSE_ROOTS="+root,
			"DREY_DEFAULT_SOURCE_DIR="+defaultDir,
		)

		stateRes := server.api(t, http.MethodGet, "/api/v1/state", nil)
		requireStatus(t, stateRes, http.StatusOK)
		var state struct {
			DefaultSourceDir string `json:"default_source_dir"`
			GitOpsOnly       bool   `json:"gitops_only"`
		}
		stateRes.decode(t, &state)
		if state.DefaultSourceDir != defaultDir {
			t.Fatalf("state.default_source_dir = %q, want %q", state.DefaultSourceDir, defaultDir)
		}
		if state.GitOpsOnly {
			t.Fatalf("state.gitops_only = true, want false")
		}

		treeRes := server.api(t, http.MethodGet, "/api/v1/fs/tree", nil)
		requireStatus(t, treeRes, http.StatusOK)
		var tree struct {
			Path    string `json:"path"`
			Entries []struct {
				Name string `json:"name"`
			} `json:"entries"`
		}
		treeRes.decode(t, &tree)
		if tree.Path != defaultDir {
			t.Fatalf("GET /api/v1/fs/tree path = %q, want %q", tree.Path, defaultDir)
		}
		if len(tree.Entries) != 1 || tree.Entries[0].Name != "photos" {
			t.Fatalf("GET /api/v1/fs/tree entries = %+v, want [photos]", tree.Entries)
		}

		// Remote source paths (including /data and even server.dataDir) must not
		// be rejected by local conflict checks or report local missing_paths.
		agent, _ := createSmokeAgent(t, server, "v012-remote-path-agent")
		remoteRes := server.api(t, http.MethodPost, "/api/v1/sources", map[string]any{
			"name":     "v012-remote-data",
			"agent_id": agent.ID,
			"paths":    []string{"/data", server.dataDir},
		})
		requireStatus(t, remoteRes, http.StatusCreated)
		var remoteSrc source
		remoteRes.decode(t, &remoteSrc)

		detailRes := server.api(t, http.MethodGet, "/api/v1/sources/"+remoteSrc.ID, nil)
		requireStatus(t, detailRes, http.StatusOK)
		var detail struct {
			AgentID      string   `json:"agent_id"`
			MissingPaths []string `json:"missing_paths"`
		}
		detailRes.decode(t, &detail)
		if detail.AgentID != agent.ID {
			t.Fatalf("remote source agent_id = %q, want %q", detail.AgentID, agent.ID)
		}
		if len(detail.MissingPaths) != 0 {
			t.Fatalf("remote source missing_paths = %v, want empty", detail.MissingPaths)
		}

		// Local source overlapping DREY_DATA_DIR is still rejected.
		localConflict := server.api(t, http.MethodPost, "/api/v1/sources", map[string]any{
			"name":  "v012-local-conflict",
			"paths": []string{server.dataDir},
		})
		requireStatus(t, localConflict, http.StatusBadRequest)
	})

	t.Run("default_source_dir outside browse root falls back safely", func(t *testing.T) {
		root := t.TempDir()
		outside := t.TempDir()
		server := startDreyServerWithEnv(t, resticBin,
			"DREY_BROWSE_ROOTS="+root,
			"DREY_DEFAULT_SOURCE_DIR="+outside,
		)
		treeRes := server.api(t, http.MethodGet, "/api/v1/fs/tree", nil)
		requireStatus(t, treeRes, http.StatusOK)
		var tree struct {
			Path string `json:"path"`
		}
		treeRes.decode(t, &tree)
		if tree.Path != root {
			t.Fatalf("GET /api/v1/fs/tree fallback path = %q, want %q", tree.Path, root)
		}
	})
}
