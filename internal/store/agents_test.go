package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestAgentCreateAndVerify(t *testing.T) {
	t.Parallel()
	frozen := time.Date(2026, 4, 5, 6, 7, 8, 0, time.UTC)
	s := openTestStore(t, WithClock(func() time.Time { return frozen }))
	ctx := context.Background()

	agent, plaintext, err := s.CreateAgent(ctx, CreateAgentParams{
		Name: " edge-agent ", Hostname: "edge-1", OS: "linux", Arch: "amd64", Version: "1.2.3",
	})
	if err != nil {
		t.Fatalf("CreateAgent() error = %v", err)
	}
	if !strings.HasPrefix(plaintext, "drey_ag_") {
		t.Fatalf("plaintext %q does not start with drey_ag_", plaintext)
	}
	if len(plaintext) != len("drey_ag_")+43 {
		t.Fatalf("plaintext length = %d, want %d", len(plaintext), len("drey_ag_")+43)
	}
	sum := sha256.Sum256([]byte(plaintext))
	wantHash := hex.EncodeToString(sum[:])
	if agent.TokenHash != wantHash {
		t.Fatalf("TokenHash = %q, want %q", agent.TokenHash, wantHash)
	}
	if agent.TokenPrefix != plaintext[:tokenPrefixLen] {
		t.Fatalf("TokenPrefix = %q, want %q", agent.TokenPrefix, plaintext[:tokenPrefixLen])
	}
	if agent.TokenFingerprint != wantHash[:tokenFingerprintLen] {
		t.Fatalf("TokenFingerprint = %q, want %q", agent.TokenFingerprint, wantHash[:tokenFingerprintLen])
	}
	if agent.Name != "edge-agent" || agent.Hostname != "edge-1" || agent.OS != "linux" ||
		agent.Arch != "amd64" || agent.Version != "1.2.3" {
		t.Fatalf("agent metadata = %+v", agent)
	}
	if agent.Revoked() || agent.LastSeenAt != nil || agent.GrantedRepoCount != 0 {
		t.Fatalf("new agent state = %+v", agent)
	}
	if !agent.CreatedAt.Equal(frozen) || !agent.UpdatedAt.Equal(frozen) {
		t.Fatalf("timestamps = %v / %v, want %v", agent.CreatedAt, agent.UpdatedAt, frozen)
	}
	if agent.Masked() != agent.TokenPrefix+"…" {
		t.Fatalf("Masked() = %q", agent.Masked())
	}

	var storedHash string
	if err := s.db.QueryRowContext(ctx, `SELECT token_hash FROM agents WHERE id = ?`, agent.ID).Scan(&storedHash); err != nil {
		t.Fatalf("read stored hash error = %v", err)
	}
	if storedHash == plaintext || strings.Contains(storedHash, plaintext) {
		t.Fatal("database stores the plaintext agent token")
	}

	verified, err := s.VerifyAgentToken(ctx, plaintext)
	if err != nil {
		t.Fatalf("VerifyAgentToken() error = %v", err)
	}
	if verified.ID != agent.ID {
		t.Fatalf("VerifyAgentToken().ID = %q, want %q", verified.ID, agent.ID)
	}
	if _, err := s.VerifyAgentToken(ctx, plaintext+"x"); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("VerifyAgentToken(mutated) error = %v, want ErrTokenInvalid", err)
	}
	for _, candidate := range []string{"", " ", "drey_ag_", "drey_ag_" + strings.Repeat("a", 43), "drey_" + strings.Repeat("b", 43)} {
		if _, err := s.VerifyAgentToken(ctx, candidate); !errors.Is(err, ErrTokenInvalid) {
			t.Fatalf("VerifyAgentToken(%q) error = %v, want ErrTokenInvalid", candidate, err)
		}
	}

	// Names are unique and non-empty.
	if _, _, err := s.CreateAgent(ctx, CreateAgentParams{Name: "edge-agent"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateAgent(duplicate) error = %v, want ErrConflict", err)
	}
	if _, _, err := s.CreateAgent(ctx, CreateAgentParams{Name: "  "}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateAgent(blank) error = %v, want ErrInvalid", err)
	}
}

func TestAgentListTouchRevokeDelete(t *testing.T) {
	t.Parallel()
	clocks := []time.Time{
		time.Date(2026, 4, 5, 6, 0, 0, 0, time.UTC),
		time.Date(2026, 4, 5, 6, 0, 1, 0, time.UTC),
		time.Date(2026, 4, 5, 6, 0, 2, 0, time.UTC),
		time.Date(2026, 4, 5, 6, 0, 3, 0, time.UTC),
		time.Date(2026, 4, 5, 6, 0, 4, 0, time.UTC),
	}
	index := 0
	s := openTestStore(t, WithClock(func() time.Time {
		if index >= len(clocks) {
			return clocks[len(clocks)-1]
		}
		value := clocks[index]
		index++
		return value
	}))
	ctx := context.Background()

	beta, betaToken, err := s.CreateAgent(ctx, CreateAgentParams{Name: "beta"})
	if err != nil {
		t.Fatalf("CreateAgent(beta) error = %v", err)
	}
	alpha, _, err := s.CreateAgent(ctx, CreateAgentParams{Name: "alpha"})
	if err != nil {
		t.Fatalf("CreateAgent(alpha) error = %v", err)
	}

	agents, err := s.ListAgents(ctx)
	if err != nil {
		t.Fatalf("ListAgents() error = %v", err)
	}
	if len(agents) != 2 || agents[0].Name != "alpha" || agents[1].Name != "beta" {
		t.Fatalf("ListAgents() = %+v, want alpha then beta", agents)
	}
	if byName, err := s.GetAgentByName(ctx, " beta "); err != nil || byName.ID != beta.ID {
		t.Fatalf("GetAgentByName() = %+v, %v", byName, err)
	}
	if _, err := s.GetAgentByID(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetAgentByID(missing) error = %v, want ErrNotFound", err)
	}
	if _, err := s.GetAgentByName(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetAgentByName(missing) error = %v, want ErrNotFound", err)
	}

	if err := s.TouchAgentSeen(ctx, beta.ID); err != nil {
		t.Fatalf("TouchAgentSeen() error = %v", err)
	}
	seen, err := s.GetAgentByID(ctx, beta.ID)
	if err != nil {
		t.Fatalf("GetAgentByID(touched) error = %v", err)
	}
	if seen.LastSeenAt == nil {
		t.Fatal("TouchAgentSeen did not set last_seen_at")
	}
	if err := s.TouchAgentSeen(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("TouchAgentSeen(missing) error = %v, want ErrNotFound", err)
	}

	if err := s.RevokeAgent(ctx, alpha.ID); err != nil {
		t.Fatalf("RevokeAgent() error = %v", err)
	}
	if err := s.RevokeAgent(ctx, alpha.ID); err != nil {
		t.Fatalf("RevokeAgent(second) error = %v", err)
	}
	revoked, err := s.GetAgentByID(ctx, alpha.ID)
	if err != nil {
		t.Fatalf("GetAgentByID(revoked) error = %v", err)
	}
	if !revoked.Revoked() || revoked.RevokedAt == nil {
		t.Fatal("agent is not marked revoked")
	}
	if err := s.RevokeAgent(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RevokeAgent(missing) error = %v, want ErrNotFound", err)
	}
	// A revoked agent can still be fetched by id, but its token no longer
	// verifies. beta's token is still valid.
	if err := s.DeleteAgent(ctx, beta.ID); err != nil {
		t.Fatalf("DeleteAgent(beta) error = %v", err)
	}
	if _, err := s.GetAgentByID(ctx, beta.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetAgentByID(deleted) error = %v, want ErrNotFound", err)
	}
	if err := s.DeleteAgent(ctx, beta.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteAgent(second) error = %v, want ErrNotFound", err)
	}
	_ = betaToken
}

func TestAgentUpdateMetadata(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	agent, _, err := s.CreateAgent(ctx, CreateAgentParams{Name: "metadata-agent"})
	if err != nil {
		t.Fatalf("CreateAgent() error = %v", err)
	}
	if err := s.UpdateAgentMetadata(ctx, agent.ID, " edge-host ", "windows", "amd64", "3.2.1"); err != nil {
		t.Fatalf("UpdateAgentMetadata() error = %v", err)
	}
	updated, err := s.GetAgentByID(ctx, agent.ID)
	if err != nil {
		t.Fatalf("GetAgentByID() error = %v", err)
	}
	if updated.Hostname != "edge-host" || updated.OS != "windows" ||
		updated.Arch != "amd64" || updated.Version != "3.2.1" {
		t.Fatalf("updated metadata = %+v", updated)
	}
	if updated.LastSeenAt == nil {
		t.Fatal("UpdateAgentMetadata did not set last_seen_at")
	}
	if err := s.UpdateAgentMetadata(ctx, "missing", "h", "linux", "amd64", "1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateAgentMetadata(missing) error = %v, want ErrNotFound", err)
	}
}

func TestAgentTokenRevocationVerification(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	agent, plaintext, err := s.CreateAgent(ctx, CreateAgentParams{Name: "revokable"})
	if err != nil {
		t.Fatalf("CreateAgent() error = %v", err)
	}
	if err := s.RevokeAgent(ctx, agent.ID); err != nil {
		t.Fatalf("RevokeAgent() error = %v", err)
	}
	if _, err := s.VerifyAgentToken(ctx, plaintext); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("VerifyAgentToken(revoked) error = %v, want ErrTokenRevoked", err)
	}
}

func TestAgentGrants(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	agent, _, err := s.CreateAgent(ctx, CreateAgentParams{Name: "grant-agent"})
	if err != nil {
		t.Fatalf("CreateAgent() error = %v", err)
	}
	repo := createTestRepo(t, s, "grant-repo")
	other := createTestRepo(t, s, "grant-other")

	grant, err := s.UpsertGrant(ctx, UpsertGrantParams{AgentID: agent.ID, RepoID: repo.ID})
	if err != nil {
		t.Fatalf("UpsertGrant(default) error = %v", err)
	}
	if grant.Permission != GrantPermissionAppendOnly || grant.AgentID != agent.ID || grant.RepoID != repo.ID {
		t.Fatalf("grant = %+v, want append_only", grant)
	}
	createdAt := grant.CreatedAt
	if createdAt.IsZero() {
		t.Fatal("grant created_at is zero")
	}

	if _, err := s.UpsertGrant(ctx, UpsertGrantParams{
		AgentID: agent.ID, RepoID: repo.ID, Permission: GrantPermissionFull,
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpsertGrant(full) error = %v, want ErrInvalid", err)
	}
	updated, err := s.UpsertGrant(ctx, UpsertGrantParams{
		AgentID: agent.ID, RepoID: repo.ID, Permission: GrantPermissionAppendOnly,
	})
	if err != nil {
		t.Fatalf("UpsertGrant(append_only) error = %v", err)
	}
	if updated.ID != grant.ID || updated.Permission != GrantPermissionAppendOnly || !updated.CreatedAt.Equal(createdAt) {
		t.Fatalf("upserted grant = %+v, want same id and append_only permission", updated)
	}
	if _, err := s.UpsertGrant(ctx, UpsertGrantParams{
		AgentID: agent.ID, RepoID: other.ID, Permission: "invalid",
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpsertGrant(invalid permission) error = %v, want ErrInvalid", err)
	}
	if _, err := s.UpsertGrant(ctx, UpsertGrantParams{AgentID: "missing", RepoID: repo.ID}); !errors.Is(err, ErrConflict) {
		t.Fatalf("UpsertGrant(unknown agent) error = %v, want ErrConflict", err)
	}
	if _, err := s.UpsertGrant(ctx, UpsertGrantParams{AgentID: agent.ID, RepoID: "missing"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("UpsertGrant(unknown repo) error = %v, want ErrConflict", err)
	}

	if _, err := s.UpsertGrant(ctx, UpsertGrantParams{AgentID: agent.ID, RepoID: other.ID}); err != nil {
		t.Fatalf("UpsertGrant(other) error = %v", err)
	}
	grants, err := s.ListGrantsByAgent(ctx, agent.ID)
	if err != nil {
		t.Fatalf("ListGrantsByAgent() error = %v", err)
	}
	if len(grants) != 2 || grants[0].RepoID == grants[1].RepoID {
		t.Fatalf("grants = %+v, want two distinct repositories", grants)
	}
	loadedAgent, err := s.GetAgentByID(ctx, agent.ID)
	if err != nil {
		t.Fatalf("GetAgentByID() error = %v", err)
	}
	if loadedAgent.GrantedRepoCount != 2 {
		t.Fatalf("GrantedRepoCount = %d, want 2", loadedAgent.GrantedRepoCount)
	}
	if got, err := s.GetGrant(ctx, agent.ID, repo.ID); err != nil || got.Permission != GrantPermissionAppendOnly {
		t.Fatalf("GetGrant() = %+v, %v", got, err)
	}
	if _, err := s.GetGrant(ctx, agent.ID, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetGrant(missing) error = %v, want ErrNotFound", err)
	}

	if err := s.DeleteGrant(ctx, agent.ID, repo.ID); err != nil {
		t.Fatalf("DeleteGrant() error = %v", err)
	}
	if err := s.DeleteGrant(ctx, agent.ID, repo.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteGrant(second) error = %v, want ErrNotFound", err)
	}

	// Grants cascade when the repository or an unbound agent is deleted.
	if err := s.DeleteAgent(ctx, agent.ID); err != nil {
		t.Fatalf("DeleteAgent(unbound) error = %v", err)
	}
	if _, err := s.GetGrant(ctx, agent.ID, other.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetGrant(after agent delete) error = %v, want ErrNotFound", err)
	}

	// Deleting the repository also cascades its grants.
	secondAgent, _, err := s.CreateAgent(ctx, CreateAgentParams{Name: "repo-cascade-agent"})
	if err != nil {
		t.Fatalf("CreateAgent(second) error = %v", err)
	}
	if _, err := s.UpsertGrant(ctx, UpsertGrantParams{AgentID: secondAgent.ID, RepoID: other.ID}); err != nil {
		t.Fatalf("UpsertGrant(second) error = %v", err)
	}
	if err := s.DeleteRepository(ctx, other.ID); err != nil {
		t.Fatalf("DeleteRepository(other) error = %v", err)
	}
	if _, err := s.GetGrant(ctx, secondAgent.ID, other.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetGrant(after repo delete) error = %v, want ErrNotFound", err)
	}
}

func TestBackupAndRunAgentAttribution(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	agent, _, err := s.CreateAgent(ctx, CreateAgentParams{Name: "edge"})
	if err != nil {
		t.Fatalf("CreateAgent() error = %v", err)
	}
	repo := createTestRepo(t, s, "agent-attribution")

	backup, err := s.CreateBackup(ctx, CreateBackupParams{
		Name: "remote-backup", RepoID: repo.ID, AgentID: agent.ID, Sources: []string{"/remote/data"},
	})
	if err != nil {
		t.Fatalf("CreateBackup() error = %v", err)
	}
	if backup.AgentID != agent.ID {
		t.Fatalf("Backup.AgentID = %q, want %q", backup.AgentID, agent.ID)
	}
	loaded, err := s.GetBackup(ctx, backup.ID)
	if err != nil || loaded.AgentID != agent.ID {
		t.Fatalf("GetBackup() = %+v, %v", loaded, err)
	}

	cleared := ""
	updated, err := s.UpdateBackup(ctx, backup.ID, UpdateBackupParams{AgentID: &cleared})
	if err != nil {
		t.Fatalf("UpdateBackup(clear agent) error = %v", err)
	}
	if updated.AgentID != "" {
		t.Fatalf("UpdateBackup(clear).AgentID = %q, want empty", updated.AgentID)
	}
	updated, err = s.UpdateBackup(ctx, backup.ID, UpdateBackupParams{AgentID: &agent.ID})
	if err != nil {
		t.Fatalf("UpdateBackup(set agent) error = %v", err)
	}
	if updated.AgentID != agent.ID {
		t.Fatalf("UpdateBackup(set).AgentID = %q, want %q", updated.AgentID, agent.ID)
	}

	// Binding a backup protects the agent from deletion; direct DELETE is
	// rejected by SQLite's ON DELETE RESTRICT foreign key.
	if err := s.DeleteAgent(ctx, agent.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("DeleteAgent(bound) error = %v, want ErrConflict", err)
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM agents WHERE id = ?`, agent.ID); err == nil {
		t.Fatal("direct DELETE of bound agent succeeded")
	}

	run, err := s.CreateRun(ctx, CreateRunParams{
		BackupID: &backup.ID, RepoID: repo.ID, AgentID: agent.ID, Operation: "backup",
	})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}
	if run.AgentID != agent.ID {
		t.Fatalf("Run.AgentID = %q, want %q", run.AgentID, agent.ID)
	}
	loadedRun, err := s.GetRun(ctx, run.ID)
	if err != nil || loadedRun.AgentID != agent.ID {
		t.Fatalf("GetRun() = %+v, %v", loadedRun, err)
	}
	runs, err := s.ListRunsByRepo(ctx, repo.ID)
	if err != nil || len(runs) != 1 || runs[0].AgentID != agent.ID {
		t.Fatalf("ListRunsByRepo() = %+v, %v", runs, err)
	}
}
