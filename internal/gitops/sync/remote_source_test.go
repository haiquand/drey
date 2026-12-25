package sync

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/store"
)

func TestGitOpsSyncRemoteSourceInheritanceNoDiffAndConflict(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	engine := env.newEngine()

	agentA, _, err := env.st.CreateAgent(env.ctx, store.CreateAgentParams{Name: "gitops-agent-a"})
	if err != nil {
		t.Fatal(err)
	}
	agentB, _, err := env.st.CreateAgent(env.ctx, store.CreateAgentParams{Name: "gitops-agent-b"})
	if err != nil {
		t.Fatal(err)
	}

	localRepoPath := filepath.Join(env.t.TempDir(), "local-repo")
	repo, err := env.st.CreateRepository(env.ctx, store.CreateRepositoryParams{
		Name: "gitops-remote-repo", Type: store.RepoTypeLocal, Location: localRepoPath,
		Origin: store.RepoOriginInit, Password: []byte("repo-secret-pw"),
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = repo

	// Remote source overlaps DREY_DATA_DIR and the local repository path and
	// also contains a Windows absolute path.
	remoteSrc, err := env.st.CreateSource(env.ctx, store.CreateSourceParams{
		Name:    "remote-overlap-src",
		Paths:   []string{env.dataDir, localRepoPath, `C:\Users\Alice\Docs`},
		AgentID: agentA.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = remoteSrc

	cfg := env.createSync("remote-inherit-sync", func(p *store.CreateGitSyncParams) {
		p.AutoApply = true
	})
	bundle := "version: 1\nbackups:\n  - name: remote-inherited-backup\n    repo_name: gitops-remote-repo\n    source_name: remote-overlap-src\n"
	sha1 := env.gitRepo.commit(t, map[string]string{"drey.yaml": bundle})

	plan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan() for remote source inheritance error = %v", err)
	}
	item := findPlanItem(t, plan, "backups", "remote-inherited-backup")
	if item.Action != ActionCreate {
		t.Fatalf("plan item = %+v, want create", item)
	}

	applied, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha1})
	if err != nil {
		t.Fatalf("Apply() for remote source inheritance error = %v", err)
	}
	if applied.Created != 1 {
		t.Fatalf("applied = %+v, want created=1", applied)
	}
	stored, err := env.st.GetBackupByName(env.ctx, "remote-inherited-backup")
	if err != nil {
		t.Fatal(err)
	}
	if stored.AgentID != agentA.ID {
		t.Fatalf("applied backup AgentID = %q, want inherited %q", stored.AgentID, agentA.ID)
	}

	// Re-planning immediately must produce zero spurious agent_name diff.
	secondPlan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("second Plan() error = %v", err)
	}
	if secondPlan.HasChanges() || len(secondPlan.Items) != 0 {
		t.Fatalf("second plan has spurious diff: %+v", secondPlan)
	}

	// Updating a stored remote source in the same bundle still skips local
	// containment checks against DREY_DATA_DIR / local repository path.
	own := "git:" + cfg.Name
	if _, err := env.st.UpdateSource(env.ctx, remoteSrc.ID, store.UpdateSourceParams{ManagedBy: &own}); err != nil {
		t.Fatal(err)
	}
	updateBundle := "version: 1\nsources:\n  - name: remote-overlap-src\n    paths:\n      - " + quoteYAML(env.dataDir) +
		"\n      - " + quoteYAML(localRepoPath) +
		"\nbackups:\n  - name: remote-inherited-backup\n    repo_name: gitops-remote-repo\n    source_name: remote-overlap-src\n"
	sha2 := env.gitRepo.commit(t, map[string]string{"drey.yaml": updateBundle})
	updatePlan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan() updating remote source error = %v", err)
	}
	if updatePlan.Counts.Update != 1 || updatePlan.Counts.Create != 0 {
		t.Fatalf("update plan = %+v, want source update only", updatePlan)
	}
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha2}); err != nil {
		t.Fatalf("Apply() updating remote source error = %v", err)
	}
	afterSrcUpdate, err := env.st.GetBackupByName(env.ctx, "remote-inherited-backup")
	if err != nil {
		t.Fatal(err)
	}
	if afterSrcUpdate.AgentID != agentA.ID {
		t.Fatalf("backup AgentID after remote source update = %q, want %q", afterSrcUpdate.AgentID, agentA.ID)
	}

	// Explicit conflicting agent_name must fail BOTH Plan and Apply with no partial writes.
	conflictBundle := "version: 1\nrepositories:\n  - name: conflict-new-repo\n    type: local\n    location: " + quoteYAML(filepath.Join(env.t.TempDir(), "conflict-repo")) +
		"\n    password: conflict-pw\nsources:\n  - name: remote-overlap-src\n    paths:\n      - " + quoteYAML(env.dataDir) +
		"\nbackups:\n  - name: conflict-backup\n    repo_name: gitops-remote-repo\n    source_name: remote-overlap-src\n    agent_name: " + agentB.Name + "\n"
	sha3 := env.gitRepo.commit(t, map[string]string{"drey.yaml": conflictBundle})
	if _, err := engine.Plan(env.ctx, cfg.ID); !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "conflicts") {
		t.Fatalf("Plan(conflict) error = %v, want ErrValidation conflict", err)
	}
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha3}); !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "conflicts") {
		t.Fatalf("Apply(conflict) error = %v, want ErrValidation conflict", err)
	}
	if _, err := env.st.GetRepositoryByName(env.ctx, "conflict-new-repo"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Apply(conflict) left partial repository: %v", err)
	}
	if _, err := env.st.GetBackupByName(env.ctx, "conflict-backup"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Apply(conflict) created conflicting backup: %v", err)
	}
}
