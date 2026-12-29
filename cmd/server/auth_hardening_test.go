package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/api"
	"github.com/haiquand/drey/internal/secret"
)

func TestLoadConfigTrustedProxies(t *testing.T) {
	t.Parallel()
	cfg, err := loadConfigArgs(nil, envMap(nil))
	if err != nil {
		t.Fatalf("loadConfigArgs(default) error = %v", err)
	}
	if len(cfg.trustedProxies) != 0 {
		t.Fatalf("default trustedProxies = %v, want empty (loopback-only)", cfg.trustedProxies)
	}

	cfg, err = loadConfigArgs(nil, envMap(map[string]string{
		"DREY_TRUSTED_PROXIES": "127.0.0.1, 10.0.0.0/8, ::1",
	}))
	if err != nil {
		t.Fatalf("loadConfigArgs(valid trusted proxies) error = %v", err)
	}
	if len(cfg.trustedProxies) != 3 {
		t.Fatalf("trustedProxies len = %d, want 3", len(cfg.trustedProxies))
	}

	for _, raw := range []string{"not-a-cidr", "10.0.0.0/99", "10.0.0.1,", ",10.0.0.1"} {
		_, err := loadConfigArgs(nil, envMap(map[string]string{"DREY_TRUSTED_PROXIES": raw}))
		if err == nil {
			t.Fatalf("loadConfigArgs(DREY_TRUSTED_PROXIES=%q) error = nil, want error", raw)
		}
		if !strings.Contains(err.Error(), api.EnvTrustedProxies) {
			t.Fatalf("error = %v, want %s named", err, api.EnvTrustedProxies)
		}
	}
}

func TestRunServerRejectsShortSetupToken(t *testing.T) {
	t.Parallel()
	const short = "short-token"
	root := t.TempDir()
	env := envMap(map[string]string{
		secret.EnvEncryptionKey: testMasterKeyHex(),
		"DREY_DATA_DIR":         filepath.Join(root, "data"),
		"DREY_DB_PATH":          filepath.Join(root, "drey.db"),
		"DREY_LISTEN_ADDR":      "127.0.0.1:0",
		"DREY_LOG_LEVEL":        "error",
		"DREY_SETUP_TOKEN":      short,
	})
	cfg, err := loadConfigArgs(nil, env)
	if err != nil {
		t.Fatalf("loadConfigArgs() error = %v", err)
	}
	err = runServer(context.Background(), cfg, appEnv{name: "drey-server", getenv: env})
	if err == nil {
		t.Fatal("runServer() error = nil, want short setup token rejection")
	}
	if !strings.Contains(err.Error(), "DREY_SETUP_TOKEN") || !strings.Contains(err.Error(), "16") {
		t.Fatalf("runServer() error = %v, want DREY_SETUP_TOKEN min length", err)
	}
	if strings.Contains(err.Error(), short) {
		t.Fatalf("runServer() error leaked setup token value: %v", err)
	}
}
