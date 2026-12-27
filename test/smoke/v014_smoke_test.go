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
	// Place both the server's browseRoot (backup source) and every restic TMPDIR
	// under a dedicated gitignored root outside shared /tmp so unrelated /tmp
	// activity never bumps an ancestor directory's mtime during skip_if_unchanged.
	smokeRoot, err := os.MkdirTemp(filepath.Join(repositoryRoot(t), "bin"), "smoke-v014-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(smokeRoot) })
	isolatedBrowse := filepath.Join(smokeRoot, "browse")
	isolatedTmp := filepath.Join(smokeRoot, "tmp")
	for _, dir := range []string{isolatedBrowse, isolatedTmp} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	server := startDreyServerWithOptionsSession(t, resticBin, serverStartOptions{
		extraEnv: []string{
			"TMPDIR=" + isolatedTmp,
			"DREY_BROWSE_ROOTS=" + isolatedBrowse,
		},
	})
	server.browseRoot = isolatedBrowse
	cliEnv := func(extra ...string) []string {
		return append([]string{"TMPDIR=" + isolatedTmp}, extra...)
	}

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

	// Verify chunker_polynomial matches between primary and cold via real `restic cat config`.
	primaryCfgRaw, err := runResticCLI(t, resticBin, srcRepoDir, []string{"RESTIC_PASSWORD=" + srcPass}, "--no-cache", "cat", "config")
	if err != nil {
		t.Fatalf("primary cat config error = %v\n%s", err, primaryCfgRaw)
	}
	coldCfgRaw, err := runResticCLI(t, resticBin, dstRepoDir, []string{"RESTIC_PASSWORD=" + dstPass}, "--no-cache", "cat", "config")
	if err != nil {
		t.Fatalf("cold cat config error = %v\n%s", err, coldCfgRaw)
	}
	var primaryCfg, coldCfg struct {
		ChunkerPolynomial string `json:"chunker_polynomial"`
	}
	if err := json.Unmarshal([]byte(primaryCfgRaw), &primaryCfg); err != nil {
		t.Fatalf("decode primary config: %v\n%s", err, primaryCfgRaw)
	}
	if err := json.Unmarshal([]byte(coldCfgRaw), &coldCfg); err != nil {
		t.Fatalf("decode cold config: %v\n%s", err, coldCfgRaw)
	}
	if primaryCfg.ChunkerPolynomial == "" || primaryCfg.ChunkerPolynomial != coldCfg.ChunkerPolynomial {
		t.Fatalf("chunker_polynomial mismatch: primary=%q cold=%q", primaryCfg.ChunkerPolynomial, coldCfg.ChunkerPolynomial)
	}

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
	if jr.Status != "failed" {
		t.Fatalf("fallback DAG job_run status = %q, want failed (steps=%+v)", jr.Status, stepStatuses)
	}

	// 6. Verify --skip-if-unchanged through the real Drey API + Run summary + restic CLI.
	skipDataDir := filepath.Join(server.browseRoot, "v014-skip-data")
	if err := os.MkdirAll(skipDataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skipDataDir, "stable.txt"), []byte("unchanged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	skipBakRes := server.api(t, http.MethodPost, "/api/v1/backups", map[string]any{
		"name":              "v014-skip-bak",
		"repo_id":           primaryRepo.ID,
		"sources":           []string{skipDataDir},
		"tags":              []string{"smoke-skip-api"},
		"skip_if_unchanged": true,
	})
	requireStatus(t, skipBakRes, http.StatusCreated)
	var skipBak backup
	skipBakRes.decode(t, &skipBak)

	skipStart1 := server.api(t, http.MethodPost, "/api/v1/backups/"+skipBak.ID+"/backup", nil)
	requireStatus(t, skipStart1, http.StatusAccepted)
	var skipRun1 run
	skipStart1.decode(t, &skipRun1)
	skipDone1 := waitForRunTerminal(t, server, skipRun1.ID)
	if skipDone1.Status != "completed" || skipDone1.SnapshotID == "" {
		t.Fatalf("skip-if-unchanged run 1 = %+v, want completed with snapshot_id", skipDone1)
	}
	snapsAfter1Raw, err := runResticCLI(t, resticBin, srcRepoDir, cliEnv("RESTIC_PASSWORD="+srcPass), "--no-cache", "snapshots", "--tag", "smoke-skip-api", "--json")
	if err != nil {
		t.Fatalf("snapshots after run 1 error = %v\n%s", err, snapsAfter1Raw)
	}
	var snapsAfter1 []map[string]any
	if err := json.Unmarshal([]byte(snapsAfter1Raw), &snapsAfter1); err != nil {
		t.Fatal(err)
	}
	if len(snapsAfter1) != 1 {
		t.Fatalf("snapshot count after run 1 = %d, want 1", len(snapsAfter1))
	}

	skipStart2 := server.api(t, http.MethodPost, "/api/v1/backups/"+skipBak.ID+"/backup", nil)
	requireStatus(t, skipStart2, http.StatusAccepted)
	var skipRun2 run
	skipStart2.decode(t, &skipRun2)
	skipDone2 := waitForRunTerminal(t, server, skipRun2.ID)
	if skipDone2.Status != "completed" || skipDone2.SnapshotID != "" {
		t.Fatalf("skip-if-unchanged run 2 = %+v, want completed with empty snapshot_id", skipDone2)
	}
	if skipDone2.ExitCode == nil || *skipDone2.ExitCode != 0 {
		t.Fatalf("skip-if-unchanged run 2 exit_code = %v, want 0", skipDone2.ExitCode)
	}
	var summary2 map[string]any
	if err := json.Unmarshal(skipDone2.Summary, &summary2); err != nil {
		t.Fatalf("decode skip run 2 summary: %v (raw=%s)", err, skipDone2.Summary)
	}
	if skipped, ok := summary2["skipped_no_changes"].(bool); !ok || !skipped {
		t.Fatalf("skip run 2 summary skipped_no_changes = %v, want true (raw=%s)", summary2["skipped_no_changes"], skipDone2.Summary)
	}
	snapsAfter2Raw, err := runResticCLI(t, resticBin, srcRepoDir, cliEnv("RESTIC_PASSWORD="+srcPass), "--no-cache", "snapshots", "--tag", "smoke-skip-api", "--json")
	if err != nil {
		t.Fatalf("snapshots after run 2 error = %v\n%s", err, snapsAfter2Raw)
	}
	var snapsAfter2 []map[string]any
	if err := json.Unmarshal([]byte(snapsAfter2Raw), &snapsAfter2); err != nil {
		t.Fatal(err)
	}
	if len(snapsAfter2) != 1 {
		t.Fatalf("skip-if-unchanged created extra snapshot: count after run 2 = %d, want 1", len(snapsAfter2))
	}
}
