package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

func TestCreateRepositoryCopyChunkerParamsFrom(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	const srcPass = "chunker-src-secret-pw"
	src := env.createRepositoryViaStore("primary", "/srv/restic/primary", srcPass)

	// Valid init with copy_chunker_params_from.
	dstDir := t.TempDir()
	rec := env.request(http.MethodPost, "/api/v1/repos", map[string]any{
		"name":                     "cold",
		"type":                     "local",
		"location":                 dstDir,
		"origin":                   "init",
		"password":                 "chunker-dst-secret-pw",
		"copy_chunker_params_from": "primary",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create repo status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	env.restic.mu.Lock()
	calls := append([]initCall(nil), env.restic.initCalls...)
	env.restic.mu.Unlock()
	if len(calls) != 1 || calls[0].opts.CopyChunkerParamsFrom == nil {
		t.Fatalf("expected init call with CopyChunkerParamsFrom, got %+v", calls)
	}
	if calls[0].opts.CopyChunkerParamsFrom.Location != src.Location || calls[0].opts.CopyChunkerParamsFrom.Password != srcPass {
		t.Fatalf("CopyChunkerParamsFrom mismatch: %+v", calls[0].opts.CopyChunkerParamsFrom)
	}
	if strings.Contains(rec.Body.String(), srcPass) || strings.Contains(rec.Body.String(), "chunker-dst-secret-pw") {
		t.Fatalf("create response leaked passwords: %s", rec.Body.String())
	}

	// Unknown source returns 404.
	if got := env.request(http.MethodPost, "/api/v1/repos", map[string]any{
		"name": "cold-missing", "type": "local", "location": t.TempDir(),
		"origin": "init", "password": "pw", "copy_chunker_params_from": "does-not-exist",
	}).Code; got != http.StatusNotFound {
		t.Fatalf("unknown source status = %d, want 404", got)
	}

	// Empty string returns 400.
	if got := env.request(http.MethodPost, "/api/v1/repos", map[string]any{
		"name": "cold-empty", "type": "local", "location": t.TempDir(),
		"origin": "init", "password": "pw", "copy_chunker_params_from": "  ",
	}).Code; got != http.StatusBadRequest {
		t.Fatalf("blank copy_chunker_params_from status = %d, want 400", got)
	}

	// Self-reference returns 400.
	if got := env.request(http.MethodPost, "/api/v1/repos", map[string]any{
		"name": "cold-self", "type": "local", "location": t.TempDir(),
		"origin": "init", "password": "pw", "copy_chunker_params_from": "cold-self",
	}).Code; got != http.StatusBadRequest {
		t.Fatalf("self copy_chunker_params_from status = %d, want 400", got)
	}

	// Attach origin rejects copy_chunker_params_from.
	if got := env.request(http.MethodPost, "/api/v1/repos", map[string]any{
		"name": "cold-attach", "type": "local", "location": t.TempDir(),
		"origin": "attach", "password": "pw", "copy_chunker_params_from": "primary",
	}).Code; got != http.StatusBadRequest {
		t.Fatalf("attach with copy_chunker_params_from status = %d, want 400", got)
	}

	// Error redaction scrubs both source and destination passwords.
	env.restic.mu.Lock()
	env.restic.initErr = errors.New("init failed src=" + srcPass + " dst=chunker-err-dst")
	env.restic.mu.Unlock()
	errRec := env.request(http.MethodPost, "/api/v1/repos", map[string]any{
		"name": "cold-err", "type": "local", "location": t.TempDir(),
		"origin": "init", "password": "chunker-err-dst", "copy_chunker_params_from": "primary",
	})
	if errRec.Code < 400 {
		t.Fatalf("expected error status, got %d", errRec.Code)
	}
	if strings.Contains(errRec.Body.String(), srcPass) || strings.Contains(errRec.Body.String(), "chunker-err-dst") {
		t.Fatalf("error response leaked passwords: %s", errRec.Body.String())
	}
}

func TestCopyRepositoryEndpointAndActivity(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	const (
		srcPass = "api-copy-src-secret"
		dstPass = "api-copy-dst-secret"
	)
	src := env.createRepositoryViaStore("src-repo", "/srv/restic/src", srcPass)
	dst := env.createRepositoryViaStore("dst-repo", "/srv/restic/dst", dstPass)

	env.restic.copyFn = func(_ context.Context, opts core.CopyOptions) (*core.CopyResult, error) {
		return &core.CopyResult{
			CommandResult: core.CommandResult{
				RunID:     opts.RunID,
				Operation: core.OperationCopy,
				Status:    core.StatusCompletedWithWarnings,
				ExitCode:  3,
				Output:    "snapshot deadbeef saved (leak=" + srcPass + " " + dstPass + ")",
				Warnings:  []core.Warning{{Message: "partial warning"}},
			},
			Summary: &core.CopySummary{
				CopiedSnapshots: 2,
				SnapshotIDs:     []string{"deadbeef", "cafebabe"},
			},
		}, nil
	}

	// Copy by source name with filters.
	rec := env.request(http.MethodPost, "/api/v1/repos/"+dst.ID+"/copy", map[string]any{
		"from_repo":    "src-repo",
		"snapshot_ids": []string{"a1b2c3d4"},
		"hosts":        []string{"nas-01"},
		"tags":         []string{"nightly"},
		"paths":        []string{"/data"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("copy status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), srcPass) || strings.Contains(rec.Body.String(), dstPass) {
		t.Fatalf("copy response leaked passwords: %s", rec.Body.String())
	}
	var resp copyRepositoryResponse
	decodeBody(t, rec, &resp)
	if resp.Operation != "copy" || resp.Status != string(store.RunStatusCompletedWithWarnings) ||
		resp.CopiedSnapshots != 2 || len(resp.SnapshotIDs) != 2 {
		t.Fatalf("unexpected copy response: %+v", resp)
	}
	if resp.ExitCode == nil || *resp.ExitCode != 3 {
		t.Fatalf("exit_code = %v, want 3", resp.ExitCode)
	}

	// Stored run_log is redacted.
	logRow, err := env.store.GetRunLog(t.Context(), resp.ID)
	if err != nil {
		t.Fatalf("GetRunLog() error = %v", err)
	}
	if strings.Contains(logRow.Content, srcPass) || strings.Contains(logRow.Content, dstPass) {
		t.Fatalf("run_log leaked secrets: %s", logRow.Content)
	}

	// Activity maintenance stream includes the copy run.
	actRec := env.request(http.MethodGet, "/api/v1/activity/runs?kind=maintenance", nil)
	if actRec.Code != http.StatusOK {
		t.Fatalf("activity status = %d: %s", actRec.Code, actRec.Body.String())
	}
	var act struct {
		Items []struct {
			ID        string `json:"id"`
			Operation string `json:"operation"`
		} `json:"items"`
	}
	if err := json.Unmarshal(actRec.Body.Bytes(), &act); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range act.Items {
		if r.ID == resp.ID && r.Operation == "copy" {
			found = true
		}
	}
	if !found {
		t.Fatalf("copy run %s not visible in activity maintenance stream: %s", resp.ID, actRec.Body.String())
	}

	// Validation rejections.
	if got := env.request(http.MethodPost, "/api/v1/repos/"+dst.ID+"/copy", map[string]any{
		"from_repo": dst.ID,
	}).Code; got != http.StatusBadRequest {
		t.Fatalf("self-copy status = %d, want 400", got)
	}
	if got := env.request(http.MethodPost, "/api/v1/repos/"+dst.ID+"/copy", map[string]any{
		"from_repo": "missing-src",
	}).Code; got != http.StatusNotFound {
		t.Fatalf("unknown source status = %d, want 404", got)
	}
	if got := env.request(http.MethodPost, "/api/v1/repos/"+dst.ID+"/copy", map[string]any{
		"from_repo":    src.ID,
		"snapshot_ids": []string{"not-hex!"},
	}).Code; got != http.StatusBadRequest {
		t.Fatalf("invalid snapshot_id status = %d, want 400", got)
	}
}
