package store

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestSourceCRUDRoundTrip(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()

	created, err := s.CreateSource(ctx, CreateSourceParams{
		Name:     " docs ",
		Paths:    []string{"/home/drey/docs", "/srv/docs"},
		Excludes: []string{"*.tmp"},
	})
	if err != nil {
		t.Fatalf("CreateSource() error = %v", err)
	}
	if created.ID == "" || created.Name != "docs" {
		t.Fatalf("created source = %+v", created)
	}
	if created.ManagedBy != DefaultManagedBy {
		t.Fatalf("ManagedBy = %q, want %q", created.ManagedBy, DefaultManagedBy)
	}
	if len(created.Paths) != 2 || created.Paths[0] != "/home/drey/docs" {
		t.Fatalf("Paths = %v", created.Paths)
	}
	if len(created.Excludes) != 1 || created.Excludes[0] != "*.tmp" {
		t.Fatalf("Excludes = %v", created.Excludes)
	}
	if created.CreatedAt.IsZero() || created.UpdatedAt.IsZero() {
		t.Fatalf("timestamps not set: %+v", created)
	}

	got, err := s.GetSource(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetSource() error = %v", err)
	}
	if got.ID != created.ID || got.Name != created.Name || !got.CreatedAt.Equal(created.CreatedAt) {
		t.Fatalf("GetSource() = %+v, want %+v", got, created)
	}

	byName, err := s.GetSourceByName(ctx, " docs ")
	if err != nil || byName.ID != created.ID {
		t.Fatalf("GetSourceByName() = %+v, %v", byName, err)
	}

	empty, err := s.CreateSource(ctx, CreateSourceParams{Name: "empty", Paths: []string{"/data"}})
	if err != nil {
		t.Fatalf("CreateSource(empty excludes) error = %v", err)
	}
	if empty.Excludes == nil || len(empty.Excludes) != 0 {
		t.Fatalf("Excludes = %v, want empty non-nil", empty.Excludes)
	}

	listed, err := s.ListSources(ctx)
	if err != nil {
		t.Fatalf("ListSources() error = %v", err)
	}
	if len(listed) != 2 || listed[0].Name != "docs" || listed[1].Name != "empty" {
		t.Fatalf("ListSources() = %+v, want docs then empty", listed)
	}

	name := "documents"
	paths := []string{"/srv/new", "/srv/other"}
	excludes := []string{"*.log", "**/cache/**"}
	managedBy := "gitops"
	updated, err := s.UpdateSource(ctx, created.ID, UpdateSourceParams{
		Name: &name, Paths: &paths, Excludes: &excludes, ManagedBy: &managedBy,
	})
	if err != nil {
		t.Fatalf("UpdateSource() error = %v", err)
	}
	if updated.Name != name || len(updated.Paths) != 2 || updated.Paths[1] != "/srv/other" ||
		len(updated.Excludes) != 2 || updated.ManagedBy != managedBy {
		t.Fatalf("updated source = %+v", updated)
	}

	if err := s.DeleteSource(ctx, created.ID); err != nil {
		t.Fatalf("DeleteSource() error = %v", err)
	}
	if _, err := s.GetSource(ctx, created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetSource() after delete error = %v, want ErrNotFound", err)
	}
	if err := s.DeleteSource(ctx, created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteSource(second) error = %v, want ErrNotFound", err)
	}
	if _, err := s.GetSource(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetSource(missing) error = %v, want ErrNotFound", err)
	}
	if _, err := s.GetSourceByName(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetSourceByName(missing) error = %v, want ErrNotFound", err)
	}
}

func TestSourceValidationAndConflicts(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	valid := CreateSourceParams{Name: "unique", Paths: []string{"/data"}}
	if _, err := s.CreateSource(ctx, valid); err != nil {
		t.Fatalf("CreateSource(valid) error = %v", err)
	}

	tests := map[string]struct {
		params CreateSourceParams
		want   error
	}{
		"blank name":    {CreateSourceParams{Name: " ", Paths: []string{"/data"}}, ErrInvalid},
		"no paths":      {CreateSourceParams{Name: "p", Paths: nil}, ErrInvalid},
		"blank path":    {CreateSourceParams{Name: "p", Paths: []string{""}}, ErrInvalid},
		"blank exclude": {CreateSourceParams{Name: "p", Paths: []string{"/data"}, Excludes: []string{" "}}, ErrInvalid},
		"duplicate":     {CreateSourceParams{Name: "unique", Paths: []string{"/data"}}, ErrConflict},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := s.CreateSource(ctx, tc.params); !errors.Is(err, tc.want) {
				t.Fatalf("CreateSource() error = %v, want %v", err, tc.want)
			}
		})
	}

	created, err := s.GetSourceByName(ctx, "unique")
	if err != nil {
		t.Fatalf("GetSourceByName() error = %v", err)
	}
	emptyPaths := []string{}
	if _, err := s.UpdateSource(ctx, created.ID, UpdateSourceParams{Paths: &emptyPaths}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpdateSource(empty paths) error = %v, want ErrInvalid", err)
	}
	blank := " "
	if _, err := s.UpdateSource(ctx, created.ID, UpdateSourceParams{Name: &blank}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpdateSource(blank name) error = %v, want ErrInvalid", err)
	}
	if _, err := s.UpdateSource(ctx, "missing", UpdateSourceParams{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateSource(missing) error = %v, want ErrNotFound", err)
	}
}

func TestSourceDeleteConflictWhenReferencedByBackup(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "source-ref-repo")
	source, err := s.CreateSource(ctx, CreateSourceParams{
		Name: "referenced", Paths: []string{"/home/drey/docs"}, Excludes: []string{"*.tmp"},
	})
	if err != nil {
		t.Fatalf("CreateSource() error = %v", err)
	}
	backup, err := s.CreateBackup(ctx, CreateBackupParams{
		Name: "bound", RepoID: repository.ID, SourceID: source.ID,
		Sources: source.Paths, Excludes: source.Excludes,
	})
	if err != nil {
		t.Fatalf("CreateBackup(bound) error = %v", err)
	}
	if backup.SourceID != source.ID {
		t.Fatalf("backup.SourceID = %q, want %q", backup.SourceID, source.ID)
	}

	if err := s.DeleteSource(ctx, source.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("DeleteSource(referenced) error = %v, want ErrConflict", err)
	}

	// Updating the source keeps the bound backup's denormalised lists in sync.
	updatedPaths := []string{"/home/drey/new"}
	updatedExcludes := []string{"*.bak"}
	if _, err := s.UpdateSource(ctx, source.ID, UpdateSourceParams{
		Paths: &updatedPaths, Excludes: &updatedExcludes,
	}); err != nil {
		t.Fatalf("UpdateSource() error = %v", err)
	}
	refreshed, err := s.GetBackup(ctx, backup.ID)
	if err != nil {
		t.Fatalf("GetBackup(refreshed) error = %v", err)
	}
	if len(refreshed.Sources) != 1 || refreshed.Sources[0] != "/home/drey/new" ||
		len(refreshed.Excludes) != 1 || refreshed.Excludes[0] != "*.bak" {
		t.Fatalf("refreshed backup = %+v, want source mirror", refreshed)
	}

	// Even a direct SQL delete must be blocked by ON DELETE RESTRICT.
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sources WHERE id = ?`, source.ID); err == nil {
		t.Fatal("direct DELETE of referenced source succeeded, want FK restriction")
	}

	// Clearing the binding makes the source deletable again.
	clear := ""
	if _, err := s.UpdateBackup(ctx, backup.ID, UpdateBackupParams{SourceID: &clear}); err != nil {
		t.Fatalf("UpdateBackup(clear source) error = %v", err)
	}
	if err := s.DeleteSource(ctx, source.ID); err != nil {
		t.Fatalf("DeleteSource(unreferenced) error = %v", err)
	}
}

func TestBackupRejectsUnknownSource(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "source-unknown-repo")
	if _, err := s.CreateBackup(ctx, CreateBackupParams{
		Name: "bad-source", RepoID: repository.ID, SourceID: "missing",
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateBackup(unknown source) error = %v, want ErrConflict", err)
	}
}

func TestSourceAgentIDValidationSyncAndDeleteProtection(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repo := createTestRepo(t, s, "source-agent-sync-repo")
	agentA, _, err := s.CreateAgent(ctx, CreateAgentParams{Name: "agent-a"})
	if err != nil {
		t.Fatal(err)
	}
	agentB, _, err := s.CreateAgent(ctx, CreateAgentParams{Name: "agent-b"})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.CreateSource(ctx, CreateSourceParams{
		Name: "bad-agent-src", Paths: []string{"/data"}, AgentID: "missing-agent",
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("CreateSource(unknown agent) error = %v, want ErrNotFound", err)
	}

	src, err := s.CreateSource(ctx, CreateSourceParams{
		Name: "local-src", Paths: []string{"/data"},
	})
	if err != nil {
		t.Fatalf("CreateSource() error = %v", err)
	}
	if src.AgentID != "" {
		t.Fatalf("new local source AgentID = %q, want empty", src.AgentID)
	}
	bound, err := s.CreateBackup(ctx, CreateBackupParams{
		Name: "bound-bk", RepoID: repo.ID, SourceID: src.ID, Sources: src.Paths,
	})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateBackup(ctx, CreateBackupParams{
		Name: "other-bk", RepoID: repo.ID, Sources: []string{"/other"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Updating with unknown agent fails without mutating source or backups.
	missing := "missing-agent"
	if _, err := s.UpdateSource(ctx, src.ID, UpdateSourceParams{AgentID: &missing}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateSource(unknown agent) error = %v, want ErrNotFound", err)
	}

	// Local -> Agent A propagates to bound backups in the same transaction.
	if _, err := s.UpdateSource(ctx, src.ID, UpdateSourceParams{AgentID: &agentA.ID}); err != nil {
		t.Fatalf("UpdateSource(agentA) error = %v", err)
	}
	if got, err := s.GetBackup(ctx, bound.ID); err != nil || got.AgentID != agentA.ID {
		t.Fatalf("bound backup AgentID = %q (%v), want %q", got.AgentID, err, agentA.ID)
	}
	if got, err := s.GetBackup(ctx, other.ID); err != nil || got.AgentID != "" {
		t.Fatalf("unrelated backup AgentID = %q (%v), want empty", got.AgentID, err)
	}

	// Agent A -> Agent B propagates to bound backups.
	if _, err := s.UpdateSource(ctx, src.ID, UpdateSourceParams{AgentID: &agentB.ID}); err != nil {
		t.Fatalf("UpdateSource(agentB) error = %v", err)
	}
	if got, err := s.GetBackup(ctx, bound.ID); err != nil || got.AgentID != agentB.ID {
		t.Fatalf("bound backup AgentID = %q (%v), want %q", got.AgentID, err, agentB.ID)
	}

	// DeleteAgent blocks a source-only binding (no backup referencing agentC).
	agentC, _, err := s.CreateAgent(ctx, CreateAgentParams{Name: "agent-c"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateSource(ctx, CreateSourceParams{
		Name: "source-only", Paths: []string{"/only"}, AgentID: agentC.ID,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAgent(ctx, agentC.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("DeleteAgent(source-only) error = %v, want ErrConflict", err)
	}
	boundSources, boundBackups, err := s.GetAgentBoundResources(ctx, agentC.ID)
	if err != nil || len(boundSources) != 1 || boundSources[0].Name != "source-only" || len(boundBackups) != 0 {
		t.Fatalf("GetAgentBoundResources(agentC) = sources:%+v backups:%+v err:%v", boundSources, boundBackups, err)
	}

	// Agent B -> Local clears bound backups' inherited agent_id.
	clear := ""
	if _, err := s.UpdateSource(ctx, src.ID, UpdateSourceParams{AgentID: &clear}); err != nil {
		t.Fatalf("UpdateSource(clear) error = %v", err)
	}
	if got, err := s.GetBackup(ctx, bound.ID); err != nil || got.AgentID != "" {
		t.Fatalf("bound backup AgentID after clear = %q (%v), want empty", got.AgentID, err)
	}
	if err := s.DeleteAgent(ctx, agentB.ID); err != nil {
		t.Fatalf("DeleteAgent(unbound agentB) error = %v", err)
	}

	// Store-level CreateBackup / UpdateBackup enforce inheritance and conflict.
	inheritedBk, err := s.CreateBackup(ctx, CreateBackupParams{
		Name: "store-inherit-bk", RepoID: repo.ID, SourceID: src.ID, Sources: src.Paths,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateSource(ctx, src.ID, UpdateSourceParams{AgentID: &agentA.ID}); err != nil {
		t.Fatal(err)
	}
	agentD, _, err := s.CreateAgent(ctx, CreateAgentParams{Name: "agent-d"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateBackup(ctx, CreateBackupParams{
		Name: "store-conflict-bk", RepoID: repo.ID, SourceID: src.ID, AgentID: agentD.ID, Sources: src.Paths,
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateBackup(conflicting agent_id) error = %v, want ErrInvalid", err)
	}
	autoBk, err := s.CreateBackup(ctx, CreateBackupParams{
		Name: "store-auto-bk", RepoID: repo.ID, SourceID: src.ID, Sources: src.Paths,
	})
	if err != nil || autoBk.AgentID != agentA.ID {
		t.Fatalf("CreateBackup(auto-inherit) = %+v (%v), want agent %q", autoBk, err, agentA.ID)
	}
	if _, err := s.UpdateBackup(ctx, inheritedBk.ID, UpdateBackupParams{AgentID: &agentD.ID}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpdateBackup(conflicting agent_id) error = %v, want ErrInvalid", err)
	}
}

func TestUpdateSourceProtectsGitOpsManagedBackupAgent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openTestStore(t)

	repo, err := s.CreateRepository(ctx, CreateRepositoryParams{
		Name: "gitops-guard-repo", Type: RepoTypeLocal, Location: "/srv/restic/guard", Origin: RepoOriginInit, Password: []byte("pw"),
	})
	if err != nil {
		t.Fatal(err)
	}
	agentA, _, err := s.CreateAgent(ctx, CreateAgentParams{Name: "guard-agent-a"})
	if err != nil {
		t.Fatal(err)
	}
	agentB, _, err := s.CreateAgent(ctx, CreateAgentParams{Name: "guard-agent-b"})
	if err != nil {
		t.Fatal(err)
	}
	src, err := s.CreateSource(ctx, CreateSourceParams{
		Name: "ui-shared-src", Paths: []string{"/data"}, AgentID: agentA.ID, ManagedBy: DefaultManagedBy,
	})
	if err != nil {
		t.Fatal(err)
	}
	gitBackup, err := s.CreateBackup(ctx, CreateBackupParams{
		Name: "git-bound-bk", RepoID: repo.ID, SourceID: src.ID, AgentID: agentA.ID,
		Sources: src.Paths, ManagedBy: "git:prod",
	})
	if err != nil {
		t.Fatal(err)
	}
	uiBackup, err := s.CreateBackup(ctx, CreateBackupParams{
		Name: "ui-bound-bk", RepoID: repo.ID, SourceID: src.ID, AgentID: agentA.ID,
		Sources: src.Paths, ManagedBy: DefaultManagedBy,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. UI source + GitOps-managed backup: changing agent_id returns ErrConflict
	// and leaves both source and backups unchanged.
	if _, err := s.UpdateSource(ctx, src.ID, UpdateSourceParams{AgentID: &agentB.ID}); !errors.Is(err, ErrConflict) {
		t.Fatalf("UpdateSource(agent change with gitops backup) error = %v, want ErrConflict", err)
	}
	if got, err := s.GetSource(ctx, src.ID); err != nil || got.AgentID != agentA.ID {
		t.Fatalf("source AgentID after conflict = %q (%v), want %q", got.AgentID, err, agentA.ID)
	}
	if got, err := s.GetBackup(ctx, gitBackup.ID); err != nil || got.AgentID != agentA.ID {
		t.Fatalf("git backup AgentID after conflict = %q (%v), want %q", got.AgentID, err, agentA.ID)
	}
	if got, err := s.GetBackup(ctx, uiBackup.ID); err != nil || got.AgentID != agentA.ID {
		t.Fatalf("ui backup AgentID after conflict = %q (%v), want %q", got.AgentID, err, agentA.ID)
	}

	// 2. UI source + GitOps backup: changing paths/name without changing agent_id is allowed.
	renamed := "ui-shared-src-renamed"
	newPaths := []string{"/data-v2"}
	if _, err := s.UpdateSource(ctx, src.ID, UpdateSourceParams{
		Name: &renamed, Paths: &newPaths, AgentID: &agentA.ID,
	}); err != nil {
		t.Fatalf("UpdateSource(same agent, rename/paths) error = %v", err)
	}
	if got, err := s.GetBackup(ctx, gitBackup.ID); err != nil || len(got.Sources) != 1 || got.Sources[0] != "/data-v2" {
		t.Fatalf("git backup sources mirror = %v (%v), want [/data-v2]", got.Sources, err)
	}

	// 3. UI source + only UI-managed backups: changing agent_id is allowed and propagates.
	uiOnlySrc, err := s.CreateSource(ctx, CreateSourceParams{
		Name: "ui-only-src", Paths: []string{"/only-ui"}, AgentID: agentA.ID, ManagedBy: DefaultManagedBy,
	})
	if err != nil {
		t.Fatal(err)
	}
	uiOnlyBk, err := s.CreateBackup(ctx, CreateBackupParams{
		Name: "ui-only-bk", RepoID: repo.ID, SourceID: uiOnlySrc.ID, AgentID: agentA.ID,
		Sources: uiOnlySrc.Paths, ManagedBy: DefaultManagedBy,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateSource(ctx, uiOnlySrc.ID, UpdateSourceParams{AgentID: &agentB.ID}); err != nil {
		t.Fatalf("UpdateSource(ui-only agent change) error = %v", err)
	}
	if got, err := s.GetBackup(ctx, uiOnlyBk.ID); err != nil || got.AgentID != agentB.ID {
		t.Fatalf("ui-only backup AgentID = %q (%v), want %q", got.AgentID, err, agentB.ID)
	}

	// 4. Cross-GitOps source (git:A) + foreign GitOps backup (git:B): changing
	//    agent_id returns ErrConflict naming the conflicting backup and owner,
	//    with zero writes; same-owner (git:A) and UI-bound backups remain allowed
	//    when no foreign GitOps backup exists.
	gitASrc, err := s.CreateSource(ctx, CreateSourceParams{
		Name: "git-a-src", Paths: []string{"/git-a"}, AgentID: agentA.ID, ManagedBy: "git:A",
	})
	if err != nil {
		t.Fatal(err)
	}
	gitABk, err := s.CreateBackup(ctx, CreateBackupParams{
		Name: "git-a-bk", RepoID: repo.ID, SourceID: gitASrc.ID, AgentID: agentA.ID,
		Sources: gitASrc.Paths, ManagedBy: "git:A",
	})
	if err != nil {
		t.Fatal(err)
	}
	gitBBk, err := s.CreateBackup(ctx, CreateBackupParams{
		Name: "git-b-bk", RepoID: repo.ID, SourceID: gitASrc.ID, AgentID: agentA.ID,
		Sources: gitASrc.Paths, ManagedBy: "git:B",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateSource(ctx, gitASrc.ID, UpdateSourceParams{AgentID: &agentB.ID}); !errors.Is(err, ErrConflict) ||
		!strings.Contains(err.Error(), "git-b-bk") || !strings.Contains(err.Error(), "git:B") {
		t.Fatalf("UpdateSource(git:A -> git:B conflict) error = %v, want ErrConflict naming git-b-bk (git:B)", err)
	}
	if got, err := s.GetSource(ctx, gitASrc.ID); err != nil || got.AgentID != agentA.ID {
		t.Fatalf("git:A source AgentID after conflict = %q (%v), want %q", got.AgentID, err, agentA.ID)
	}
	if got, err := s.GetBackup(ctx, gitABk.ID); err != nil || got.AgentID != agentA.ID {
		t.Fatalf("git:A backup AgentID after conflict = %q (%v), want %q", got.AgentID, err, agentA.ID)
	}
	if got, err := s.GetBackup(ctx, gitBBk.ID); err != nil || got.AgentID != agentA.ID {
		t.Fatalf("git:B backup AgentID after conflict = %q (%v), want %q", got.AgentID, err, agentA.ID)
	}
	// Updating paths on git:A source without changing agent_id still succeeds.
	gitAPaths := []string{"/git-a-v2"}
	if _, err := s.UpdateSource(ctx, gitASrc.ID, UpdateSourceParams{Paths: &gitAPaths, AgentID: &agentA.ID}); err != nil {
		t.Fatalf("UpdateSource(git:A same agent, paths) error = %v", err)
	}
	// Removing the foreign git:B backup allows git:A source to propagate agent_id to git:A backup.
	if err := s.DeleteBackup(ctx, gitBBk.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateSource(ctx, gitASrc.ID, UpdateSourceParams{AgentID: &agentB.ID}); err != nil {
		t.Fatalf("UpdateSource(git:A same owner agent change) error = %v", err)
	}
	if got, err := s.GetBackup(ctx, gitABk.ID); err != nil || got.AgentID != agentB.ID {
		t.Fatalf("git:A backup AgentID = %q (%v), want %q", got.AgentID, err, agentB.ID)
	}

	// 5. GitOps source (git:A) + UI-managed backup: changing agent_id is allowed
	//    and propagates to the UI backup (only foreign non-UI backups are blocked).
	gitAWithUISrc, err := s.CreateSource(ctx, CreateSourceParams{
		Name: "git-a-ui-bk-src", Paths: []string{"/git-a-ui"}, AgentID: agentA.ID, ManagedBy: "git:A",
	})
	if err != nil {
		t.Fatal(err)
	}
	uiOnGitABk, err := s.CreateBackup(ctx, CreateBackupParams{
		Name: "ui-on-git-a-bk", RepoID: repo.ID, SourceID: gitAWithUISrc.ID, AgentID: agentA.ID,
		Sources: gitAWithUISrc.Paths, ManagedBy: DefaultManagedBy,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateSource(ctx, gitAWithUISrc.ID, UpdateSourceParams{AgentID: &agentB.ID}); err != nil {
		t.Fatalf("UpdateSource(git:A source with ui backup agent change) error = %v", err)
	}
	if got, err := s.GetSource(ctx, gitAWithUISrc.ID); err != nil || got.AgentID != agentB.ID {
		t.Fatalf("git:A source AgentID = %q (%v), want %q", got.AgentID, err, agentB.ID)
	}
	if got, err := s.GetBackup(ctx, uiOnGitABk.ID); err != nil || got.AgentID != agentB.ID {
		t.Fatalf("ui backup on git:A source AgentID = %q (%v), want %q", got.AgentID, err, agentB.ID)
	}
}
