package store

import (
	"context"
	"errors"
	"testing"
)

func TestDeleteHookPrunesGlobalNotificationTargets(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	removed := createTestHook(t, s, "notify-removed", nil)
	kept := createTestHook(t, s, "notify-kept", nil)
	other := createTestHook(t, s, "notify-other", nil)

	if _, err := s.SetGlobalNotificationHooks(ctx, GlobalNotificationHooks{
		OnWarning: []string{removed.ID, kept.ID},
		OnError:   []string{other.ID, removed.ID},
	}); err != nil {
		t.Fatalf("SetGlobalNotificationHooks() error = %v", err)
	}

	if err := s.DeleteHook(ctx, removed.ID); err != nil {
		t.Fatalf("DeleteHook() error = %v", err)
	}
	if _, err := s.GetHook(ctx, removed.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetHook(deleted) error = %v, want ErrNotFound", err)
	}
	cfg, err := s.GetGlobalNotificationHooks(ctx)
	if err != nil {
		t.Fatalf("GetGlobalNotificationHooks() error = %v", err)
	}
	if len(cfg.OnWarning) != 1 || cfg.OnWarning[0] != kept.ID {
		t.Fatalf("on_warning = %v, want [%s]", cfg.OnWarning, kept.ID)
	}
	if len(cfg.OnError) != 1 || cfg.OnError[0] != other.ID {
		t.Fatalf("on_error = %v, want [%s]", cfg.OnError, other.ID)
	}

	// Missing hooks still return ErrNotFound and leave settings untouched.
	if err := s.DeleteHook(ctx, removed.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteHook(missing) error = %v, want ErrNotFound", err)
	}
	after, err := s.GetGlobalNotificationHooks(ctx)
	if err != nil {
		t.Fatalf("GetGlobalNotificationHooks() after missing delete error = %v", err)
	}
	if len(after.OnWarning) != 1 || after.OnWarning[0] != kept.ID ||
		len(after.OnError) != 1 || after.OnError[0] != other.ID {
		t.Fatalf("settings changed by missing delete: %+v", after)
	}
}

func TestDeleteHookFailsClosedOnCorruptNotificationSettings(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	hook := createTestHook(t, s, "notify-corrupt", nil)
	const corrupt = "{not valid json"
	if _, err := s.SetAppSetting(ctx, SettingGlobalNotificationHooks, corrupt); err != nil {
		t.Fatalf("SetAppSetting() error = %v", err)
	}

	if err := s.DeleteHook(ctx, hook.ID); err == nil {
		t.Fatal("DeleteHook(corrupt settings) error = nil, want error")
	}
	if _, err := s.GetHook(ctx, hook.ID); err != nil {
		t.Fatalf("hook was deleted despite corrupt settings: %v", err)
	}
	setting, err := s.GetAppSetting(ctx, SettingGlobalNotificationHooks)
	if err != nil {
		t.Fatalf("GetAppSetting() error = %v", err)
	}
	if setting.Value != corrupt {
		t.Fatalf("setting value = %q, want unchanged %q", setting.Value, corrupt)
	}
}
