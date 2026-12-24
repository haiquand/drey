package store

import (
	"context"
	"errors"
	"testing"
)

func TestBackupAndHookManagedByCRUD(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repo := createTestRepo(t, s, "managed-repo")

	backup, err := s.CreateBackup(ctx, CreateBackupParams{Name: "ui-backup", RepoID: repo.ID})
	if err != nil {
		t.Fatalf("CreateBackup(default) error = %v", err)
	}
	if backup.ManagedBy != DefaultManagedBy {
		t.Fatalf("default backup managed_by = %q, want %q", backup.ManagedBy, DefaultManagedBy)
	}
	gitManaged, err := s.CreateBackup(ctx, CreateBackupParams{
		Name: "git-backup", RepoID: repo.ID, ManagedBy: " git:prod ",
	})
	if err != nil {
		t.Fatalf("CreateBackup(git managed) error = %v", err)
	}
	if gitManaged.ManagedBy != "git:prod" {
		t.Fatalf("git backup managed_by = %q, want git:prod", gitManaged.ManagedBy)
	}
	newOwner := "ui"
	updated, err := s.UpdateBackup(ctx, gitManaged.ID, UpdateBackupParams{ManagedBy: &newOwner})
	if err != nil || updated.ManagedBy != "ui" {
		t.Fatalf("UpdateBackup(managed_by) = %+v, %v", updated, err)
	}
	blank := " "
	if _, err := s.UpdateBackup(ctx, backup.ID, UpdateBackupParams{ManagedBy: &blank}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpdateBackup(blank managed_by) error = %v, want ErrInvalid", err)
	}

	hook := createTestHook(t, s, "ui-hook", nil)
	if hook.ManagedBy != DefaultManagedBy {
		t.Fatalf("default hook managed_by = %q, want %q", hook.ManagedBy, DefaultManagedBy)
	}
	gitHook, err := s.CreateHook(ctx, CreateHookParams{
		Name: "git-hook", Type: HookTypeHTTP, ManagedBy: "git:prod", Enabled: true,
	})
	if err != nil {
		t.Fatalf("CreateHook(git managed) error = %v", err)
	}
	if gitHook.ManagedBy != "git:prod" {
		t.Fatalf("git hook managed_by = %q, want git:prod", gitHook.ManagedBy)
	}
	updatedHook, err := s.UpdateHook(ctx, gitHook.ID, UpdateHookParams{ManagedBy: &newOwner})
	if err != nil || updatedHook.ManagedBy != "ui" {
		t.Fatalf("UpdateHook(managed_by) = %+v, %v", updatedHook, err)
	}
	if _, err := s.UpdateHook(ctx, hook.ID, UpdateHookParams{ManagedBy: &blank}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpdateHook(blank managed_by) error = %v, want ErrInvalid", err)
	}
}
