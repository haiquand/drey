package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestOwnerAccountCRUD(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()

	if initialized, err := s.IsOwnerInitialized(ctx); err != nil || initialized {
		t.Fatalf("IsOwnerInitialized() = %v, %v, want false, nil", initialized, err)
	}
	if _, err := s.GetOwnerAccount(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetOwnerAccount() error = %v, want ErrNotFound", err)
	}
	account, err := s.CreateOwnerAccount(ctx, CreateOwnerAccountParams{
		Username: "owner", PasswordHash: "$2a$10$hash",
	})
	if err != nil {
		t.Fatalf("CreateOwnerAccount() error = %v", err)
	}
	if account.ID != 1 || account.Username != "owner" || account.PasswordHash != "$2a$10$hash" {
		t.Fatalf("account = %+v", account)
	}
	if _, err := s.CreateOwnerAccount(ctx, CreateOwnerAccountParams{Username: "other", PasswordHash: "x"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("second CreateOwnerAccount() error = %v, want ErrConflict", err)
	}
	newName := "renamed"
	newHash := "$2a$10$new"
	updated, err := s.UpdateOwnerAccount(ctx, UpdateOwnerAccountParams{Username: &newName, PasswordHash: &newHash})
	if err != nil || updated.Username != "renamed" || updated.PasswordHash != newHash {
		t.Fatalf("UpdateOwnerAccount() = %+v, %v", updated, err)
	}
	if err := s.DeleteOwnerAccount(ctx); err != nil {
		t.Fatalf("DeleteOwnerAccount() error = %v", err)
	}
	if _, err := s.GetOwnerAccount(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetOwnerAccount() after delete error = %v, want ErrNotFound", err)
	}
}

func TestOwnerSessionCRUDAndExpiry(t *testing.T) {
	t.Parallel()
	frozen := time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)
	s := openTestStore(t, WithClock(func() time.Time { return frozen }))
	ctx := context.Background()
	hash := strings.Repeat("a", 64)
	session, err := s.CreateOwnerSession(ctx, CreateOwnerSessionParams{
		TokenHash: hash, ExpiresAt: frozen.Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("CreateOwnerSession() error = %v", err)
	}
	if session.ID == "" || session.TokenHash != hash {
		t.Fatalf("session = %+v", session)
	}
	verified, err := s.VerifyOwnerSession(ctx, hash, frozen.Add(30*time.Minute))
	if err != nil || verified.ID != session.ID {
		t.Fatalf("VerifyOwnerSession() = %+v, %v", verified, err)
	}
	if _, err := s.VerifyOwnerSession(ctx, strings.Repeat("b", 64), frozen); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("VerifyOwnerSession(unknown) error = %v, want ErrSessionInvalid", err)
	}
	if _, err := s.VerifyOwnerSession(ctx, hash, frozen.Add(2*time.Hour)); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("VerifyOwnerSession(expired) error = %v, want ErrSessionExpired", err)
	}
	if _, err := s.GetOwnerSession(ctx, session.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired session was not removed: %v", err)
	}
}

func TestAppSettingsAndBackupsPaused(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	if paused, err := s.GetBackupsPaused(ctx); err != nil || paused {
		t.Fatalf("default GetBackupsPaused() = %v, %v", paused, err)
	}
	if err := s.SetBackupsPaused(ctx, true); err != nil {
		t.Fatalf("SetBackupsPaused(true) error = %v", err)
	}
	setting, err := s.GetAppSetting(ctx, SettingBackupsPaused)
	if err != nil || setting.Value != "true" {
		t.Fatalf("GetAppSetting() = %+v, %v", setting, err)
	}
	if paused, err := s.GetBackupsPaused(ctx); err != nil || !paused {
		t.Fatalf("GetBackupsPaused() = %v, %v", paused, err)
	}
	if err := s.SetBackupsPaused(ctx, false); err != nil {
		t.Fatalf("SetBackupsPaused(false) error = %v", err)
	}
	if paused, err := s.GetBackupsPaused(ctx); err != nil || paused {
		t.Fatalf("GetBackupsPaused() = %v, %v", paused, err)
	}
}
