//go:build smoke

package smoke

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestV014CopyChunkerCopyContinueOnAndSkipIfUnchangedSmoke(t *testing.T) {
	resticBin := requireRestic(t)
	server := startDreyServer(t, resticBin)

	// 1. Create primary repo and back up a small directory.
	srcDataDir := filepath.Join(server.browseRoot, "v014-data")
	if err := os.MkdirAll(srcDataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDataDir, "hello.txt"), []byte("hello v014\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	srcRepoDir := filepath.Join(t.TempDir(), "primary-repo")
	dstRepoDir := filepath.Join(t.TempDir(), "cold-repo")
	const (
		srcPass = "v014-smoke-src-pw"
		dstPass = "v014-smoke-dst-pw"
	)

	primaryRes := server.api(t, http.MethodPost, "/api/v1/repos", map[string]any{
		"name":     "primary",
		"type":     "local",
		"location": srcRepoDir,
		"origin":   "init",
		"password": srcPass,
	})
	requireStatus(t, primaryRes, http.StatusCreated)
	var primaryRepo repository
	primaryRes.decode(t, &primaryRepo)

	// 2. Init cold repo reusing primary's chunker params via copy_chunker_params_from.
	coldRes := server.api(t, http.MethodPost, "/api/v1/repos", map[string]any{
		"name":                     "cold",
		"type":                     "local",
		"location":                 dstRepoDir,
		"origin":                   "init",
		"password":                 dstPass,
		"copy_chunker_params_from": "primary",
	})
	requireStatus(t, coldRes, http.StatusCreated)
	var coldRepo repository
	coldRes.decode(t, &coldRepo)

	// 3. Create backup + run real restic backup (creates 1 snapshot).
	bakRes := server.api(t, http.MethodPost, "/api/v1/backups", map[string]any{
		"name":    "v014-bak",
		"repo_id": primaryRepo.ID,
		"sources": []string{srcDataDir},
		"tags":    []string{"v014"},
	})
	requireStatus(t, bakRes, http.StatusCreated)
	var bak backup
	bakRes.decode(t, &bak)

	start1 := server.api(t, http.MethodPost, "/api/v1/backups/"+bak.ID+"/backup", nil)
	requireStatus(t, start1, http.StatusAccepted)
	var r1 run
	start1.decode(t, &r1)
	finished1 := waitForRunTerminal(t, server, r1.ID)
	if finished1.Status != "completed" || finished1.SnapshotID == "" {
		t.Fatalf("backup 1 = %+v, want completed with snapshot", finished1)
	}

	// 4. Copy snapshot via POST /api/v1/repos/{coldID}/copy and verify via real restic CLI.
	copyRes := server.api(t, http.MethodPost, "/api/v1/repos/"+coldRepo.ID+"/copy", map[string]any{
		"from_repo": "primary",
	})
	requireStatus(t, copyRes, http.StatusOK)
	var copyBody struct {
		ID              string   `json:"id"`
		Operation       string   `json:"operation"`
		Status          string   `json:"status"`
		CopiedSnapshots int      `json:"copied_snapshots"`
		SnapshotIDs     []string `json:"snapshot_ids"`
	}
	copyRes.decode(t, &copyBody)
	if copyBody.Operation != "copy" || copyBody.Status != "completed" || copyBody.CopiedSnapshots != 1 || len(copyBody.SnapshotIDs) != 1 {
		t.Fatalf("copy response = %+v, want completed with 1 copied snapshot", copyBody)
	}
	if strings.Contains(string(copyRes.Body), srcPass) || strings.Contains(string(copyRes.Body), dstPass) {
		t.Fatalf("copy response leaked passwords: %s", copyRes.Body)
	}

	// Cross-check destination repository with real restic CLI.
	cliOut, cliErr := runResticCLI(t, resticBin, dstRepoDir, []string{"RESTIC_PASSWORD=" + dstPass}, "--no-cache", "snapshots", "--json")
	if cliErr != nil {
		t.Fatalf("restic CLI snapshots error = %v\noutput: %s", cliErr, cliOut)
	}
	var dstSnaps []map[string]any
	if err := json.Unmarshal([]byte(cliOut), &dstSnaps); err != nil {
		t.Fatalf("decode restic snapshots: %v\noutput: %s", err, cliOut)
	}
	if len(dstSnaps) != 1 {
		t.Fatalf("restic CLI dst snapshot count = %d, want 1", len(dstSnaps))
	}

	// Second copy is idempotent (0 snapshots copied).
	copy2Res := server.api(t, http.MethodPost, "/api/v1/repos/"+coldRepo.ID+"/copy", map[string]any{
		"from_repo": "primary",
	})
	requireStatus(t, copy2Res, http.StatusOK)
	var copy2Body struct {
		CopiedSnapshots int `json:"copied_snapshots"`
	}
	copy2Res.decode(t, &copy2Body)
	if copy2Body.CopiedSnapshots != 0 {
		t.Fatalf("second copy copied_snapshots = %d, want 0", copy2Body.CopiedSnapshots)
	}

	// 5. mount -> copy(fail) -> unmount(continue_on: always) fallback DAG using HTTP sidecar stub.
	var (
		mu    sync.Mutex
		calls []string
	)
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer sidecar.Close()

	// Create a third repo, then delete its directory so `restic copy` fails during execution.
	missingRepoRes := server.api(t, http.MethodPost, "/api/v1/repos", map[string]any{
		"name":     "broken-cold",
		"type":     "local",
		"location": filepath.Join(t.TempDir(), "broken-cold-repo"),
		"origin":   "init",
		"password": "broken-cold-password",
	})
	requireStatus(t, missingRepoRes, http.StatusCreated)
	var brokenRepo repository
	missingRepoRes.decode(t, &brokenRepo)
	if err := os.RemoveAll(brokenRepo.Location); err != nil {
		t.Fatal(err)
	}

	jobYAML := `version: 1
name: v014-cold-fallback
steps:
  - id: mount
    http:
      url: ` + sidecar.URL + `/mount
      method: POST
  - id: copy
    uses: copy
    with:
      from_repo: primary
      to_repo: broken-cold
  - id: unmount
    continue_on: always
    http:
      url: ` + sidecar.URL + `/unmount
      method: POST
`
	applyRes := server.api(t, http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": jobYAML})
	requireStatus(t, applyRes, http.StatusOK)

	jobsRes := server.api(t, http.MethodGet, "/api/v1/jobs", nil)
	requireStatus(t, jobsRes, http.StatusOK)
	var jobsList struct {
		Jobs []job `json:"jobs"`
	}
	jobsRes.decode(t, &jobsList)
	var fallbackJob job
	for _, j := range jobsList.Jobs {
		if j.Name == "v014-cold-fallback" {
			fallbackJob = j
			break
		}
	}
	if fallbackJob.ID == "" {
		t.Fatalf("v014-cold-fallback job missing from list: %+v", jobsList.Jobs)
	}

	trigRes := server.api(t, http.MethodPost, "/api/v1/jobs/"+fallbackJob.ID+"/run", nil)
	requireStatus(t, trigRes, http.StatusAccepted)
	var trig jobRunTrigger
	trigRes.decode(t, &trig)
	jr := waitForJobRun(t, server, trig.JobRunID, func(candidate jobRun) bool {
		switch candidate.Status {
		case "completed", "completed_with_warnings", "failed", "canceled", "interrupted":
			return true
		}
		return false
	})

	mu.Lock()
	gotCalls := append([]string(nil), calls...)
	mu.Unlock()
	if !slices.Contains(gotCalls, "POST /mount") || !slices.Contains(gotCalls, "POST /unmount") {
		t.Fatalf("expected sidecar mount and unmount calls, got %v (job_run=%+v)", gotCalls, jr)
	}
	stepStatuses := map[string]string{}
	for _, st := range jr.Steps {
		stepStatuses[st.StepID] = st.Status
	}
	if stepStatuses["mount"] != "completed" || stepStatuses["copy"] != "failed" || stepStatuses["unmount"] != "completed" {
		t.Fatalf("unexpected fallback DAG step statuses: %+v", stepStatuses)
	}

	// 6. Verify real restic --skip-if-unchanged creates no new snapshot on unchanged dir.
	t.Chdir(srcDataDir)
	if out, err := runResticCLI(t, resticBin, srcRepoDir, []string{"RESTIC_PASSWORD=" + srcPass}, "--no-cache", "backup", "--skip-if-unchanged", "--host", "smoke-skip", "."); err != nil {
		t.Fatalf("smoke-skip initial backup failed: %v\n%s", err, out)
	}
	afterSnapsRaw, err := runResticCLI(t, resticBin, srcRepoDir, []string{"RESTIC_PASSWORD=" + srcPass}, "--no-cache", "snapshots", "--host", "smoke-skip", "--json")
	if err != nil {
		t.Fatalf("smoke-skip snapshots error = %v\n%s", err, afterSnapsRaw)
	}
	var afterSnaps []map[string]any
	if err := json.Unmarshal([]byte(afterSnapsRaw), &afterSnaps); err != nil {
		t.Fatal(err)
	}
	if len(afterSnaps) != 1 {
		t.Fatalf("smoke-skip initial snapshot count = %d, want 1", len(afterSnaps))
	}
	skipOut, err := runResticCLI(t, resticBin, srcRepoDir, []string{"RESTIC_PASSWORD=" + srcPass}, "--no-cache", "backup", "--json", "--skip-if-unchanged", "--host", "smoke-skip", ".")
	if err != nil {
		t.Fatalf("smoke-skip repeat backup failed: %v\n%s", err, skipOut)
	}
	if strings.Contains(skipOut, `"snapshot_id"`) {
		t.Fatalf("expected skip-if-unchanged summary without snapshot_id, got: %s", skipOut)
	}
	afterSkipRaw, err := runResticCLI(t, resticBin, srcRepoDir, []string{"RESTIC_PASSWORD=" + srcPass}, "--no-cache", "snapshots", "--host", "smoke-skip", "--json")
	if err != nil {
		t.Fatalf("smoke-skip snapshots after skip error = %v\n%s", err, afterSkipRaw)
	}
	var afterSkipSnaps []map[string]any
	if err := json.Unmarshal([]byte(afterSkipRaw), &afterSkipSnaps); err != nil {
		t.Fatal(err)
	}
	if len(afterSkipSnaps) != len(afterSnaps) {
		t.Fatalf("skip-if-unchanged created unexpected snapshot: before=%d after=%d", len(afterSnaps), len(afterSkipSnaps))
	}
}
