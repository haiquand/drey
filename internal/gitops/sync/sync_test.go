package sync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/core/declarative"
	"github.com/haiquand/drey/internal/gitops/git"
	"github.com/haiquand/drey/internal/gitops/sops"
	"github.com/haiquand/drey/internal/secret"
	"github.com/haiquand/drey/internal/store"
	"github.com/haiquand/drey/internal/store/storetest"
)

func runSyncGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

type syncTestRepo struct {
	bare string
	work string
}

func TestMain(m *testing.M) {
	// All sync unit tests use local bare git repos in t.TempDir(); enabling this
	// once in TestMain avoids per-test t.Setenv calls so tests can run in parallel.
	// The default-reject guard subprocess sets the opt-out env marker so it
	// still verifies the real production default.
	if os.Getenv("DREY_TEST_SYNC_DEFAULT_LOCAL_REJECT") != "1" {
		_ = os.Setenv("DREY_GITOPS_ALLOW_LOCAL_REPOS", "true")
	}
	os.Exit(m.Run())
}

func newSyncTestRepo(t *testing.T) *syncTestRepo {
	t.Helper()
	root := t.TempDir()
	bare := filepath.Join(root, "repo.git")
	work := filepath.Join(root, "work")
	for _, dir := range []string{bare, work} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	runSyncGit(t, bare, "init", "--bare", "-b", "main")
	runSyncGit(t, work, "init", "-b", "main")
	runSyncGit(t, work, "config", "user.email", "test@example.com")
	runSyncGit(t, work, "config", "user.name", "Test")
	runSyncGit(t, work, "config", "commit.gpgsign", "false")
	runSyncGit(t, work, "remote", "add", "origin", bare)
	return &syncTestRepo{bare: bare, work: work}
}

func (r *syncTestRepo) commit(t *testing.T, files map[string]string, remove ...string) string {
	t.Helper()
	for path, content := range files {
		full := filepath.Join(r.work, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range remove {
		if err := os.Remove(filepath.Join(r.work, filepath.FromSlash(path))); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	runSyncGit(t, r.work, "add", "-A")
	runSyncGit(t, r.work, "commit", "--allow-empty", "-m", "test commit")
	runSyncGit(t, r.work, "push", "origin", "main")
	return runSyncGit(t, r.work, "rev-parse", "HEAD")
}

type fullBundleParams struct {
	repoName     string
	repoType     string
	repoLocation string
	repoPassword string
	sourceName   string
	sourcePath   string
	backupName   string
	backupTags   []string
	hookName     string
	hookURL      string
	hookSecret   string
	jobName      string
	jobCron      string
}

func defaultFullBundle(t *testing.T) fullBundleParams {
	t.Helper()
	return fullBundleParams{
		repoName:     "main-repo",
		repoType:     "local",
		repoLocation: filepath.Join(t.TempDir(), "restic-repo"),
		repoPassword: "repo-pass-1",
		sourceName:   "photos",
		sourcePath:   filepath.Join(t.TempDir(), "photos"),
		backupName:   "photos-daily",
		backupTags:   []string{"daily"},
		hookName:     "alert",
		hookURL:      "https://hooks.example.com/notify",
		hookSecret:   "hook-secret-1",
		jobName:      "nightly",
		jobCron:      "0 2 * * *",
	}
}

func quoteYAML(value string) string { return strconv.Quote(value) }

func renderFullBundle(p fullBundleParams) string {
	var b strings.Builder
	b.WriteString("version: 1\n\nrepositories:\n")
	fmt.Fprintf(&b, "  - name: %s\n    type: %s\n    location: %s\n", quoteYAML(p.repoName), quoteYAML(p.repoType), quoteYAML(p.repoLocation))
	if p.repoPassword != "" {
		fmt.Fprintf(&b, "    password: %s\n", quoteYAML(p.repoPassword))
	}
	b.WriteString("\nsources:\n")
	fmt.Fprintf(&b, "  - name: %s\n    paths:\n      - %s\n", quoteYAML(p.sourceName), quoteYAML(p.sourcePath))
	b.WriteString("\nbackups:\n")
	fmt.Fprintf(&b, "  - name: %s\n    repo_name: %s\n    source_name: %s\n", quoteYAML(p.backupName), quoteYAML(p.repoName), quoteYAML(p.sourceName))
	if len(p.backupTags) > 0 {
		tags := make([]string, len(p.backupTags))
		for i, tag := range p.backupTags {
			tags[i] = quoteYAML(tag)
		}
		fmt.Fprintf(&b, "    tags: [%s]\n", strings.Join(tags, ", "))
	}
	b.WriteString("\nhooks:\n")
	fmt.Fprintf(&b, "  - name: %s\n    http:\n      url: %s\n", quoteYAML(p.hookName), quoteYAML(p.hookURL))
	if p.hookSecret != "" {
		fmt.Fprintf(&b, "      secret: %s\n", quoteYAML(p.hookSecret))
	}
	b.WriteString("\njobs:\n")
	fmt.Fprintf(&b, "  - name: %s\n", quoteYAML(p.jobName))
	if p.jobCron != "" {
		fmt.Fprintf(&b, "    on:\n      cron: %s\n      timezone: UTC\n      overlap: skip\n", quoteYAML(p.jobCron))
	}
	fmt.Fprintf(&b, "    hooks:\n      on_success: [%s]\n", quoteYAML(p.hookName))
	fmt.Fprintf(&b, "    steps:\n      - id: run\n        uses: backup\n        with:\n          backup_name: %s\n      - id: verify\n        uses: check\n        with:\n          repo_name: %s\n",
		quoteYAML(p.backupName), quoteYAML(p.repoName))
	return b.String()
}

func repoOnlyBundle(name, repoType, location, password string) string {
	var b strings.Builder
	b.WriteString("version: 1\nrepositories:\n")
	fmt.Fprintf(&b, "  - name: %s\n    type: %s\n    location: %s\n", quoteYAML(name), quoteYAML(repoType), quoteYAML(location))
	if password != "" {
		fmt.Fprintf(&b, "    password: %s\n", quoteYAML(password))
	}
	return b.String()
}

type syncEnv struct {
	t              *testing.T
	ctx            context.Context
	st             *store.Store
	dataDir        string
	gitRepo        *syncTestRepo
	initCalls      []string
	verifyCalls    []string
	repoChanged    []string
	repoChangedIDs []string
	scheduleCalls  int
}

func newSyncEnv(t *testing.T) *syncEnv {
	t.Helper()
	ctx := context.Background()
	key, err := secret.NewKey([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	st := storetest.OpenContext(t, ctx, store.WithSecretKey(key))
	return &syncEnv{
		t:       t,
		ctx:     ctx,
		st:      st,
		dataDir: t.TempDir(),
		gitRepo: newSyncTestRepo(t),
	}
}

func (env *syncEnv) newEngine(opts ...Option) *Engine {
	env.t.Helper()
	base := []Option{
		WithDataDir(env.dataDir),
		WithRepoInitializer(func(_ context.Context, repo core.Repository) error {
			env.initCalls = append(env.initCalls, repo.Location)
			return nil
		}),
		WithRepoVerifier(func(_ context.Context, repo core.Repository) error {
			env.verifyCalls = append(env.verifyCalls, repo.Location)
			return nil
		}),
		WithOnRepoChanged(func(_ context.Context, name, id string) {
			env.repoChanged = append(env.repoChanged, name)
			env.repoChangedIDs = append(env.repoChangedIDs, id)
		}),
		WithOnScheduleChanged(func(context.Context) {
			env.scheduleCalls++
		}),
	}
	base = append(base, opts...)
	engine, err := New(env.st, base...)
	if err != nil {
		env.t.Fatalf("New() error = %v", err)
	}
	return engine
}

func (env *syncEnv) createSync(name string, mutate func(*store.CreateGitSyncParams)) *store.GitSync {
	env.t.Helper()
	params := store.CreateGitSyncParams{
		Name:      name,
		RepoURL:   env.gitRepo.bare,
		Branch:    "main",
		ScanPaths: []string{"."},
	}
	if mutate != nil {
		mutate(&params)
	}
	cfg, err := env.st.CreateGitSync(env.ctx, params)
	if err != nil {
		env.t.Fatalf("CreateGitSync() error = %v", err)
	}
	return cfg
}

func findPlanItem(t *testing.T, plan *SyncPlan, entity, name string) PlanItem {
	t.Helper()
	for _, item := range plan.Items {
		if item.EntityType == entity && item.Name == name {
			return item
		}
	}
	t.Fatalf("plan has no item for %s/%s: %+v", entity, name, plan.Items)
	return PlanItem{}
}

func countPlanItems(plan *SyncPlan, action PlanAction) int {
	n := 0
	for _, item := range plan.Items {
		if item.Action == action {
			n++
		}
	}
	return n
}

func assertNoSecretsInAudits(t *testing.T, st *store.Store, secrets ...string) {
	t.Helper()
	audits, err := st.ListAudits(context.Background(), store.AuditFilter{Limit: 1000})
	if err != nil {
		t.Fatalf("ListAudits() error = %v", err)
	}
	for _, audit := range audits {
		raw, _ := json.Marshal(audit.Detail)
		rendered := string(raw) + " " + audit.ErrorMsg
		for _, secretValue := range secrets {
			if secretValue == "" {
				continue
			}
			if strings.Contains(rendered, secretValue) {
				t.Fatalf("audit %s/%s leaked secret %q: %s", audit.Action, audit.Status, secretValue, rendered)
			}
		}
	}
}

func TestFullFiveEntityLifecyclePlanApplyNoopUpdateDelete(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	params := defaultFullBundle(t)
	sha1 := env.gitRepo.commit(t, map[string]string{"bundle.yaml": renderFullBundle(params)})

	const pat = "ghp_full_lifecycle_pat_secret"
	cfg := env.createSync("prod", func(p *store.CreateGitSyncParams) {
		p.AuthType = store.GitSyncAuthToken
		p.AuthSecret = []byte(pat)
	})
	engine := env.newEngine()

	// 1. Initial plan creates all five entities.
	plan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	if plan.CommitSHA != sha1 || plan.ManagedBy != "git:prod" || plan.SyncName != "prod" {
		t.Fatalf("plan identity = %+v", plan)
	}
	if plan.Counts.Create != 5 || plan.Counts.Update != 0 || plan.Counts.Delete != 0 ||
		plan.Counts.Conflict != 0 || plan.Counts.Warning != 0 || plan.Counts.Unchanged != 0 {
		t.Fatalf("initial counts = %+v, want create=5", plan.Counts)
	}
	if plan.HasConflicts || plan.HasDeletes || plan.HasRepoWarnings {
		t.Fatalf("initial flags = conflicts:%v deletes:%v warnings:%v", plan.HasConflicts, plan.HasDeletes, plan.HasRepoWarnings)
	}
	storedCfg, err := env.st.GetGitSyncByID(env.ctx, cfg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if storedCfg.LastStatus != store.GitSyncStatusPendingApproval || storedCfg.LastCommitSHA != sha1 {
		t.Fatalf("stored after plan status=%q sha=%q", storedCfg.LastStatus, storedCfg.LastCommitSHA)
	}
	for _, secretValue := range []string{params.repoPassword, params.hookSecret, pat} {
		if strings.Contains(string(storedCfg.LastPlan), secretValue) {
			t.Fatalf("last_plan_json leaked secret %q", secretValue)
		}
	}
	planAudits, err := env.st.ListAudits(env.ctx, store.AuditFilter{Action: "sync.plan"})
	if err != nil || len(planAudits) != 1 || planAudits[0].Status != store.AuditStatusPendingApproval {
		t.Fatalf("plan audits = %+v, %v", planAudits, err)
	}

	// 2. Apply creates everything in forward topological order.
	applyResult, err := engine.Apply(env.ctx, ApplyRequest{
		SyncID:            cfg.ID,
		ExpectedCommitSHA: sha1,
		Trigger:           "manual",
		Actor:             "admin",
	})
	if err != nil {
		t.Fatalf("Apply(create) error = %v", err)
	}
	if applyResult.Status != store.GitSyncStatusSucceeded || applyResult.Applied != 5 || applyResult.Created != 5 {
		t.Fatalf("apply create result = %+v", applyResult)
	}
	if len(env.initCalls) != 1 || env.initCalls[0] != params.repoLocation {
		t.Fatalf("init calls = %v, want %q", env.initCalls, params.repoLocation)
	}
	if len(env.repoChanged) != 1 || env.repoChanged[0] != params.repoName {
		t.Fatalf("repo changed callbacks = %v", env.repoChanged)
	}
	if env.scheduleCalls < 1 {
		t.Fatalf("schedule changed callback calls = %d, want >=1", env.scheduleCalls)
	}

	repo, err := env.st.GetRepositoryByName(env.ctx, params.repoName)
	if err != nil {
		t.Fatal(err)
	}
	if repo.ManagedBy != "git:prod" || repo.Origin != store.RepoOriginInit || repo.Location != params.repoLocation {
		t.Fatalf("repository = %+v", repo)
	}
	pw, err := env.st.DecryptRepositoryPassword(repo)
	if err != nil || string(pw) != params.repoPassword {
		t.Fatalf("repo password = %q, err=%v", pw, err)
	}
	source, err := env.st.GetSourceByName(env.ctx, params.sourceName)
	if err != nil || source.ManagedBy != "git:prod" || len(source.Paths) != 1 || source.Paths[0] != params.sourcePath {
		t.Fatalf("source = %+v, err=%v", source, err)
	}
	backup, err := env.st.GetBackupByName(env.ctx, params.backupName)
	if err != nil || backup.ManagedBy != "git:prod" || backup.RepoID != repo.ID || backup.SourceID != source.ID {
		t.Fatalf("backup = %+v, err=%v", backup, err)
	}
	if backup.Schedule.Active() {
		t.Fatalf("backup schedule should be inactive: %+v", backup.Schedule)
	}
	hook, err := env.st.GetHookByName(env.ctx, params.hookName)
	if err != nil || hook.ManagedBy != "git:prod" || !hook.Enabled || !hook.HasSecret {
		t.Fatalf("hook = %+v, err=%v", hook, err)
	}
	hookSecret, err := env.st.DecryptHookSecret(env.ctx, hook.ID)
	if err != nil || string(hookSecret) != params.hookSecret {
		t.Fatalf("hook secret = %q, err=%v", hookSecret, err)
	}
	jobItem, err := env.st.GetJobByName(env.ctx, params.jobName)
	if err != nil || jobItem.ManagedBy != "git:prod" {
		t.Fatalf("job = %+v, err=%v", jobItem, err)
	}
	if !jobItem.Schedule.Active() || jobItem.Schedule.CronExpr != params.jobCron {
		t.Fatalf("job schedule = %+v, want cron %q", jobItem.Schedule, params.jobCron)
	}
	stepsJSON, _ := json.Marshal(jobItem.Definition)
	if !strings.Contains(string(stepsJSON), backup.ID) || !strings.Contains(string(stepsJSON), repo.ID) {
		t.Fatalf("job definition did not resolve ids: %s (backup=%s repo=%s)", stepsJSON, backup.ID, repo.ID)
	}
	if !strings.Contains(fmt.Sprint(jobItem.Hooks), hook.ID) {
		t.Fatalf("job hooks did not resolve hook id: %+v (hook=%s)", jobItem.Hooks, hook.ID)
	}

	// 3. Re-plan and re-apply are a noop.
	replan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan(noop) error = %v", err)
	}
	if replan.Counts.Unchanged != 5 || len(replan.Items) != 0 {
		t.Fatalf("noop plan = %+v items=%+v", replan.Counts, replan.Items)
	}
	noopApply, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha1})
	if err != nil {
		t.Fatalf("Apply(noop) error = %v", err)
	}
	if noopApply.Status != store.GitSyncStatusNoop || noopApply.Applied != 0 {
		t.Fatalf("noop apply = %+v", noopApply)
	}

	// 4. Update all five entities in a new commit.
	updated := params
	updated.repoPassword = "repo-pass-2"
	updated.sourcePath = filepath.Join(t.TempDir(), "photos-updated")
	updated.backupTags = []string{"daily", "updated"}
	updated.hookURL = "https://hooks.example.com/notify-v2"
	updated.hookSecret = "hook-secret-2"
	updated.jobCron = "0 4 * * *"
	sha2 := env.gitRepo.commit(t, map[string]string{"bundle.yaml": renderFullBundle(updated)})
	updatePlan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan(update) error = %v", err)
	}
	if updatePlan.CommitSHA != sha2 || updatePlan.Counts.Update != 5 || updatePlan.Counts.Create != 0 || updatePlan.Counts.Delete != 0 {
		t.Fatalf("update plan counts = %+v items=%+v", updatePlan.Counts, updatePlan.Items)
	}
	repoUpdate := findPlanItem(t, updatePlan, string(declarative.EntityRepositories), params.repoName)
	foundSecret := false
	for _, field := range repoUpdate.Fields {
		if field.Field == "password" {
			foundSecret = true
			if !field.Secret || field.Old != "***" || field.New != "***" {
				t.Fatalf("repo password diff leaked or unmasked: %+v", field)
			}
		}
	}
	if !foundSecret {
		t.Fatalf("repo update missing password field diff: %+v", repoUpdate.Fields)
	}
	hookUpdate := findPlanItem(t, updatePlan, string(declarative.EntityHooks), params.hookName)
	foundHookSecret := false
	for _, field := range hookUpdate.Fields {
		if field.Field == "http.secret" {
			foundHookSecret = true
			if !field.Secret || field.Old != "***" || field.New != "***" {
				t.Fatalf("hook secret diff leaked or unmasked: %+v", field)
			}
		}
	}
	if !foundHookSecret {
		t.Fatalf("hook update missing secret field diff: %+v", hookUpdate.Fields)
	}
	updateApply, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha2})
	if err != nil {
		t.Fatalf("Apply(update) error = %v", err)
	}
	if updateApply.Updated != 5 || updateApply.Status != store.GitSyncStatusSucceeded {
		t.Fatalf("update apply = %+v", updateApply)
	}
	repo, _ = env.st.GetRepositoryByName(env.ctx, params.repoName)
	pw, _ = env.st.DecryptRepositoryPassword(repo)
	if string(pw) != updated.repoPassword {
		t.Fatalf("updated repo password = %q, want %q", pw, updated.repoPassword)
	}
	hook, _ = env.st.GetHookByName(env.ctx, params.hookName)
	hookSecret, _ = env.st.DecryptHookSecret(env.ctx, hook.ID)
	if string(hookSecret) != updated.hookSecret {
		t.Fatalf("updated hook secret = %q, want %q", hookSecret, updated.hookSecret)
	}
	source, _ = env.st.GetSourceByName(env.ctx, params.sourceName)
	if len(source.Paths) != 1 || source.Paths[0] != updated.sourcePath {
		t.Fatalf("updated source paths = %+v", source.Paths)
	}
	backup, _ = env.st.GetBackupByName(env.ctx, params.backupName)
	if strings.Join(backup.Tags, ",") != "daily,updated" {
		t.Fatalf("updated backup tags = %+v", backup.Tags)
	}
	jobItem, _ = env.st.GetJobByName(env.ctx, params.jobName)
	if jobItem.Schedule.CronExpr != updated.jobCron {
		t.Fatalf("updated job schedule = %+v", jobItem.Schedule)
	}

	// 5. Omitting secrets preserves the existing sealed values. Local repository
	// locations are immutable, so trigger the update through the hook URL while
	// omitting both the repository password and hook secret.
	preserve := updated
	preserve.repoPassword = ""
	preserve.hookSecret = ""
	preserve.hookURL = "https://hooks.example.com/notify-v3"
	sha3 := env.gitRepo.commit(t, map[string]string{"bundle.yaml": renderFullBundle(preserve)})
	preservePlan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan(preserve) error = %v", err)
	}
	if preservePlan.Counts.Update != 1 || preservePlan.Counts.Unchanged != 4 {
		t.Fatalf("preserve plan counts = %+v items=%+v", preservePlan.Counts, preservePlan.Items)
	}
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha3}); err != nil {
		t.Fatalf("Apply(preserve) error = %v", err)
	}
	repo, _ = env.st.GetRepositoryByName(env.ctx, params.repoName)
	if repo.Location != preserve.repoLocation {
		t.Fatalf("repo location = %q, want unchanged %q", repo.Location, preserve.repoLocation)
	}
	pw, _ = env.st.DecryptRepositoryPassword(repo)
	if string(pw) != updated.repoPassword {
		t.Fatalf("omitted password overwrote sealed value: %q", pw)
	}
	hook, _ = env.st.GetHookByName(env.ctx, params.hookName)
	hookSecret, _ = env.st.DecryptHookSecret(env.ctx, hook.ID)
	if string(hookSecret) != updated.hookSecret {
		t.Fatalf("omitted hook secret overwrote sealed value: %q", hookSecret)
	}

	// 6. Delete all entities: deletes require confirmation and repository
	// deletion is SQLite detach only (disk data untouched).
	marker := filepath.Join(preserve.repoLocation, "sentinel.txt")
	if err := os.MkdirAll(preserve.repoLocation, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte("keep me"), 0o640); err != nil {
		t.Fatal(err)
	}
	sha4 := env.gitRepo.commit(t, map[string]string{"bundle.yaml": "version: 1\n"})
	deletePlan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan(delete) error = %v", err)
	}
	if deletePlan.Counts.Delete != 5 || !deletePlan.HasDeletes {
		t.Fatalf("delete plan counts = %+v hasDeletes=%v items=%+v", deletePlan.Counts, deletePlan.HasDeletes, deletePlan.Items)
	}
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha4}); !errors.Is(err, ErrDeleteConfirmationRequired) {
		t.Fatalf("Apply(delete without confirm) error = %v, want ErrDeleteConfirmationRequired", err)
	}
	if repos, _ := env.st.ListRepositories(env.ctx); len(repos) != 1 {
		t.Fatalf("rows were deleted without confirmation: %+v", repos)
	}
	deleteApply, err := engine.Apply(env.ctx, ApplyRequest{
		SyncID:            cfg.ID,
		ExpectedCommitSHA: sha4,
		ConfirmDeletes:    true,
	})
	if err != nil {
		t.Fatalf("Apply(delete) error = %v", err)
	}
	if deleteApply.Deleted != 5 || deleteApply.Status != store.GitSyncStatusSucceeded {
		t.Fatalf("delete apply = %+v", deleteApply)
	}
	if repos, _ := env.st.ListRepositories(env.ctx); len(repos) != 0 {
		t.Fatalf("repositories remain after delete: %+v", repos)
	}
	if sources, _ := env.st.ListSources(env.ctx); len(sources) != 0 {
		t.Fatalf("sources remain after delete: %+v", sources)
	}
	if backups, _ := env.st.ListBackups(env.ctx); len(backups) != 0 {
		t.Fatalf("backups remain after delete: %+v", backups)
	}
	if hooks, _ := env.st.ListHooks(env.ctx); len(hooks) != 0 {
		t.Fatalf("hooks remain after delete: %+v", hooks)
	}
	if jobs, _ := env.st.ListJobs(env.ctx); len(jobs) != 0 {
		t.Fatalf("jobs remain after delete: %+v", jobs)
	}
	if content, err := os.ReadFile(marker); err != nil || string(content) != "keep me" {
		t.Fatalf("repository disk data was modified/removed: content=%q err=%v", content, err)
	}

	// Secret hygiene across every persisted plan, error and audit record.
	assertNoSecretsInAudits(t, env.st, params.repoPassword, updated.repoPassword, params.hookSecret, updated.hookSecret, pat)
	finalCfg, _ := env.st.GetGitSyncByID(env.ctx, cfg.ID)
	if strings.Contains(string(finalCfg.LastPlan), updated.repoPassword) || strings.Contains(finalCfg.LastError, pat) {
		t.Fatalf("final sync state leaked secrets: plan=%s err=%s", finalCfg.LastPlan, finalCfg.LastError)
	}
}

func TestGitOpsApplyRejectsLocalRepositoryLocationChange(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	oldLocation := filepath.Join(t.TempDir(), "existing-local-repo")
	if err := os.MkdirAll(oldLocation, 0o750); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(oldLocation, "keep.txt")
	if err := os.WriteFile(sentinel, []byte("existing repository data"), 0o640); err != nil {
		t.Fatal(err)
	}
	existing, err := env.st.CreateRepository(env.ctx, store.CreateRepositoryParams{
		Name: "locked-local", Type: store.RepoTypeLocal, Location: oldLocation,
		Origin: store.RepoOriginAttach, Password: []byte("existing-pass"),
		ManagedBy: "git:prod",
	})
	if err != nil {
		t.Fatal(err)
	}
	originalCiphertext := append([]byte(nil), existing.Password...)
	newLocation := filepath.Join(t.TempDir(), "moved-local-repo")
	sha := env.gitRepo.commit(t, map[string]string{
		"bundle.yaml": repoOnlyBundle("locked-local", "local", newLocation, "rotated-pass"),
	})
	cfg := env.createSync("prod", nil)
	engine := env.newEngine()

	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha}); !errors.Is(err, ErrValidation) {
		t.Fatalf("Apply(local location change) error = %v, want ErrValidation", err)
	} else if !strings.Contains(err.Error(), "local repository location cannot be changed") {
		t.Fatalf("Apply(local location change) error = %v, want immutable location message", err)
	}
	if len(env.initCalls) != 0 || len(env.verifyCalls) != 0 {
		t.Fatalf("restic side effects on rejected move: init=%v verify=%v", env.initCalls, env.verifyCalls)
	}
	stored, err := env.st.GetRepository(env.ctx, existing.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Location != oldLocation || stored.ID != existing.ID || string(stored.Password) != string(originalCiphertext) {
		t.Fatalf("rejected local move mutated repository: %+v", stored)
	}
	if content, err := os.ReadFile(sentinel); err != nil || string(content) != "existing repository data" {
		t.Fatalf("existing local repository data changed: content=%q err=%v", content, err)
	}
	if _, err := os.Stat(newLocation); !os.IsNotExist(err) {
		t.Fatalf("new local repository path was touched: stat err=%v", err)
	}
}

func TestManagedByUICollisionAndNonOwnedEntitiesProtected(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	uiRepo, err := env.st.CreateRepository(env.ctx, store.CreateRepositoryParams{
		Name: "ui-repo", Type: store.RepoTypeLocal, Location: "/tmp/ui-repo",
		Origin: store.RepoOriginAttach, Password: []byte("ui-pass"),
	})
	if err != nil {
		t.Fatal(err)
	}
	otherSource, err := env.st.CreateSource(env.ctx, store.CreateSourceParams{
		Name: "other-source", Paths: []string{"/tmp/other"}, ManagedBy: "git:other",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.st.CreateSource(env.ctx, store.CreateSourceParams{
		Name: "ui-orphan", Paths: []string{"/tmp/orphan"},
	}); err != nil {
		t.Fatal(err)
	}
	bundle := "version: 1\n" +
		"repositories:\n" +
		"  - name: ui-repo\n    type: local\n    location: /tmp/git-repo\n    password: \"git-pass\"\n" +
		"sources:\n" +
		"  - name: other-source\n    paths:\n      - /tmp/git-other\n"
	sha := env.gitRepo.commit(t, map[string]string{"bundle.yaml": bundle})
	cfg := env.createSync("prod", func(p *store.CreateGitSyncParams) { p.AutoApply = true })
	engine := env.newEngine()

	plan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	if plan.Counts.Conflict != 2 || !plan.HasConflicts {
		t.Fatalf("conflict plan counts = %+v items=%+v", plan.Counts, plan.Items)
	}
	uiItem := findPlanItem(t, plan, string(declarative.EntityRepositories), "ui-repo")
	if uiItem.Action != ActionConflict || !strings.Contains(uiItem.Reason, `"ui"`) {
		t.Fatalf("ui conflict item = %+v", uiItem)
	}
	otherItem := findPlanItem(t, plan, string(declarative.EntitySources), "other-source")
	if otherItem.Action != ActionConflict || !strings.Contains(otherItem.Reason, `"git:other"`) {
		t.Fatalf("other sync conflict item = %+v", otherItem)
	}
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha}); !errors.Is(err, ErrPlanHasConflicts) {
		t.Fatalf("Apply(conflicts) error = %v, want ErrPlanHasConflicts", err)
	}
	// Auto-apply also downgrades on conflicts.
	res, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha, AutoApply: true})
	if err != nil {
		t.Fatalf("Apply(auto conflict) error = %v", err)
	}
	if res.Status != store.GitSyncStatusPendingApproval {
		t.Fatalf("auto conflict status = %q, want pending_approval", res.Status)
	}

	storedRepo, _ := env.st.GetRepositoryByName(env.ctx, "ui-repo")
	pw, _ := env.st.DecryptRepositoryPassword(storedRepo)
	if storedRepo.ID != uiRepo.ID || storedRepo.Location != "/tmp/ui-repo" || storedRepo.ManagedBy != "ui" || string(pw) != "ui-pass" {
		t.Fatalf("ui repository was overwritten: %+v password=%q", storedRepo, pw)
	}
	storedSource, _ := env.st.GetSourceByName(env.ctx, "other-source")
	if storedSource.ID != otherSource.ID || storedSource.ManagedBy != "git:other" || storedSource.Paths[0] != "/tmp/other" {
		t.Fatalf("other sync source was overwritten: %+v", storedSource)
	}

	// Removing all YAML must never delete ui/git:<other> entities.
	sha2 := env.gitRepo.commit(t, map[string]string{"bundle.yaml": "version: 1\n"})
	emptyPlan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan(empty) error = %v", err)
	}
	if emptyPlan.Counts.Delete != 0 || len(emptyPlan.Items) != 0 {
		t.Fatalf("empty plan emitted deletes for non-owned entities: %+v", emptyPlan.Items)
	}
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha2}); err != nil {
		t.Fatalf("Apply(empty) error = %v", err)
	}
	if _, err := env.st.GetRepository(env.ctx, uiRepo.ID); err != nil {
		t.Fatalf("ui repository was deleted: %v", err)
	}
	if _, err := env.st.GetSource(env.ctx, otherSource.ID); err != nil {
		t.Fatalf("other sync source was deleted: %v", err)
	}
	if _, err := env.st.GetSourceByName(env.ctx, "ui-orphan"); err != nil {
		t.Fatalf("ui orphan source was deleted: %v", err)
	}
}

func TestNonEmptyDirectoryWarningAndConfirmation(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	dir := t.TempDir()
	sentinel := filepath.Join(dir, "existing.txt")
	if err := os.WriteFile(sentinel, []byte("keep"), 0o640); err != nil {
		t.Fatal(err)
	}
	bundle := repoOnlyBundle("warn-repo", "local", dir, "warn-pass")
	sha := env.gitRepo.commit(t, map[string]string{"bundle.yaml": bundle})
	cfg := env.createSync("prod", func(p *store.CreateGitSyncParams) { p.AutoApply = true })

	// Engine with non-empty init disabled: warning is emitted, apply blocked.
	disabled := env.newEngine()
	plan, err := disabled.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan(disabled) error = %v", err)
	}
	warningItem := findPlanItem(t, plan, string(declarative.EntityRepositories), "warn-repo")
	if warningItem.Action != ActionWarning || !warningItem.RequiresRepoConfirm {
		t.Fatalf("warning item = %+v", warningItem)
	}
	if !plan.HasRepoWarnings || plan.Counts.Warning != 1 || plan.Counts.Create != 0 {
		t.Fatalf("warning plan = %+v items=%+v", plan.Counts, plan.Items)
	}
	if _, err := disabled.Apply(env.ctx, ApplyRequest{
		SyncID: cfg.ID, ExpectedCommitSHA: sha, ConfirmRepoNames: []string{"warn-repo"},
	}); !errors.Is(err, ErrNonEmptyDirDisallowed) {
		t.Fatalf("Apply(disabled) error = %v, want ErrNonEmptyDirDisallowed", err)
	}
	if _, err := env.st.GetRepositoryByName(env.ctx, "warn-repo"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("repository was created while non-empty init disabled: %v", err)
	}

	enabled := env.newEngine(WithAllowInitNonEmptyDir(true))
	// auto_apply must downgrade on repo warning even with confirmation.
	autoRes, err := enabled.Apply(env.ctx, ApplyRequest{
		SyncID: cfg.ID, ExpectedCommitSHA: sha, AutoApply: true, ConfirmRepoNames: []string{"warn-repo"},
	})
	if err != nil {
		t.Fatalf("Apply(auto warning) error = %v", err)
	}
	if autoRes.Status != store.GitSyncStatusPendingApproval {
		t.Fatalf("auto warning status = %q, want pending_approval", autoRes.Status)
	}
	if _, err := env.st.GetRepositoryByName(env.ctx, "warn-repo"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("auto apply created non-empty repo: %v", err)
	}
	// Manual apply requires exact confirmation.
	if _, err := enabled.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha}); !errors.Is(err, ErrRepoConfirmationRequired) {
		t.Fatalf("Apply(missing confirm) error = %v, want ErrRepoConfirmationRequired", err)
	}
	if _, err := enabled.Apply(env.ctx, ApplyRequest{
		SyncID: cfg.ID, ExpectedCommitSHA: sha, ConfirmRepoNames: []string{"wrong"},
	}); !errors.Is(err, ErrRepoConfirmationRequired) {
		t.Fatalf("Apply(wrong confirm) error = %v, want ErrRepoConfirmationRequired", err)
	}
	res, err := enabled.Apply(env.ctx, ApplyRequest{
		SyncID: cfg.ID, ExpectedCommitSHA: sha, ConfirmRepoNames: []string{"warn-repo"},
	})
	if err != nil {
		t.Fatalf("Apply(confirmed) error = %v", err)
	}
	if res.Created != 1 || res.Status != store.GitSyncStatusSucceeded {
		t.Fatalf("confirmed apply = %+v", res)
	}
	repo, err := env.st.GetRepositoryByName(env.ctx, "warn-repo")
	if err != nil || repo.ManagedBy != "git:prod" || repo.Origin != store.RepoOriginInit {
		t.Fatalf("created repo = %+v, err=%v", repo, err)
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("existing directory content was disturbed: %v", err)
	}
}

func TestAutoApplyDowngradesDeletesAndHonorsAutoApplyDeletes(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	params := defaultFullBundle(t)
	sha1 := env.gitRepo.commit(t, map[string]string{"bundle.yaml": renderFullBundle(params)})
	cfg := env.createSync("prod", func(p *store.CreateGitSyncParams) {
		p.AutoApply = true
		p.AutoApplyDeletes = false
	})
	engine := env.newEngine()

	// auto_apply without high-risk changes applies normally.
	createRes, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha1, AutoApply: true})
	if err != nil {
		t.Fatalf("Apply(auto create) error = %v", err)
	}
	if createRes.Status != store.GitSyncStatusSucceeded || createRes.Created != 5 {
		t.Fatalf("auto create result = %+v", createRes)
	}
	// Deletes downgrade while auto_apply_deletes=false.
	sha2 := env.gitRepo.commit(t, map[string]string{"bundle.yaml": "version: 1\n"})
	downRes, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha2, AutoApply: true})
	if err != nil {
		t.Fatalf("Apply(auto delete downgraded) error = %v", err)
	}
	if downRes.Status != store.GitSyncStatusPendingApproval {
		t.Fatalf("auto delete status = %q, want pending_approval", downRes.Status)
	}
	if repos, _ := env.st.ListRepositories(env.ctx); len(repos) != 1 {
		t.Fatalf("auto_apply deleted entities despite guard: %+v", repos)
	}
	audits, _ := env.st.ListAudits(env.ctx, store.AuditFilter{Action: "sync.apply", Limit: 10})
	foundDowngrade := false
	for _, audit := range audits {
		if audit.Status == store.AuditStatusPendingApproval && audit.Detail["downgraded"] == true {
			foundDowngrade = true
		}
	}
	if !foundDowngrade {
		t.Fatalf("no downgraded pending_approval audit found: %+v", audits)
	}
	// Once auto_apply_deletes=true, auto apply may delete.
	allowDeletes := true
	if _, err := env.st.UpdateGitSync(env.ctx, cfg.ID, store.UpdateGitSyncParams{AutoApplyDeletes: &allowDeletes}); err != nil {
		t.Fatal(err)
	}
	deleteRes, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha2, AutoApply: true})
	if err != nil {
		t.Fatalf("Apply(auto delete allowed) error = %v", err)
	}
	if deleteRes.Status != store.GitSyncStatusSucceeded || deleteRes.Deleted != 5 {
		t.Fatalf("auto delete allowed result = %+v", deleteRes)
	}
}

func TestExpectedCommitSHAMismatchRejected(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	params := defaultFullBundle(t)
	sha1 := env.gitRepo.commit(t, map[string]string{"bundle.yaml": renderFullBundle(params)})
	cfg := env.createSync("prod", nil)
	engine := env.newEngine()

	plan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil || plan.CommitSHA != sha1 {
		t.Fatalf("Plan() = %+v, %v", plan, err)
	}
	params.hookURL = "https://hooks.example.com/changed"
	sha2 := env.gitRepo.commit(t, map[string]string{"bundle.yaml": renderFullBundle(params)})
	_, err = engine.Apply(env.ctx, ApplyRequest{
		SyncID:            cfg.ID,
		ExpectedCommitSHA: sha1,
		ConfirmDeletes:    true,
	})
	if !errors.Is(err, ErrCommitMismatch) {
		t.Fatalf("Apply(stale expected commit) error = %v, want ErrCommitMismatch", err)
	}
	if repos, _ := env.st.ListRepositories(env.ctx); len(repos) != 0 {
		t.Fatalf("entities were created despite commit mismatch: %+v", repos)
	}
	audits, _ := env.st.ListAudits(env.ctx, store.AuditFilter{Action: "sync.apply", Limit: 10})
	found := false
	for _, audit := range audits {
		if audit.Status == store.AuditStatusFailed && strings.Contains(audit.ErrorMsg, sha1) && strings.Contains(audit.ErrorMsg, sha2) {
			found = true
		}
	}
	if !found {
		t.Fatalf("commit mismatch audit missing: %+v", audits)
	}
}

func TestInvalidYAMLAndCrossFileErrorsAbortPlanWithoutTouchingDB(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"syntax error": "version: 1\nrepositories: [\n",
		"cross-file error": "version: 1\n" +
			"repositories:\n" +
			"  - name: repo-a\n    type: local\n    location: /tmp/repo-a\n    password: \"secret-pw-1\"\n" +
			"backups:\n" +
			"  - name: backup-a\n    repo_name: missing-repo\n    paths:\n      - /data/photos\n",
	}
	for name, badYAML := range cases {
		t.Run(name, func(t *testing.T) {
			env := newSyncEnv(t)
			if _, err := env.st.CreateRepository(env.ctx, store.CreateRepositoryParams{
				Name: "existing-ui", Type: store.RepoTypeLocal, Location: "/tmp/existing-ui",
				Origin: store.RepoOriginAttach, Password: []byte("ui-password"),
			}); err != nil {
				t.Fatal(err)
			}
			env.gitRepo.commit(t, map[string]string{"bundle.yaml": badYAML})
			cfg := env.createSync("prod", nil)
			engine := env.newEngine()
			if _, err := engine.Plan(env.ctx, cfg.ID); err == nil {
				t.Fatal("Plan() succeeded on invalid bundle, want error")
			}
			stored, err := env.st.GetGitSyncByID(env.ctx, cfg.ID)
			if err != nil {
				t.Fatal(err)
			}
			if stored.LastStatus != store.GitSyncStatusFailed || stored.LastError == "" {
				t.Fatalf("failed plan state status=%q error=%q", stored.LastStatus, stored.LastError)
			}
			if strings.Contains(stored.LastError, "secret-pw-1") || strings.Contains(stored.LastError, "ui-password") {
				t.Fatalf("last_error leaked a secret: %s", stored.LastError)
			}
			repos, _ := env.st.ListRepositories(env.ctx)
			if len(repos) != 1 || repos[0].Name != "existing-ui" {
				t.Fatalf("repository table mutated by failed plan: %+v", repos)
			}
			if backups, _ := env.st.ListBackups(env.ctx); len(backups) != 0 {
				t.Fatalf("backup table mutated by failed plan: %+v", backups)
			}
			if sources, _ := env.st.ListSources(env.ctx); len(sources) != 0 {
				t.Fatalf("source table mutated by failed plan: %+v", sources)
			}
			if hooks, _ := env.st.ListHooks(env.ctx); len(hooks) != 0 {
				t.Fatalf("hook table mutated by failed plan: %+v", hooks)
			}
			if jobs, _ := env.st.ListJobs(env.ctx); len(jobs) != 0 {
				t.Fatalf("job table mutated by failed plan: %+v", jobs)
			}
			audits, _ := env.st.ListAudits(env.ctx, store.AuditFilter{Action: "sync.plan"})
			if len(audits) != 1 || audits[0].Status != store.AuditStatusFailed || audits[0].ErrorMsg == "" {
				t.Fatalf("failed plan audit = %+v", audits)
			}
			assertNoSecretsInAudits(t, env.st, "secret-pw-1", "ui-password")
		})
	}
}

func TestPlanRejectsScanPathTraversalAndSymlinkEscape(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	params := defaultFullBundle(t)
	env.gitRepo.commit(t, map[string]string{"bundle.yaml": renderFullBundle(params)})
	// Add a symlink in the repository worktree pointing outside the clone.
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "outside.yaml")
	if err := os.WriteFile(outsideFile, []byte(repoOnlyBundle("escaped", "local", "/tmp/escaped", "pw")), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(env.gitRepo.work, "escape.yaml")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	env.gitRepo.commit(t, nil)

	traversalCfg := env.createSync("prod-traversal", func(p *store.CreateGitSyncParams) {
		p.ScanPaths = []string{"../outside"}
	})
	engine := env.newEngine()
	if _, err := engine.Plan(env.ctx, traversalCfg.ID); err == nil {
		t.Fatal("Plan() accepted ../ scan path")
	}
	symlinkCfg := env.createSync("prod-symlink", func(p *store.CreateGitSyncParams) {
		p.ScanPaths = []string{"escape.yaml"}
	})
	if _, err := engine.Plan(env.ctx, symlinkCfg.ID); err == nil {
		t.Fatal("Plan() accepted symlink escaping workspace")
	}
	stored, _ := env.st.GetGitSyncByID(env.ctx, symlinkCfg.ID)
	if stored.LastStatus != store.GitSyncStatusFailed {
		t.Fatalf("symlink plan status = %q, want failed", stored.LastStatus)
	}
}

func TestPlanAndApplyAuditLogsRecordZeroSecrets(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	params := defaultFullBundle(t)
	params.repoPassword = "audit-repo-password-donotlog"
	params.hookSecret = "audit-hook-secret-donotlog"
	sha := env.gitRepo.commit(t, map[string]string{"bundle.yaml": renderFullBundle(params)})
	const pat = "audit-pat-donotlog"
	cfg := env.createSync("prod", func(p *store.CreateGitSyncParams) {
		p.AuthType = store.GitSyncAuthToken
		p.AuthSecret = []byte(pat)
	})
	engine := env.newEngine()
	if _, err := engine.Plan(env.ctx, cfg.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha, Actor: "admin"}); err != nil {
		t.Fatal(err)
	}
	assertNoSecretsInAudits(t, env.st, params.repoPassword, params.hookSecret, pat)
	audits, _ := env.st.ListAudits(env.ctx, store.AuditFilter{ResourceType: "git_sync", ResourceID: cfg.ID, Limit: 100})
	if len(audits) < 2 {
		t.Fatalf("expected plan and apply audits, got %+v", audits)
	}
	actions := map[string]bool{}
	for _, audit := range audits {
		actions[audit.Action] = true
		if audit.ResourceName != "prod" || audit.Trigger != store.AuditTriggerManual {
			t.Fatalf("audit attribution = %+v", audit)
		}
	}
	if !actions["sync.plan"] || !actions["sync.apply"] {
		t.Fatalf("audit actions = %v", actions)
	}
	applyAudits, _ := env.st.ListAudits(env.ctx, store.AuditFilter{Action: "sync.apply", ResourceID: cfg.ID})
	if len(applyAudits) == 0 {
		t.Fatal("missing sync.apply audit")
	}
	detail := applyAudits[0].Detail
	if detail["commit_sha"] != sha || detail["applied"] == nil || detail["counts"] == nil {
		t.Fatalf("apply audit detail = %+v", detail)
	}
}

func TestRepositoryAttachExistingResticRepo(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	resticDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(resticDir, "config"), []byte("restic-config"), 0o640); err != nil {
		t.Fatal(err)
	}
	sha := env.gitRepo.commit(t, map[string]string{
		"bundle.yaml": repoOnlyBundle("attach-repo", "local", resticDir, "attach-pass"),
	})
	cfg := env.createSync("prod", nil)
	engine := env.newEngine()

	plan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan(attach) error = %v", err)
	}
	item := findPlanItem(t, plan, string(declarative.EntityRepositories), "attach-repo")
	if item.Action != ActionCreate || !strings.Contains(item.Reason, "attach") {
		t.Fatalf("attach plan item = %+v", item)
	}
	res, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha})
	if err != nil {
		t.Fatalf("Apply(attach) error = %v", err)
	}
	if res.Created != 1 || res.Status != store.GitSyncStatusSucceeded {
		t.Fatalf("attach apply result = %+v", res)
	}
	if len(env.initCalls) != 0 {
		t.Fatalf("init was called for existing restic repository: %v", env.initCalls)
	}
	if len(env.verifyCalls) != 1 || env.verifyCalls[0] != resticDir {
		t.Fatalf("verify calls = %v, want %q", env.verifyCalls, resticDir)
	}
	repo, err := env.st.GetRepositoryByName(env.ctx, "attach-repo")
	if err != nil || repo.Origin != store.RepoOriginAttach || repo.ManagedBy != "git:prod" {
		t.Fatalf("attached repo = %+v, err=%v", repo, err)
	}
}

func TestDeleteOwnedRepoAndSourceBlockedByForeignManagedBackup(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	params := defaultFullBundle(t)
	sha1 := env.gitRepo.commit(t, map[string]string{"bundle.yaml": renderFullBundle(params)})
	cfg := env.createSync("prod", nil)
	engine := env.newEngine()
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha1}); err != nil {
		t.Fatalf("Apply(create) error = %v", err)
	}
	repo, err := env.st.GetRepositoryByName(env.ctx, params.repoName)
	if err != nil {
		t.Fatal(err)
	}
	source, err := env.st.GetSourceByName(env.ctx, params.sourceName)
	if err != nil {
		t.Fatal(err)
	}
	uiBackup, err := env.st.CreateBackup(env.ctx, store.CreateBackupParams{
		Name:      "ui-backup",
		RepoID:    repo.ID,
		SourceID:  source.ID,
		Sources:   []string{params.sourcePath},
		ManagedBy: store.DefaultManagedBy,
	})
	if err != nil {
		t.Fatalf("CreateBackup(ui) error = %v", err)
	}

	sha2 := env.gitRepo.commit(t, map[string]string{"bundle.yaml": "version: 1\n"})
	plan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan(delete with foreign dependent) error = %v", err)
	}
	if !plan.HasConflicts {
		t.Fatalf("plan has no conflicts: %+v", plan)
	}
	repoItem := findPlanItem(t, plan, string(declarative.EntityRepositories), params.repoName)
	if repoItem.Action != ActionConflict || !strings.Contains(repoItem.Reason, "ui-backup") || !repoItem.blockedDelete {
		t.Fatalf("repo conflict item = %+v", repoItem)
	}
	sourceItem := findPlanItem(t, plan, string(declarative.EntitySources), params.sourceName)
	if sourceItem.Action != ActionConflict || !strings.Contains(sourceItem.Reason, "ui-backup") || !sourceItem.blockedDelete {
		t.Fatalf("source conflict item = %+v", sourceItem)
	}
	if _, err := engine.Apply(env.ctx, ApplyRequest{
		SyncID: cfg.ID, ExpectedCommitSHA: sha2, ConfirmDeletes: true,
	}); !errors.Is(err, ErrManagedByConflict) {
		t.Fatalf("Apply(delete with foreign dependent) error = %v, want ErrManagedByConflict", err)
	}
	if _, err := env.st.GetRepository(env.ctx, repo.ID); err != nil {
		t.Fatalf("owned repository was deleted despite foreign backup: %v", err)
	}
	if _, err := env.st.GetSource(env.ctx, source.ID); err != nil {
		t.Fatalf("owned source was deleted despite foreign backup: %v", err)
	}
	storedBackup, err := env.st.GetBackup(env.ctx, uiBackup.ID)
	if err != nil {
		t.Fatalf("foreign UI backup was deleted/cascaded: %v", err)
	}
	if storedBackup.ManagedBy != store.DefaultManagedBy || storedBackup.RepoID != repo.ID || storedBackup.SourceID != source.ID {
		t.Fatalf("foreign UI backup was mutated: %+v", storedBackup)
	}
}

func TestReqAutoApplyCannotBypassStoredAutoApplyFalse(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	params := defaultFullBundle(t)
	sha1 := env.gitRepo.commit(t, map[string]string{"bundle.yaml": renderFullBundle(params)})
	cfg := env.createSync("prod", func(p *store.CreateGitSyncParams) {
		p.AutoApply = false
		p.AutoApplyDeletes = true
	})
	engine := env.newEngine()
	if _, err := engine.Apply(env.ctx, ApplyRequest{
		SyncID: cfg.ID, ExpectedCommitSHA: sha1, AutoApply: true,
	}); err != nil {
		t.Fatalf("Apply(create with req.AutoApply) error = %v", err)
	}
	if repos, _ := env.st.ListRepositories(env.ctx); len(repos) != 1 {
		t.Fatalf("create with req.AutoApply did not apply: %+v", repos)
	}
	sha2 := env.gitRepo.commit(t, map[string]string{"bundle.yaml": "version: 1\n"})
	if _, err := engine.Apply(env.ctx, ApplyRequest{
		SyncID: cfg.ID, ExpectedCommitSHA: sha2, AutoApply: true,
	}); !errors.Is(err, ErrDeleteConfirmationRequired) {
		t.Fatalf("Apply(delete req.AutoApply with cfg.AutoApply=false) error = %v, want ErrDeleteConfirmationRequired", err)
	}
	if repos, _ := env.st.ListRepositories(env.ctx); len(repos) != 1 {
		t.Fatalf("delete bypassed stored auto_apply=false: %+v", repos)
	}
}

func TestSOPSEncryptedFieldsNeverLeakIntoPlanOrLastPlanJSON(t *testing.T) {
	env := newSyncEnv(t)
	script := filepath.Join(t.TempDir(), "fake-sops.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncat \"$DREY_FAKE_SOPS_OUTPUT\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	plaintextPath := filepath.Join(t.TempDir(), "plain.yaml")
	t.Setenv("DREY_FAKE_SOPS_OUTPUT", plaintextPath)
	encryptedSOPS := "sops:\n  version: 3.8.1\n  age:\n    - recipient: age1test\n"

	repoLocation := filepath.Join(t.TempDir(), "restic-repo")
	sourcePath := filepath.Join(t.TempDir(), "photos")
	writePlain := func(suffix string) {
		t.Helper()
		body := fmt.Sprintf(`version: 1
repositories:
  - name: main-repo
    type: local
    location: %s
    password: %s
sources:
  - name: photos
    paths:
      - %s
backups:
  - name: photos-daily
    repo_name: main-repo
    source_name: photos
hooks:
  - name: alert
    http:
      url: https://hooks.example.com/notify
      headers:
        X-Api-Key: %s
      body_template: %s
      secret: %s
jobs:
  - name: nightly
    hooks:
      on_success: [alert]
    steps:
      - id: run
        uses: backup
        with:
          backup_name: photos-daily
      - id: approve
        uses: approval
        with:
          timeout: 1h
          message: %s
`,
			quoteYAML(repoLocation),
			quoteYAML("repo-pw-constant"),
			quoteYAML(sourcePath),
			quoteYAML("sops-header-secret-"+suffix),
			quoteYAML(`{"token":"sops-body-secret-`+suffix+`"}`),
			quoteYAML("sops-hook-secret-"+suffix),
			quoteYAML("sops-step-secret-"+suffix),
		)
		if err := os.WriteFile(plaintextPath, []byte(body), 0o640); err != nil {
			t.Fatal(err)
		}
	}

	writePlain("one")
	sha1 := env.gitRepo.commit(t, map[string]string{"secret-bundle.yaml": encryptedSOPS})
	cfg := env.createSync("prod", nil)
	t.Setenv("SOPS_AGE_KEY", "AGE-SECRET-KEY-1-FAKE-SOPS-TEST")
	engine := env.newEngine(WithSopsOptions(sops.Options{SopsBinary: script}))

	checkNoLeak := func(plan *SyncPlan, secrets []string) {
		t.Helper()
		raw, err := json.Marshal(plan)
		if err != nil {
			t.Fatal(err)
		}
		stored, err := env.st.GetGitSyncByID(env.ctx, cfg.ID)
		if err != nil {
			t.Fatal(err)
		}
		haystack := string(raw) + "\n" + string(stored.LastPlan)
		for _, secretValue := range secrets {
			if strings.Contains(haystack, secretValue) {
				t.Fatalf("plan leaked decrypted secret %q: %s", secretValue, haystack)
			}
		}
	}

	secrets1 := []string{
		"repo-pw-constant", "sops-header-secret-one", "sops-body-secret-one",
		"sops-hook-secret-one", "sops-step-secret-one",
	}
	plan1, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan(SOPS create) error = %v", err)
	}
	checkNoLeak(plan1, secrets1)
	hookItem := findPlanItem(t, plan1, string(declarative.EntityHooks), "alert")
	foundHeader, foundTemplate := false, false
	for _, field := range hookItem.Fields {
		switch field.Field {
		case "http.headers":
			foundHeader = true
			if !field.Secret || field.New != "***" {
				t.Fatalf("SOPS hook headers field not redacted: %+v", field)
			}
		case "http.body_template":
			foundTemplate = true
			if !field.Secret || field.New != "***" {
				t.Fatalf("SOPS hook body_template field not redacted: %+v", field)
			}
		}
	}
	if !foundHeader || !foundTemplate {
		t.Fatalf("hook plan missing redacted header/body fields: %+v", hookItem.Fields)
	}
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha1}); err != nil {
		t.Fatalf("Apply(SOPS create) error = %v", err)
	}

	writePlain("two")
	sha2 := env.gitRepo.commit(t, map[string]string{"secret-bundle.yaml": encryptedSOPS + "# revision two\n"})
	plan2, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan(SOPS update) error = %v", err)
	}
	allSecrets := append(append([]string{}, secrets1...), []string{
		"sops-header-secret-two", "sops-body-secret-two",
		"sops-hook-secret-two", "sops-step-secret-two",
	}...)
	checkNoLeak(plan2, allSecrets)
	if plan2.Counts.Update != 2 {
		t.Fatalf("SOPS update counts = %+v items=%+v", plan2.Counts, plan2.Items)
	}
	_ = sha2
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha2}); err != nil {
		t.Fatalf("Apply(SOPS update) error = %v", err)
	}
	assertNoSecretsInAudits(t, env.st, allSecrets...)
}

func TestHookHeadersAndBodyTemplateMaskedInFieldDiff(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	repoLocation := filepath.Join(t.TempDir(), "restic-repo")
	sourcePath := filepath.Join(t.TempDir(), "photos")
	render := func(headerValue, template string) string {
		return fmt.Sprintf(`version: 1
repositories:
  - name: main-repo
    type: local
    location: %s
    password: "repo-pass"
sources:
  - name: photos
    paths:
      - %s
hooks:
  - name: alert
    http:
      url: https://hooks.example.com/notify
      headers:
        X-Api-Key: %s
      body_template: %s
`, quoteYAML(repoLocation), quoteYAML(sourcePath), quoteYAML(headerValue), quoteYAML(template))
	}
	sha1 := env.gitRepo.commit(t, map[string]string{"bundle.yaml": render("plain-header-secret", `{"token":"plain-template-secret"}`)})
	cfg := env.createSync("prod", nil)
	engine := env.newEngine()
	plan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan(create) error = %v", err)
	}
	assertPlanRawClean := func(plan *SyncPlan, secrets ...string) {
		t.Helper()
		raw, _ := json.Marshal(plan)
		stored, _ := env.st.GetGitSyncByID(env.ctx, cfg.ID)
		haystack := string(raw) + "\n" + string(stored.LastPlan)
		for _, secretValue := range secrets {
			if strings.Contains(haystack, secretValue) {
				t.Fatalf("plan leaked hook header/template value %q: %s", secretValue, haystack)
			}
		}
	}
	assertPlanRawClean(plan, "plain-header-secret", "plain-template-secret")
	hookItem := findPlanItem(t, plan, string(declarative.EntityHooks), "alert")
	for _, field := range hookItem.Fields {
		switch field.Field {
		case "http.headers":
			masked, ok := field.New.(map[string]any)
			if !field.Secret || !ok || masked["X-Api-Key"] != "***" {
				t.Fatalf("hook headers not masked: %+v", field)
			}
		case "http.body_template":
			if !field.Secret || field.New != "***" {
				t.Fatalf("hook body_template not masked: %+v", field)
			}
		}
	}
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha1}); err != nil {
		t.Fatal(err)
	}
	sha2 := env.gitRepo.commit(t, map[string]string{"bundle.yaml": render("plain-header-secret-two", `{"token":"plain-template-secret-two"}`)})
	updatePlan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan(update) error = %v", err)
	}
	assertPlanRawClean(updatePlan,
		"plain-header-secret", "plain-template-secret",
		"plain-header-secret-two", "plain-template-secret-two")
	hookUpdate := findPlanItem(t, updatePlan, string(declarative.EntityHooks), "alert")
	for _, field := range hookUpdate.Fields {
		switch field.Field {
		case "http.headers":
			oldMasked, oldOK := field.Old.(map[string]any)
			newMasked, newOK := field.New.(map[string]any)
			if !field.Secret || !oldOK || !newOK || oldMasked["X-Api-Key"] != "***" || newMasked["X-Api-Key"] != "***" {
				t.Fatalf("hook update headers field not masked: %+v", field)
			}
		case "http.body_template":
			if !field.Secret || field.Old != "***" || field.New != "***" {
				t.Fatalf("hook update body_template field not masked: %+v", field)
			}
		}
	}
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha2}); err != nil {
		t.Fatal(err)
	}
	assertNoSecretsInAudits(t, env.st,
		"plain-header-secret", "plain-template-secret",
		"plain-header-secret-two", "plain-template-secret-two")
}

func TestSOPSParseErrorSanitizesEchoedSecretAndPreservesSentinel(t *testing.T) {
	env := newSyncEnv(t)
	script := filepath.Join(t.TempDir(), "fake-sops.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncat \"$DREY_FAKE_SOPS_OUTPUT\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	plaintextPath := filepath.Join(t.TempDir(), "plain.yaml")
	t.Setenv("DREY_FAKE_SOPS_OUTPUT", plaintextPath)
	const secret = "sops-echoed-timezone-secret"
	malformed := fmt.Sprintf(`version: 1
jobs:
  - name: broken
    on:
      cron: "0 2 * * *"
      timezone: %s
    steps:
      - id: approve
        uses: approval
`, quoteYAML(secret))
	if err := os.WriteFile(plaintextPath, []byte(malformed), 0o640); err != nil {
		t.Fatal(err)
	}
	env.gitRepo.commit(t, map[string]string{
		"secret-bundle.yaml": "sops:\n  version: 3.8.1\n  age:\n    - recipient: age1test\n",
	})
	cfg := env.createSync("prod", nil)
	t.Setenv("SOPS_AGE_KEY", "AGE-SECRET-KEY-1-FAKE-SOPS-TEST")
	engine := env.newEngine(WithSopsOptions(sops.Options{SopsBinary: script}))

	_, err := engine.Plan(env.ctx, cfg.ID)
	if err == nil {
		t.Fatal("Plan() succeeded on malformed SOPS YAML, want error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("returned error leaked SOPS secret: %v", err)
	}
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("error = %v, want errors.Is(ErrValidation)", err)
	}
	stored, err := env.st.GetGitSyncByID(env.ctx, cfg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.LastStatus != store.GitSyncStatusFailed || stored.LastError == "" {
		t.Fatalf("failed plan state status=%q error=%q", stored.LastStatus, stored.LastError)
	}
	if strings.Contains(stored.LastError, secret) {
		t.Fatalf("last_error leaked SOPS secret: %s", stored.LastError)
	}
	audits, err := env.st.ListAudits(env.ctx, store.AuditFilter{Action: "sync.plan", Limit: 10})
	if err != nil || len(audits) != 1 || audits[0].Status != store.AuditStatusFailed {
		t.Fatalf("failed plan audits = %+v, %v", audits, err)
	}
	if strings.Contains(audits[0].ErrorMsg, secret) {
		t.Fatalf("audit error_msg leaked SOPS secret: %s", audits[0].ErrorMsg)
	}
	rawDetail, _ := json.Marshal(audits[0].Detail)
	if strings.Contains(string(rawDetail), secret) {
		t.Fatalf("audit detail leaked SOPS secret: %s", rawDetail)
	}
}

func TestSOPSParseErrorScrubsOverlappingSecretsLongestFirst(t *testing.T) {
	env := newSyncEnv(t)
	script := filepath.Join(t.TempDir(), "fake-sops.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncat \"$DREY_FAKE_SOPS_OUTPUT\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	plaintextPath := filepath.Join(t.TempDir(), "plain.yaml")
	t.Setenv("DREY_FAKE_SOPS_OUTPUT", plaintextPath)
	const (
		shortSecret  = "hunter2"
		longSecret   = "hunter2-and-more-secret"
		leakedSuffix = "and-more-secret"
	)
	malformed := fmt.Sprintf(`version: 1
repositories:
  - name: main-repo
    type: local
    location: /tmp/restic-repo
    password: %s
backups:
  - name: broken-backup
    repo_name: main-repo
    paths:
      - /tmp/source
    on:
      cron: "0 2 * * *"
      timezone: %s
`, quoteYAML(shortSecret), quoteYAML(longSecret))
	if err := os.WriteFile(plaintextPath, []byte(malformed), 0o640); err != nil {
		t.Fatal(err)
	}
	env.gitRepo.commit(t, map[string]string{
		"secret-bundle.yaml": "sops:\n  version: 3.8.1\n  age:\n    - recipient: age1test\n",
	})
	cfg := env.createSync("prod", nil)
	t.Setenv("SOPS_AGE_KEY", "AGE-SECRET-KEY-1-FAKE-SOPS-TEST")
	engine := env.newEngine(WithSopsOptions(sops.Options{SopsBinary: script}))

	assertScrubbed := func(label, text string) {
		t.Helper()
		for _, forbidden := range []string{shortSecret, longSecret, leakedSuffix} {
			if strings.Contains(text, forbidden) {
				t.Fatalf("%s leaked overlapping SOPS secret fragment %q: %s", label, forbidden, text)
			}
		}
	}

	_, err := engine.Plan(env.ctx, cfg.ID)
	if err == nil {
		t.Fatal("Plan() succeeded on malformed SOPS YAML, want error")
	}
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("error = %v, want errors.Is(ErrValidation)", err)
	}
	assertScrubbed("returned error", err.Error())

	stored, err := env.st.GetGitSyncByID(env.ctx, cfg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.LastStatus != store.GitSyncStatusFailed || stored.LastError == "" {
		t.Fatalf("failed plan state status=%q error=%q", stored.LastStatus, stored.LastError)
	}
	assertScrubbed("last_error", stored.LastError)
	if !strings.Contains(stored.LastError, "***") {
		t.Fatalf("last_error = %q, want redaction marker", stored.LastError)
	}

	audits, err := env.st.ListAudits(env.ctx, store.AuditFilter{Action: "sync.plan", Limit: 10})
	if err != nil || len(audits) != 1 || audits[0].Status != store.AuditStatusFailed {
		t.Fatalf("failed plan audits = %+v, %v", audits, err)
	}
	assertScrubbed("audit error_msg", audits[0].ErrorMsg)
	rawDetail, _ := json.Marshal(audits[0].Detail)
	assertScrubbed("audit detail", string(rawDetail))
}

func TestSOPSParseErrorSanitizesNonStringSecretScalarAndPreservesSentinel(t *testing.T) {
	cases := map[string]struct {
		yamlValue string
		rawSecret string
	}{
		"oversized int": {
			yamlValue: "!!int 9223372036854775808",
			rawSecret: "9223372036854775808",
		},
		"invalid bool": {
			yamlValue: "!!bool definitely-not-a-bool",
			rawSecret: "definitely-not-a-bool",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			env := newSyncEnv(t)
			script := filepath.Join(t.TempDir(), "fake-sops.sh")
			if err := os.WriteFile(script, []byte("#!/bin/sh\ncat \"$DREY_FAKE_SOPS_OUTPUT\"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			plaintextPath := filepath.Join(t.TempDir(), "plain.yaml")
			t.Setenv("DREY_FAKE_SOPS_OUTPUT", plaintextPath)
			malformed := fmt.Sprintf(`version: 1
jobs:
  - name: broken
    on:
      cron: "0 2 * * *"
      timezone: UTC
    steps:
      - id: run
        uses: backup
        with:
          backup_name: photos-daily
          token: %s
`, tc.yamlValue)
			if err := os.WriteFile(plaintextPath, []byte(malformed), 0o640); err != nil {
				t.Fatal(err)
			}
			env.gitRepo.commit(t, map[string]string{
				"secret-bundle.yaml": "sops:\n  version: 3.8.1\n  age:\n    - recipient: age1test\n",
			})
			cfg := env.createSync("prod", nil)
			t.Setenv("SOPS_AGE_KEY", "AGE-SECRET-KEY-1-FAKE-SOPS-TEST")
			engine := env.newEngine(WithSopsOptions(sops.Options{SopsBinary: script}))

			_, err := engine.Plan(env.ctx, cfg.ID)
			if err == nil {
				t.Fatal("Plan() succeeded on malformed SOPS YAML, want error")
			}
			if strings.Contains(err.Error(), tc.rawSecret) {
				t.Fatalf("returned error leaked SOPS secret: %v", err)
			}
			if !errors.Is(err, ErrValidation) {
				t.Fatalf("error = %v, want errors.Is(ErrValidation)", err)
			}
			stored, err := env.st.GetGitSyncByID(env.ctx, cfg.ID)
			if err != nil {
				t.Fatal(err)
			}
			if stored.LastStatus != store.GitSyncStatusFailed || stored.LastError == "" {
				t.Fatalf("failed plan state status=%q error=%q", stored.LastStatus, stored.LastError)
			}
			if strings.Contains(stored.LastError, tc.rawSecret) {
				t.Fatalf("last_error leaked SOPS secret: %s", stored.LastError)
			}
			audits, err := env.st.ListAudits(env.ctx, store.AuditFilter{Action: "sync.plan", Limit: 10})
			if err != nil || len(audits) != 1 || audits[0].Status != store.AuditStatusFailed {
				t.Fatalf("failed plan audits = %+v, %v", audits, err)
			}
			if strings.Contains(audits[0].ErrorMsg, tc.rawSecret) {
				t.Fatalf("audit error_msg leaked SOPS secret: %s", audits[0].ErrorMsg)
			}
			rawDetail, _ := json.Marshal(audits[0].Detail)
			if strings.Contains(string(rawDetail), tc.rawSecret) {
				t.Fatalf("audit detail leaked SOPS secret: %s", rawDetail)
			}
			assertNoSecretsInAudits(t, env.st, tc.rawSecret)
		})
	}
}

func TestSOPSCommonValuesDoNotOverRedactNonSOPSFieldsOrReasons(t *testing.T) {
	env := newSyncEnv(t)
	script := filepath.Join(t.TempDir(), "fake-sops.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncat \"$DREY_FAKE_SOPS_OUTPUT\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	plaintextPath := filepath.Join(t.TempDir(), "plain.yaml")
	t.Setenv("DREY_FAKE_SOPS_OUTPUT", plaintextPath)
	repoLocation := filepath.Join(t.TempDir(), "sops-repo")
	sourcePath := filepath.Join(t.TempDir(), "plain-photos")
	const sopsPassword = "sops-password-secret"
	sopsPlaintext := fmt.Sprintf(`version: 1
repositories:
  - name: sops-repo
    type: local
    location: %s
    password: %s
`, quoteYAML(repoLocation), quoteYAML(sopsPassword))
	if err := os.WriteFile(plaintextPath, []byte(sopsPlaintext), 0o640); err != nil {
		t.Fatal(err)
	}
	nonEmptyDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(nonEmptyDir, "keep.txt"), []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}
	plainBundle := fmt.Sprintf(`version: 1
repositories:
  - name: warn-repo
    type: local
    location: %s
    password: "plain-warn-password"
sources:
  - name: plain-source
    paths:
      - %s
backups:
  - name: plain-backup
    repo_name: sops-repo
    source_name: plain-source
    tags: [production-tag-long]
`, quoteYAML(nonEmptyDir), quoteYAML(sourcePath))
	env.gitRepo.commit(t, map[string]string{
		"10-sops.yaml":  "sops:\n  version: 3.8.1\n  age:\n    - recipient: age1test\n",
		"20-plain.yaml": plainBundle,
	})
	cfg := env.createSync("prod", nil)
	t.Setenv("SOPS_AGE_KEY", "AGE-SECRET-KEY-1-FAKE-SOPS-TEST")
	engine := env.newEngine(
		WithSopsOptions(sops.Options{SopsBinary: script}),
		WithAllowInitNonEmptyDir(true),
	)
	plan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	rawPlan, _ := json.Marshal(plan)
	stored, _ := env.st.GetGitSyncByID(env.ctx, cfg.ID)
	if strings.Contains(string(rawPlan)+string(stored.LastPlan), sopsPassword) {
		t.Fatalf("plan leaked SOPS password")
	}
	sourceItem := findPlanItem(t, plan, string(declarative.EntitySources), "plain-source")
	if len(sourceItem.Fields) != 1 || sourceItem.Fields[0].Field != "paths" {
		t.Fatalf("source fields = %+v", sourceItem.Fields)
	}
	paths, ok := sourceItem.Fields[0].New.([]string)
	if !ok || len(paths) != 1 || paths[0] != sourcePath {
		t.Fatalf("non-SOPS source paths were corrupted: %#v", sourceItem.Fields[0].New)
	}
	backupItem := findPlanItem(t, plan, string(declarative.EntityBackups), "plain-backup")
	foundTags := false
	for _, field := range backupItem.Fields {
		if field.Field == "tags" {
			foundTags = true
			tags, ok := field.New.([]string)
			if !ok || len(tags) != 1 || tags[0] != "production-tag-long" {
				t.Fatalf("non-SOPS backup tags were corrupted: %#v", field.New)
			}
		}
	}
	if !foundTags {
		t.Fatalf("backup plan missing tags field: %+v", backupItem.Fields)
	}
	warningItem := findPlanItem(t, plan, string(declarative.EntityRepositories), "warn-repo")
	if warningItem.Action != ActionWarning || strings.Contains(warningItem.Reason, "***") ||
		!strings.Contains(warningItem.Reason, "DREY_ALLOW_INIT_NONEMPTY_DIR") {
		t.Fatalf("non-SOPS warning reason was corrupted: %+v", warningItem)
	}
	// Error paths must preserve the sentinel and readable confirm_repo_names text.
	_, applyErr := engine.Apply(env.ctx, ApplyRequest{
		SyncID: cfg.ID, ExpectedCommitSHA: plan.CommitSHA,
	})
	if !errors.Is(applyErr, ErrRepoConfirmationRequired) {
		t.Fatalf("Apply() error = %v, want ErrRepoConfirmationRequired", applyErr)
	}
	msg := applyErr.Error()
	if !strings.Contains(msg, "confirm_repo_names") || !strings.Contains(msg, "warn-repo") || strings.Contains(msg, "***") {
		t.Fatalf("confirmation error message was corrupted: %s", msg)
	}
}

func TestRedactedErrorPreservesSentinelErrors(t *testing.T) {
	t.Parallel()
	red := &redactor{}
	red.add("super-secret-value")
	sentinels := []error{
		ErrValidation,
		ErrManagedByConflict,
		ErrRepoConfirmationRequired,
		ErrDeleteConfirmationRequired,
		ErrCommitMismatch,
		ErrPlanHasConflicts,
	}
	for _, sentinel := range sentinels {
		err := red.err(fmt.Errorf("%w: leaked super-secret-value", sentinel))
		if !errors.Is(err, sentinel) {
			t.Fatalf("redacted error %v does not match sentinel %v", err, sentinel)
		}
		if strings.Contains(err.Error(), "super-secret-value") || !strings.Contains(err.Error(), "***") {
			t.Fatalf("redacted error = %q, want scrubbed message", err.Error())
		}
		wrapped := fmt.Errorf("outer: %w", err)
		if !errors.Is(wrapped, sentinel) {
			t.Fatalf("nested wrapped error %v lost sentinel %v", wrapped, sentinel)
		}
	}
}

func TestRepositoryDeleteCallbackCarriesRepositoryID(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	const repoName = "delete-callback-repo"
	location := filepath.Join(t.TempDir(), "restic-repo")
	bundle := repoOnlyBundle(repoName, "local", location, "delete-pass")
	sha1 := env.gitRepo.commit(t, map[string]string{"bundle.yaml": bundle})
	cfg := env.createSync("prod", nil)
	engine := env.newEngine()

	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha1}); err != nil {
		t.Fatalf("Apply(create) error = %v", err)
	}
	repo, err := env.st.GetRepositoryByName(env.ctx, repoName)
	if err != nil {
		t.Fatalf("GetRepositoryByName() error = %v", err)
	}
	if len(env.repoChanged) != 1 || env.repoChanged[0] != repoName ||
		len(env.repoChangedIDs) != 1 || env.repoChangedIDs[0] != repo.ID {
		t.Fatalf("create callbacks = names %v ids %v, want %q/%q", env.repoChanged, env.repoChangedIDs, repoName, repo.ID)
	}

	sha2 := env.gitRepo.commit(t, map[string]string{"bundle.yaml": "version: 1\n"})
	deleteRes, err := engine.Apply(env.ctx, ApplyRequest{
		SyncID: cfg.ID, ExpectedCommitSHA: sha2, ConfirmDeletes: true,
	})
	if err != nil {
		t.Fatalf("Apply(delete) error = %v", err)
	}
	if deleteRes.Deleted != 1 || deleteRes.Status != store.GitSyncStatusSucceeded {
		t.Fatalf("delete apply result = %+v", deleteRes)
	}
	if _, err := env.st.GetRepositoryByName(env.ctx, repoName); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("repository still exists after delete: %v", err)
	}
	if len(env.repoChanged) != 2 || env.repoChanged[1] != repoName ||
		len(env.repoChangedIDs) != 2 || env.repoChangedIDs[1] != repo.ID {
		t.Fatalf("delete callbacks = names %v ids %v, want %q/%q", env.repoChanged, env.repoChangedIDs, repoName, repo.ID)
	}
}

func TestSOPSNonSecretDiffFieldsStayReadable(t *testing.T) {
	env := newSyncEnv(t)
	script := filepath.Join(t.TempDir(), "fake-sops.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncat \"$DREY_FAKE_SOPS_OUTPUT\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	plaintextPath := filepath.Join(t.TempDir(), "plain.yaml")
	t.Setenv("DREY_FAKE_SOPS_OUTPUT", plaintextPath)
	encryptedSOPS := "sops:\n  version: 3.8.1\n  age:\n    - recipient: age1test\n"
	repoLocation := filepath.Join(t.TempDir(), "restic-repo")
	sourcePath := filepath.Join(t.TempDir(), "photos")
	hookURL := "https://hooks.example.com/readable"
	body := fmt.Sprintf(`version: 1
repositories:
  - name: readable-repo
    type: local
    location: %s
    password: %s
sources:
  - name: readable-source
    paths:
      - %s
backups:
  - name: readable-backup
    repo_name: readable-repo
    source_name: readable-source
    tags: [readable-tag]
hooks:
  - name: readable-hook
    http:
      url: %s
      headers:
        X-Api-Key: %s
      body_template: %s
      secret: %s
  - name: readable-hook
    http:
      url: https://hooks.example.com/second
`,
		quoteYAML(repoLocation), quoteYAML("readable-password-secret"),
		quoteYAML(sourcePath), quoteYAML(hookURL), quoteYAML("readable-header-secret"),
		quoteYAML(`{"token":"readable-body-secret"}`), quoteYAML("readable-hook-secret"))
	// Remove duplicate hook name; second source line was only to keep fmt simple.
	body = strings.Replace(body, "  - name: readable-hook\n    http:\n      url: https://hooks.example.com/second\n", "", 1)
	if err := os.WriteFile(plaintextPath, []byte(body), 0o640); err != nil {
		t.Fatal(err)
	}
	env.gitRepo.commit(t, map[string]string{"secret-bundle.yaml": encryptedSOPS})
	cfg := env.createSync("sops-readable", nil)
	t.Setenv("SOPS_AGE_KEY", "AGE-SECRET-KEY-1-FAKE-SOPS-TEST")
	engine := env.newEngine(WithSopsOptions(sops.Options{SopsBinary: script}))
	plan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	if raw, _ := json.Marshal(plan); strings.Contains(string(raw), "readable-password-secret") ||
		strings.Contains(string(raw), "readable-header-secret") ||
		strings.Contains(string(raw), "readable-body-secret") || strings.Contains(string(raw), "readable-hook-secret") {
		t.Fatalf("SOPS plan leaked secrets: %s", raw)
	}
	repoItem := findPlanItem(t, plan, string(declarative.EntityRepositories), "readable-repo")
	var locationField *FieldDiff
	for i := range repoItem.Fields {
		if repoItem.Fields[i].Field == "location" {
			locationField = &repoItem.Fields[i]
		}
		if repoItem.Fields[i].Field == "password" {
			if !repoItem.Fields[i].Secret || repoItem.Fields[i].New != "***" {
				t.Fatalf("SOPS password field not masked: %+v", repoItem.Fields[i])
			}
		}
	}
	if locationField == nil || locationField.Secret || locationField.New != repoLocation {
		t.Fatalf("SOPS repository location field not readable: %+v", repoItem.Fields)
	}
	sourceItem := findPlanItem(t, plan, string(declarative.EntitySources), "readable-source")
	if len(sourceItem.Fields) != 1 || sourceItem.Fields[0].Field != "paths" || sourceItem.Fields[0].Secret {
		t.Fatalf("SOPS source paths field not readable: %+v", sourceItem.Fields)
	}
	hookItem := findPlanItem(t, plan, string(declarative.EntityHooks), "readable-hook")
	foundURL, foundHeaders, foundBody := false, false, false
	for _, field := range hookItem.Fields {
		switch field.Field {
		case "http.url":
			foundURL = true
			if field.Secret || field.New != "https://hooks.example.com" {
				t.Fatalf("SOPS hook URL field not readable at host level: %+v", field)
			}
		case "http.headers":
			foundHeaders = true
			if !field.Secret || field.New != "***" {
				t.Fatalf("SOPS hook headers field not masked: %+v", field)
			}
		case "http.body_template":
			foundBody = true
			if !field.Secret || field.New != "***" {
				t.Fatalf("SOPS hook body template not masked: %+v", field)
			}
		}
	}
	if !foundURL || !foundHeaders || !foundBody {
		t.Fatalf("SOPS hook fields missing readable url or masked secret fields: %+v", hookItem.Fields)
	}
}

func TestConflictCarriesFileLineAndFieldDiff(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	if _, err := env.st.CreateRepository(env.ctx, store.CreateRepositoryParams{
		Name: "ui-repo", Type: store.RepoTypeLocal, Location: "/tmp/ui-repo",
		Origin: store.RepoOriginAttach, Password: []byte("ui-pass"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.st.CreateSource(env.ctx, store.CreateSourceParams{
		Name: "ui-source", Paths: []string{"/tmp/ui-source"},
	}); err != nil {
		t.Fatal(err)
	}
	bundle := `version: 1
repositories:
  - name: ui-repo
    type: local
    location: /tmp/git-repo
    password: "git-pass"
sources:
  - name: ui-source
    paths:
      - /tmp/git-source
`
	sha := env.gitRepo.commit(t, map[string]string{"bundle.yaml": bundle})
	cfg := env.createSync("prod", nil)
	engine := env.newEngine()
	plan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	for _, tc := range []struct {
		entity, name, wantField string
	}{
		{string(declarative.EntityRepositories), "ui-repo", "location"},
		{string(declarative.EntitySources), "ui-source", "paths"},
	} {
		item := findPlanItem(t, plan, tc.entity, tc.name)
		if item.Action != ActionConflict {
			t.Fatalf("conflict item %s/%s = %+v", tc.entity, tc.name, item)
		}
		if item.File != "bundle.yaml" || item.Line <= 0 || !strings.HasPrefix(item.Location, "bundle.yaml:") {
			t.Fatalf("conflict provenance = file:%q line:%d location:%q", item.File, item.Line, item.Location)
		}
		foundManaged, foundField := false, false
		for _, field := range item.Fields {
			if field.Field == "managed_by" {
				foundManaged = true
			}
			if field.Field == tc.wantField {
				foundField = true
			}
		}
		if !foundManaged || !foundField {
			t.Fatalf("conflict field diff = %+v, want managed_by and %s", item.Fields, tc.wantField)
		}
	}
	_, err = engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha})
	if !errors.Is(err, ErrPlanHasConflicts) {
		t.Fatalf("Apply(conflicts) error = %v, want ErrPlanHasConflicts", err)
	}
	if !strings.Contains(err.Error(), "bundle.yaml:") || !strings.Contains(err.Error(), "location") {
		t.Fatalf("conflict error lacks file:line/fields: %v", err)
	}
}

func TestGitProviderSecretWorksWhenBoundToSync(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	params := defaultFullBundle(t)
	env.gitRepo.commit(t, map[string]string{"bundle.yaml": renderFullBundle(params)})
	provider, err := env.st.CreateGitProvider(env.ctx, store.CreateGitProviderParams{
		Name: "local-provider", ProviderType: store.GitProviderGeneric,
		BaseURL: "https://github.com", AuthType: store.GitSyncAuthToken,
		AuthSecret: []byte("provider-pat-secret"),
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := env.createSync("provider-bound", func(p *store.CreateGitSyncParams) {
		p.AuthType = store.GitSyncAuthNone
		p.ProviderID = provider.ID
	})
	engine := env.newEngine()
	plan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	if plan.Counts.Create != 5 {
		t.Fatalf("provider-bound plan counts = %+v", plan.Counts)
	}
	stored, _ := env.st.GetGitSyncByID(env.ctx, cfg.ID)
	if stored.ProviderID != provider.ID {
		t.Fatalf("stored sync provider_id = %q, want %q", stored.ProviderID, provider.ID)
	}
	if strings.Contains(string(stored.LastPlan), "provider-pat-secret") {
		t.Fatalf("provider secret leaked into last_plan_json: %s", stored.LastPlan)
	}
	assertNoSecretsInAudits(t, env.st, "provider-pat-secret")
}

func TestSOPSInlineJobHookLiteralSecretIsRejectedAndNeverPersisted(t *testing.T) {
	env := newSyncEnv(t)
	script := filepath.Join(t.TempDir(), "fake-sops.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncat \"$DREY_FAKE_SOPS_OUTPUT\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	plaintextPath := filepath.Join(t.TempDir(), "plain.yaml")
	t.Setenv("DREY_FAKE_SOPS_OUTPUT", plaintextPath)
	encryptedSOPS := "sops:\n  version: 3.8.1\n  age:\n    - recipient: age1test\n"
	const literalSecret = "sops-inline-literal-secret-value"
	plaintext := fmt.Sprintf(`version: 1
jobs:
  - name: sops-inline-job
    hooks:
      on_success:
        - name: inline-sops
          http:
            url: https://hooks.example.com/inline
            method: POST
            secret: %s
    steps:
      - id: approve
        uses: approval
        with:
          timeout: 1m
`, quoteYAML(literalSecret))
	if err := os.WriteFile(plaintextPath, []byte(plaintext), 0o640); err != nil {
		t.Fatal(err)
	}
	env.gitRepo.commit(t, map[string]string{"secret-bundle.yaml": encryptedSOPS})
	cfg := env.createSync("sops-inline", nil)
	t.Setenv("SOPS_AGE_KEY", "AGE-SECRET-KEY-1-FAKE-SOPS-TEST")
	engine := env.newEngine(WithSopsOptions(sops.Options{SopsBinary: script}))
	_, err := engine.Plan(env.ctx, cfg.ID)
	if err == nil {
		t.Fatal("Plan() accepted SOPS-decrypted literal inline hook secret")
	}
	if strings.Contains(err.Error(), literalSecret) {
		t.Fatalf("Plan error leaked literal inline secret: %v", err)
	}
	stored, _ := env.st.GetGitSyncByID(env.ctx, cfg.ID)
	if strings.Contains(stored.LastError, literalSecret) || strings.Contains(string(stored.LastPlan), literalSecret) {
		t.Fatalf("stored sync leaked literal inline secret: error=%q plan=%s", stored.LastError, stored.LastPlan)
	}
	assertNoSecretsInAudits(t, env.st, literalSecret)
}

func TestSOPSRedactNestedStringMapSecrets(t *testing.T) {
	t.Parallel()
	fields := []FieldDiff{{
		Field: "hooks",
		New: map[string]any{
			"named": "alert",
			"http":  map[string]string{"secret": "nested-secret-value", "url": "https://example.com"},
		},
	}}
	redacted := redactFieldsForSOPS(fields)
	raw, _ := json.Marshal(redacted)
	if strings.Contains(string(raw), "nested-secret-value") {
		t.Fatalf("nested map[string]string secret leaked: %s", raw)
	}
	if !strings.Contains(string(raw), "***") || !strings.Contains(string(raw), "alert") {
		t.Fatalf("unexpected nested redaction result: %s", raw)
	}
}

type recordingSyncPuller struct {
	pat string
}

func (p *recordingSyncPuller) Sync(_ context.Context, req git.PullRequest) (git.PullResult, error) {
	p.pat = req.PAT
	return git.PullResult{}, errors.New("stop after recording pat")
}

func TestGitProviderAuthNoneDoesNotUseStoredProviderSecret(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	provider, err := env.st.CreateGitProvider(env.ctx, store.CreateGitProviderParams{
		Name: "provider-mode-test", ProviderType: store.GitProviderGeneric,
		BaseURL: "https://github.com", AuthType: store.GitSyncAuthToken,
		AuthSecret: []byte("provider-secret-pat"),
	})
	if err != nil {
		t.Fatal(err)
	}
	none := store.GitSyncAuthNone
	provider, err = env.st.UpdateGitProvider(env.ctx, provider.ID, store.UpdateGitProviderParams{AuthType: &none})
	if err != nil {
		t.Fatal(err)
	}
	if !provider.HasAuthSecret || provider.AuthType != store.GitSyncAuthNone {
		t.Fatalf("provider update = %+v, want auth none retaining sealed secret", provider)
	}
	cfg := env.createSync("provider-none-sync", func(p *store.CreateGitSyncParams) {
		p.ProviderID = provider.ID
		p.AuthType = store.GitSyncAuthNone
	})
	puller := &recordingSyncPuller{}
	engine := env.newEngine(WithPuller(puller))
	if _, err := engine.Plan(env.ctx, cfg.ID); err == nil {
		t.Fatal("Plan() unexpectedly succeeded with recording puller")
	}
	if puller.pat != "" {
		t.Fatalf("provider auth_type none passed PAT %q to puller, want empty", puller.pat)
	}
	token := store.GitSyncAuthToken
	if _, err := env.st.UpdateGitProvider(env.ctx, provider.ID, store.UpdateGitProviderParams{AuthType: &token}); err != nil {
		t.Fatal(err)
	}
	puller.pat = ""
	if _, err := engine.Plan(env.ctx, cfg.ID); err == nil {
		t.Fatal("Plan() unexpectedly succeeded with recording puller")
	}
	if puller.pat != "provider-secret-pat" {
		t.Fatalf("provider auth_type token passed PAT %q, want provider secret", puller.pat)
	}
}

func TestSyncEngineRejectsLocalReposByDefault(t *testing.T) {
	if os.Getenv("DREY_TEST_SYNC_DEFAULT_LOCAL_REJECT") == "1" {
		env := newSyncEnv(t)
		engine := env.newEngine()
		for _, tc := range []struct {
			name string
			url  string
		}{
			{"local path", env.gitRepo.bare},
			{"file scheme", "file://" + env.gitRepo.bare},
		} {
			cfg, err := env.st.CreateGitSync(env.ctx, store.CreateGitSyncParams{
				Name:    "reject-local-" + strings.ReplaceAll(tc.name, " ", "-"),
				RepoURL: tc.url,
				Branch:  "main",
			})
			if err != nil {
				t.Fatalf("CreateGitSync(%s) error = %v", tc.name, err)
			}
			if _, err := engine.Plan(env.ctx, cfg.ID); !errors.Is(err, git.ErrUnsafeRepoURL) {
				t.Fatalf("Plan(%s) error = %v, want git.ErrUnsafeRepoURL when %s is unset", tc.name, err, git.EnvAllowLocalRepos)
			}
		}
		return
	}

	t.Parallel()
	cmd := exec.Command(os.Args[0], "-test.run=^TestSyncEngineRejectsLocalReposByDefault$")
	filtered := make([]string, 0, len(os.Environ())+1)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, git.EnvAllowLocalRepos+"=") || strings.HasPrefix(kv, "DREY_TEST_SYNC_DEFAULT_LOCAL_REJECT=") {
			continue
		}
		filtered = append(filtered, kv)
	}
	cmd.Env = append(filtered, "DREY_TEST_SYNC_DEFAULT_LOCAL_REJECT=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("default local-repo reject subprocess failed: %v\n%s", err, out)
	}
}
