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

func TestOwnerAPITokenCreateVerifyListAndRevoke(t *testing.T) {
	t.Parallel()
	frozen := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	s := openTestStore(t, WithClock(func() time.Time { return frozen }))
	ctx := context.Background()

	token, plaintext, err := s.CreateOwnerAPIToken(ctx, "ci")
	if err != nil {
		t.Fatalf("CreateOwnerAPIToken() error = %v", err)
	}
	if !strings.HasPrefix(plaintext, OwnerAPITokenScheme) {
		t.Fatalf("plaintext = %q, want %s prefix", plaintext, OwnerAPITokenScheme)
	}
	if len(plaintext) != len(OwnerAPITokenScheme)+43 {
		t.Fatalf("plaintext length = %d, want %d", len(plaintext), len(OwnerAPITokenScheme)+43)
	}
	sum := sha256.Sum256([]byte(plaintext))
	wantHash := hex.EncodeToString(sum[:])
	if token.TokenHash != wantHash {
		t.Fatalf("TokenHash = %q, want %q", token.TokenHash, wantHash)
	}
	if token.TokenPrefix != plaintext[:ownerAPITokenPrefixLen] {
		t.Fatalf("TokenPrefix = %q, want %q", token.TokenPrefix, plaintext[:ownerAPITokenPrefixLen])
	}
	if token.Masked() != OwnerAPITokenScheme+"••••"+plaintext[len(OwnerAPITokenScheme):len(OwnerAPITokenScheme)+4] {
		t.Fatalf("Masked() = %q", token.Masked())
	}
	if token.TokenFingerprint != wantHash[:tokenFingerprintLen] {
		t.Fatalf("TokenFingerprint = %q, want %q", token.TokenFingerprint, wantHash[:tokenFingerprintLen])
	}
	if token.LastUsedAt != nil || token.RevokedAt != nil || !token.CreatedAt.Equal(frozen) {
		t.Fatalf("token = %+v", token)
	}

	verified, err := s.VerifyOwnerAPIToken(ctx, plaintext)
	if err != nil || verified.ID != token.ID {
		t.Fatalf("VerifyOwnerAPIToken() = %+v, %v", verified, err)
	}
	if _, err := s.VerifyOwnerAPIToken(ctx, plaintext+"x"); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("VerifyOwnerAPIToken(mutated) error = %v, want ErrTokenInvalid", err)
	}

	if err := s.TouchOwnerAPIToken(ctx, token.ID, frozen.Add(30*time.Second)); err != nil {
		t.Fatalf("TouchOwnerAPIToken() error = %v", err)
	}
	touched, err := s.GetOwnerAPIToken(ctx, token.ID)
	if err != nil || touched.LastUsedAt == nil || !touched.LastUsedAt.Equal(frozen.Add(30*time.Second)) {
		t.Fatalf("touched = %+v, %v", touched, err)
	}
	// Within the throttle window the timestamp stays put.
	if err := s.TouchOwnerAPIToken(ctx, token.ID, frozen.Add(45*time.Second)); err != nil {
		t.Fatalf("TouchOwnerAPIToken(throttled) error = %v", err)
	}
	throttled, _ := s.GetOwnerAPIToken(ctx, token.ID)
	if throttled.LastUsedAt == nil || !throttled.LastUsedAt.Equal(frozen.Add(30*time.Second)) {
		t.Fatalf("throttled LastUsedAt = %v", throttled.LastUsedAt)
	}

	list, err := s.ListOwnerAPITokens(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListOwnerAPITokens() = %+v, %v", list, err)
	}
	payload, _ := json.Marshal(list)
	if strings.Contains(string(payload), plaintext) || strings.Contains(string(payload), token.TokenHash) {
		t.Fatalf("list JSON leaked secret: %s", payload)
	}

	if err := s.RevokeOwnerAPIToken(ctx, token.ID); err != nil {
		t.Fatalf("RevokeOwnerAPIToken() error = %v", err)
	}
	if _, err := s.VerifyOwnerAPIToken(ctx, plaintext); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("VerifyOwnerAPIToken(revoked) error = %v, want ErrTokenRevoked", err)
	}
	// Revoking again is a no-op.
	if err := s.RevokeOwnerAPIToken(ctx, token.ID); err != nil {
		t.Fatalf("RevokeOwnerAPIToken(again) error = %v", err)
	}
	if err := s.RevokeOwnerAPIToken(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RevokeOwnerAPIToken(missing) error = %v, want ErrNotFound", err)
	}
}

func TestOwnerAPITokenNameUniqueAndValidation(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	if _, _, err := s.CreateOwnerAPIToken(ctx, " "); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty name error = %v, want ErrInvalid", err)
	}
	if _, _, err := s.CreateOwnerAPIToken(ctx, "ci"); err != nil {
		t.Fatalf("CreateOwnerAPIToken() error = %v", err)
	}
	if _, _, err := s.CreateOwnerAPIToken(ctx, "ci"); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate name error = %v, want ErrConflict", err)
	}
}

func TestUpdateOwnerPasswordRevokesAllSessions(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.CreateOwnerAccount(ctx, CreateOwnerAccountParams{Username: "owner", PasswordHash: "old-hash"}); err != nil {
		t.Fatalf("CreateOwnerAccount() error = %v", err)
	}
	for _, hash := range []string{strings.Repeat("a", 64), strings.Repeat("b", 64)} {
		if _, err := s.CreateOwnerSession(ctx, CreateOwnerSessionParams{
			TokenHash: hash, ExpiresAt: time.Now().Add(time.Hour),
		}); err != nil {
			t.Fatalf("CreateOwnerSession() error = %v", err)
		}
	}
	updated, revoked, err := s.UpdateOwnerPasswordAndRevokeSessions(ctx, "new-hash")
	if err != nil {
		t.Fatalf("UpdateOwnerPasswordAndRevokeSessions() error = %v", err)
	}
	if updated.PasswordHash != "new-hash" || revoked != 2 {
		t.Fatalf("updated=%+v revoked=%d", updated, revoked)
	}
	sessions, err := s.ListOwnerSessions(ctx)
	if err != nil || len(sessions) != 0 {
		t.Fatalf("sessions after password change = %+v, %v", sessions, err)
	}
}

func TestVerifyOwnerAPITokenRejectsLegacyPreOwnerToken(t *testing.T) {
	t.Parallel()
	clock := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	s := openTestStore(t, WithClock(func() time.Time { return clock }))
	ctx := context.Background()

	legacy, legacyPlain, err := s.CreateOwnerAPIToken(ctx, "legacy")
	if err != nil {
		t.Fatalf("CreateOwnerAPIToken(legacy) error = %v", err)
	}
	clock = clock.Add(time.Minute)
	if _, err := s.CreateOwnerAccount(ctx, CreateOwnerAccountParams{Username: "owner", PasswordHash: "hash"}); err != nil {
		t.Fatalf("CreateOwnerAccount() error = %v", err)
	}
	// Equal timestamps are allowed (created at the same instant as the owner).
	if _, boundaryPlain, err := s.CreateOwnerAPIToken(ctx, "boundary"); err != nil {
		t.Fatalf("CreateOwnerAPIToken(boundary) error = %v", err)
	} else if _, err := s.VerifyOwnerAPIToken(ctx, boundaryPlain); err != nil {
		t.Fatalf("VerifyOwnerAPIToken(boundary) error = %v, want nil", err)
	}
	clock = clock.Add(time.Minute)
	_, afterPlain, err := s.CreateOwnerAPIToken(ctx, "after")
	if err != nil {
		t.Fatalf("CreateOwnerAPIToken(after) error = %v", err)
	}

	if _, err := s.VerifyOwnerAPIToken(ctx, legacyPlain); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("VerifyOwnerAPIToken(legacy) error = %v, want ErrTokenRevoked", err)
	}
	stored, err := s.GetOwnerAPIToken(ctx, legacy.ID)
	if err != nil {
		t.Fatalf("GetOwnerAPIToken(legacy) error = %v", err)
	}
	if stored.RevokedAt == nil {
		t.Fatal("legacy token was not lazily marked revoked")
	}
	if _, err := s.VerifyOwnerAPIToken(ctx, afterPlain); err != nil {
		t.Fatalf("VerifyOwnerAPIToken(after) error = %v, want nil", err)
	}
}
