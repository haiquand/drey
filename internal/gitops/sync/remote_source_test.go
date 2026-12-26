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
	if _, err := env.st.UpsertGrant(env.ctx, store.UpsertGrantParams{AgentID: agentA.ID, RepoID: repo.ID}); err != nil {
		t.Fatal(err)
	}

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

	// Updating a stored remote source in the same bundle with agent_name keeps
	// skipping local containment checks against DREY_DATA_DIR / local repository path.
	own := "git:" + cfg.Name
	if _, err := env.st.UpdateSource(env.ctx, remoteSrc.ID, store.UpdateSourceParams{ManagedBy: &own}); err != nil {
		t.Fatal(err)
	}
	updateBundle := "version: 1\nsources:\n  - name: remote-overlap-src\n    agent_name: " + agentA.Name + "\n    paths:\n      - " + quoteYAML(env.dataDir) +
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
		"\n    password: conflict-pw\nsources:\n  - name: remote-overlap-src\n    agent_name: " + agentA.Name + "\n    paths:\n      - " + quoteYAML(env.dataDir) +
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

func TestGitOpsSyncSourceAgentNameLayeredValidation(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	engine := env.newEngine()

	agentA, tokenA, err := env.st.CreateAgent(env.ctx, store.CreateAgentParams{Name: "layer-agent-a"})
	if err != nil {
		t.Fatal(err)
	}
	agentB, tokenB, err := env.st.CreateAgent(env.ctx, store.CreateAgentParams{Name: "layer-agent-b"})
	if err != nil {
		t.Fatal(err)
	}
	revokedAgent, tokenRevoked, err := env.st.CreateAgent(env.ctx, store.CreateAgentParams{Name: "layer-agent-revoked"})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.st.RevokeAgent(env.ctx, revokedAgent.ID); err != nil {
		t.Fatal(err)
	}

	localRepoPath := filepath.Join(env.t.TempDir(), "layer-repo")
	repo, err := env.st.CreateRepository(env.ctx, store.CreateRepositoryParams{
		Name: "layer-repo", Type: store.RepoTypeLocal, Location: localRepoPath,
		Origin: store.RepoOriginInit, Password: []byte("repo-secret-pw"),
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := env.createSync("layer-sync", func(p *store.CreateGitSyncParams) {
		p.AutoApply = true
	})

	assertNoTokens := func(t *testing.T, text string) {
		t.Helper()
		for _, secret := range []string{tokenA, tokenB, tokenRevoked} {
			if secret != "" && strings.Contains(text, secret) {
				t.Fatalf("output leaked agent token: %s", text)
			}
		}
	}

	// 1. Unknown agent_name on sources[] blocks Plan & Apply.
	unknownBundle := "version: 1\nsources:\n  - name: bad-src\n    paths: [/remote/docs]\n    agent_name: missing-agent\n"
	shaUnknown := env.gitRepo.commit(t, map[string]string{"drey.yaml": unknownBundle})
	_, err = engine.Plan(env.ctx, cfg.ID)
	if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "bad-src") || !strings.Contains(err.Error(), "missing-agent") {
		t.Fatalf("Plan(unknown agent) error = %v, want ErrValidation naming source and agent", err)
	}
	assertNoTokens(t, err.Error())
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: shaUnknown}); !errors.Is(err, ErrValidation) {
		t.Fatalf("Apply(unknown agent) error = %v, want ErrValidation", err)
	}

	// 2. Revoked agent_name on sources[] and backups[] blocks Plan & Apply.
	revokedSrcBundle := "version: 1\nsources:\n  - name: revoked-src\n    paths: [/remote/docs]\n    agent_name: layer-agent-revoked\n"
	shaRevoked := env.gitRepo.commit(t, map[string]string{"drey.yaml": revokedSrcBundle})
	_, err = engine.Plan(env.ctx, cfg.ID)
	if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "revoked-src") || !strings.Contains(err.Error(), "layer-agent-revoked") {
		t.Fatalf("Plan(revoked source agent) error = %v, want ErrValidation naming source and agent", err)
	}
	assertNoTokens(t, err.Error())
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: shaRevoked}); !errors.Is(err, ErrValidation) {
		t.Fatalf("Apply(revoked source agent) error = %v, want ErrValidation", err)
	}

	revokedBkBundle := "version: 1\nsources:\n  - name: ok-src\n    paths: [/remote/docs]\nbackups:\n  - name: revoked-bk\n    repo_name: layer-repo\n    source_name: ok-src\n    agent_name: layer-agent-revoked\n"
	env.gitRepo.commit(t, map[string]string{"drey.yaml": revokedBkBundle})
	_, err = engine.Plan(env.ctx, cfg.ID)
	if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "revoked-bk") || !strings.Contains(err.Error(), "layer-agent-revoked") {
		t.Fatalf("Plan(revoked backup agent) error = %v, want ErrValidation naming backup and agent", err)
	}
	assertNoTokens(t, err.Error())

	// 3. Offline registered agent is ALLOWED; missing grant emits non-blocking Warning
	//    in Plan and Apply (even with AutoApply=true), persisting sources.agent_id and
	//    inherited backups.agent_id. Remote paths overlapping DREY_DATA_DIR are accepted.
	bundle1 := "version: 1\nsources:\n  - name: remote-src\n    agent_name: layer-agent-a\n    paths:\n      - " + quoteYAML(env.dataDir) +
		"\n      - " + quoteYAML(localRepoPath) +
		"\nbackups:\n  - name: remote-bk\n    repo_name: layer-repo\n    source_name: remote-src\n"
	sha1 := env.gitRepo.commit(t, map[string]string{"drey.yaml": bundle1})
	plan1, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("Plan(offline + ungranted) error = %v", err)
	}
	if plan1.Counts.Create != 2 || plan1.Counts.Warning != 1 || plan1.HasRepoWarnings || plan1.HasConflicts {
		t.Fatalf("plan1 counts/flags unexpected: %+v", plan1)
	}
	warningItem := findPlanItemByAction(t, plan1, "backups", "remote-bk", ActionWarning)
	if warningItem.RequiresRepoConfirm || !strings.Contains(warningItem.Reason, "layer-agent-a") || !strings.Contains(warningItem.Reason, "layer-repo") {
		t.Fatalf("warning item = %+v", warningItem)
	}
	assertNoTokens(t, plan1.AggregatedYAML)
	if !strings.Contains(plan1.AggregatedYAML, "agent_name: layer-agent-a") {
		t.Fatalf("aggregated YAML missing source agent_name:\n%s", plan1.AggregatedYAML)
	}

	applied1, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha1, AutoApply: true})
	if err != nil {
		t.Fatalf("Apply(offline + ungranted) error = %v", err)
	}
	if applied1.Status != store.GitSyncStatusSucceeded || applied1.Created != 2 || applied1.Applied != 2 {
		t.Fatalf("applied1 = %+v", applied1)
	}
	src1, err := env.st.GetSourceByName(env.ctx, "remote-src")
	if err != nil {
		t.Fatal(err)
	}
	if src1.AgentID != agentA.ID {
		t.Fatalf("source AgentID = %q, want %q", src1.AgentID, agentA.ID)
	}
	bk1, err := env.st.GetBackupByName(env.ctx, "remote-bk")
	if err != nil {
		t.Fatal(err)
	}
	if bk1.AgentID != agentA.ID {
		t.Fatalf("backup AgentID = %q, want inherited %q", bk1.AgentID, agentA.ID)
	}

	// Verify audit recorded warning count.
	audits, err := env.st.ListAudits(env.ctx, store.AuditFilter{Action: "sync.apply", ResourceID: cfg.ID, Limit: 5})
	if err != nil || len(audits) == 0 {
		t.Fatalf("ListAudits error=%v len=%d", err, len(audits))
	}
	if !strings.Contains(canonicalJSON(audits[0].Detail), `"warning":1`) {
		t.Fatalf("apply audit detail missing warning count: %+v", audits[0].Detail)
	}

	// 4. Unchanged backup with missing grant emits Warning on re-plan; Apply is noop.
	replan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("replan error = %v", err)
	}
	if replan.Counts.Create != 0 || replan.Counts.Update != 0 || replan.Counts.Warning != 1 || replan.Counts.Unchanged != 2 {
		t.Fatalf("replan counts = %+v, want unchanged=2 warning=1", replan.Counts)
	}
	storedAfterReplan, err := env.st.GetGitSyncByID(env.ctx, cfg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if storedAfterReplan.LastStatus != store.GitSyncStatusNoop {
		t.Fatalf("sync LastStatus after non-blocking-warning replan = %q, want noop", storedAfterReplan.LastStatus)
	}
	planAudits, err := env.st.ListAudits(env.ctx, store.AuditFilter{Action: "sync.plan", ResourceID: cfg.ID, Limit: 5})
	if err != nil || len(planAudits) == 0 {
		t.Fatalf("ListAudits(sync.plan) error=%v len=%d", err, len(planAudits))
	}
	if planAudits[0].Status != store.AuditStatusNoop {
		t.Fatalf("plan audit status after non-blocking-warning replan = %q, want noop", planAudits[0].Status)
	}
	noopApplied, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha1})
	if err != nil {
		t.Fatalf("noop apply error = %v", err)
	}
	if noopApplied.Status != store.GitSyncStatusNoop {
		t.Fatalf("noop apply status = %q, want noop", noopApplied.Status)
	}

	// 5. Grant agentB and create a UI-managed backup bound to remote-src; updating
	//    source agent_name A -> B atomically syncs BOTH git-managed and UI-managed bound backups.
	if _, err := env.st.UpsertGrant(env.ctx, store.UpsertGrantParams{AgentID: agentB.ID, RepoID: repo.ID}); err != nil {
		t.Fatal(err)
	}
	uiBk, err := env.st.CreateBackup(env.ctx, store.CreateBackupParams{
		Name: "ui-bound-bk", RepoID: repo.ID, SourceID: src1.ID, Sources: src1.Paths, ManagedBy: store.DefaultManagedBy,
	})
	if err != nil {
		t.Fatal(err)
	}
	bundle2 := "version: 1\nsources:\n  - name: remote-src\n    agent_name: layer-agent-b\n    paths:\n      - /remote/safe\nbackups:\n  - name: remote-bk\n    repo_name: layer-repo\n    source_name: remote-src\n"
	sha2 := env.gitRepo.commit(t, map[string]string{"drey.yaml": bundle2})
	plan2, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("plan2 error = %v", err)
	}
	if plan2.Counts.Update != 2 || plan2.Counts.Warning != 0 {
		t.Fatalf("plan2 counts = %+v, want update=2 warning=0", plan2.Counts)
	}
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha2}); err != nil {
		t.Fatalf("apply2 error = %v", err)
	}
	src2, _ := env.st.GetSourceByName(env.ctx, "remote-src")
	bk2, _ := env.st.GetBackupByName(env.ctx, "remote-bk")
	uiBk2, _ := env.st.GetBackup(env.ctx, uiBk.ID)
	if src2.AgentID != agentB.ID || bk2.AgentID != agentB.ID || uiBk2.AgentID != agentB.ID {
		t.Fatalf("after A->B: src=%q bk=%q uiBk=%q, want all %q", src2.AgentID, bk2.AgentID, uiBk2.AgentID, agentB.ID)
	}

	// 6. Clearing source agent_name (omitting it) clears sources.agent_id AND bound backup agent_id;
	//    local containment check now applies to the cleared source.
	badClear := "version: 1\nsources:\n  - name: remote-src\n    paths:\n      - " + quoteYAML(env.dataDir) + "\n"
	env.gitRepo.commit(t, map[string]string{"drey.yaml": badClear})
	if _, err := engine.Plan(env.ctx, cfg.ID); !errors.Is(err, ErrValidation) {
		t.Fatalf("Plan(clear to overlapping local path) error = %v, want ErrValidation", err)
	}

	clearBundle := "version: 1\nsources:\n  - name: remote-src\n    paths:\n      - /local/safe\nbackups:\n  - name: remote-bk\n    repo_name: layer-repo\n    source_name: remote-src\n"
	sha3 := env.gitRepo.commit(t, map[string]string{"drey.yaml": clearBundle})
	plan3, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("plan3 error = %v", err)
	}
	if plan3.Counts.Update != 2 || plan3.Counts.Warning != 0 {
		t.Fatalf("plan3 counts = %+v, want update=2 warning=0", plan3.Counts)
	}
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha3}); err != nil {
		t.Fatalf("apply3 error = %v", err)
	}
	src3, _ := env.st.GetSourceByName(env.ctx, "remote-src")
	bk3, _ := env.st.GetBackupByName(env.ctx, "remote-bk")
	uiBk3, _ := env.st.GetBackup(env.ctx, uiBk.ID)
	if src3.AgentID != "" || bk3.AgentID != "" || uiBk3.AgentID != "" {
		t.Fatalf("after clear: src=%q bk=%q uiBk=%q, want all empty", src3.AgentID, bk3.AgentID, uiBk3.AgentID)
	}
	cleanPlan, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("cleanPlan error = %v", err)
	}
	if cleanPlan.HasChanges() || cleanPlan.Counts.Warning != 0 {
		t.Fatalf("cleanPlan has spurious diff/warning: %+v", cleanPlan)
	}
	// UI-managed backup still exists (no implicit delete).
	if _, err := env.st.GetBackup(env.ctx, uiBk.ID); err != nil {
		t.Fatalf("UI-managed backup deleted implicitly: %v", err)
	}
}

func TestGitOpsSyncClearSourceAgentPreservesLegacyBackupAgent(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	engine := env.newEngine()

	agentA, _, err := env.st.CreateAgent(env.ctx, store.CreateAgentParams{Name: "legacy-agent-a"})
	if err != nil {
		t.Fatal(err)
	}
	repo, err := env.st.CreateRepository(env.ctx, store.CreateRepositoryParams{
		Name: "legacy-repo", Type: store.RepoTypeLocal, Location: filepath.Join(env.t.TempDir(), "repo"),
		Origin: store.RepoOriginInit, Password: []byte("repo-secret-pw"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.st.UpsertGrant(env.ctx, store.UpsertGrantParams{AgentID: agentA.ID, RepoID: repo.ID}); err != nil {
		t.Fatal(err)
	}
	cfg := env.createSync("legacy-sync", nil)
	initial := "version: 1\nsources:\n  - name: legacy-src\n    agent_name: legacy-agent-a\n    paths: [/remote/docs]\nbackups:\n  - name: legacy-bk\n    repo_name: legacy-repo\n    source_name: legacy-src\n    agent_name: legacy-agent-a\n"
	sha1 := env.gitRepo.commit(t, map[string]string{"drey.yaml": initial})
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha1}); err != nil {
		t.Fatalf("initial apply error = %v", err)
	}
	// Clear source agent_name while backup keeps explicit legacy agent_name.
	updated := "version: 1\nsources:\n  - name: legacy-src\n    paths: [/remote/docs]\nbackups:\n  - name: legacy-bk\n    repo_name: legacy-repo\n    source_name: legacy-src\n    agent_name: legacy-agent-a\n"
	sha2 := env.gitRepo.commit(t, map[string]string{"drey.yaml": updated})
	plan2, err := engine.Plan(env.ctx, cfg.ID)
	if err != nil {
		t.Fatalf("update plan error = %v", err)
	}
	if plan2.Counts.Create != 0 || plan2.Counts.Update != 1 || plan2.Counts.Unchanged != 1 {
		t.Fatalf("plan2 counts = %+v, want create=0 update=1 unchanged=1", plan2.Counts)
	}
	applied2, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha2})
	if err != nil {
		t.Fatalf("update apply error = %v", err)
	}
	if applied2.Created != 0 || applied2.Updated != 1 || applied2.Applied != 1 {
		t.Fatalf("applied2 = %+v, want created=0 updated=1 applied=1 (matching plan counts)", applied2)
	}
	audits, err := env.st.ListAudits(env.ctx, store.AuditFilter{Action: "sync.apply", ResourceID: cfg.ID, Limit: 5})
	if err != nil || len(audits) == 0 {
		t.Fatalf("ListAudits error=%v len=%d", err, len(audits))
	}
	detailJSON := canonicalJSON(audits[0].Detail)
	if !strings.Contains(detailJSON, `"updated":1`) || !strings.Contains(detailJSON, `"applied":1`) {
		t.Fatalf("apply audit detail = %s, want updated=1 applied=1", detailJSON)
	}
	src, _ := env.st.GetSourceByName(env.ctx, "legacy-src")
	bk, _ := env.st.GetBackupByName(env.ctx, "legacy-bk")
	if src.AgentID != "" {
		t.Fatalf("source AgentID = %q, want empty", src.AgentID)
	}
	if bk.AgentID != agentA.ID {
		t.Fatalf("backup AgentID = %q, want preserved explicit %q", bk.AgentID, agentA.ID)
	}
}

func TestGitOpsSyncBackupInheritingRevokedStoredSourceBlocked(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	engine := env.newEngine()

	revokedAgent, tokenRevoked, err := env.st.CreateAgent(env.ctx, store.CreateAgentParams{Name: "stored-revoked-agent"})
	if err != nil {
		t.Fatal(err)
	}
	repo, err := env.st.CreateRepository(env.ctx, store.CreateRepositoryParams{
		Name: "rev-inherit-repo", Type: store.RepoTypeLocal, Location: filepath.Join(env.t.TempDir(), "repo"),
		Origin: store.RepoOriginInit, Password: []byte("repo-secret-pw"),
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = repo
	if _, err := env.st.CreateSource(env.ctx, store.CreateSourceParams{
		Name: "stored-revoked-src", Paths: []string{"/remote/docs"}, AgentID: revokedAgent.ID,
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.st.RevokeAgent(env.ctx, revokedAgent.ID); err != nil {
		t.Fatal(err)
	}

	cfg := env.createSync("rev-inherit-sync", nil)
	bundle := "version: 1\nrepositories:\n  - name: partial-rev-repo\n    type: local\n    location: " + quoteYAML(filepath.Join(env.t.TempDir(), "partial")) +
		"\n    password: pw\nbackups:\n  - name: rev-inherit-bk\n    repo_name: rev-inherit-repo\n    source_name: stored-revoked-src\n"
	sha := env.gitRepo.commit(t, map[string]string{"drey.yaml": bundle})
	_, err = engine.Plan(env.ctx, cfg.ID)
	if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "revoked") || !strings.Contains(err.Error(), "stored-revoked-agent") {
		t.Fatalf("Plan(inherited revoked source) err = %v, want ErrValidation mentioning revoked agent", err)
	}
	if strings.Contains(err.Error(), tokenRevoked) {
		t.Fatalf("Plan error leaked agent token")
	}
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha}); !errors.Is(err, ErrValidation) {
		t.Fatalf("Apply(inherited revoked source) err = %v, want ErrValidation", err)
	}
	if _, err := env.st.GetRepositoryByName(env.ctx, "partial-rev-repo"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Apply(inherited revoked source) left partial repo: %v", err)
	}
}

func findPlanItemByAction(t *testing.T, plan *SyncPlan, entityType, name string, action PlanAction) PlanItem {
	t.Helper()
	for _, item := range plan.Items {
		if item.EntityType == entityType && item.Name == name && item.Action == action {
			return item
		}
	}
	t.Fatalf("plan item %s/%s action=%s not found in %+v", entityType, name, action, plan.Items)
	return PlanItem{}
}
