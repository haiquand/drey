package sync

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/store"
)

func TestAutoApplyEnabled(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		cfg        *store.GitSync
		gitopsOnly bool
		want       bool
	}{
		{name: "nil cfg normal", cfg: nil, gitopsOnly: false, want: false},
		{name: "nil cfg strict", cfg: nil, gitopsOnly: true, want: false},
		{name: "off normal", cfg: &store.GitSync{AutoApply: false}, gitopsOnly: false, want: false},
		{name: "off strict", cfg: &store.GitSync{AutoApply: false}, gitopsOnly: true, want: true},
		{name: "on normal", cfg: &store.GitSync{AutoApply: true}, gitopsOnly: false, want: true},
		{name: "on strict", cfg: &store.GitSync{AutoApply: true}, gitopsOnly: true, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := AutoApplyEnabled(tc.cfg, tc.gitopsOnly); got != tc.want {
				t.Fatalf("AutoApplyEnabled(%+v, %v) = %v, want %v", tc.cfg, tc.gitopsOnly, got, tc.want)
			}
		})
	}
}

func TestGitOpsOnlyAutoApplyWhenSyncAutoApplyFalse(t *testing.T) {
	env := newSyncEnv(t)
	bundle := "version: 1\n" +
		"repositories:\n" +
		"  - name: strict-repo\n    type: local\n    location: " + filepath.Join(t.TempDir(), "repo") + "\n    password: \"secret\"\n" +
		"sources:\n" +
		"  - name: strict-source\n    paths:\n      - " + t.TempDir() + "\n"
	sha := env.gitRepo.commit(t, map[string]string{"bundle.yaml": bundle})
	// Sync itself has auto_apply=false; DREY_GITOPS_ONLY=true must still apply.
	cfg := env.createSync("strict", func(p *store.CreateGitSyncParams) { p.AutoApply = false })
	engine := env.newEngine(WithGitOpsOnly(true))

	res, err := engine.Apply(env.ctx, ApplyRequest{
		SyncID:            cfg.ID,
		ExpectedCommitSHA: sha,
		Trigger:           store.AuditTriggerPoll,
		Actor:             "scheduler",
		AutoApply:         true,
	})
	if err != nil {
		t.Fatalf("Apply(gitops_only conflict-free) error = %v", err)
	}
	if res.Status != store.GitSyncStatusSucceeded || res.Created != 2 {
		t.Fatalf("Apply(gitops_only) = %+v, want succeeded with 2 creates", res)
	}
	if _, err := env.st.GetRepositoryByName(env.ctx, "strict-repo"); err != nil {
		t.Fatalf("strict-repo not created: %v", err)
	}
	if _, err := env.st.GetSourceByName(env.ctx, "strict-source"); err != nil {
		t.Fatalf("strict-source not created: %v", err)
	}
}

func TestGitOpsOnlyAutoApplyDowngradesConflictsAndPreservesManagedBy(t *testing.T) {
	env := newSyncEnv(t)
	uiRepo, err := env.st.CreateRepository(env.ctx, store.CreateRepositoryParams{
		Name: "ui-repo", Type: store.RepoTypeLocal, Location: "/tmp/ui-repo",
		Origin: store.RepoOriginInit, Password: []byte("ui-pass"), ManagedBy: "ui",
	})
	if err != nil {
		t.Fatal(err)
	}
	bundle := "version: 1\n" +
		"repositories:\n" +
		"  - name: ui-repo\n    type: local\n    location: /tmp/git-repo\n    password: \"git-pass\"\n"
	sha := env.gitRepo.commit(t, map[string]string{"bundle.yaml": bundle})
	cfg := env.createSync("strict", func(p *store.CreateGitSyncParams) { p.AutoApply = false })
	engine := env.newEngine(WithGitOpsOnly(true))

	res, err := engine.Apply(env.ctx, ApplyRequest{
		SyncID: cfg.ID, ExpectedCommitSHA: sha, AutoApply: true,
	})
	if err != nil {
		t.Fatalf("Apply(gitops_only conflict) error = %v", err)
	}
	if res.Status != store.GitSyncStatusPendingApproval {
		t.Fatalf("status = %q, want pending_approval", res.Status)
	}
	stored, _ := env.st.GetRepositoryByName(env.ctx, "ui-repo")
	if stored.ID != uiRepo.ID || stored.ManagedBy != "ui" || stored.Location != "/tmp/ui-repo" {
		t.Fatalf("ui-managed repo was overwritten: %+v", stored)
	}
}

func TestGitOpsOnlyAutoApplyHonorsNonEmptyDirGuard(t *testing.T) {
	env := newSyncEnv(t)
	nonEmptyDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(nonEmptyDir, "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	bundle := "version: 1\n" +
		"repositories:\n" +
		"  - name: warn-repo\n    type: local\n    location: " + nonEmptyDir + "\n    password: \"git-pass\"\n"
	sha := env.gitRepo.commit(t, map[string]string{"bundle.yaml": bundle})
	cfg := env.createSync("strict", func(p *store.CreateGitSyncParams) { p.AutoApply = false })

	for _, allow := range []bool{false, true} {
		engine := env.newEngine(WithGitOpsOnly(true), WithAllowInitNonEmptyDir(allow))
		res, err := engine.Apply(env.ctx, ApplyRequest{
			SyncID: cfg.ID, ExpectedCommitSHA: sha, AutoApply: true, ConfirmRepoNames: []string{"warn-repo"},
		})
		if err != nil {
			t.Fatalf("allow=%v Apply error = %v", allow, err)
		}
		if res.Status != store.GitSyncStatusPendingApproval {
			t.Fatalf("allow=%v status = %q, want pending_approval", allow, res.Status)
		}
		if _, err := env.st.GetRepositoryByName(env.ctx, "warn-repo"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("allow=%v warn-repo was initialized without human approval", allow)
		}
	}
}

func TestGitOpsOnlyAutoApplyHonorsDeleteGuard(t *testing.T) {
	env := newSyncEnv(t)
	repoLoc := filepath.Join(t.TempDir(), "repo")
	bundle1 := "version: 1\nrepositories:\n  - name: del-repo\n    type: local\n    location: " + repoLoc + "\n    password: \"pw\"\n"
	sha1 := env.gitRepo.commit(t, map[string]string{"bundle.yaml": bundle1})
	cfg := env.createSync("strict", func(p *store.CreateGitSyncParams) {
		p.AutoApply = false
		p.AutoApplyDeletes = false
	})
	engine := env.newEngine(WithGitOpsOnly(true))

	res1, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha1, AutoApply: true})
	if err != nil || res1.Status != store.GitSyncStatusSucceeded {
		t.Fatalf("create apply = %+v err=%v", res1, err)
	}

	sha2 := env.gitRepo.commit(t, map[string]string{"bundle.yaml": "version: 1\nrepositories: []\n"})
	downRes, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha2, AutoApply: true})
	if err != nil || downRes.Status != store.GitSyncStatusPendingApproval {
		t.Fatalf("delete downgrade = %+v err=%v, want pending_approval", downRes, err)
	}
	if _, err := env.st.GetRepositoryByName(env.ctx, "del-repo"); err != nil {
		t.Fatalf("del-repo deleted despite auto_apply_deletes=false: %v", err)
	}

	allowDeletes := true
	if _, err := env.st.UpdateGitSync(env.ctx, cfg.ID, store.UpdateGitSyncParams{AutoApplyDeletes: &allowDeletes}); err != nil {
		t.Fatal(err)
	}
	delRes, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha2, AutoApply: true})
	if err != nil || delRes.Status != store.GitSyncStatusSucceeded || delRes.Deleted != 1 {
		t.Fatalf("delete with auto_apply_deletes=true = %+v err=%v", delRes, err)
	}
	if _, err := env.st.GetRepositoryByName(env.ctx, "del-repo"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("del-repo still exists after approved auto delete: %v", err)
	}
}

func TestGitOpsOnlyQueuedWebhookRefreshAutoApplies(t *testing.T) {
	env := newSyncEnv(t)
	bundle := "version: 1\nsources:\n  - name: queued-source\n    paths:\n      - " + t.TempDir() + "\n"
	_ = env.gitRepo.commit(t, map[string]string{"bundle.yaml": bundle})
	cfg := env.createSync("strict-queued", func(p *store.CreateGitSyncParams) { p.AutoApply = false })
	engine := env.newEngine(WithGitOpsOnly(true))
	defer func() { _ = engine.Close() }()

	engine.QueueWebhook(cfg.ID)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := env.st.GetSourceByName(env.ctx, "queued-source"); err == nil {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("queued webhook refresh in gitops_only mode did not auto-apply queued-source")
}
