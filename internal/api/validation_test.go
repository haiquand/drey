package api

import (
	"net/http"
	"runtime"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/store"
)

func TestRepositoryNameValidation(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	invalid := map[string]string{
		"parent traversal": "../evil",
		"nested traversal": "a/../b",
		"slash":            "a/b",
		"space":            "with space",
		"leading dot":      ".hidden",
		"leading dash":     "-dash",
		"too long":         strings.Repeat("a", 65),
		"empty":            "   ",
		"newline":          "line\nbreak",
	}
	for name, repoName := range invalid {
		t.Run(name, func(t *testing.T) {
			rec := env.request(http.MethodPost, "/api/v1/repos", map[string]any{
				"name":     repoName,
				"type":     "local",
				"location": "/srv/restic/" + name,
				"origin":   "init",
				"password": "password",
			})
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
		})
	}

	valid := []string{"ok.name_1-2", "A", strings.Repeat("a", 64), "0numeric"}
	for i, repoName := range valid {
		rec := env.request(http.MethodPost, "/api/v1/repos", map[string]any{
			"name":     repoName,
			"type":     "local",
			"location": "/srv/restic/valid-" + string(rune('a'+i)),
			"origin":   "init",
			"password": "password",
		})
		if rec.Code != http.StatusCreated {
			t.Fatalf("name %q status = %d, want 201: %s", repoName, rec.Code, rec.Body.String())
		}
	}
}

func TestRepositoryLocationValidation(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	tests := map[string]struct {
		repoType     string
		origin       string
		location     string
		status       int
		wantLocation string
	}{
		"relative local path":          {"local", "init", "srv/restic/repo", http.StatusBadRequest, ""},
		"local traversal":              {"local", "init", "/srv/../etc", http.StatusBadRequest, ""},
		"local traversal at end":       {"local", "init", "/srv/restic/../../etc", http.StatusBadRequest, ""},
		"local dotdot only":            {"local", "init", "..", http.StatusBadRequest, ""},
		"local nul byte":               {"local", "init", "/srv/restic/\x00repo", http.StatusBadRequest, ""},
		"local control character":      {"local", "init", "/srv/restic/\x01repo", http.StatusBadRequest, ""},
		"local empty":                  {"local", "init", "  ", http.StatusBadRequest, ""},
		"rest with credentials":        {"rest", "init", "https://user:password@restic.example.com/repo/", http.StatusBadRequest, ""},
		"rest prefix with credentials": {"rest", "init", "rest:https://user:password@restic.example.com/repo/", http.StatusBadRequest, ""},
		"rest bad scheme":              {"rest", "init", "ftp://restic.example.com/repo/", http.StatusBadRequest, ""},
		"rest without host":            {"rest", "init", "https://", http.StatusBadRequest, ""},
		"rest not a url":               {"rest", "init", "not a url", http.StatusBadRequest, ""},
		"rest control character":       {"rest", "init", "https://restic.example.com/\x01repo/", http.StatusBadRequest, ""},
		// restic 0.18 only accepts REST repositories with the "rest:" selector,
		// so a bare https:// location is normalised before it is stored.
		"valid rest":           {"rest", "init", "https://restic.example.com/drey/", http.StatusCreated, "rest:https://restic.example.com/drey/"},
		"valid rest prefix":    {"rest", "init", "rest:https://restic.example.com/drey2/", http.StatusCreated, "rest:https://restic.example.com/drey2/"},
		"valid rest with path": {"rest", "init", "rest:http://127.0.0.1:8000/repo", http.StatusCreated, "rest:http://127.0.0.1:8000/repo"},
		"valid local":          {"local", "init", "/srv/restic/location-ok", http.StatusCreated, "/srv/restic/location-ok"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			rec := env.request(http.MethodPost, "/api/v1/repos", map[string]any{
				"name":     "loc-" + strings.ReplaceAll(name, " ", "-"),
				"type":     tc.repoType,
				"location": tc.location,
				"origin":   tc.origin,
				"password": "location-password",
			})
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), "location-password") {
				t.Fatalf("response leaks the password: %s", rec.Body.String())
			}
			if tc.status != http.StatusCreated {
				return
			}
			var body repositoryResponse
			decodeBody(t, rec, &body)
			if strings.Contains(body.Location, "@") {
				t.Fatalf("stored location exposes credentials: %q", body.Location)
			}
			if tc.wantLocation != "" && body.Location != tc.wantLocation {
				t.Fatalf("location = %q, want %q", body.Location, tc.wantLocation)
			}
			if tc.repoType == "rest" && !strings.HasPrefix(body.Location, "rest:") {
				t.Fatalf("stored rest location = %q, want the rest: selector", body.Location)
			}
		})
	}
}

func TestRepositoryLocationIsCleaned(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	rec := env.request(http.MethodPost, "/api/v1/repos", map[string]any{
		"name":     "cleaned",
		"type":     "local",
		"location": "/srv/restic//nested/../nested/",
		"origin":   "init",
		"password": "password",
	})
	// ".." is rejected outright, even when it would clean up safely.
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("traversal status = %d, want 400", rec.Code)
	}

	clean := env.request(http.MethodPost, "/api/v1/repos", map[string]any{
		"name":     "cleaned",
		"type":     "local",
		"location": "/srv/restic//cleaned/",
		"origin":   "init",
		"password": "password",
	})
	if clean.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", clean.Code, clean.Body.String())
	}
	var body repositoryResponse
	decodeBody(t, clean, &body)
	if body.Location != "/srv/restic/cleaned" {
		t.Fatalf("location = %q, want the cleaned path", body.Location)
	}
}

func TestUpdateRepositoryLocationValidation(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("patch-location", "/srv/restic/patch", "p")

	for name, location := range map[string]string{
		"relative":  "srv/elsewhere",
		"traversal": "/srv/../etc",
		"nul":       "/srv/\x00",
		"control":   "/srv/\x01",
	} {
		t.Run(name, func(t *testing.T) {
			rec := env.request(http.MethodPatch, "/api/v1/repos/"+repository.ID, map[string]any{"location": location})
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
		})
	}

	// A local repository location cannot be changed; an equal value is a no-op.
	same := env.request(http.MethodPatch, "/api/v1/repos/"+repository.ID, map[string]any{"location": "/srv/restic/patch"})
	if same.Code != http.StatusOK {
		t.Fatalf("same location status = %d, want 200: %s", same.Code, same.Body.String())
	}
	if changed := env.request(http.MethodPatch, "/api/v1/repos/"+repository.ID, map[string]any{"location": "/srv/restic//moved/"}); changed.Code != http.StatusBadRequest {
		t.Fatalf("local location change status = %d, want 400: %s", changed.Code, changed.Body.String())
	}

	restRepo, err := env.store.CreateRepository(t.Context(), store.CreateRepositoryParams{
		Name: "rest-patch", Type: store.RepoTypeREST, Location: "https://restic.example.com/repo",
		Origin: store.RepoOriginAttach, Password: []byte("p"),
	})
	if err != nil {
		t.Fatalf("CreateRepository(rest) error = %v", err)
	}
	ok := env.request(http.MethodPatch, "/api/v1/repos/"+restRepo.ID, map[string]any{"location": "https://restic.example.com//moved/"})
	if ok.Code != http.StatusOK {
		t.Fatalf("rest location status = %d, want 200: %s", ok.Code, ok.Body.String())
	}
	var body repositoryResponse
	decodeBody(t, ok, &body)
	if body.Location != "rest:https://restic.example.com//moved/" {
		t.Fatalf("location = %q, want canonical rest URL", body.Location)
	}

	// Names are validated on update as well.
	if got := env.request(http.MethodPatch, "/api/v1/repos/"+repository.ID, map[string]any{"name": "bad name"}).Code; got != http.StatusBadRequest {
		t.Fatalf("unsafe name status = %d, want 400", got)
	}
}

func TestBackupSourcesValidation(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("backup-source-validation", "/srv/restic/pv", "p")

	invalid := map[string][]string{
		"relative":        {"data"},
		"traversal":       {"/data/../etc"},
		"traversal only":  {".."},
		"nul":             {"/data\x00"},
		"control":         {"/data\x01"},
		"empty entry":     {""},
		"one bad of many": {"/data", "../etc"},
	}
	for name, sources := range invalid {
		t.Run(name, func(t *testing.T) {
			rec := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
				"name":    "backup-" + strings.ReplaceAll(name, " ", "-"),
				"repo_id": repository.ID,
				"sources": sources,
			})
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
		})
	}

	created := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name":     "backup-valid",
		"repo_id":  repository.ID,
		"sources":  []string{"/data//nested/", "/var/backups"},
		"excludes": []string{"*.tmp", "/cache/**"},
	})
	if created.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", created.Code, created.Body.String())
	}
	var backup backupResponse
	decodeBody(t, created, &backup)
	if backup.Sources[0] != "/data/nested" {
		t.Fatalf("sources = %v, want the cleaned path first", backup.Sources)
	}
	if backup.Excludes[0] != "*.tmp" {
		t.Fatalf("excludes = %v, want the pattern preserved", backup.Excludes)
	}

	// PATCH goes through the same validation.
	if got := env.request(http.MethodPatch, "/api/v1/backups/"+backup.ID, map[string]any{"sources": []string{"relative"}}).Code; got != http.StatusBadRequest {
		t.Fatalf("patch relative source status = %d, want 400", got)
	}
	if got := env.request(http.MethodPatch, "/api/v1/backups/"+backup.ID, map[string]any{"sources": []string{"/data/../etc"}}).Code; got != http.StatusBadRequest {
		t.Fatalf("patch traversal source status = %d, want 400", got)
	}
	patched := env.request(http.MethodPatch, "/api/v1/backups/"+backup.ID, map[string]any{"sources": []string{"/srv//data/"}})
	if patched.Code != http.StatusOK {
		t.Fatalf("patch valid source status = %d, want 200: %s", patched.Code, patched.Body.String())
	}
	var patchedBackup backupResponse
	decodeBody(t, patched, &patchedBackup)
	if patchedBackup.Sources[0] != "/srv/data" {
		t.Fatalf("patched sources = %v, want /srv/data", patchedBackup.Sources)
	}
}

func TestBackupExcludesValidation(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("backup-exclude-validation", "/srv/restic/pe", "p")

	for name, excludes := range map[string][]string{
		"nul":                 {"bad\x00pattern"},
		"control":             {"bad\x01pattern"},
		"newline":             {"line\nbreak"},
		"empty item":          {""},
		"parent traversal":    {"../secret"},
		"embedded traversal":  {"/data/../../etc"},
		"middle traversal":    {"foo/../bar"},
		"traversal only":      {".."},
		"mixed valid/invalid": {"*.tmp", "../secret"},
	} {
		t.Run(name, func(t *testing.T) {
			rec := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
				"name":     "exclude-" + strings.ReplaceAll(name, " ", "-"),
				"repo_id":  repository.ID,
				"sources":  []string{"/data"},
				"excludes": excludes,
			})
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestRemoteBackupSourcesValidationOSAgnostic(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("remote-path-validation", "/srv/restic/remote-path-validation", "p")

	agentRec := env.request(http.MethodPost, "/api/v1/agents", map[string]any{"name": "windows-agent"})
	if agentRec.Code != http.StatusCreated {
		t.Fatalf("create agent status = %d: %s", agentRec.Code, agentRec.Body.String())
	}
	var agent agentResponse
	decodeBody(t, agentRec, &agent)

	wantSources := []string{`C:\Users\Alice\Documents`, "D:/Data/photos", "/posix/data//nested/"}
	wantCleaned := []string{`C:\Users\Alice\Documents`, "D:/Data/photos", "/posix/data/nested"}
	created := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name":     "remote-windows-paths",
		"repo_id":  repository.ID,
		"agent_id": agent.ID,
		"sources":  wantSources,
	})
	if created.Code != http.StatusCreated {
		t.Fatalf("create remote backup status = %d, want 201: %s", created.Code, created.Body.String())
	}
	var createdBackup backupResponse
	decodeBody(t, created, &createdBackup)
	if len(createdBackup.Sources) != len(wantCleaned) {
		t.Fatalf("sources = %v, want %v", createdBackup.Sources, wantCleaned)
	}
	for i, want := range wantCleaned {
		if createdBackup.Sources[i] != want {
			t.Fatalf("sources[%d] = %q, want %q", i, createdBackup.Sources[i], want)
		}
	}

	patched := env.request(http.MethodPatch, "/api/v1/backups/"+createdBackup.ID, map[string]any{
		"sources": []string{`E:\Archive\Data`, "C:/More/Data"},
	})
	if patched.Code != http.StatusOK {
		t.Fatalf("patch remote windows sources status = %d, want 200: %s", patched.Code, patched.Body.String())
	}
	var patchedBackup backupResponse
	decodeBody(t, patched, &patchedBackup)
	if len(patchedBackup.Sources) != 2 || patchedBackup.Sources[0] != `E:\Archive\Data` ||
		patchedBackup.Sources[1] != "C:/More/Data" {
		t.Fatalf("patched remote sources = %v", patchedBackup.Sources)
	}

	for name, sources := range map[string][]string{
		"drive relative":      {`C:relative`},
		"windows traversal":   {`C:\Users\..\etc`},
		"posix traversal":     {"/data/../etc"},
		"relative path":       {"relative/path"},
		"empty source string": {""},
	} {
		t.Run(name, func(t *testing.T) {
			rec := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
				"name":     "remote-invalid-" + strings.ReplaceAll(name, " ", "-"),
				"repo_id":  repository.ID,
				"agent_id": agent.ID,
				"sources":  sources,
			})
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
		})
	}

	// Local backups keep strict filepath.IsAbs semantics: a Windows drive path
	// must not be accepted on a non-Windows Server.
	if runtime.GOOS != "windows" {
		local := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
			"name":    "local-windows-path-rejected",
			"repo_id": repository.ID,
			"sources": []string{`C:\Users\Alice\Documents`},
		})
		if local.Code != http.StatusBadRequest {
			t.Fatalf("local windows path status = %d, want 400: %s", local.Code, local.Body.String())
		}
	}
}
