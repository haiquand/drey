package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestBackupRESTV014OptionsCRUDValidationAndDefaults(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repo := env.createRepositoryViaStore("rest-v014", t.TempDir(), "pw1")
	srcDir := t.TempDir()

	// Create with all v0.1.4 options.
	createRec := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name":                "bak-full-opts",
		"repo_id":             repo.ID,
		"sources":             []string{srcDir},
		"excludes":            []string{"*.tmp"},
		"iexcludes":           []string{"*.BAK"},
		"exclude_files":       []string{"/etc/drey/exclude.txt"},
		"exclude_caches":      true,
		"exclude_if_present":  []string{".nobackup"},
		"exclude_larger_than": "100M",
		"one_file_system":     true,
		"host":                "web-01",
		"compression":         "max",
		"skip_if_unchanged":   true,
		"limit_upload":        1024,
		"limit_download":      2048,
		"read_concurrency":    8,
	})
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create backup status = %d, want 201: %s", createRec.Code, createRec.Body.String())
	}
	var created backupResponse
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created backup: %v", err)
	}
	if created.Compression != "max" || created.Host != "web-01" || !created.ExcludeCaches ||
		!created.OneFileSystem || !created.SkipIfUnchanged || created.ExcludeLargerThan != "100M" ||
		created.LimitUpload != 1024 || created.LimitDownload != 2048 || created.ReadConcurrency != 8 ||
		len(created.IExcludes) != 1 || created.IExcludes[0] != "*.BAK" ||
		len(created.ExcludeFiles) != 1 || created.ExcludeFiles[0] != "/etc/drey/exclude.txt" ||
		len(created.ExcludeIfPresent) != 1 || created.ExcludeIfPresent[0] != ".nobackup" {
		t.Fatalf("created backup fields mismatch: %+v", created)
	}

	// GET detail & list return all fields.
	getRec := env.request(http.MethodGet, "/api/v1/backups/"+created.ID, nil)
	if getRec.Code != http.StatusOK {
		t.Fatalf("get backup status = %d, want 200", getRec.Code)
	}
	var fetched backupResponse
	if err := json.Unmarshal(getRec.Body.Bytes(), &fetched); err != nil {
		t.Fatal(err)
	}
	if fetched.ExcludeLargerThan != "100M" || fetched.Compression != "max" || fetched.ReadConcurrency != 8 {
		t.Fatalf("fetched backup mismatch: %+v", fetched)
	}

	listRec := env.request(http.MethodGet, "/api/v1/backups", nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list backups status = %d, want 200", listRec.Code)
	}
	var listed backupListResponse
	if err := json.Unmarshal(listRec.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Backups) != 1 || listed.Backups[0].LimitUpload != 1024 || !listed.Backups[0].OneFileSystem {
		t.Fatalf("listed backups mismatch: %+v", listed.Backups)
	}

	// Partial PATCH updates only supplied fields.
	patchRec := env.request(http.MethodPatch, "/api/v1/backups/"+created.ID, map[string]any{
		"compression":      "off",
		"limit_upload":     0,
		"read_concurrency": 4,
	})
	if patchRec.Code != http.StatusOK {
		t.Fatalf("patch backup status = %d, want 200: %s", patchRec.Code, patchRec.Body.String())
	}
	var patched backupResponse
	if err := json.Unmarshal(patchRec.Body.Bytes(), &patched); err != nil {
		t.Fatal(err)
	}
	if patched.Compression != "off" || patched.LimitUpload != 0 || patched.LimitDownload != 2048 ||
		patched.ReadConcurrency != 4 || !patched.ExcludeCaches || !patched.OneFileSystem ||
		patched.Host != "web-01" || patched.ExcludeLargerThan != "100M" {
		t.Fatalf("patched backup mismatch: %+v", patched)
	}

	// Defaults when omitted.
	defRec := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name":    "bak-defaults",
		"repo_id": repo.ID,
		"sources": []string{srcDir},
	})
	if defRec.Code != http.StatusCreated {
		t.Fatalf("create default backup status = %d, want 201: %s", defRec.Code, defRec.Body.String())
	}
	var def backupResponse
	if err := json.Unmarshal(defRec.Body.Bytes(), &def); err != nil {
		t.Fatal(err)
	}
	if def.Compression != "auto" || def.LimitUpload != 0 || def.LimitDownload != 0 ||
		def.ReadConcurrency != 0 || def.ExcludeCaches || def.OneFileSystem || def.SkipIfUnchanged {
		t.Fatalf("default backup mismatch: %+v", def)
	}

	// Validation rejects invalid values on both create and patch without echoing sentinels.
	const sentinel = "SENSITIVE-REST-VAL-99"
	invalidCases := []struct {
		name string
		body map[string]any
	}{
		{"invalid compression", map[string]any{"compression": sentinel}},
		{"invalid exclude_larger_than", map[string]any{"exclude_larger_than": sentinel}},
		{"negative limit_upload", map[string]any{"limit_upload": -1}},
		{"negative limit_download", map[string]any{"limit_download": -5}},
		{"read_concurrency 33", map[string]any{"read_concurrency": 33}},
		{"read_concurrency -1", map[string]any{"read_concurrency": -1}},
		{"iexcludes escape", map[string]any{"iexcludes": []string{"../" + sentinel}}},
		{"exclude_files escape", map[string]any{"exclude_files": []string{"../" + sentinel}}},
		{"exclude_if_present escape", map[string]any{"exclude_if_present": []string{"../" + sentinel}}},
		{"host control chars", map[string]any{"host": "bad\n" + sentinel}},
	}
	for _, tc := range invalidCases {
		t.Run("create-"+tc.name, func(t *testing.T) {
			payload := map[string]any{"name": "bad", "repo_id": repo.ID, "sources": []string{srcDir}}
			for k, v := range tc.body {
				payload[k] = v
			}
			rec := env.request(http.MethodPost, "/api/v1/backups", payload)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), sentinel) {
				t.Fatalf("response leaked sentinel %q: %s", sentinel, rec.Body.String())
			}
		})
		t.Run("patch-"+tc.name, func(t *testing.T) {
			rec := env.request(http.MethodPatch, "/api/v1/backups/"+created.ID, tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), sentinel) {
				t.Fatalf("response leaked sentinel %q: %s", sentinel, rec.Body.String())
			}
		})
	}
}
