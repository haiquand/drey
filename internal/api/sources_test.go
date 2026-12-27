package api

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/store"
)

func TestSourceCRUD(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)

	created := env.request(http.MethodPost, "/api/v1/sources", map[string]any{
		"name":     " documents ",
		"paths":    []string{"/home/drey//docs/", "/srv/data"},
		"excludes": []string{"*.tmp", "**/cache/**"},
	})
	if created.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201: %s", created.Code, created.Body.String())
	}
	var source sourceResponse
	decodeBody(t, created, &source)
	if source.ID == "" || source.Name != "documents" || source.ManagedBy != "ui" {
		t.Fatalf("created source = %+v", source)
	}
	if len(source.Paths) != 2 || source.Paths[0] != "/home/drey/docs" || source.Paths[1] != "/srv/data" {
		t.Fatalf("paths = %v, want cleaned absolute paths", source.Paths)
	}
	if len(source.Excludes) != 2 || source.Excludes[0] != "*.tmp" {
		t.Fatalf("excludes = %v", source.Excludes)
	}

	got := env.request(http.MethodGet, "/api/v1/sources/"+source.ID, nil)
	if got.Code != http.StatusOK {
		t.Fatalf("get status = %d, want 200: %s", got.Code, got.Body.String())
	}
	var gotSource sourceResponse
	decodeBody(t, got, &gotSource)
	if gotSource.ID != source.ID || gotSource.Name != source.Name {
		t.Fatalf("get source = %+v", gotSource)
	}

	list := env.request(http.MethodGet, "/api/v1/sources", nil)
	if list.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200", list.Code)
	}
	var listBody sourceListResponse
	decodeBody(t, list, &listBody)
	if len(listBody.Sources) != 1 || listBody.Sources[0].ID != source.ID {
		t.Fatalf("sources = %+v", listBody.Sources)
	}

	updated := env.request(http.MethodPut, "/api/v1/sources/"+source.ID, map[string]any{
		"name":       "archives",
		"paths":      []string{"/archive/2026"},
		"excludes":   []string{"*.iso"},
		"managed_by": "gitops",
	})
	if updated.Code != http.StatusOK {
		t.Fatalf("update status = %d, want 200: %s", updated.Code, updated.Body.String())
	}
	var updatedSource sourceResponse
	decodeBody(t, updated, &updatedSource)
	if updatedSource.Name != "archives" || len(updatedSource.Paths) != 1 ||
		updatedSource.Paths[0] != "/archive/2026" || len(updatedSource.Excludes) != 1 ||
		updatedSource.Excludes[0] != "*.iso" || updatedSource.ManagedBy != "gitops" {
		t.Fatalf("updated source = %+v", updatedSource)
	}

	if got := env.request(http.MethodDelete, "/api/v1/sources/"+source.ID, nil); got.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204: %s", got.Code, got.Body.String())
	}
	if got := env.request(http.MethodGet, "/api/v1/sources/"+source.ID, nil); got.Code != http.StatusNotFound {
		t.Fatalf("get after delete status = %d, want 404", got.Code)
	}
	if got := env.request(http.MethodDelete, "/api/v1/sources/"+source.ID, nil); got.Code != http.StatusNotFound {
		t.Fatalf("second delete status = %d, want 404", got.Code)
	}
}

func TestSourceValidation(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)

	if got := env.request(http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "valid", "paths": []string{"/data"},
	}); got.Code != http.StatusCreated {
		t.Fatalf("fixture create status = %d: %s", got.Code, got.Body.String())
	}

	cases := map[string]struct {
		payload any
		status  int
	}{
		"blank name":       {map[string]any{"name": " ", "paths": []string{"/data"}}, http.StatusBadRequest},
		"no paths":         {map[string]any{"name": "no-paths", "paths": []string{}}, http.StatusBadRequest},
		"missing paths":    {map[string]any{"name": "missing-paths"}, http.StatusBadRequest},
		"relative path":    {map[string]any{"name": "relative", "paths": []string{"data"}}, http.StatusBadRequest},
		"traversal path":   {map[string]any{"name": "traversal", "paths": []string{"/data/../etc"}}, http.StatusBadRequest},
		"blank path entry": {map[string]any{"name": "blank-path", "paths": []string{"/data", " "}}, http.StatusBadRequest},
		"control path":     {map[string]any{"name": "control", "paths": []string{"/data\x01"}}, http.StatusBadRequest},
		"bad exclude":      {map[string]any{"name": "exclude", "paths": []string{"/data"}, "excludes": []string{"../secret"}}, http.StatusBadRequest},
		"duplicate name":   {map[string]any{"name": "valid", "paths": []string{"/other"}}, http.StatusConflict},
		"bad update paths": {`{"paths":[]}`, http.StatusBadRequest},
	}
	listRec := env.request(http.MethodGet, "/api/v1/sources", nil)
	var list sourceListResponse
	decodeBody(t, listRec, &list)
	existing := list.Sources[0]

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if name == "bad update paths" {
				rec := env.request(http.MethodPut, "/api/v1/sources/"+existing.ID, tc.payload)
				if rec.Code != tc.status {
					t.Fatalf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body.String())
				}
				return
			}
			if got := env.request(http.MethodPost, "/api/v1/sources", tc.payload); got.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", got.Code, tc.status, got.Body.String())
			}
		})
	}

	if got := env.request(http.MethodGet, "/api/v1/sources/missing", nil).Code; got != http.StatusNotFound {
		t.Fatalf("missing source status = %d, want 404", got)
	}
	if got := env.request(http.MethodPut, "/api/v1/sources/missing", map[string]any{"name": "x"}).Code; got != http.StatusNotFound {
		t.Fatalf("update missing status = %d, want 404", got)
	}
}

func TestSourceUpdateCrossFieldInvariants(t *testing.T) {
	t.Parallel()
	type sourceFields struct {
		name      string
		paths     []string
		excludes  []string
		managedBy string
	}
	original := sourceFields{
		name:      "docs",
		paths:     []string{t.TempDir(), t.TempDir()},
		excludes:  []string{"*.tmp", "*.bak"},
		managedBy: "gitops",
	}
	cases := []struct {
		name       string
		payload    map[string]any
		wantStatus int
		want       sourceFields
	}{
		{
			name:       "empty managed_by",
			payload:    map[string]any{"managed_by": ""},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "whitespace managed_by",
			payload:    map[string]any{"managed_by": "   "},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "empty name",
			payload:    map[string]any{"name": "   "},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "empty paths",
			payload:    map[string]any{"paths": []string{}},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "partial update name preserves untouched fields",
			payload:    map[string]any{"name": "renamed"},
			wantStatus: http.StatusOK,
			want: sourceFields{
				name:      "renamed",
				paths:     original.paths,
				excludes:  original.excludes,
				managedBy: original.managedBy,
			},
		},
		{
			name:       "partial update excludes preserves untouched fields",
			payload:    map[string]any{"excludes": []string{"*.log"}},
			wantStatus: http.StatusOK,
			want: sourceFields{
				name:      original.name,
				paths:     original.paths,
				excludes:  []string{"*.log"},
				managedBy: original.managedBy,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEnv(t)
			// Seed the source directly so the legacy non-UI managed_by value can be
			// exercised without going through the restricted UI create endpoint.
			seeded, err := env.store.CreateSource(context.Background(), store.CreateSourceParams{
				Name: original.name, Paths: original.paths, Excludes: original.excludes,
				ManagedBy: original.managedBy,
			})
			if err != nil {
				t.Fatalf("seed source error = %v", err)
			}
			before := toSourceResponse(seeded)

			rec := env.request(http.MethodPut, "/api/v1/sources/"+before.ID, tc.payload)
			if rec.Code != tc.wantStatus {
				t.Fatalf("PUT source status = %d, want %d: %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			gotRec := env.request(http.MethodGet, "/api/v1/sources/"+before.ID, nil)
			if gotRec.Code != http.StatusOK {
				t.Fatalf("get source status = %d: %s", gotRec.Code, gotRec.Body.String())
			}
			var after sourceResponse
			decodeBody(t, gotRec, &after)
			if tc.wantStatus == http.StatusBadRequest {
				if !reflect.DeepEqual(before, after) {
					t.Fatalf("rejected update mutated source: before=%+v after=%+v", before, after)
				}
				return
			}
			if after.Name != tc.want.name || !reflect.DeepEqual(after.Paths, tc.want.paths) ||
				!reflect.DeepEqual(after.Excludes, tc.want.excludes) || after.ManagedBy != tc.want.managedBy {
				t.Fatalf("updated source = %+v, want fields %+v", after, tc.want)
			}
		})
	}
}

func TestSourceDeleteConflictsWhenReferencedByBackup(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("source-delete-ref", "/srv/restic/source-ref", "p")

	created := env.request(http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "bound", "paths": []string{"/data/docs"},
	})
	if created.Code != http.StatusCreated {
		t.Fatalf("create source status = %d: %s", created.Code, created.Body.String())
	}
	var source sourceResponse
	decodeBody(t, created, &source)

	backupRec := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "bound-backup", "repo_id": repository.ID, "source_id": source.ID,
	})
	if backupRec.Code != http.StatusCreated {
		t.Fatalf("create backup status = %d: %s", backupRec.Code, backupRec.Body.String())
	}
	var backup backupResponse
	decodeBody(t, backupRec, &backup)

	conflict := env.request(http.MethodDelete, "/api/v1/sources/"+source.ID, nil)
	if conflict.Code != http.StatusConflict {
		t.Fatalf("delete referenced source status = %d, want 409: %s", conflict.Code, conflict.Body.String())
	}
	if !strings.Contains(conflict.Body.String(), "conflict") {
		t.Fatalf("conflict body = %s", conflict.Body.String())
	}

	if rec := env.request(http.MethodDelete, "/api/v1/backups/"+backup.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete backup status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := env.request(http.MethodDelete, "/api/v1/sources/"+source.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete unreferenced source status = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestBackupSupportsSourceIDAndLegacyFallback(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("backup-source-repo", "/srv/restic/bs", "p")

	created := env.request(http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "source-a", "paths": []string{"/data/a"}, "excludes": []string{"*.tmp"},
	})
	if created.Code != http.StatusCreated {
		t.Fatalf("create source status = %d: %s", created.Code, created.Body.String())
	}
	var source sourceResponse
	decodeBody(t, created, &source)

	// Bound source is authoritative for paths; excludes belong to the backup.
	backupRec := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "bound", "repo_id": repository.ID, "source_id": source.ID,
		"sources":  []string{"/should/be/ignored"},
		"excludes": []string{"*.bak"},
	})
	if backupRec.Code != http.StatusCreated {
		t.Fatalf("create bound backup status = %d: %s", backupRec.Code, backupRec.Body.String())
	}
	var bound backupResponse
	decodeBody(t, backupRec, &bound)
	if bound.SourceID != source.ID || len(bound.Sources) != 1 || bound.Sources[0] != "/data/a" ||
		len(bound.Excludes) != 1 || bound.Excludes[0] != "*.bak" {
		t.Fatalf("bound backup = %+v", bound)
	}

	// Legacy payload without source_id stays supported.
	legacyRec := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "legacy", "repo_id": repository.ID, "sources": []string{"/legacy/data"},
		"excludes": []string{"*.log"},
	})
	if legacyRec.Code != http.StatusCreated {
		t.Fatalf("create legacy backup status = %d: %s", legacyRec.Code, legacyRec.Body.String())
	}
	var legacy backupResponse
	decodeBody(t, legacyRec, &legacy)
	if legacy.SourceID != "" || len(legacy.Sources) != 1 || legacy.Sources[0] != "/legacy/data" {
		t.Fatalf("legacy backup = %+v", legacy)
	}

	// PATCH can rebind to another source, resolving its paths while keeping backup excludes.
	second := env.request(http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "source-b", "paths": []string{"/data/b"}, "excludes": []string{"*.iso"},
	})
	var secondSource sourceResponse
	decodeBody(t, second, &secondSource)
	patched := env.request(http.MethodPatch, "/api/v1/backups/"+legacy.ID, map[string]any{
		"source_id": secondSource.ID,
	})
	if patched.Code != http.StatusOK {
		t.Fatalf("patch source_id status = %d: %s", patched.Code, patched.Body.String())
	}
	var rebound backupResponse
	decodeBody(t, patched, &rebound)
	if rebound.SourceID != secondSource.ID || len(rebound.Sources) != 1 || rebound.Sources[0] != "/data/b" ||
		len(rebound.Excludes) != 1 || rebound.Excludes[0] != "*.log" {
		t.Fatalf("rebound backup = %+v", rebound)
	}

	// Unknown source IDs are rejected.
	if got := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "missing-source", "repo_id": repository.ID, "source_id": "missing",
	}).Code; got != http.StatusNotFound {
		t.Fatalf("unknown source create status = %d, want 404", got)
	}
	if got := env.request(http.MethodPatch, "/api/v1/backups/"+bound.ID, map[string]any{
		"source_id": "missing",
	}).Code; got != http.StatusNotFound {
		t.Fatalf("unknown source patch status = %d, want 404", got)
	}
}

func TestUpdateBackupRejectsManualSourcesForBoundBackup(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("bound-patch-repo", "/srv/restic/bp", "p")

	created := env.request(http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "bound-patch-source", "paths": []string{"/data/a"}, "excludes": []string{"*.tmp"},
	})
	if created.Code != http.StatusCreated {
		t.Fatalf("create source status = %d: %s", created.Code, created.Body.String())
	}
	var source sourceResponse
	decodeBody(t, created, &source)

	backupRec := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "bound-patch-backup", "repo_id": repository.ID, "source_id": source.ID,
	})
	if backupRec.Code != http.StatusCreated {
		t.Fatalf("create backup status = %d: %s", backupRec.Code, backupRec.Body.String())
	}
	var bound backupResponse
	decodeBody(t, backupRec, &bound)

	// Patching sources on a bound backup is rejected, while patching excludes
	// is allowed because exclusion rules belong to the backup (v0.1.4).
	for _, payload := range []map[string]any{
		{"sources": []string{"/manual/override"}},
		{"sources": []string{"/manual/override"}, "excludes": []string{"manual"}},
	} {
		rec := env.request(http.MethodPatch, "/api/v1/backups/"+bound.ID, payload)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("patch bound sources status = %d, want 400: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "source_id") || !strings.Contains(rec.Body.String(), "bound source") {
			t.Fatalf("patch bound sources body = %s, want bound source explanation", rec.Body.String())
		}
	}

	got := env.request(http.MethodGet, "/api/v1/backups/"+bound.ID, nil)
	if got.Code != http.StatusOK {
		t.Fatalf("get backup status = %d: %s", got.Code, got.Body.String())
	}
	var after backupResponse
	decodeBody(t, got, &after)
	if after.SourceID != source.ID || len(after.Sources) != 1 || after.Sources[0] != "/data/a" || len(after.Excludes) != 0 {
		t.Fatalf("bound backup mirror mutated after rejected patch: %+v", after)
	}

	patchEx := env.request(http.MethodPatch, "/api/v1/backups/"+bound.ID, map[string]any{
		"excludes": []string{"manual"},
	})
	if patchEx.Code != http.StatusOK {
		t.Fatalf("patch bound excludes status = %d, want 200: %s", patchEx.Code, patchEx.Body.String())
	}
	var updated backupResponse
	decodeBody(t, patchEx, &updated)
	if len(updated.Excludes) != 1 || updated.Excludes[0] != "manual" {
		t.Fatalf("bound backup excludes = %v, want [manual]", updated.Excludes)
	}

	// Clearing source_id allows manual sources/excludes again.
	cleared := env.request(http.MethodPatch, "/api/v1/backups/"+bound.ID, map[string]any{
		"source_id": "", "sources": []string{"/manual/override"}, "excludes": []string{"manual"},
	})
	if cleared.Code != http.StatusOK {
		t.Fatalf("clear source_id patch status = %d: %s", cleared.Code, cleared.Body.String())
	}
	var manual backupResponse
	decodeBody(t, cleared, &manual)
	if manual.SourceID != "" || len(manual.Sources) != 1 || manual.Sources[0] != "/manual/override" ||
		len(manual.Excludes) != 1 || manual.Excludes[0] != "manual" {
		t.Fatalf("manual backup after clearing source_id = %+v", manual)
	}
}
