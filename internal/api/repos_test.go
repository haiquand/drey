package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/store"
)

func TestCreateRepositoryInit(t *testing.T) {
	env := newTestEnv(t)
	rec := env.request(http.MethodPost, "/api/v1/repos", map[string]any{
		"name":     "prod",
		"type":     "local",
		"location": "/srv/restic/prod",
		"origin":   "init",
		"password": "init-secret",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body.String())
	}

	_, verify, _, _ := env.restic.counts()
	if verify != 0 {
		t.Fatalf("verify calls = %d, want 0 for origin=init", verify)
	}
	env.restic.mu.Lock()
	initCalls := append([]initCall(nil), env.restic.initCalls...)
	env.restic.mu.Unlock()
	if len(initCalls) != 1 {
		t.Fatalf("init calls = %d, want 1", len(initCalls))
	}
	if initCalls[0].repo.Location != "/srv/restic/prod" || initCalls[0].repo.Password != "init-secret" {
		t.Fatalf("init call = %+v, want the request location and password", initCalls[0])
	}

	if len(env.invalidated) != 1 || env.invalidated[0] != "prod" {
		t.Fatalf("invalidated = %v, want [prod]", env.invalidated)
	}

	var body repositoryResponse
	decodeBody(t, rec, &body)
	if body.Name != "prod" || body.Origin != "init" || body.ManagedBy != store.DefaultManagedBy {
		t.Fatalf("response = %+v", body)
	}
	if body.Password != maskedPassword {
		t.Fatalf("password = %q, want %q", body.Password, maskedPassword)
	}
	if strings.Contains(rec.Body.String(), "init-secret") {
		t.Fatalf("response leaks the password: %s", rec.Body.String())
	}
}

func TestCreateRepositoryAttach(t *testing.T) {
	env := newTestEnv(t)
	rec := env.request(http.MethodPost, "/api/v1/repos", map[string]any{
		"name":       "adopted",
		"type":       "local",
		"location":   "/mnt/backup/existing",
		"origin":     "attach",
		"managed_by": "gitops",
		"password":   "existing-secret",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	initCalls, verifyCalls, _, _ := env.restic.counts()
	if initCalls != 0 || verifyCalls != 1 {
		t.Fatalf("init/verify calls = %d/%d, want 0/1", initCalls, verifyCalls)
	}
	env.restic.mu.Lock()
	call := env.restic.verifyCalls[0]
	env.restic.mu.Unlock()
	if call.repo.Location != "/mnt/backup/existing" || call.repo.Password != "existing-secret" {
		t.Fatalf("verify call = %+v", call)
	}

	var body repositoryResponse
	decodeBody(t, rec, &body)
	if body.Origin != "attach" || body.ManagedBy != "gitops" {
		t.Fatalf("response = %+v", body)
	}
}

func TestCreateRepositoryValidation(t *testing.T) {
	env := newTestEnv(t)
	env.createRepositoryViaStore("taken", "/srv/restic/taken", "p")

	valid := map[string]any{
		"name":     "valid",
		"type":     "local",
		"location": "/srv/restic/valid",
		"origin":   "init",
		"password": "password",
	}
	mutations := map[string]struct {
		mutate func(map[string]any)
		status int
	}{
		"empty name":     {func(m map[string]any) { m["name"] = "  " }, http.StatusBadRequest},
		"bad type":       {func(m map[string]any) { m["type"] = "s3" }, http.StatusBadRequest},
		"empty location": {func(m map[string]any) { m["location"] = "" }, http.StatusBadRequest},
		"bad origin":     {func(m map[string]any) { m["origin"] = "adopt" }, http.StatusBadRequest},
		"empty password": {func(m map[string]any) { m["password"] = " " }, http.StatusBadRequest},
		"duplicate name": {func(m map[string]any) { m["name"] = "taken" }, http.StatusConflict},
	}
	for name, tc := range mutations {
		t.Run(name, func(t *testing.T) {
			payload := make(map[string]any, len(valid))
			for key, value := range valid {
				payload[key] = value
			}
			tc.mutate(payload)
			rec := env.request(http.MethodPost, "/api/v1/repos", payload)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body.String())
			}
		})
	}

	t.Run("invalid json", func(t *testing.T) {
		rec := env.request(http.MethodPost, "/api/v1/repos", "{not json")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("unknown field", func(t *testing.T) {
		// Huma classifies unknown fields as a request validation error (422).
		rec := env.request(http.MethodPost, "/api/v1/repos", `{"name":"x","type":"local","location":"/srv/x","origin":"init","password":"p","secret":"y"}`)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422: %s", rec.Code, rec.Body.String())
		}
	})
}

func TestCreateRepositoryResticFailureDoesNotPersist(t *testing.T) {
	env := newTestEnv(t)
	const password = "restic-password-value"
	env.restic.initErr = fmt.Errorf("restic init exited with status 1: Fatal: wrong password %s", password)

	rec := env.request(http.MethodPost, "/api/v1/repos", map[string]any{
		"name":     "failing",
		"type":     "local",
		"location": "/srv/restic/failing",
		"origin":   "init",
		"password": password,
	})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), password) {
		t.Fatalf("error response leaks the password: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), maskedPassword) {
		t.Fatalf("error response = %s, want the password masked", rec.Body.String())
	}
	if _, err := env.store.GetRepositoryByName(t.Context(), "failing"); err == nil {
		t.Fatal("failed init must not persist a repository row")
	}
}

func TestRepositoryPasswordIsAlwaysMasked(t *testing.T) {
	env := newTestEnv(t)
	const password = "never-return-this-password"
	repository := env.createRepositoryViaStore("masked", "/srv/restic/masked", password)

	detail := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID, nil)
	if detail.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", detail.Code)
	}
	list := env.request(http.MethodGet, "/api/v1/repos", nil)
	if list.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200", list.Code)
	}

	for name, rec := range map[string]string{"detail": detail.Body.String(), "list": list.Body.String()} {
		if strings.Contains(rec, password) {
			t.Fatalf("%s leaks the password: %s", name, rec)
		}
		if strings.Contains(rec, "ciphertext") || strings.Contains(rec, "password_ciphertext") {
			t.Fatalf("%s leaks ciphertext metadata: %s", name, rec)
		}
		var decoded any
		if err := json.Unmarshal([]byte(rec), &decoded); err != nil {
			t.Fatalf("%s is not JSON: %v", name, err)
		}
	}
	var body repositoryResponse
	decodeBody(t, detail, &body)
	if body.Password != maskedPassword {
		t.Fatalf("password = %q, want %q", body.Password, maskedPassword)
	}
}

func TestUpdateRepositoryInvalidatesOldAndNewNames(t *testing.T) {
	env := newTestEnv(t)
	const oldPassword = "old-password"
	repository := env.createRepositoryViaStore("old-name", "/srv/restic/old", oldPassword)

	rec := env.request(http.MethodPatch, "/api/v1/repos/"+repository.ID, map[string]any{
		"name":     "new-name",
		"location": "/srv/restic/new",
		"password": "new-password",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var body repositoryResponse
	decodeBody(t, rec, &body)
	if body.Name != "new-name" || body.Location != "/srv/restic/new" || body.Password != maskedPassword {
		t.Fatalf("response = %+v", body)
	}
	if strings.Contains(rec.Body.String(), "new-password") || strings.Contains(rec.Body.String(), oldPassword) {
		t.Fatalf("response leaks a password: %s", rec.Body.String())
	}
	want := []string{"old-name", "new-name"}
	if strings.Join(env.invalidated, ",") != strings.Join(want, ",") {
		t.Fatalf("invalidated = %v, want %v", env.invalidated, want)
	}

	// The stored password was rotated, not just echoed.
	stored, err := env.store.GetRepository(t.Context(), repository.ID)
	if err != nil {
		t.Fatalf("GetRepository() error = %v", err)
	}
	plaintext, err := env.store.DecryptRepositoryPassword(stored)
	if err != nil {
		t.Fatalf("DecryptRepositoryPassword() error = %v", err)
	}
	if string(plaintext) != "new-password" {
		t.Fatalf("stored password = %q, want new-password", plaintext)
	}
}

func TestUpdateRepositoryValidation(t *testing.T) {
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("update", "/srv/restic/update", "password")

	if rec := env.request(http.MethodPatch, "/api/v1/repos/missing", `{"name":"x"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("missing status = %d, want 404", rec.Code)
	}
	if rec := env.request(http.MethodPatch, "/api/v1/repos/"+repository.ID, `{"password":""}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty password status = %d, want 400", rec.Code)
	}
	if rec := env.request(http.MethodPatch, "/api/v1/repos/"+repository.ID, `{"name":" "}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("blank name status = %d, want 400", rec.Code)
	}
	if rec := env.request(http.MethodPatch, "/api/v1/repos/"+repository.ID, "{broken"); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad json status = %d, want 400", rec.Code)
	}
	other := env.createRepositoryViaStore("other", "/srv/restic/other", "password")
	if rec := env.request(http.MethodPatch, "/api/v1/repos/"+other.ID, `{"name":"update"}`); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate name status = %d, want 409", rec.Code)
	}
}

func TestDeleteRepositoryInvalidatesCache(t *testing.T) {
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("doomed", "/srv/restic/doomed", "password")
	plan := env.createPlanViaStore("doomed-plan", repository)

	rec := env.request(http.MethodDelete, "/api/v1/repos/"+repository.ID, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	if len(env.invalidated) != 1 || env.invalidated[0] != "doomed" {
		t.Fatalf("invalidated = %v, want [doomed]", env.invalidated)
	}
	if _, err := env.store.GetRepository(t.Context(), repository.ID); err == nil {
		t.Fatal("repository still exists after delete")
	}
	if _, err := env.store.GetPlan(t.Context(), plan.ID); err == nil {
		t.Fatal("plan still exists after repository delete (cascade failed)")
	}
	if got := env.request(http.MethodDelete, "/api/v1/repos/"+repository.ID, nil).Code; got != http.StatusNotFound {
		t.Fatalf("second delete status = %d, want 404", got)
	}
}

func TestGetRepositoryNotFound(t *testing.T) {
	env := newTestEnv(t)
	if rec := env.request(http.MethodGet, "/api/v1/repos/missing", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestListRepositories(t *testing.T) {
	env := newTestEnv(t)
	env.createRepositoryViaStore("zeta", "/srv/restic/zeta", "p")
	env.createRepositoryViaStore("alpha", "/srv/restic/alpha", "p")

	rec := env.request(http.MethodGet, "/api/v1/repos", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body repositoryListResponse
	decodeBody(t, rec, &body)
	if len(body.Repositories) != 2 || body.Repositories[0].Name != "alpha" || body.Repositories[1].Name != "zeta" {
		t.Fatalf("repositories = %+v", body.Repositories)
	}
	for _, repository := range body.Repositories {
		if repository.Password != maskedPassword {
			t.Fatalf("repository %q password = %q", repository.Name, repository.Password)
		}
	}
}

// ensure io import is used even if helpers change
var _ = io.Discard
