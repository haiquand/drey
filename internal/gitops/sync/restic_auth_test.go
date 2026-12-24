package sync

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

func followupRESTRepoBundle(name, location, password string, restEnabled bool, restUser, restPass string) string {
	var b strings.Builder
	b.WriteString("version: 1\nrepositories:\n")
	fmt.Fprintf(&b, "  - name: %s\n    type: rest\n    location: %s\n", quoteYAML(name), quoteYAML(location))
	if password != "" {
		fmt.Fprintf(&b, "    password: %s\n", quoteYAML(password))
	}
	if restEnabled {
		b.WriteString("    rest_auth_enabled: true\n")
	}
	if restUser != "" {
		fmt.Fprintf(&b, "    rest_username: %s\n", quoteYAML(restUser))
	}
	if restPass != "" {
		fmt.Fprintf(&b, "    rest_password: %s\n", quoteYAML(restPass))
	}
	return b.String()
}

func followupEnvHas(repoEnv []string, want string) bool {
	for _, entry := range repoEnv {
		if entry == want {
			return true
		}
	}
	return false
}

func TestFollowupGitOpsRESTAuthCreateUpdatePreserveDisable(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	location := "https://restic.example.com/gitops-rest"
	const (
		repoPass = "gitops-rest-repo-pass"
		restPass = "gitops-rest-basic-pass-1"
	)
	var initRepos []core.Repository
	engine := env.newEngine(WithRepoInitializer(func(_ context.Context, repo core.Repository) error {
		initRepos = append(initRepos, repo)
		return nil
	}))
	cfg := env.createSync("prod-rest", nil)

	// 1. Create persists sealed REST credentials and injects env into init.
	sha1 := env.gitRepo.commit(t, map[string]string{
		"bundle.yaml": followupRESTRepoBundle("rest-main", location, repoPass, true, "rest-user-1", restPass),
	})
	plan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan(create) error = %v", err)
	}
	item := findPlanItem(t, plan, "repositories", "rest-main")
	if item.Action != ActionCreate {
		t.Fatalf("create plan item = %+v", item)
	}
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha1}); err != nil {
		t.Fatalf("Apply(create) error = %v", err)
	}
	stored, err := env.st.GetRepositoryByName(env.ctx, "rest-main")
	if err != nil {
		t.Fatal(err)
	}
	if stored.Type != store.RepoTypeREST || stored.RestUsername != "rest-user-1" || stored.RestPassword.Empty() {
		t.Fatalf("stored REST repository = %+v", stored)
	}
	decrypted, err := env.st.DecryptRepositoryRestPassword(stored)
	if err != nil || string(decrypted) != restPass {
		t.Fatalf("decrypted REST password = %q, %v", decrypted, err)
	}
	if len(initRepos) != 1 {
		t.Fatalf("init calls = %d, want 1", len(initRepos))
	}
	if !followupEnvHas(initRepos[0].Env, "RESTIC_REST_USERNAME=rest-user-1") ||
		!followupEnvHas(initRepos[0].Env, "RESTIC_REST_PASSWORD="+restPass) {
		t.Fatalf("init env = %v, want REST Basic Auth env", initRepos[0].Env)
	}
	assertNoSecretsInAudits(t, env.st, repoPass, restPass)
	storedCfg, err := env.st.GetGitSyncByID(env.ctx, cfg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(storedCfg.LastPlan), restPass) {
		t.Fatalf("last_plan leaked rest password: %s", storedCfg.LastPlan)
	}
	originalCiphertext := string(stored.RestPassword)

	// 2. Update username only with omitted rest_password preserves sealed creds
	// and injects the decrypted existing password into init.
	sha2 := env.gitRepo.commit(t, map[string]string{
		"bundle.yaml": followupRESTRepoBundle("rest-main", location, repoPass, true, "rest-user-2", ""),
	})
	updatePlan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan(update) error = %v", err)
	}
	updateItem := findPlanItem(t, updatePlan, "repositories", "rest-main")
	if updateItem.Action != ActionUpdate {
		t.Fatalf("update plan item = %+v", updateItem)
	}
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha2}); err != nil {
		t.Fatalf("Apply(update) error = %v", err)
	}
	stored, _ = env.st.GetRepositoryByName(env.ctx, "rest-main")
	if stored.RestUsername != "rest-user-2" || string(stored.RestPassword) != originalCiphertext {
		t.Fatalf("omitted rest_password did not preserve sealed creds: %+v", stored)
	}
	if got, err := env.st.DecryptRepositoryRestPassword(stored); err != nil || string(got) != restPass {
		t.Fatalf("preserved REST password = %q, %v", got, err)
	}
	if len(initRepos) != 2 {
		t.Fatalf("init calls after update = %d, want 2", len(initRepos))
	}
	if !followupEnvHas(initRepos[1].Env, "RESTIC_REST_USERNAME=rest-user-2") ||
		!followupEnvHas(initRepos[1].Env, "RESTIC_REST_PASSWORD="+restPass) {
		t.Fatalf("update init env = %v, want effective REST auth env", initRepos[1].Env)
	}
	assertNoSecretsInAudits(t, env.st, repoPass, restPass)

	// 3. Disabling rest_auth_enabled clears username and sealed password and
	// stops injecting REST env.
	sha3 := env.gitRepo.commit(t, map[string]string{
		"bundle.yaml": followupRESTRepoBundle("rest-main", location, repoPass, false, "", ""),
	})
	disablePlan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan(disable) error = %v", err)
	}
	if item := findPlanItem(t, disablePlan, "repositories", "rest-main"); item.Action != ActionUpdate {
		t.Fatalf("disable plan item = %+v", item)
	}
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha3}); err != nil {
		t.Fatalf("Apply(disable) error = %v", err)
	}
	stored, _ = env.st.GetRepositoryByName(env.ctx, "rest-main")
	if stored.RestUsername != "" || !stored.RestPassword.Empty() {
		t.Fatalf("disable did not clear REST auth: %+v", stored)
	}
	if len(initRepos) != 3 {
		t.Fatalf("init calls after disable = %d, want 3", len(initRepos))
	}
	for _, entry := range initRepos[2].Env {
		if strings.HasPrefix(entry, "RESTIC_REST_") {
			t.Fatalf("disabled REST repo received REST env %q", entry)
		}
	}
}

func TestFollowupGitOpsRESTAuthEnvReferenceAndRedaction(t *testing.T) {
	env := newSyncEnv(t)
	location := "https://restic.example.com/gitops-env"
	const restSecret = "gitops-env-rest-secret"
	t.Setenv("DREY_SECRET_GITOPS_REST_PASSWORD", restSecret)
	var initRepos []core.Repository
	engine := env.newEngine(WithRepoInitializer(func(_ context.Context, repo core.Repository) error {
		initRepos = append(initRepos, repo)
		return nil
	}))
	cfg := env.createSync("prod-rest-env", nil)
	sha := env.gitRepo.commit(t, map[string]string{
		"bundle.yaml": followupRESTRepoBundle("rest-env", location, "repo-pass", true, "env-user", "env://DREY_SECRET_GITOPS_REST_PASSWORD"),
	})
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha}); err != nil {
		t.Fatalf("Apply(env rest_password) error = %v", err)
	}
	stored, err := env.st.GetRepositoryByName(env.ctx, "rest-env")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := env.st.DecryptRepositoryRestPassword(stored); err != nil || string(got) != restSecret {
		t.Fatalf("resolved env REST password = %q, %v", got, err)
	}
	if len(initRepos) != 1 || !followupEnvHas(initRepos[0].Env, "RESTIC_REST_PASSWORD="+restSecret) {
		t.Fatalf("env init env = %+v", initRepos)
	}
	assertNoSecretsInAudits(t, env.st, restSecret)
	storedCfg, _ := env.st.GetGitSyncByID(env.ctx, cfg.ID)
	if strings.Contains(string(storedCfg.LastPlan), restSecret) {
		t.Fatalf("last_plan leaked env REST password: %s", storedCfg.LastPlan)
	}
}

func TestFollowupGitOpsRESTAuthInitFailureRedactsSecrets(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	location := "https://restic.example.com/gitops-fail"
	const (
		repoPass = "gitops-fail-repo-pass"
		restPass = "gitops-fail-rest-secret"
	)
	engine := env.newEngine(WithRepoInitializer(func(_ context.Context, repo core.Repository) error {
		return errors.New("init failed with " + repo.Password + " and " + strings.TrimPrefix(repo.Env[1], "RESTIC_REST_PASSWORD="))
	}))
	cfg := env.createSync("prod-rest-fail", nil)
	sha := env.gitRepo.commit(t, map[string]string{
		"bundle.yaml": followupRESTRepoBundle("rest-fail", location, repoPass, true, "fail-user", restPass),
	})
	_, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha})
	if err == nil {
		t.Fatal("Apply() error = nil, want redacted init failure")
	}
	if strings.Contains(err.Error(), restPass) || strings.Contains(err.Error(), repoPass) {
		t.Fatalf("Apply() error leaks secret: %q", err.Error())
	}
	if !strings.Contains(err.Error(), "***") {
		t.Fatalf("Apply() error = %q, want redacted marker", err.Error())
	}
	storedCfg, _ := env.st.GetGitSyncByID(env.ctx, cfg.ID)
	if strings.Contains(storedCfg.LastError, restPass) || strings.Contains(storedCfg.LastError, repoPass) {
		t.Fatalf("sync LastError leaks secret: %q", storedCfg.LastError)
	}
	assertNoSecretsInAudits(t, env.st, repoPass, restPass)
	if _, err := env.st.GetRepositoryByName(env.ctx, "rest-fail"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("failed init persisted repository: %v", err)
	}
}

func TestFollowupGitOpsLocalRepoRejectsRESTAuthFields(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	location := filepath.Join(t.TempDir(), "local-rest-invalid")
	bundle := fmt.Sprintf(`version: 1
repositories:
  - name: local-rest-invalid
    type: local
    location: %s
    password: "local-pass"
    rest_auth_enabled: true
    rest_username: "u"
    rest_password: "p"
`, quoteYAML(location))
	sha := env.gitRepo.commit(t, map[string]string{"bundle.yaml": bundle})
	cfg := env.createSync("prod-local-invalid", nil)
	engine := env.newEngine()
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha}); err == nil {
		t.Fatal("Apply(local with REST auth) error = nil, want rejection")
	}
	if _, err := env.st.GetRepositoryByName(env.ctx, "local-rest-invalid"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("rejected local repository was persisted: %v", err)
	}
}

func TestFollowupGitOpsRESTAuthCredentialsRequireEnabled(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	location := "https://restic.example.com/gitops-flag-missing"
	// Bundle has rest_username/rest_password but omits rest_auth_enabled: true.
	bundle := `version: 1
repositories:
  - name: rest-flag-missing
    type: rest
    location: "` + location + `"
    password: "repo-pass"
    rest_username: "flag-user"
    rest_password: "flag-secret"
`
	sha := env.gitRepo.commit(t, map[string]string{"bundle.yaml": bundle})
	cfg := env.createSync("prod-rest-flag-missing", nil)
	engine := env.newEngine()
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha}); err == nil {
		t.Fatal("Apply(rest creds without rest_auth_enabled) error = nil, want rejection")
	}
	if _, err := env.st.GetRepositoryByName(env.ctx, "rest-flag-missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("rejected REST repository was persisted: %v", err)
	}
}
