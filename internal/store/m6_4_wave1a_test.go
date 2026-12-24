package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestOwnerPreferencesAndSetupDefaults(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openTestStore(t)
	defaults := DefaultOwnerPreferences()
	if got, err := s.GetOwnerPreferences(ctx); err != nil || *got != defaults {
		t.Fatalf("GetOwnerPreferences(default) = %+v, %v", got, err)
	}
	if _, err := s.CreateOwnerAccount(ctx, CreateOwnerAccountParams{
		Username: "owner", PasswordHash: "hash",
		Preferences: &OwnerPreferences{Language: "zh", Theme: "dark", TimeDisplay: "absolute", TimeFormat: "12h", Timezone: "Asia/Shanghai"},
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetOwnerPreferences(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.Language != "zh" || got.Theme != "dark" || got.TimeDisplay != "absolute" || got.TimeFormat != "12h" || got.Timezone != "Asia/Shanghai" {
		t.Fatalf("preferences = %+v", got)
	}
	if _, err := s.SetOwnerPreferences(ctx, OwnerPreferences{Language: "en", Theme: "light", TimeDisplay: "relative", TimeFormat: "24h", Timezone: "UTC"}); err != nil {
		t.Fatal(err)
	}
	var raw string
	if err := s.db.QueryRowContext(ctx, `SELECT preferences_json FROM owner_account WHERE id = 1`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(raw, `"1"`) || !strings.Contains(raw, `"en"`) {
		t.Fatalf("preferences envelope = %s", raw)
	}
	if _, err := s.SetOwnerPreferences(ctx, OwnerPreferences{Language: "fr"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid language error = %v, want ErrInvalid", err)
	}
	if _, err := s.SetOwnerPreferences(ctx, OwnerPreferences{Timezone: "Mars/Base"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid timezone error = %v, want ErrInvalid", err)
	}
	if _, err := s.SetOwnerPreferences(ctx, OwnerPreferences{Timezone: "   "}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("blank nonempty timezone error = %v, want ErrInvalid", err)
	}
	// Unparseable stored JSON falls back to defaults.
	if _, err := s.db.ExecContext(ctx, `UPDATE owner_account SET preferences_json = '{broken' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetOwnerPreferences(ctx); err != nil || *got != defaults {
		t.Fatalf("unparseable preferences = %+v, %v", got, err)
	}
}

func TestControlSettingsDefaultsAndValidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openTestStore(t)
	if v, err := s.GetMaxConcurrentBackups(ctx); err != nil || v != 4 {
		t.Fatalf("default max concurrent = %d, %v", v, err)
	}
	if p, err := s.GetDefaultOverlapPolicy(ctx); err != nil || p != ScheduleOverlapSkip {
		t.Fatalf("default overlap = %q, %v", p, err)
	}
	if err := s.SetMaxConcurrentBackups(ctx, 8); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.GetMaxConcurrentBackups(ctx); v != 8 {
		t.Fatalf("max concurrent = %d, want 8", v)
	}
	if err := s.SetMaxConcurrentBackups(ctx, 17); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid max concurrent error = %v", err)
	}
	if err := s.SetDefaultOverlapPolicy(ctx, ScheduleOverlapQueue); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.GetDefaultOverlapPolicy(ctx); p != ScheduleOverlapQueue {
		t.Fatalf("overlap = %q, want queue", p)
	}
}

func TestNotificationWebhookSecretSemanticsAndState(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openTestStore(t)
	created, err := s.SetGlobalNotificationWebhook(ctx, SetGlobalNotificationWebhookParams{
		Enabled: true, URL: "https://hooks.example.com/a", Events: []string{"on_error"}, Secret: strPtr("secret-one"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !created.HasSecret || !created.Enabled || created.URL != "https://hooks.example.com/a" || len(created.Events) != 1 {
		t.Fatalf("created = %+v", created)
	}
	var raw string
	if err := s.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key = ?`, SettingGlobalNotificationWebhook).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, "secret-one") {
		t.Fatal("notification webhook secret stored in plaintext")
	}
	// nil preserves secret.
	preserved, err := s.SetGlobalNotificationWebhook(ctx, SetGlobalNotificationWebhookParams{
		Enabled: true, URL: "https://hooks.example.com/b", Events: []string{"on_error"},
	})
	if err != nil || !preserved.HasSecret {
		t.Fatalf("preserve secret = %+v, %v", preserved, err)
	}
	secret, err := s.DecryptGlobalNotificationWebhookSecret(ctx)
	if err != nil || string(secret) != "secret-one" {
		t.Fatalf("decrypt = %q, %v", secret, err)
	}
	// empty clears secret.
	cleared, err := s.SetGlobalNotificationWebhook(ctx, SetGlobalNotificationWebhookParams{
		Enabled: false, URL: "https://hooks.example.com/b", Events: []string{"on_error"}, Secret: strPtr(""),
	})
	if err != nil || cleared.HasSecret {
		t.Fatalf("clear secret = %+v, %v", cleared, err)
	}
	tested, err := s.RecordGlobalNotificationWebhookTest(ctx, time.Now().UTC(), true)
	if err != nil || tested.LastTestAt == nil || tested.LastTestOK == nil || !*tested.LastTestOK {
		t.Fatalf("record test = %+v, %v", tested, err)
	}
	delivered, err := s.RecordGlobalNotificationWebhookDelivery(ctx, time.Now().UTC())
	if err != nil || delivered.LastDeliveryAt == nil {
		t.Fatalf("record delivery = %+v, %v", delivered, err)
	}
}

func TestSopsAgeKeySealedAndCleared(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openTestStore(t)
	if configured, updated, err := s.GetSopsAgeKey(ctx); err != nil || configured || updated != nil {
		t.Fatalf("initial sops key state = %v %v %v", configured, updated, err)
	}
	const keyValue = "AGE-SECRET-KEY-1-TESTKEYVALUE"
	updated, err := s.SetSopsAgeKey(ctx, []byte(keyValue))
	if err != nil || updated.IsZero() {
		t.Fatalf("SetSopsAgeKey() = %v, %v", updated, err)
	}
	configured, storedUpdated, err := s.GetSopsAgeKey(ctx)
	if err != nil || !configured || storedUpdated == nil {
		t.Fatalf("GetSopsAgeKey() = %v, %v, %v", configured, storedUpdated, err)
	}
	decrypted, err := s.DecryptSopsAgeKey(ctx)
	if err != nil || string(decrypted) != keyValue {
		t.Fatalf("DecryptSopsAgeKey() = %q, %v", decrypted, err)
	}
	var raw string
	if err := s.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key = ?`, SettingSopsAgeKey).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, keyValue) {
		t.Fatal("sops age key stored in plaintext")
	}
	if err := s.DeleteSopsAgeKey(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSopsAgeKey(ctx); err != nil {
		t.Fatalf("idempotent delete error = %v", err)
	}
	if configured, _, _ := s.GetSopsAgeKey(ctx); configured {
		t.Fatal("sops key still configured after delete")
	}
}

func TestDeleteGitSyncCascadeProtectsExternalReferencesAndDeletesOwned(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openTestStore(t)
	syncCfg, err := s.CreateGitSync(ctx, CreateGitSyncParams{Name: "prod", RepoURL: "https://example.com/repo.git"})
	if err != nil {
		t.Fatal(err)
	}
	own := "git:prod"
	ownedRepo, err := s.CreateRepository(ctx, CreateRepositoryParams{
		Name: "owned-repo", Type: RepoTypeLocal, Location: "/srv/owned", Origin: RepoOriginInit,
		Password: []byte("pw"), ManagedBy: own,
	})
	if err != nil {
		t.Fatal(err)
	}
	ownedSource, err := s.CreateSource(ctx, CreateSourceParams{
		Name: "owned-source", Paths: []string{"/data"}, ManagedBy: own,
	})
	if err != nil {
		t.Fatal(err)
	}
	ownedBackup, err := s.CreateBackup(ctx, CreateBackupParams{
		Name: "owned-backup", RepoID: ownedRepo.ID, SourceID: ownedSource.ID, Sources: []string{"/data"}, ManagedBy: own,
	})
	if err != nil {
		t.Fatal(err)
	}
	ownedHook, err := s.CreateHook(ctx, CreateHookParams{
		Name: "owned-hook", Type: HookTypeHTTP, Config: map[string]any{"url": "https://example.com/hook"}, Enabled: true, ManagedBy: own,
	})
	if err != nil {
		t.Fatal(err)
	}
	ownedJob, err := s.CreateJob(ctx, CreateJobParams{
		Name: "owned-job", Mode: JobModeGraph, Definition: map[string]any{"steps": []any{map[string]any{"id": "p", "action": "plan"}}}, ManagedBy: own,
	})
	if err != nil {
		t.Fatal(err)
	}
	// External UI backup referencing owned repo blocks deletion.
	extRepo, err := s.CreateRepository(ctx, CreateRepositoryParams{
		Name: "ui-repo", Type: RepoTypeLocal, Location: "/srv/ui", Origin: RepoOriginInit, Password: []byte("pw"),
	})
	if err != nil {
		t.Fatal(err)
	}
	extBackup, err := s.CreateBackup(ctx, CreateBackupParams{
		Name: "ui-backup-refs-owned", RepoID: ownedRepo.ID, Sources: []string{"/data"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteGitSync(ctx, syncCfg.ID); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), extBackup.Name) {
		t.Fatalf("DeleteGitSync with external backup error = %v, want conflict naming backup", err)
	}
	if _, err := s.GetGitSyncByID(ctx, syncCfg.ID); err != nil {
		t.Fatal("sync deleted despite blocked reference")
	}
	if err := s.DeleteBackup(ctx, extBackup.ID); err != nil {
		t.Fatal(err)
	}
	// External UI job referencing owned hook blocks too.
	extJob, err := s.CreateJob(ctx, CreateJobParams{
		Name: "ui-job-refs-owned", Mode: JobModeGraph,
		Definition: map[string]any{"steps": []any{map[string]any{"id": "b", "action": "backup", "params": map[string]any{"backup_id": ownedBackup.ID}}}},
		Hooks:      map[string]any{"on_success": []any{ownedHook.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	refs, err := s.GitSyncDeleteReferences(ctx, syncCfg.ID)
	if err != nil || len(refs) == 0 {
		t.Fatalf("GitSyncDeleteReferences() = %v, %v", refs, err)
	}
	if err := s.DeleteGitSync(ctx, syncCfg.ID); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), extJob.Name) {
		t.Fatalf("DeleteGitSync with external job error = %v, want conflict naming job", err)
	}
	if err := s.DeleteJob(ctx, extJob.ID); err != nil {
		t.Fatal(err)
	}
	// Now cascade succeeds and removes only owned rows.
	if err := s.DeleteGitSync(ctx, syncCfg.ID); err != nil {
		t.Fatalf("DeleteGitSync cascade error = %v", err)
	}
	if _, err := s.GetGitSyncByID(ctx, syncCfg.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("sync after delete error = %v", err)
	}
	for name, check := range map[string]func() error{
		"owned repo":   func() error { _, err := s.GetRepository(ctx, ownedRepo.ID); return err },
		"owned source": func() error { _, err := s.GetSource(ctx, ownedSource.ID); return err },
		"owned backup": func() error { _, err := s.GetBackup(ctx, ownedBackup.ID); return err },
		"owned hook":   func() error { _, err := s.GetHook(ctx, ownedHook.ID); return err },
		"owned job":    func() error { _, err := s.GetJob(ctx, ownedJob.ID); return err },
	} {
		if err := check(); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s after cascade error = %v, want ErrNotFound", name, err)
		}
	}
	if _, err := s.GetRepository(ctx, extRepo.ID); err != nil {
		t.Fatalf("external UI repository was deleted: %v", err)
	}
}
