package sops

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/gitops/sops/sopstest"
)

func TestDecryptDebugLogsAreSanitized(t *testing.T) {
	const (
		restPass   = "sops-restic-secret-password-214"
		agentToken = "drey_ag_sops_debug_secret_214"
		ephemeral  = "drey_ep_sops_debug_secret_214"
		repoToken  = "drey_rp_sops_debug_secret_214"
		gitPAT     = "ghp_1234567890abcdefghijklmnopsops"
		plainVal   = "decrypted-sentinel-value-214"
	)
	kp := sopstest.GenerateKeyPair(t)
	wrongKP := sopstest.GenerateKeyPair(t)

	encrypted := sopstest.EncryptYAML(t, []byte("repositories:\n  password: \""+plainVal+"\"\n  token: \""+repoToken+"\"\n"), kp.Recipient)
	filePath := filepath.Join(t.TempDir(), "secrets-"+gitPAT+".yaml")

	t.Setenv("RESTIC_PASSWORD", restPass)
	t.Setenv("DREY_AGENT_TOKEN", agentToken)

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	opts := Options{
		Env: []string{
			"SOPS_AGE_KEY=" + kp.PrivateKey,
			"RESTIC_PASSWORD=" + restPass,
			"DREY_AGENT_TOKEN=" + agentToken,
			"UNUSED_SECRET=" + gitPAT + ephemeral + repoToken,
		},
		Logger: logger,
	}
	if _, err := DecryptBytesWithOptions(context.Background(), filePath, encrypted, opts); err != nil {
		t.Fatalf("DecryptBytesWithOptions() error = %v", err)
	}

	all := logs.String()
	for _, secret := range []string{kp.PrivateKey, restPass, agentToken, ephemeral, repoToken, gitPAT, plainVal, "ENC[AES256_GCM"} {
		if strings.Contains(all, secret) {
			t.Fatalf("sops DEBUG logs leaked %q:\n%s", secret, all)
		}
	}

	var sawDecrypt bool
	for _, line := range strings.Split(strings.TrimSpace(all), "\n") {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("invalid JSON log line %q: %v", line, err)
		}
		if entry["msg"] == "sops.decrypt" {
			sawDecrypt = true
			if _, ok := entry["file"].(string); !ok {
				t.Fatalf("sops.decrypt missing file field: %v", entry)
			}
			if _, ok := entry["duration_ms"]; !ok {
				t.Fatalf("sops.decrypt missing duration_ms: %v", entry)
			}
			if okVal, ok := entry["ok"].(bool); !ok || !okVal {
				t.Fatalf("sops.decrypt ok = %v, want true", entry["ok"])
			}
		}
	}
	if !sawDecrypt {
		t.Fatalf("sops DEBUG logs missing sops.decrypt event:\n%s", all)
	}

	// Failing decryption must not leak plaintext, ciphertext, or age private keys.
	logs.Reset()
	failOpts := Options{
		Env:    []string{"SOPS_AGE_KEY=" + wrongKP.PrivateKey},
		Logger: slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	}
	if _, err := DecryptBytesWithOptions(context.Background(), filePath, encrypted, failOpts); err == nil {
		t.Fatal("failing decrypt error = nil, want error")
	}
	failLogs := logs.String()
	for _, secret := range []string{kp.PrivateKey, wrongKP.PrivateKey, plainVal, repoToken, gitPAT, "ENC[AES256_GCM"} {
		if strings.Contains(failLogs, secret) {
			t.Fatalf("failing sops logs leaked %q:\n%s", secret, failLogs)
		}
	}
	var sawFail bool
	for _, line := range strings.Split(strings.TrimSpace(failLogs), "\n") {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatal(err)
		}
		if entry["msg"] == "sops.decrypt" {
			if okVal, ok := entry["ok"].(bool); ok && !okVal {
				sawFail = true
			}
		}
	}
	if !sawFail {
		t.Fatalf("failing sops.decrypt log missing ok=false:\n%s", failLogs)
	}

	// INFO logger must not emit DEBUG tracing; nil logger must be silent.
	logs.Reset()
	infoOpts := opts
	infoOpts.Logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if _, err := DecryptBytesWithOptions(context.Background(), filePath, encrypted, infoOpts); err != nil {
		t.Fatalf("DecryptBytesWithOptions(INFO) error = %v", err)
	}
	if strings.Contains(logs.String(), "sops.decrypt") {
		t.Fatalf("INFO logger emitted sops.decrypt trace:\n%s", logs.String())
	}
	nilOpts := opts
	nilOpts.Logger = nil
	if _, err := DecryptBytesWithOptions(context.Background(), filePath, encrypted, nilOpts); err != nil {
		t.Fatalf("DecryptBytesWithOptions(nil logger) error = %v", err)
	}
}
