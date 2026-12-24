package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	secretpkg "github.com/haiquand/drey/internal/secret"
)

func TestHookCRUDAndSecretLifecycle(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	const plaintext = "hook-signing-secret-value"

	hook := createTestHook(t, s, "notify-prod", []byte(plaintext))
	if !hook.HasSecret {
		t.Fatal("HasSecret = false, want true")
	}
	if !hook.Enabled {
		t.Fatal("Enabled = false, want true")
	}
	if rendered := fmt.Sprintf("%+v", *hook); strings.Contains(rendered, plaintext) {
		t.Fatalf("Hook rendering leaks the secret: %q", rendered)
	}
	encoded, err := json.Marshal(hook)
	if err != nil {
		t.Fatalf("json.Marshal(Hook) error = %v", err)
	}
	if strings.Contains(string(encoded), plaintext) {
		t.Fatalf("Hook JSON leaks the secret: %s", encoded)
	}
	var raw []byte
	if err := s.db.QueryRowContext(ctx,
		`SELECT secret_ciphertext FROM hooks WHERE id = ?`, hook.ID).Scan(&raw); err != nil {
		t.Fatalf("read raw hook secret error = %v", err)
	}
	if len(raw) == 0 || strings.Contains(string(raw), plaintext) {
		t.Fatalf("raw hook secret is empty or contains plaintext: %q", raw)
	}
	decrypted, err := s.DecryptHookSecret(ctx, hook.ID)
	if err != nil {
		t.Fatalf("DecryptHookSecret() error = %v", err)
	}
	if string(decrypted) != plaintext {
		t.Fatalf("DecryptHookSecret() = %q, want %q", decrypted, plaintext)
	}

	noSecret := createTestHook(t, s, "notify-no-secret", nil)
	if noSecret.HasSecret {
		t.Fatal("HasSecret = true for a hook without a secret")
	}
	if _, err := s.DecryptHookSecret(ctx, noSecret.ID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("DecryptHookSecret(no secret) error = %v, want ErrInvalid", err)
	}

	list, err := s.ListHooks(ctx)
	if err != nil || len(list) != 2 || list[0].Name != "notify-no-secret" || list[1].Name != "notify-prod" {
		t.Fatalf("ListHooks() = %+v, %v", list, err)
	}
	byName, err := s.GetHookByName(ctx, " notify-prod ")
	if err != nil || byName.ID != hook.ID || !byName.HasSecret {
		t.Fatalf("GetHookByName() = %+v, %v", byName, err)
	}

	renamed := "notify-prod-v2"
	newConfig := map[string]any{"url": "https://hooks.example/v2", "timeout": float64(5)}
	enabled := false
	newSecret := []byte("rotated-hook-secret")
	updated, err := s.UpdateHook(ctx, hook.ID, UpdateHookParams{
		Name:    &renamed,
		Config:  &newConfig,
		Secret:  newSecret,
		Enabled: &enabled,
	})
	if err != nil {
		t.Fatalf("UpdateHook() error = %v", err)
	}
	if updated.Name != renamed || updated.Enabled || !updated.HasSecret ||
		updated.Config["url"] != "https://hooks.example/v2" {
		t.Fatalf("updated hook = %+v", updated)
	}
	decrypted, err = s.DecryptHookSecret(ctx, hook.ID)
	if err != nil || string(decrypted) != string(newSecret) {
		t.Fatalf("DecryptHookSecret(rotated) = %q, %v", decrypted, err)
	}

	cleared, err := s.UpdateHook(ctx, hook.ID, UpdateHookParams{Secret: []byte{}})
	if err != nil {
		t.Fatalf("UpdateHook(clear secret) error = %v", err)
	}
	if cleared.HasSecret {
		t.Fatal("HasSecret = true after clearing the secret")
	}
	if _, err := s.DecryptHookSecret(ctx, hook.ID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("DecryptHookSecret(cleared) error = %v, want ErrInvalid", err)
	}

	if _, err := s.CreateHook(ctx, CreateHookParams{
		Name: renamed, Type: HookTypeHTTP,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateHook(duplicate) error = %v, want ErrConflict", err)
	}
	if _, err := s.CreateHook(ctx, CreateHookParams{
		Name: "bad-type", Type: "websocket",
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateHook(bad type) error = %v, want ErrInvalid", err)
	}
	if _, err := s.CreateHook(ctx, CreateHookParams{
		Name: "bad-config", Type: HookTypeHTTP, Config: map[string]any{"": "x"},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateHook(empty config key) error = %v, want ErrInvalid", err)
	}

	if err := s.DeleteHook(ctx, hook.ID); err != nil {
		t.Fatalf("DeleteHook() error = %v", err)
	}
	if _, err := s.GetHook(ctx, hook.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetHook(deleted) error = %v, want ErrNotFound", err)
	}
	if err := s.DeleteHook(ctx, hook.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteHook(deleted) error = %v, want ErrNotFound", err)
	}
}

func TestHookSecretIsBoundToRowAndTamperResistant(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	first := createTestHook(t, s, "first", []byte("first-secret"))
	second := createTestHook(t, s, "second", []byte("second-secret"))

	var firstCiphertext []byte
	if err := s.db.QueryRowContext(ctx,
		`SELECT secret_ciphertext FROM hooks WHERE id = ?`, first.ID).Scan(&firstCiphertext); err != nil {
		t.Fatalf("read first ciphertext error = %v", err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE hooks SET secret_ciphertext = ? WHERE id = ?`,
		firstCiphertext, second.ID); err != nil {
		t.Fatalf("transplant ciphertext error = %v", err)
	}
	if _, err := s.DecryptHookSecret(ctx, second.ID); !errors.Is(err, secretpkg.ErrDecrypt) {
		t.Fatalf("DecryptHookSecret(transplanted) error = %v, want secret.ErrDecrypt", err)
	}
	plaintext, err := s.DecryptHookSecret(ctx, first.ID)
	if err != nil || string(plaintext) != "first-secret" {
		t.Fatalf("DecryptHookSecret(original) = %q, %v", plaintext, err)
	}

	tampered := append([]byte(nil), firstCiphertext...)
	tampered[len(tampered)-1] ^= 0x01
	if _, err := s.db.ExecContext(ctx, `UPDATE hooks SET secret_ciphertext = ? WHERE id = ?`,
		tampered, first.ID); err != nil {
		t.Fatalf("tamper ciphertext error = %v", err)
	}
	if _, err := s.DecryptHookSecret(ctx, first.ID); !errors.Is(err, secretpkg.ErrDecrypt) {
		t.Fatalf("DecryptHookSecret(tampered) error = %v, want secret.ErrDecrypt", err)
	}
}

func TestHookRequiresSecretKeyOnlyWhenSealing(t *testing.T) {
	t.Parallel()
	s, err := Open(context.Background(), testDBPath(t))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer s.Close()
	ctx := context.Background()

	if _, err := s.CreateHook(ctx, CreateHookParams{
		Name: "with-secret", Type: HookTypeHTTP, Secret: []byte("secret"),
	}); !errors.Is(err, ErrNoSecretKey) {
		t.Fatalf("CreateHook(secret) without key error = %v, want ErrNoSecretKey", err)
	}
	hook, err := s.CreateHook(ctx, CreateHookParams{Name: "without-secret", Type: HookTypeHTTP})
	if err != nil {
		t.Fatalf("CreateHook(no secret) without key error = %v", err)
	}
	if hook.HasSecret {
		t.Fatal("HasSecret = true for a hook without a secret")
	}
	if _, err := s.UpdateHook(ctx, hook.ID, UpdateHookParams{Secret: []byte("secret")}); !errors.Is(err, ErrNoSecretKey) {
		t.Fatalf("UpdateHook(secret) without key error = %v, want ErrNoSecretKey", err)
	}
}
