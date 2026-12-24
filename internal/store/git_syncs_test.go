package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestGitSyncCRUDDefaultsAndSecrets(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()

	minimal, err := s.CreateGitSync(ctx, CreateGitSyncParams{
		Name:    "public-sync",
		RepoURL: "https://example.com/drey.git",
	})
	if err != nil {
		t.Fatalf("CreateGitSync(minimal) error = %v", err)
	}
	if len(minimal.ID) != 32 {
		t.Fatalf("GitSync.ID length = %d, want 32", len(minimal.ID))
	}
	if minimal.Branch != "main" || len(minimal.ScanPaths) != 1 || minimal.ScanPaths[0] != "." {
		t.Fatalf("defaults branch=%q scanPaths=%v", minimal.Branch, minimal.ScanPaths)
	}
	if minimal.AuthType != GitSyncAuthNone || !minimal.Enabled || minimal.AutoApply || minimal.AutoApplyDeletes {
		t.Fatalf("defaults authType=%q enabled=%v auto=%v deletes=%v",
			minimal.AuthType, minimal.Enabled, minimal.AutoApply, minimal.AutoApplyDeletes)
	}
	if minimal.PollIntervalSec != 0 || minimal.LastStatus != GitSyncStatusIdle ||
		minimal.LastCommitSHA != "" || minimal.LastError != "" || len(minimal.LastPlan) != 0 ||
		minimal.LastSyncedAt != nil || minimal.HasAuthSecret || minimal.HasWebhookSecret {
		t.Fatalf("default state = %+v", minimal)
	}
	if minimal.CreatedAt.IsZero() || minimal.UpdatedAt.IsZero() {
		t.Fatal("timestamps must be set")
	}

	const authSecret = "ghp_super_secret_pat_value"
	const webhookSecret = "whsec_super_secret_webhook"
	disabled := false
	full, err := s.CreateGitSync(ctx, CreateGitSyncParams{
		Name:             "private-sync",
		RepoURL:          "https://github.com/example/private.git",
		Branch:           "release",
		ScanPaths:        []string{"shared/", "photos/"},
		AuthType:         GitSyncAuthToken,
		AuthSecret:       []byte(authSecret),
		WebhookSecret:    []byte(webhookSecret),
		PollIntervalSec:  300,
		AutoApply:        true,
		AutoApplyDeletes: true,
		Enabled:          &disabled,
	})
	if err != nil {
		t.Fatalf("CreateGitSync(full) error = %v", err)
	}
	if !full.HasAuthSecret || !full.HasWebhookSecret || full.Enabled ||
		full.AuthType != GitSyncAuthToken || full.PollIntervalSec != 300 ||
		!full.AutoApply || !full.AutoApplyDeletes {
		t.Fatalf("full = %+v", full)
	}
	if rendered := fmt.Sprintf("%+v", *full); strings.Contains(rendered, authSecret) || strings.Contains(rendered, webhookSecret) {
		t.Fatalf("GitSync rendering leaks a secret: %q", rendered)
	}
	encoded, err := json.Marshal(full)
	if err != nil {
		t.Fatalf("json.Marshal(GitSync) error = %v", err)
	}
	if strings.Contains(string(encoded), authSecret) || strings.Contains(string(encoded), webhookSecret) {
		t.Fatalf("GitSync JSON leaks a secret: %s", encoded)
	}
	var rawAuth, rawWebhook []byte
	if err := s.db.QueryRowContext(ctx,
		`SELECT auth_secret_sealed, webhook_secret_sealed FROM git_syncs WHERE id = ?`, full.ID).
		Scan(&rawAuth, &rawWebhook); err != nil {
		t.Fatalf("read raw git sync secrets error = %v", err)
	}
	if len(rawAuth) == 0 || strings.Contains(string(rawAuth), authSecret) {
		t.Fatalf("raw auth secret is empty or plaintext: %q", rawAuth)
	}
	if len(rawWebhook) == 0 || strings.Contains(string(rawWebhook), webhookSecret) {
		t.Fatalf("raw webhook secret is empty or plaintext: %q", rawWebhook)
	}
	gotAuth, err := s.DecryptGitSyncAuthSecret(ctx, full.ID)
	if err != nil || string(gotAuth) != authSecret {
		t.Fatalf("DecryptGitSyncAuthSecret() = %q, %v", gotAuth, err)
	}
	gotWebhook, err := s.DecryptGitSyncWebhookSecret(ctx, full.ID)
	if err != nil || string(gotWebhook) != webhookSecret {
		t.Fatalf("DecryptGitSyncWebhookSecret() = %q, %v", gotWebhook, err)
	}
	if _, err := s.DecryptGitSyncAuthSecret(ctx, minimal.ID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("DecryptGitSyncAuthSecret(no secret) error = %v, want ErrInvalid", err)
	}
	if _, err := s.DecryptGitSyncWebhookSecret(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DecryptGitSyncWebhookSecret(missing) error = %v, want ErrNotFound", err)
	}

	byID, err := s.GetGitSyncByID(ctx, " "+full.ID+" ")
	if err != nil || byID.ID != full.ID || !byID.HasAuthSecret {
		t.Fatalf("GetGitSyncByID() = %+v, %v", byID, err)
	}
	byName, err := s.GetGitSyncByName(ctx, " private-sync ")
	if err != nil || byName.ID != full.ID {
		t.Fatalf("GetGitSyncByName() = %+v, %v", byName, err)
	}
	list, err := s.ListGitSyncs(ctx)
	if err != nil || len(list) != 2 || list[0].Name != "private-sync" || list[1].Name != "public-sync" {
		t.Fatalf("ListGitSyncs() = %+v, %v", list, err)
	}
	pending, err := s.CountPendingGitSyncs(ctx)
	if err != nil || pending != 0 {
		t.Fatalf("CountPendingGitSyncs() = %d, %v, want 0", pending, err)
	}

	renamed := "private-sync-v2"
	branch := "main"
	paths := []string{"infra/"}
	authType := GitSyncAuthNone
	poll := 60
	autoApply := false
	autoApplyDeletes := false
	enabled := true
	sha := " abc123 "
	status := GitSyncStatusPendingApproval
	lastError := "  waiting for approval  "
	syncedAt := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	lastPlan := json.RawMessage(`{"deletes":1,"creates":2}`)
	updated, err := s.UpdateGitSync(ctx, full.ID, UpdateGitSyncParams{
		Name:             &renamed,
		RepoURL:          strPtr("https://example.com/renamed.git"),
		Branch:           &branch,
		ScanPaths:        &paths,
		AuthType:         &authType,
		AuthSecret:       []byte("rotated-pat"),
		WebhookSecret:    []byte("rotated-webhook"),
		PollIntervalSec:  &poll,
		AutoApply:        &autoApply,
		AutoApplyDeletes: &autoApplyDeletes,
		Enabled:          &enabled,
		LastCommitSHA:    &sha,
		LastStatus:       &status,
		LastError:        &lastError,
		LastPlan:         &lastPlan,
		LastSyncedAt:     &syncedAt,
	})
	if err != nil {
		t.Fatalf("UpdateGitSync() error = %v", err)
	}
	if updated.Name != renamed || updated.RepoURL != "https://example.com/renamed.git" ||
		updated.Branch != branch || len(updated.ScanPaths) != 1 || updated.ScanPaths[0] != "infra/" ||
		updated.AuthType != GitSyncAuthNone || updated.PollIntervalSec != 60 ||
		updated.AutoApply || updated.AutoApplyDeletes || !updated.Enabled ||
		updated.LastCommitSHA != "abc123" || updated.LastStatus != GitSyncStatusPendingApproval ||
		updated.LastError != "waiting for approval" || string(updated.LastPlan) != `{"creates":2,"deletes":1}` ||
		updated.LastSyncedAt == nil || !updated.LastSyncedAt.Equal(syncedAt) ||
		!updated.HasAuthSecret || !updated.HasWebhookSecret {
		t.Fatalf("updated = %+v", updated)
	}
	gotAuth, err = s.DecryptGitSyncAuthSecret(ctx, full.ID)
	if err != nil || string(gotAuth) != "rotated-pat" {
		t.Fatalf("DecryptGitSyncAuthSecret(rotated) = %q, %v", gotAuth, err)
	}
	gotWebhook, err = s.DecryptGitSyncWebhookSecret(ctx, full.ID)
	if err != nil || string(gotWebhook) != "rotated-webhook" {
		t.Fatalf("DecryptGitSyncWebhookSecret(rotated) = %q, %v", gotWebhook, err)
	}
	pending, err = s.CountPendingGitSyncs(ctx)
	if err != nil || pending != 1 {
		t.Fatalf("CountPendingGitSyncs() = %d, %v, want 1", pending, err)
	}

	// An update without secret fields preserves the existing sealed values.
	nameOnly := "private-sync-v3"
	preserved, err := s.UpdateGitSync(ctx, full.ID, UpdateGitSyncParams{Name: &nameOnly})
	if err != nil {
		t.Fatalf("UpdateGitSync(name only) error = %v", err)
	}
	if !preserved.HasAuthSecret || !preserved.HasWebhookSecret {
		t.Fatalf("secrets were lost on partial update: %+v", preserved)
	}
	if got, err := s.DecryptGitSyncAuthSecret(ctx, full.ID); err != nil || string(got) != "rotated-pat" {
		t.Fatalf("auth secret after partial update = %q, %v", got, err)
	}

	cleared, err := s.UpdateGitSync(ctx, full.ID, UpdateGitSyncParams{
		AuthSecret:    []byte{},
		WebhookSecret: []byte{},
	})
	if err != nil {
		t.Fatalf("UpdateGitSync(clear secrets) error = %v", err)
	}
	if cleared.HasAuthSecret || cleared.HasWebhookSecret {
		t.Fatalf("secrets not cleared: %+v", cleared)
	}
	if _, err := s.DecryptGitSyncAuthSecret(ctx, full.ID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("DecryptGitSyncAuthSecret(cleared) error = %v, want ErrInvalid", err)
	}

	if _, err := s.UpdateGitSync(ctx, "missing", UpdateGitSyncParams{Name: &nameOnly}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateGitSync(missing) error = %v, want ErrNotFound", err)
	}
	if err := s.DeleteGitSync(ctx, full.ID); err != nil {
		t.Fatalf("DeleteGitSync() error = %v", err)
	}
	if err := s.DeleteGitSync(ctx, full.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteGitSync(deleted) error = %v, want ErrNotFound", err)
	}
}

func TestGitSyncValidationAndNoSecretKey(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	valid := CreateGitSyncParams{Name: "valid", RepoURL: "/srv/git/repo"}
	if _, err := s.CreateGitSync(ctx, valid); err != nil {
		t.Fatalf("CreateGitSync(valid) error = %v", err)
	}
	tests := map[string]struct {
		mutate func(*CreateGitSyncParams)
		want   error
	}{
		"empty name":      {func(p *CreateGitSyncParams) { p.Name = " " }, ErrInvalid},
		"empty repo":      {func(p *CreateGitSyncParams) { p.RepoURL = "" }, ErrInvalid},
		"duplicate name":  {func(p *CreateGitSyncParams) {}, ErrConflict},
		"bad auth":        {func(p *CreateGitSyncParams) { p.Name = "a"; p.AuthType = "ssh" }, ErrInvalid},
		"short poll":      {func(p *CreateGitSyncParams) { p.Name = "b"; p.PollIntervalSec = 30 }, ErrInvalid},
		"negative poll":   {func(p *CreateGitSyncParams) { p.Name = "c"; p.PollIntervalSec = -1 }, ErrInvalid},
		"blank scan path": {func(p *CreateGitSyncParams) { p.Name = "d"; p.ScanPaths = []string{" "} }, ErrInvalid},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			params := valid
			tc.mutate(&params)
			if _, err := s.CreateGitSync(ctx, params); !errors.Is(err, tc.want) {
				t.Fatalf("CreateGitSync() error = %v, want %v", err, tc.want)
			}
		})
	}
	created, err := s.GetGitSyncByName(ctx, "valid")
	if err != nil {
		t.Fatalf("GetGitSyncByName(valid) error = %v", err)
	}
	taken := "valid"
	if _, err := s.UpdateGitSync(ctx, created.ID, UpdateGitSyncParams{Name: &taken}); err != nil {
		t.Fatalf("UpdateGitSync(same name) error = %v", err)
	}
	// A second row with a different name lets us test a true duplicate update.
	other, err := s.CreateGitSync(ctx, CreateGitSyncParams{Name: "other", RepoURL: "/srv/git/other"})
	if err != nil {
		t.Fatalf("CreateGitSync(other) error = %v", err)
	}
	if _, err := s.UpdateGitSync(ctx, other.ID, UpdateGitSyncParams{Name: &taken}); !errors.Is(err, ErrConflict) {
		t.Fatalf("UpdateGitSync(duplicate name) error = %v, want ErrConflict", err)
	}
	blank := " "
	if _, err := s.UpdateGitSync(ctx, created.ID, UpdateGitSyncParams{Branch: &blank}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpdateGitSync(blank branch) error = %v, want ErrInvalid", err)
	}
	badAuth := GitSyncAuthType("ssh")
	if _, err := s.UpdateGitSync(ctx, created.ID, UpdateGitSyncParams{AuthType: &badAuth}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpdateGitSync(bad auth) error = %v, want ErrInvalid", err)
	}
	badPoll := 30
	if _, err := s.UpdateGitSync(ctx, created.ID, UpdateGitSyncParams{PollIntervalSec: &badPoll}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpdateGitSync(short poll) error = %v, want ErrInvalid", err)
	}
	badPlan := json.RawMessage(`{`)
	if _, err := s.UpdateGitSync(ctx, created.ID, UpdateGitSyncParams{LastPlan: &badPlan}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpdateGitSync(bad plan) error = %v, want ErrInvalid", err)
	}

	noKey, err := Open(ctx, testDBPath(t))
	if err != nil {
		t.Fatalf("Open(no key) error = %v", err)
	}
	defer noKey.Close()
	if _, err := noKey.CreateGitSync(ctx, CreateGitSyncParams{
		Name: "no-key", RepoURL: "/srv/git/no-key", AuthSecret: []byte("pat"),
	}); !errors.Is(err, ErrNoSecretKey) {
		t.Fatalf("CreateGitSync(secret no key) error = %v, want ErrNoSecretKey", err)
	}
	sync, err := noKey.CreateGitSync(ctx, CreateGitSyncParams{Name: "no-key", RepoURL: "/srv/git/no-key"})
	if err != nil {
		t.Fatalf("CreateGitSync(no secret no key) error = %v", err)
	}
	if _, err := noKey.UpdateGitSync(ctx, sync.ID, UpdateGitSyncParams{AuthSecret: []byte("pat")}); !errors.Is(err, ErrNoSecretKey) {
		t.Fatalf("UpdateGitSync(secret no key) error = %v, want ErrNoSecretKey", err)
	}
}

func strPtr(value string) *string { return &value }
