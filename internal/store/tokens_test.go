package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestTokenCreateAndVerify(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "token-create")

	token, plaintext, err := s.CreateRepoToken(ctx, repository.ID, "agent-a", true)
	if err != nil {
		t.Fatalf("CreateRepoToken() error = %v", err)
	}
	if !strings.HasPrefix(plaintext, RepoTokenScheme) {
		t.Fatalf("plaintext token %q does not start with %q", plaintext, RepoTokenScheme)
	}
	if len(plaintext) != len(RepoTokenScheme)+43 { // 32 random bytes in raw URL base64
		t.Fatalf("plaintext token length = %d, want %d", len(plaintext), len(RepoTokenScheme)+43)
	}
	sum := sha256.Sum256([]byte(plaintext))
	wantHash := hex.EncodeToString(sum[:])
	if token.TokenHash != wantHash {
		t.Fatalf("TokenHash = %q, want %q", token.TokenHash, wantHash)
	}
	if token.TokenPrefix != plaintext[:tokenPrefixLen] {
		t.Fatalf("TokenPrefix = %q, want %q", token.TokenPrefix, plaintext[:tokenPrefixLen])
	}
	if token.TokenFingerprint != wantHash[:tokenFingerprintLen] {
		t.Fatalf("TokenFingerprint = %q, want %q", token.TokenFingerprint, wantHash[:tokenFingerprintLen])
	}
	if !token.AppendOnly {
		t.Fatal("AppendOnly = false, want true")
	}
	if token.RepoID != repository.ID || token.Name != "agent-a" {
		t.Fatalf("token = %+v, want repo %q name agent-a", token, repository.ID)
	}
	if token.Revoked() {
		t.Fatal("new token must not be revoked")
	}

	// The plaintext is not recoverable from the database.
	var storedHash string
	if err := s.db.QueryRowContext(ctx, `SELECT token_hash FROM repo_tokens WHERE id = ?`,
		token.ID).Scan(&storedHash); err != nil {
		t.Fatalf("read stored hash error = %v", err)
	}
	if storedHash == plaintext || strings.Contains(storedHash, plaintext) {
		t.Fatal("database stores the plaintext token")
	}

	verified, err := s.VerifyRepoToken(ctx, plaintext)
	if err != nil {
		t.Fatalf("VerifyRepoToken() error = %v", err)
	}
	if verified.ID != token.ID {
		t.Fatalf("VerifyRepoToken().ID = %q, want %q", verified.ID, token.ID)
	}

	// Each token is unique.
	_, second, err := s.CreateRepoToken(ctx, repository.ID, "agent-b", false)
	if err != nil {
		t.Fatalf("CreateRepoToken(second) error = %v", err)
	}
	if second == plaintext {
		t.Fatal("two tokens share the same plaintext")
	}
}

func TestTokenVerifyRejectsUnknown(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "token-unknown")
	if _, plaintext, err := s.CreateRepoToken(ctx, repository.ID, "agent", false); err != nil {
		t.Fatalf("CreateRepoToken() error = %v", err)
	} else if _, err := s.VerifyRepoToken(ctx, plaintext+"x"); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("VerifyRepoToken(mutated) error = %v, want ErrTokenInvalid", err)
	}

	for _, candidate := range []string{"", " ", "drey_", "drey_" + strings.Repeat("a", 43), "not-a-token"} {
		if _, err := s.VerifyRepoToken(ctx, candidate); !errors.Is(err, ErrTokenInvalid) {
			t.Fatalf("VerifyRepoToken(%q) error = %v, want ErrTokenInvalid", candidate, err)
		}
	}
}

func TestTokenCreateValidation(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "token-validation")

	if _, _, err := s.CreateRepoToken(ctx, "  ", "agent", false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateRepoToken(empty repo) error = %v, want ErrInvalid", err)
	}
	if _, _, err := s.CreateRepoToken(ctx, repository.ID, "  ", false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateRepoToken(empty name) error = %v, want ErrInvalid", err)
	}
	if _, _, err := s.CreateRepoToken(ctx, "missing-repo", "agent", false); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateRepoToken(unknown repo) error = %v, want ErrConflict", err)
	}
}

func TestTokenNameUniquePerRepo(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	first := createTestRepo(t, s, "token-unique-a")
	second := createTestRepo(t, s, "token-unique-b")

	if _, _, err := s.CreateRepoToken(ctx, first.ID, "agent", false); err != nil {
		t.Fatalf("CreateRepoToken() error = %v", err)
	}
	if _, _, err := s.CreateRepoToken(ctx, first.ID, "agent", false); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateRepoToken(duplicate in repo) error = %v, want ErrConflict", err)
	}
	if _, _, err := s.CreateRepoToken(ctx, second.ID, "agent", false); err != nil {
		t.Fatalf("CreateRepoToken(same name, other repo) error = %v", err)
	}
}

func TestTokenListMasksSecrets(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "token-list")

	_, firstPlaintext, err := s.CreateRepoToken(ctx, repository.ID, "agent-a", false)
	if err != nil {
		t.Fatalf("CreateRepoToken() error = %v", err)
	}
	_, secondPlaintext, err := s.CreateRepoToken(ctx, repository.ID, "agent-b", true)
	if err != nil {
		t.Fatalf("CreateRepoToken() error = %v", err)
	}

	tokens, err := s.ListRepoTokens(ctx, repository.ID)
	if err != nil {
		t.Fatalf("ListRepoTokens() error = %v", err)
	}
	if len(tokens) != 2 {
		t.Fatalf("ListRepoTokens() len = %d, want 2", len(tokens))
	}
	if tokens[0].Name != "agent-a" || tokens[1].Name != "agent-b" {
		t.Fatalf("ListRepoTokens() order = %q, %q, want agent-a, agent-b",
			tokens[0].Name, tokens[1].Name)
	}

	payload, err := json.Marshal(tokens)
	if err != nil {
		t.Fatalf("json.Marshal(tokens) error = %v", err)
	}
	rendered := string(payload)
	for _, secret := range []string{firstPlaintext, secondPlaintext, tokens[0].TokenHash, tokens[1].TokenHash} {
		if strings.Contains(rendered, secret) {
			t.Fatalf("serialized tokens leak a secret: %q", rendered)
		}
	}
	if !strings.Contains(rendered, "token-a") && !strings.Contains(rendered, tokens[0].TokenPrefix) {
		t.Fatalf("serialized tokens should include the masked prefix: %q", rendered)
	}
	for _, token := range tokens {
		wantMasked := RepoTokenScheme + "••••" + token.TokenPrefix[len(RepoTokenScheme):]
		if token.Masked() != wantMasked {
			t.Fatalf("Masked() = %q, want %q", token.Masked(), wantMasked)
		}
		if token.TokenHash == "" {
			t.Fatal("TokenHash must be populated for internal use")
		}
	}
}

func TestTokenRotate(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "token-rotate")

	token, oldPlaintext, err := s.CreateRepoToken(ctx, repository.ID, "agent", true)
	if err != nil {
		t.Fatalf("CreateRepoToken() error = %v", err)
	}

	rotated, newPlaintext, err := s.RotateRepoToken(ctx, token.ID)
	if err != nil {
		t.Fatalf("RotateRepoToken() error = %v", err)
	}
	if newPlaintext == oldPlaintext {
		t.Fatal("rotation returned the same plaintext")
	}
	if rotated.ID != token.ID || rotated.Name != token.Name || rotated.RepoID != token.RepoID {
		t.Fatalf("rotation changed identity: %+v", rotated)
	}
	if !rotated.AppendOnly {
		t.Fatal("rotation lost append_only")
	}
	if rotated.TokenHash == token.TokenHash {
		t.Fatal("rotation kept the old hash")
	}
	if rotated.TokenPrefix != newPlaintext[:tokenPrefixLen] {
		t.Fatalf("rotated prefix = %q, want %q", rotated.TokenPrefix, newPlaintext[:tokenPrefixLen])
	}

	if _, err := s.VerifyRepoToken(ctx, oldPlaintext); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("VerifyRepoToken(old) error = %v, want ErrTokenInvalid", err)
	}
	if _, err := s.VerifyRepoToken(ctx, newPlaintext); err != nil {
		t.Fatalf("VerifyRepoToken(new) error = %v", err)
	}
	if _, _, err := s.RotateRepoToken(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RotateRepoToken(missing) error = %v, want ErrNotFound", err)
	}
}

func TestTokenRevoke(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "token-revoke")

	token, plaintext, err := s.CreateRepoToken(ctx, repository.ID, "agent", false)
	if err != nil {
		t.Fatalf("CreateRepoToken() error = %v", err)
	}
	if err := s.RevokeRepoToken(ctx, token.ID); err != nil {
		t.Fatalf("RevokeRepoToken() error = %v", err)
	}
	if _, err := s.VerifyRepoToken(ctx, plaintext); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("VerifyRepoToken(revoked) error = %v, want ErrTokenRevoked", err)
	}

	revoked, err := s.GetRepoToken(ctx, token.ID)
	if err != nil {
		t.Fatalf("GetRepoToken() error = %v", err)
	}
	if !revoked.Revoked() || revoked.RevokedAt == nil {
		t.Fatal("token is not marked revoked")
	}

	// Revocation is idempotent.
	if err := s.RevokeRepoToken(ctx, token.ID); err != nil {
		t.Fatalf("RevokeRepoToken(second) error = %v", err)
	}
	if err := s.RevokeRepoToken(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RevokeRepoToken(missing) error = %v, want ErrNotFound", err)
	}

	// Rotating a revoked token is refused.
	if _, _, err := s.RotateRepoToken(ctx, token.ID); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("RotateRepoToken(revoked) error = %v, want ErrTokenRevoked", err)
	}
}

func TestTokenCascadeOnRepositoryDelete(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "token-cascade")
	token, _, err := s.CreateRepoToken(ctx, repository.ID, "agent", false)
	if err != nil {
		t.Fatalf("CreateRepoToken() error = %v", err)
	}
	if err := s.DeleteRepository(ctx, repository.ID); err != nil {
		t.Fatalf("DeleteRepository() error = %v", err)
	}
	if _, err := s.GetRepoToken(ctx, token.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetRepoToken() after cascade error = %v, want ErrNotFound", err)
	}
	if tokens, err := s.ListRepoTokens(ctx, repository.ID); err != nil || len(tokens) != 0 {
		t.Fatalf("ListRepoTokens() = %d, %v, want 0, nil", len(tokens), err)
	}
}

func TestWave1AImplRepoTouchLastUsedThrottle(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "token-touch")
	token, _, err := s.CreateRepoToken(ctx, repository.ID, "agent", true)
	if err != nil {
		t.Fatalf("CreateRepoToken() error = %v", err)
	}
	if token.LastUsedAt != nil {
		t.Fatalf("new token LastUsedAt = %v, want nil", token.LastUsedAt)
	}
	first := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)
	if err := s.TouchRepoTokenLastUsed(ctx, token.ID, first); err != nil {
		t.Fatalf("TouchRepoTokenLastUsed(first) error = %v", err)
	}
	got, err := s.GetRepoToken(ctx, token.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastUsedAt == nil || !got.LastUsedAt.Equal(first) {
		t.Fatalf("LastUsedAt after first touch = %v, want %v", got.LastUsedAt, first)
	}

	// Within 60s the SQL guard refuses the write.
	second := first.Add(30 * time.Second)
	if err := s.TouchRepoTokenLastUsed(ctx, token.ID, second); err != nil {
		t.Fatalf("TouchRepoTokenLastUsed(within throttle) error = %v", err)
	}
	got, err = s.GetRepoToken(ctx, token.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastUsedAt == nil || !got.LastUsedAt.Equal(first) {
		t.Fatalf("LastUsedAt within throttle = %v, want unchanged %v", got.LastUsedAt, first)
	}

	// After 60s the timestamp is refreshed.
	third := first.Add(61 * time.Second)
	if err := s.TouchRepoTokenLastUsed(ctx, token.ID, third); err != nil {
		t.Fatalf("TouchRepoTokenLastUsed(after throttle) error = %v", err)
	}
	got, err = s.GetRepoToken(ctx, token.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastUsedAt == nil || !got.LastUsedAt.Equal(third) {
		t.Fatalf("LastUsedAt after throttle = %v, want %v", got.LastUsedAt, third)
	}

	if err := s.TouchRepoTokenLastUsed(ctx, "missing", first); !errors.Is(err, ErrNotFound) {
		t.Fatalf("TouchRepoTokenLastUsed(missing) error = %v, want ErrNotFound", err)
	}
	if err := s.TouchRepoTokenLastUsed(ctx, " ", first); !errors.Is(err, ErrInvalid) {
		t.Fatalf("TouchRepoTokenLastUsed(empty) error = %v, want ErrInvalid", err)
	}
}

func TestWave1AImplRepoTokenMaskedLegacyAndNewScheme(t *testing.T) {
	t.Parallel()
	tests := []struct {
		prefix string
		want   string
	}{
		{prefix: "", want: "…"},
		{prefix: "drey_rp_abcd", want: "drey_rp_••••abcd"},
		{prefix: "drey_legacy1", want: "drey_legacy1…"},
	}
	for _, tc := range tests {
		if got := (RepoToken{TokenPrefix: tc.prefix}).Masked(); got != tc.want {
			t.Fatalf("Masked(%q) = %q, want %q", tc.prefix, got, tc.want)
		}
	}
}

func TestWave1AImplSourceDeleteConflictListsBackupNames(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "source-named")
	source, err := s.CreateSource(ctx, CreateSourceParams{Name: "named-source", Paths: []string{"/data"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"zeta", "alpha"} {
		if _, err := s.CreateBackup(ctx, CreateBackupParams{
			Name: name, RepoID: repository.ID, SourceID: source.ID,
		}); err != nil {
			t.Fatal(err)
		}
	}
	err = s.DeleteSource(ctx, source.ID)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("DeleteSource() error = %v, want ErrConflict", err)
	}
	if !strings.Contains(err.Error(), "named-source") || !strings.Contains(err.Error(), "alpha, zeta") {
		t.Fatalf("DeleteSource() error = %v, want source and sorted backup names", err)
	}
}

func TestWave1AImplListSnapshotRunsFiltersAndOrders(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repo := createTestRepo(t, s, "snapshot-runs")
	firstAt := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	secondAt := firstAt.Add(time.Hour)
	finish := func(runID, snapshotID string) {
		if _, err := s.FinishRun(ctx, runID, FinishRunParams{Status: RunStatusCompleted, SnapshotID: snapshotID}); err != nil {
			t.Fatalf("FinishRun(%s) error = %v", runID, err)
		}
	}
	oldRun, err := s.CreateRun(ctx, CreateRunParams{RepoID: repo.ID, Operation: "backup", StartedAt: firstAt})
	if err != nil {
		t.Fatal(err)
	}
	finish(oldRun.ID, "snap-old")
	newRun, err := s.CreateRun(ctx, CreateRunParams{RepoID: repo.ID, Operation: "backup", StartedAt: secondAt})
	if err != nil {
		t.Fatal(err)
	}
	finish(newRun.ID, "snap-new")
	noSnap, err := s.CreateRun(ctx, CreateRunParams{RepoID: repo.ID, Operation: "backup", StartedAt: secondAt})
	if err != nil {
		t.Fatal(err)
	}
	finish(noSnap.ID, "")
	nonBackup, err := s.CreateRun(ctx, CreateRunParams{RepoID: repo.ID, Operation: "check", StartedAt: secondAt})
	if err != nil {
		t.Fatal(err)
	}
	finish(nonBackup.ID, "snap-check")

	runs, err := s.ListSnapshotRuns(ctx)
	if err != nil {
		t.Fatalf("ListSnapshotRuns() error = %v", err)
	}
	if len(runs) != 2 {
		t.Fatalf("ListSnapshotRuns() len = %d, want 2: %+v", len(runs), runs)
	}
	if runs[0].ID != newRun.ID || runs[1].ID != oldRun.ID {
		t.Fatalf("ListSnapshotRuns() order = %q, %q, want newest first", runs[0].ID, runs[1].ID)
	}
}
