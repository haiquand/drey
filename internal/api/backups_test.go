package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
)

func TestBackupCRUD(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("backup-repo", "/srv/restic/backup", "p")

	created := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name":     "nightly",
		"repo_id":  repository.ID,
		"sources":  []string{"/home/drey/docs"},
		"excludes": []string{"*.tmp"},
		"tags":     []string{"nightly"},
		"retention": map[string]any{
			"keep_last": 7,
		},
	})
	if created.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201: %s", created.Code, created.Body.String())
	}
	var backup backupResponse
	decodeBody(t, created, &backup)
	if backup.Name != "nightly" || backup.RepoID != repository.ID || len(backup.Sources) != 1 {
		t.Fatalf("backup = %+v", backup)
	}

	got := env.request(http.MethodGet, "/api/v1/backups/"+backup.ID, nil)
	if got.Code != http.StatusOK {
		t.Fatalf("get status = %d, want 200", got.Code)
	}
	if strings.Contains(got.Body.String(), "password") {
		t.Fatalf("backup response mentions a password: %s", got.Body.String())
	}

	list := env.request(http.MethodGet, "/api/v1/backups", nil)
	if list.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200", list.Code)
	}
	var backups backupListResponse
	decodeBody(t, list, &backups)
	if len(backups.Backups) != 1 || backups.Backups[0].ID != backup.ID {
		t.Fatalf("backups = %+v", backups.Backups)
	}

	patched := env.request(http.MethodPatch, "/api/v1/backups/"+backup.ID, map[string]any{
		"name":    "weekly",
		"sources": []string{"/var/backup-data"},
	})
	if patched.Code != http.StatusOK {
		t.Fatalf("patch status = %d, want 200: %s", patched.Code, patched.Body.String())
	}
	var updated backupResponse
	decodeBody(t, patched, &updated)
	if updated.Name != "weekly" || updated.Sources[0] != "/var/backup-data" {
		t.Fatalf("patched backup = %+v", updated)
	}

	if deleted := env.request(http.MethodDelete, "/api/v1/backups/"+backup.ID, nil); deleted.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204", deleted.Code)
	}
	if got := env.request(http.MethodGet, "/api/v1/backups/"+backup.ID, nil).Code; got != http.StatusNotFound {
		t.Fatalf("get after delete status = %d, want 404", got)
	}
	if got := env.request(http.MethodDelete, "/api/v1/backups/"+backup.ID, nil).Code; got != http.StatusNotFound {
		t.Fatalf("second delete status = %d, want 404", got)
	}
}

func TestBackupValidation(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("backup-validation", "/srv/restic/pv", "p")
	env.createBackupViaStore("taken", repository)

	tests := map[string]struct {
		payload any
		status  int
	}{
		"blank name":         {map[string]any{"name": " ", "repo_id": repository.ID}, http.StatusBadRequest},
		"missing repo_id":    {map[string]any{"name": "no-repo"}, http.StatusBadRequest},
		"unknown repo":       {map[string]any{"name": "unknown", "repo_id": "missing"}, http.StatusNotFound},
		"duplicate name":     {map[string]any{"name": "taken", "repo_id": repository.ID}, http.StatusConflict},
		"blank source entry": {map[string]any{"name": "blank", "repo_id": repository.ID, "sources": []string{""}}, http.StatusBadRequest},
		"invalid json":       {"{", http.StatusBadRequest},
		// Huma classifies unknown body fields as a validation error (422).
		"unknown field": {`{"name":"x","repo_id":"` + repository.ID + `","unknown":1}`, http.StatusUnprocessableEntity},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := env.request(http.MethodPost, "/api/v1/backups", tc.payload).Code; got != tc.status {
				t.Fatalf("status = %d, want %d", got, tc.status)
			}
		})
	}

	if got := env.request(http.MethodGet, "/api/v1/backups/missing", nil).Code; got != http.StatusNotFound {
		t.Fatalf("unknown backup status = %d, want 404", got)
	}
	if got := env.request(http.MethodPatch, "/api/v1/backups/missing", `{"name":"x"}`).Code; got != http.StatusNotFound {
		t.Fatalf("patch unknown backup status = %d, want 404", got)
	}
	if got := env.request(http.MethodPatch, "/api/v1/backups/missing", "{").Code; got != http.StatusBadRequest {
		t.Fatalf("patch bad json status = %d, want 400", got)
	}
}

func TestBackupUpdateCrossFieldInvariants(t *testing.T) {
	t.Parallel()
	type backupFixture struct {
		repositoryID string
		sourceA      sourceResponse
		sourceB      sourceResponse
		backup       backupResponse
	}
	newFixture := func(t *testing.T, env *testEnv) backupFixture {
		t.Helper()
		repository := env.createRepositoryViaStore("backup-invariants", "/srv/restic/bi", "p")
		createSource := func(name string, paths, excludes []string) sourceResponse {
			rec := env.request(http.MethodPost, "/api/v1/sources", map[string]any{
				"name": name, "paths": paths, "excludes": excludes,
			})
			if rec.Code != http.StatusCreated {
				t.Fatalf("create source %q status = %d: %s", name, rec.Code, rec.Body.String())
			}
			var source sourceResponse
			decodeBody(t, rec, &source)
			return source
		}
		sourceA := createSource("source-a", []string{"/data/a"}, []string{"*.tmp"})
		sourceB := createSource("source-b", []string{"/data/b"}, []string{"*.iso"})
		backupRec := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
			"name": "bound", "repo_id": repository.ID, "source_id": sourceA.ID,
			"tags": []string{"nightly"}, "retention": map[string]any{"keep_last": 7},
		})
		if backupRec.Code != http.StatusCreated {
			t.Fatalf("create backup status = %d: %s", backupRec.Code, backupRec.Body.String())
		}
		var bound backupResponse
		decodeBody(t, backupRec, &bound)
		return backupFixture{repositoryID: repository.ID, sourceA: sourceA, sourceB: sourceB, backup: bound}
	}

	verifyBoundMirror := func(t *testing.T, got backupResponse, fx backupFixture) {
		t.Helper()
		// Bound source is authoritative for paths only; excludes belong to the backup (v0.1.4).
		if got.SourceID != fx.sourceA.ID ||
			len(got.Sources) != len(fx.sourceA.Paths) || len(got.Sources) != 1 || got.Sources[0] != "/data/a" ||
			len(got.Excludes) != 0 {
			t.Fatalf("bound backup mirror = %+v, want source A paths and empty backup excludes", got)
		}
	}

	cases := []struct {
		name       string
		payload    func(fx backupFixture) map[string]any
		wantStatus int
		verify     func(t *testing.T, got backupResponse, fx backupFixture)
	}{
		{
			name:       "bound patch sources rejected",
			payload:    func(backupFixture) map[string]any { return map[string]any{"sources": []string{"/manual/override"}} },
			wantStatus: http.StatusBadRequest,
			verify: func(t *testing.T, got backupResponse, fx backupFixture) {
				verifyBoundMirror(t, got, fx)
				if got.Name != "bound" || !got.UpdatedAt.Equal(fx.backup.UpdatedAt) {
					t.Fatalf("rejected source patch mutated backup: %+v", got)
				}
			},
		},
		{
			name:       "bound patch excludes allowed",
			payload:    func(backupFixture) map[string]any { return map[string]any{"excludes": []string{"manual"}} },
			wantStatus: http.StatusOK,
			verify: func(t *testing.T, got backupResponse, fx backupFixture) {
				if got.SourceID != fx.sourceA.ID || len(got.Sources) != 1 || got.Sources[0] != "/data/a" ||
					len(got.Excludes) != 1 || got.Excludes[0] != "manual" {
					t.Fatalf("bound excludes patch result = %+v, want source A paths and excludes [manual]", got)
				}
			},
		},
		{
			name: "bound patch sources and excludes rejected",
			payload: func(backupFixture) map[string]any {
				return map[string]any{"sources": []string{"/manual/override"}, "excludes": []string{"manual"}}
			},
			wantStatus: http.StatusBadRequest,
			verify: func(t *testing.T, got backupResponse, fx backupFixture) {
				verifyBoundMirror(t, got, fx)
				if !got.UpdatedAt.Equal(fx.backup.UpdatedAt) {
					t.Fatalf("rejected source/excludes patch mutated backup: %+v", got)
				}
			},
		},
		{
			name: "clearing source_id allows manual sources and excludes",
			payload: func(backupFixture) map[string]any {
				return map[string]any{
					"source_id": "", "sources": []string{"/manual/override"}, "excludes": []string{"manual"},
				}
			},
			wantStatus: http.StatusOK,
			verify: func(t *testing.T, got backupResponse, _ backupFixture) {
				if got.SourceID != "" || len(got.Sources) != 1 || got.Sources[0] != "/manual/override" ||
					len(got.Excludes) != 1 || got.Excludes[0] != "manual" ||
					len(got.Tags) != 1 || got.Tags[0] != "nightly" || got.Retention["keep_last"] != float64(7) {
					t.Fatalf("manual backup after clearing source_id = %+v", got)
				}
			},
		},
		{
			name: "rebinding source_id mirrors new source paths without overwriting excludes",
			payload: func(fx backupFixture) map[string]any {
				return map[string]any{"source_id": fx.sourceB.ID}
			},
			wantStatus: http.StatusOK,
			verify: func(t *testing.T, got backupResponse, fx backupFixture) {
				if got.SourceID != fx.sourceB.ID || len(got.Sources) != 1 || got.Sources[0] != "/data/b" ||
					len(got.Excludes) != 0 {
					t.Fatalf("rebound backup = %+v", got)
				}
			},
		},
		{
			name:       "partial update name preserves bound source and metadata",
			payload:    func(backupFixture) map[string]any { return map[string]any{"name": "renamed"} },
			wantStatus: http.StatusOK,
			verify: func(t *testing.T, got backupResponse, fx backupFixture) {
				verifyBoundMirror(t, got, fx)
				if got.Name != "renamed" || len(got.Tags) != 1 || got.Tags[0] != "nightly" ||
					got.Retention["keep_last"] != float64(7) {
					t.Fatalf("partial backup update = %+v", got)
				}
			},
		},
		{
			name:       "partial update tags preserves bound source and metadata",
			payload:    func(backupFixture) map[string]any { return map[string]any{"tags": []string{"weekly"}} },
			wantStatus: http.StatusOK,
			verify: func(t *testing.T, got backupResponse, fx backupFixture) {
				verifyBoundMirror(t, got, fx)
				if got.Name != "bound" || len(got.Tags) != 1 || got.Tags[0] != "weekly" ||
					got.Retention["keep_last"] != float64(7) {
					t.Fatalf("partial backup tags update = %+v", got)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEnv(t)
			fx := newFixture(t, env)
			rec := env.request(http.MethodPatch, "/api/v1/backups/"+fx.backup.ID, tc.payload(fx))
			if rec.Code != tc.wantStatus {
				t.Fatalf("PATCH backup status = %d, want %d: %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			gotRec := env.request(http.MethodGet, "/api/v1/backups/"+fx.backup.ID, nil)
			if gotRec.Code != http.StatusOK {
				t.Fatalf("get backup status = %d: %s", gotRec.Code, gotRec.Body.String())
			}
			var got backupResponse
			decodeBody(t, gotRec, &got)
			tc.verify(t, got, fx)
		})
	}
}

func TestSnapshotsEndpoint(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	const password = "snapshot-password"
	repository := env.createRepositoryViaStore("snapshots", "/srv/restic/snapshots", password)
	env.restic.snapshotsOut = coreSnapshotsResult()

	rec := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var body snapshotListResponse
	decodeBody(t, rec, &body)
	if body.Count != 1 || len(body.Snapshots) != 1 || body.Snapshots[0].ID == "" {
		t.Fatalf("snapshots = %+v", body)
	}
	env.restic.mu.Lock()
	calls := append([]coreRepositoryCall(nil), env.restic.snapshotsCalls...)
	env.restic.mu.Unlock()
	if len(calls) != 1 || calls[0].Password != password {
		t.Fatalf("snapshots calls = %+v, want the decrypted password", calls)
	}

	// Evict the successful cache entry so the failure path hits restic again.
	env.server.SnapshotCache().Clear()
	env.restic.snapshotsErr = &passwordLeakError{password: password}
	failed := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots", nil)
	if failed.Code != http.StatusBadGateway {
		t.Fatalf("failure status = %d, want 502", failed.Code)
	}
	if strings.Contains(failed.Body.String(), password) {
		t.Fatalf("error response leaks the password: %s", failed.Body.String())
	}

	if got := env.request(http.MethodGet, "/api/v1/repos/missing/snapshots", nil).Code; got != http.StatusNotFound {
		t.Fatalf("unknown repository status = %d, want 404", got)
	}
}

func TestSnapshotsEndpointSortsNewestFirstAndMarksLatest(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("snapshots-sorted", "/srv/restic/sorted", "p")
	env.restic.snapshotsOut = &core.SnapshotsResult{
		CommandResult: core.CommandResult{Operation: core.OperationSnapshots, Status: core.StatusCompleted},
		Snapshots: []core.Snapshot{
			{ID: "old", Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)},
			{ID: "newest", Time: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)},
			{ID: "middle", Time: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)},
		},
	}

	rec := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var body snapshotListResponse
	decodeBody(t, rec, &body)
	if body.Count != 3 {
		t.Fatalf("count = %d, want 3", body.Count)
	}
	want := []string{"newest", "middle", "old"}
	for i, id := range want {
		if body.Snapshots[i].ID != id {
			t.Fatalf("snapshots[%d].ID = %q, want %q", i, body.Snapshots[i].ID, id)
		}
		if got := body.Snapshots[i].IsLatest; got != (i == 0) {
			t.Fatalf("snapshots[%d].IsLatest = %v, want %v", i, got, i == 0)
		}
	}
}

type passwordLeakError struct{ password string }

func (e *passwordLeakError) Error() string {
	return "restic snapshots failed: Fatal: wrong password " + e.password
}
