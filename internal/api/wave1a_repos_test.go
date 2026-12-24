package api

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/store"
)

func wave1aImplEnvContains(repoEnv []string, want string) bool {
	for _, entry := range repoEnv {
		if entry == want {
			return true
		}
	}
	return false
}

func TestWave1AImplRepositoryRESTAuthCreateUpdateAndEnv(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	const (
		repoPassword  = "repo-master-secret"
		restUsername  = "rest-user"
		restPassword  = "rest-basic-secret"
		restPassword2 = "rest-basic-secret-2"
	)
	rec := env.request(http.MethodPost, "/api/v1/repos", map[string]any{
		"name":              "rest-repo",
		"type":              "rest",
		"location":          "https://restic.example.com/repo",
		"origin":            "init",
		"password":          repoPassword,
		"rest_auth_enabled": true,
		"rest_username":     restUsername,
		"rest_password":     restPassword,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create rest status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), restPassword) || strings.Contains(rec.Body.String(), "rest_password") {
		t.Fatalf("create response leaks REST password: %s", rec.Body.String())
	}
	var created repositoryResponse
	decodeBody(t, rec, &created)
	if created.Type != "rest" || !created.RestAuthEnabled || created.RestUsername != restUsername ||
		created.Password != maskedPassword || created.LastStatus != store.RepoHealthNeverChecked {
		t.Fatalf("created repository = %+v", created)
	}
	env.restic.mu.Lock()
	if len(env.restic.initCalls) != 1 {
		t.Fatalf("init calls = %d, want 1", len(env.restic.initCalls))
	}
	initRepo := env.restic.initCalls[0].repo
	env.restic.mu.Unlock()
	if !wave1aImplEnvContains(initRepo.Env, "RESTIC_REST_USERNAME="+restUsername) ||
		!wave1aImplEnvContains(initRepo.Env, "RESTIC_REST_PASSWORD="+restPassword) {
		t.Fatalf("restic init env = %v, want REST Basic Auth env", initRepo.Env)
	}
	if strings.Contains(initRepo.Location, restPassword) || strings.Contains(initRepo.Password, restPassword) {
		t.Fatalf("REST credentials leaked into core.Repository fields: %+v", initRepo)
	}
	stored, err := env.store.GetRepository(t.Context(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	decryptedRest, err := env.store.DecryptRepositoryRestPassword(stored)
	if err != nil || string(decryptedRest) != restPassword {
		t.Fatalf("stored REST password decrypt = %q, %v", decryptedRest, err)
	}
	originalRestCiphertext := string(stored.RestPassword)

	// Change username only: sealed REST password is preserved.
	patched := env.request(http.MethodPatch, "/api/v1/repos/"+created.ID, map[string]any{
		"rest_username": "rest-user-2",
	})
	if patched.Code != http.StatusOK {
		t.Fatalf("patch username status = %d: %s", patched.Code, patched.Body.String())
	}
	var patchedBody repositoryResponse
	decodeBody(t, patched, &patchedBody)
	if patchedBody.RestUsername != "rest-user-2" || !patchedBody.RestAuthEnabled {
		t.Fatalf("patched repository = %+v", patchedBody)
	}
	stored, _ = env.store.GetRepository(t.Context(), created.ID)
	if string(stored.RestPassword) != originalRestCiphertext {
		t.Fatal("username-only update changed sealed REST password")
	}
	if again, err := env.store.DecryptRepositoryRestPassword(stored); err != nil || string(again) != restPassword {
		t.Fatalf("preserved REST password decrypt = %q, %v", again, err)
	}

	// Explicit new REST password reseals.
	rotated := env.request(http.MethodPatch, "/api/v1/repos/"+created.ID, map[string]any{
		"rest_password": restPassword2,
	})
	if rotated.Code != http.StatusOK {
		t.Fatalf("rotate rest password status = %d: %s", rotated.Code, rotated.Body.String())
	}
	if strings.Contains(rotated.Body.String(), restPassword2) {
		t.Fatalf("rotate response leaks REST password: %s", rotated.Body.String())
	}
	stored, _ = env.store.GetRepository(t.Context(), created.ID)
	if string(stored.RestPassword) == originalRestCiphertext {
		t.Fatal("explicit REST password did not reseal")
	}
	if got, err := env.store.DecryptRepositoryRestPassword(stored); err != nil || string(got) != restPassword2 {
		t.Fatalf("rotated REST password decrypt = %q, %v", got, err)
	}

	// rest_auth_enabled=true may omit password when one is already stored.
	keep := env.request(http.MethodPatch, "/api/v1/repos/"+created.ID, map[string]any{
		"rest_auth_enabled": true,
	})
	if keep.Code != http.StatusOK {
		t.Fatalf("enable keep status = %d: %s", keep.Code, keep.Body.String())
	}

	// Disabling clears username and sealed password.
	disabled := env.request(http.MethodPatch, "/api/v1/repos/"+created.ID, map[string]any{
		"rest_auth_enabled": false,
	})
	if disabled.Code != http.StatusOK {
		t.Fatalf("disable status = %d: %s", disabled.Code, disabled.Body.String())
	}
	var disabledBody repositoryResponse
	decodeBody(t, disabled, &disabledBody)
	if disabledBody.RestAuthEnabled || disabledBody.RestUsername != "" {
		t.Fatalf("disabled response = %+v", disabledBody)
	}
	stored, _ = env.store.GetRepository(t.Context(), created.ID)
	if stored.RestUsername != "" || !stored.RestPassword.Empty() {
		t.Fatalf("disabled stored rest auth = username %q sealed %d", stored.RestUsername, len(stored.RestPassword))
	}

	// Enabling again requires a password because none is stored.
	missingPass := env.request(http.MethodPatch, "/api/v1/repos/"+created.ID, map[string]any{
		"rest_auth_enabled": true,
		"rest_username":     "u",
	})
	if missingPass.Code != http.StatusBadRequest {
		t.Fatalf("enable without password status = %d, want 400: %s", missingPass.Code, missingPass.Body.String())
	}
	// Username is required when enabling.
	missingUser := env.request(http.MethodPatch, "/api/v1/repos/"+created.ID, map[string]any{
		"rest_auth_enabled": true,
		"rest_password":     "p",
	})
	if missingUser.Code != http.StatusBadRequest {
		t.Fatalf("enable without username status = %d, want 400: %s", missingUser.Code, missingUser.Body.String())
	}
}

func TestWave1AImplRepositoryRESTAuthValidationAndSanitization(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	localCases := []map[string]any{
		{"name": "l1", "type": "local", "location": "/srv/restic/l1", "origin": "init", "password": "p", "rest_auth_enabled": true},
		{"name": "l2", "type": "local", "location": "/srv/restic/l2", "origin": "init", "password": "p", "rest_username": "u"},
		{"name": "l3", "type": "local", "location": "/srv/restic/l3", "origin": "init", "password": "p", "rest_password": "secret"},
	}
	for i, payload := range localCases {
		rec := env.request(http.MethodPost, "/api/v1/repos", payload)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("local rest auth case %d status = %d, want 400: %s", i, rec.Code, rec.Body.String())
		}
	}
	restCases := []map[string]any{
		{"name": "r1", "type": "rest", "location": "https://restic.example.com/r1", "origin": "init", "password": "p", "rest_auth_enabled": true},
		{"name": "r2", "type": "rest", "location": "https://restic.example.com/r2", "origin": "init", "password": "p", "rest_auth_enabled": true, "rest_username": "u"},
		{"name": "r3", "type": "rest", "location": "https://restic.example.com/r3", "origin": "init", "password": "p", "rest_username": "u", "rest_password": "secret"},
	}
	for i, payload := range restCases {
		rec := env.request(http.MethodPost, "/api/v1/repos", payload)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("rest auth validation case %d status = %d, want 400: %s", i, rec.Code, rec.Body.String())
		}
	}
	// Local PATCH cannot configure REST auth; differing location is rejected.
	repository := env.createRepositoryViaStore("local-rest-patch", "/srv/restic/local", "p")
	for _, payload := range []map[string]any{
		{"rest_auth_enabled": true},
		{"rest_username": "u"},
		{"rest_password": "x"},
		{"location": "/srv/restic/other"},
	} {
		rec := env.request(http.MethodPatch, "/api/v1/repos/"+repository.ID, payload)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("local PATCH %v status = %d, want 400: %s", payload, rec.Code, rec.Body.String())
		}
	}
	// Same location is allowed as a no-op.
	if rec := env.request(http.MethodPatch, "/api/v1/repos/"+repository.ID, map[string]any{"location": "/srv/restic/local"}); rec.Code != http.StatusOK {
		t.Fatalf("same local location status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	// Failure sanitizes both repository and REST passwords from errors.
	const (
		repoPass = "repo-pass-leaky"
		restPass = "rest-pass-leaky"
	)
	env.restic.initErr = errors.New("restic init failed with " + repoPass + " and " + restPass)
	rec := env.request(http.MethodPost, "/api/v1/repos", map[string]any{
		"name": "leaky-rest", "type": "rest", "location": "https://restic.example.com/leaky",
		"origin": "init", "password": repoPass,
		"rest_auth_enabled": true, "rest_username": "u", "rest_password": restPass,
	})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("failed init status = %d, want 422: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), repoPass) || strings.Contains(rec.Body.String(), restPass) {
		t.Fatalf("failed init response leaks credentials: %s", rec.Body.String())
	}
}

func TestWave1AImplRepositoryTokenAlwaysAppendOnlyAndMasked(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("token-append-only", "/srv/restic/tokens", "p")
	rec := env.request(http.MethodPost, "/api/v1/repos/"+repository.ID+"/tokens", map[string]any{
		"name":        "agent",
		"append_only": false,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create token status = %d: %s", rec.Code, rec.Body.String())
	}
	var created tokenResponse
	decodeBody(t, rec, &created)
	if !created.AppendOnly {
		t.Fatal("created token append_only = false, want true")
	}
	if !strings.HasPrefix(created.Token, "drey_rp_") || len(created.Token) != 51 {
		t.Fatalf("token = %q, want drey_rp_ 51 chars", created.Token)
	}
	wantMasked := "drey_rp_••••" + created.Token[len("drey_rp_"):len("drey_rp_")+4]
	if created.Masked != wantMasked {
		t.Fatalf("masked = %q, want %q", created.Masked, wantMasked)
	}
	stored, err := env.store.GetRepoToken(t.Context(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !stored.AppendOnly {
		t.Fatal("stored token append_only = false, want true")
	}
	if stored.Masked() != wantMasked {
		t.Fatalf("stored Masked() = %q, want %q", stored.Masked(), wantMasked)
	}
}

func TestWave1AImplSourceMissingPathsOnlyOnDetail(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	existing := t.TempDir()
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	created := env.request(http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "detail-source", "paths": []string{existing, missing},
	})
	if created.Code != http.StatusCreated {
		t.Fatalf("create source status = %d: %s", created.Code, created.Body.String())
	}
	var source sourceResponse
	decodeBody(t, created, &source)
	if len(source.MissingPaths) != 0 {
		t.Fatalf("create response unexpectedly computed missing paths: %+v", source.MissingPaths)
	}
	detail := env.request(http.MethodGet, "/api/v1/sources/"+source.ID, nil)
	if detail.Code != http.StatusOK {
		t.Fatalf("get source status = %d: %s", detail.Code, detail.Body.String())
	}
	var got sourceResponse
	decodeBody(t, detail, &got)
	if len(got.MissingPaths) != 1 || got.MissingPaths[0] != missing {
		t.Fatalf("missing_paths = %v, want [%s]", got.MissingPaths, missing)
	}
	list := env.request(http.MethodGet, "/api/v1/sources", nil)
	if strings.Contains(list.Body.String(), "missing_paths") {
		t.Fatalf("list source response should not compute missing_paths: %s", list.Body.String())
	}
	// Updating to a non-existent path is still allowed.
	updated := env.request(http.MethodPut, "/api/v1/sources/"+source.ID, map[string]any{
		"paths": []string{filepath.Join(t.TempDir(), "also-missing")},
	})
	if updated.Code != http.StatusOK {
		t.Fatalf("update source to missing path status = %d, want 200: %s", updated.Code, updated.Body.String())
	}
}

func TestWave1AImplFSTreeRegularFileSizes(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "empty.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	content := []byte("hello")
	if err := os.WriteFile(filepath.Join(root, "data.txt"), content, 0o600); err != nil {
		t.Fatal(err)
	}
	env := newTestEnv(t, func(cfg *Config) { cfg.BrowseRoots = []string{root} })
	rec := env.request(http.MethodGet, fsTreeURL(root, true), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("fs tree status = %d: %s", rec.Code, rec.Body.String())
	}
	var body fsTreeResponse
	decodeBody(t, rec, &body)
	byName := map[string]fsTreeEntry{}
	for _, entry := range body.Entries {
		byName[entry.Name] = entry
	}
	if dir, ok := byName["dir"]; !ok || dir.Size != nil {
		t.Fatalf("dir entry = %+v, want nil size", dir)
	}
	if empty, ok := byName["empty.txt"]; !ok || empty.Size == nil || *empty.Size != 0 {
		t.Fatalf("empty file entry = %+v, want non-nil size 0", empty)
	}
	if data, ok := byName["data.txt"]; !ok || data.Size == nil || *data.Size != int64(len(content)) {
		t.Fatalf("data file entry = %+v, want size %d", data, len(content))
	}
}

func TestWave1AImplRepositoryRestAuthYAMLImportRenderUpdate(t *testing.T) {
	env := newTestEnv(t)
	const (
		repoPass = "yaml-repo-password"
		restPass = "yaml-rest-password"
	)
	yamlDoc := `version: 1
name: rest-yaml
type: rest
location: https://restic.example.com/yaml
password: ` + repoPass + `
rest_auth_enabled: true
rest_username: yaml-user
rest_password: ` + restPass + `
`
	created := env.request(http.MethodPost, "/api/v1/repos/yaml", map[string]any{"yaml": yamlDoc})
	if created.Code != http.StatusCreated {
		t.Fatalf("import repository YAML status = %d: %s", created.Code, created.Body.String())
	}
	if strings.Contains(created.Body.String(), restPass) || strings.Contains(created.Body.String(), repoPass) {
		t.Fatalf("import response leaks secret: %s", created.Body.String())
	}
	var body repositoryResponse
	decodeBody(t, created, &body)
	if body.Type != "rest" || !body.RestAuthEnabled || body.RestUsername != "yaml-user" {
		t.Fatalf("imported repository = %+v", body)
	}
	stored, err := env.store.GetRepository(t.Context(), body.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := env.store.DecryptRepositoryRestPassword(stored); err != nil || string(got) != restPass {
		t.Fatalf("imported REST password = %q, %v", got, err)
	}
	env.restic.mu.Lock()
	initRepo := env.restic.initCalls[len(env.restic.initCalls)-1].repo
	env.restic.mu.Unlock()
	if !wave1aImplEnvContains(initRepo.Env, "RESTIC_REST_USERNAME=yaml-user") ||
		!wave1aImplEnvContains(initRepo.Env, "RESTIC_REST_PASSWORD="+restPass) {
		t.Fatalf("YAML onboarding init env = %v", initRepo.Env)
	}

	exported := env.request(http.MethodGet, "/api/v1/repos/"+body.ID+"/yaml", nil)
	if exported.Code != http.StatusOK {
		t.Fatalf("export YAML status = %d: %s", exported.Code, exported.Body.String())
	}
	var doc yamlDocumentResponse
	decodeBody(t, exported, &doc)
	if strings.Contains(doc.YAML, restPass) || strings.Contains(doc.YAML, repoPass) ||
		strings.Contains(doc.YAML, "rest_password") || strings.Contains(doc.YAML, "password:") {
		t.Fatalf("exported YAML leaks secrets:\n%s", doc.YAML)
	}
	if !strings.Contains(doc.YAML, "rest_auth_enabled: true") || !strings.Contains(doc.YAML, "rest_username: yaml-user") {
		t.Fatalf("exported YAML missing rest auth metadata:\n%s", doc.YAML)
	}

	// Re-applying exported YAML preserves the sealed REST password.
	beforeCiphertext := string(stored.RestPassword)
	reapply := `version: 1
name: rest-yaml-renamed
type: rest
location: https://restic.example.com/yaml
rest_auth_enabled: true
rest_username: yaml-user-2
`
	updated := env.request(http.MethodPut, "/api/v1/repos/"+body.ID+"/yaml", map[string]any{"yaml": reapply})
	if updated.Code != http.StatusOK {
		t.Fatalf("update repository YAML status = %d: %s", updated.Code, updated.Body.String())
	}
	stored, _ = env.store.GetRepository(t.Context(), body.ID)
	if stored.Name != "rest-yaml-renamed" || stored.RestUsername != "yaml-user-2" ||
		string(stored.RestPassword) != beforeCiphertext {
		t.Fatalf("YAML update did not preserve password/apply username: %+v", stored)
	}

	// Disabling via YAML clears stored rest auth.
	disabledYAML := `version: 1
name: rest-yaml-renamed
type: rest
location: https://restic.example.com/yaml
`
	disabled := env.request(http.MethodPut, "/api/v1/repos/"+body.ID+"/yaml", map[string]any{"yaml": disabledYAML})
	if disabled.Code != http.StatusOK {
		t.Fatalf("disable repository YAML status = %d: %s", disabled.Code, disabled.Body.String())
	}
	stored, _ = env.store.GetRepository(t.Context(), body.ID)
	if stored.RestUsername != "" || !stored.RestPassword.Empty() {
		t.Fatalf("YAML disable left rest auth: %+v", stored)
	}

	// env:// resolution works for rest_password.
	t.Setenv("DREY_SECRET_REST_YAML", "env-rest-secret")
	envYAML := `version: 1
name: rest-yaml-env
type: rest
location: https://restic.example.com/env
password: ` + repoPass + `
rest_auth_enabled: true
rest_username: env-user
rest_password: env://DREY_SECRET_REST_YAML
`
	envCreated := env.request(http.MethodPost, "/api/v1/repos/yaml", map[string]any{"yaml": envYAML})
	if envCreated.Code != http.StatusCreated {
		t.Fatalf("env rest_password import status = %d: %s", envCreated.Code, envCreated.Body.String())
	}
	var envBody repositoryResponse
	decodeBody(t, envCreated, &envBody)
	stored, _ = env.store.GetRepository(t.Context(), envBody.ID)
	if got, err := env.store.DecryptRepositoryRestPassword(stored); err != nil || string(got) != "env-rest-secret" {
		t.Fatalf("env resolved REST password = %q, %v", got, err)
	}

	// Local YAML with rest auth is rejected.
	localYAML := `version: 1
name: local-rest-invalid
type: local
location: ` + t.TempDir() + `
password: p
rest_auth_enabled: true
rest_username: u
rest_password: x
`
	if rec := env.request(http.MethodPost, "/api/v1/repos/yaml", map[string]any{"yaml": localYAML}); rec.Code != http.StatusBadRequest {
		t.Fatalf("local YAML rest auth status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	// REST credential fields without rest_auth_enabled: true are rejected.
	missingFlagYAML := `version: 1
name: rest-flag-missing
type: rest
location: https://restic.example.com/flag
password: ` + repoPass + `
rest_username: flag-user
rest_password: ` + restPass + `
`
	if rec := env.request(http.MethodPost, "/api/v1/repos/yaml", map[string]any{"yaml": missingFlagYAML}); rec.Code != http.StatusBadRequest {
		t.Fatalf("rest creds without rest_auth_enabled status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	// Update YAML with rest credentials but no rest_auth_enabled is rejected too.
	updateMissingFlagYAML := `version: 1
name: rest-yaml-renamed
type: rest
location: https://restic.example.com/yaml
rest_username: flag-user
rest_password: ` + restPass + `
`
	if rec := env.request(http.MethodPut, "/api/v1/repos/"+body.ID+"/yaml", map[string]any{"yaml": updateMissingFlagYAML}); rec.Code != http.StatusBadRequest {
		t.Fatalf("update rest creds without rest_auth_enabled status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestWave1AImplUpdateRepositoryYAMLLocalLocationLocked(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	existingLocation := "/srv/restic/yaml-local-lock"
	repository := env.createRepositoryViaStore("yaml-local-lock", existingLocation, "p")
	moveYAML := `version: 1
name: yaml-local-lock
type: local
location: /srv/restic/yaml-local-moved
`
	rec := env.request(http.MethodPut, "/api/v1/repos/"+repository.ID+"/yaml", map[string]any{"yaml": moveYAML})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("YAML local location change status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	stored, err := env.store.GetRepository(t.Context(), repository.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Location != existingLocation {
		t.Fatalf("YAML rejected move still changed location: %q", stored.Location)
	}
	sameYAML := `version: 1
name: yaml-local-lock
type: local
location: /srv/restic//yaml-local-lock/
`
	if rec := env.request(http.MethodPut, "/api/v1/repos/"+repository.ID+"/yaml", map[string]any{"yaml": sameYAML}); rec.Code != http.StatusOK {
		t.Fatalf("YAML same normalized local location status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}
