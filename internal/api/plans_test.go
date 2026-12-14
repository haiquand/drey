package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
)

func TestPlanCRUD(t *testing.T) {
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("plan-repo", "/srv/restic/plan", "p")

	created := env.request(http.MethodPost, "/api/v1/plans", map[string]any{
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
	var plan planResponse
	decodeBody(t, created, &plan)
	if plan.Name != "nightly" || plan.RepoID != repository.ID || len(plan.Sources) != 1 {
		t.Fatalf("plan = %+v", plan)
	}

	got := env.request(http.MethodGet, "/api/v1/plans/"+plan.ID, nil)
	if got.Code != http.StatusOK {
		t.Fatalf("get status = %d, want 200", got.Code)
	}
	if strings.Contains(got.Body.String(), "password") {
		t.Fatalf("plan response mentions a password: %s", got.Body.String())
	}

	list := env.request(http.MethodGet, "/api/v1/plans", nil)
	if list.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200", list.Code)
	}
	var plans planListResponse
	decodeBody(t, list, &plans)
	if len(plans.Plans) != 1 || plans.Plans[0].ID != plan.ID {
		t.Fatalf("plans = %+v", plans.Plans)
	}

	patched := env.request(http.MethodPatch, "/api/v1/plans/"+plan.ID, map[string]any{
		"name":    "weekly",
		"sources": []string{"/srv"},
	})
	if patched.Code != http.StatusOK {
		t.Fatalf("patch status = %d, want 200: %s", patched.Code, patched.Body.String())
	}
	var updated planResponse
	decodeBody(t, patched, &updated)
	if updated.Name != "weekly" || updated.Sources[0] != "/srv" {
		t.Fatalf("patched plan = %+v", updated)
	}

	if deleted := env.request(http.MethodDelete, "/api/v1/plans/"+plan.ID, nil); deleted.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204", deleted.Code)
	}
	if got := env.request(http.MethodGet, "/api/v1/plans/"+plan.ID, nil).Code; got != http.StatusNotFound {
		t.Fatalf("get after delete status = %d, want 404", got)
	}
	if got := env.request(http.MethodDelete, "/api/v1/plans/"+plan.ID, nil).Code; got != http.StatusNotFound {
		t.Fatalf("second delete status = %d, want 404", got)
	}
}

func TestPlanValidation(t *testing.T) {
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("plan-validation", "/srv/restic/pv", "p")
	env.createPlanViaStore("taken", repository)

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
			if got := env.request(http.MethodPost, "/api/v1/plans", tc.payload).Code; got != tc.status {
				t.Fatalf("status = %d, want %d", got, tc.status)
			}
		})
	}

	if got := env.request(http.MethodGet, "/api/v1/plans/missing", nil).Code; got != http.StatusNotFound {
		t.Fatalf("unknown plan status = %d, want 404", got)
	}
	if got := env.request(http.MethodPatch, "/api/v1/plans/missing", `{"name":"x"}`).Code; got != http.StatusNotFound {
		t.Fatalf("patch unknown plan status = %d, want 404", got)
	}
	if got := env.request(http.MethodPatch, "/api/v1/plans/missing", "{").Code; got != http.StatusBadRequest {
		t.Fatalf("patch bad json status = %d, want 400", got)
	}
}

func TestSnapshotsEndpoint(t *testing.T) {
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
