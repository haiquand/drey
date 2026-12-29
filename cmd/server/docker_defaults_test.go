package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/secret"
)

func TestLoadConfigDefaultSourceDir(t *testing.T) {
	t.Parallel()
	cfg, err := loadConfigArgs(nil, envMap(nil))
	if err != nil {
		t.Fatalf("loadConfigArgs(default) error = %v", err)
	}
	if cfg.defaultSourceDir != "/" {
		t.Fatalf("defaultSourceDir = %q, want /", cfg.defaultSourceDir)
	}

	for raw, want := range map[string]string{
		"":             "/",
		"   ":          "/",
		"/":            "/",
		"/sources":     "/sources",
		"/sources/":    "/sources",
		" /data/src/ ": "/data/src",
	} {
		cfg, err = loadConfigArgs(nil, envMap(map[string]string{"DREY_DEFAULT_SOURCE_DIR": raw}))
		if err != nil {
			t.Fatalf("loadConfigArgs(%q) error = %v", raw, err)
		}
		if cfg.defaultSourceDir != want {
			t.Fatalf("loadConfigArgs(%q) defaultSourceDir = %q, want %q", raw, cfg.defaultSourceDir, want)
		}
	}

	for _, invalid := range []string{"sources", "./sources", "/sources/../etc", "/sources\x00dir", "/sources\ndir"} {
		if _, err := loadConfigArgs(nil, envMap(map[string]string{"DREY_DEFAULT_SOURCE_DIR": invalid})); err == nil {
			t.Fatalf("loadConfigArgs(%q) accepted invalid DREY_DEFAULT_SOURCE_DIR", invalid)
		}
	}
}

func TestLoadConfigRestoreOwner(t *testing.T) {
	t.Parallel()
	cfg, err := loadConfigArgs(nil, envMap(nil))
	if err != nil {
		t.Fatalf("loadConfigArgs(default) error = %v", err)
	}
	if cfg.restoreUID != nil || cfg.restoreGID != nil {
		t.Fatalf("restore owner defaults = %v/%v, want nil/nil", cfg.restoreUID, cfg.restoreGID)
	}

	cfg, err = loadConfigArgs(nil, envMap(map[string]string{
		"DREY_RESTORE_UID": "1000",
		"DREY_RESTORE_GID": " 1001 ",
	}))
	if err != nil {
		t.Fatalf("loadConfigArgs(valid restore owner) error = %v", err)
	}
	if cfg.restoreUID == nil || *cfg.restoreUID != 1000 || cfg.restoreGID == nil || *cfg.restoreGID != 1001 {
		t.Fatalf("restore owner = %v/%v, want 1000/1001", cfg.restoreUID, cfg.restoreGID)
	}

	cases := map[string]map[string]string{
		"only uid":          {"DREY_RESTORE_UID": "1000"},
		"only gid":          {"DREY_RESTORE_GID": "1000"},
		"zero uid":          {"DREY_RESTORE_UID": "0", "DREY_RESTORE_GID": "1000"},
		"zero gid":          {"DREY_RESTORE_UID": "1000", "DREY_RESTORE_GID": "0"},
		"negative uid":      {"DREY_RESTORE_UID": "-1", "DREY_RESTORE_GID": "1000"},
		"plus sign":         {"DREY_RESTORE_UID": "+1000", "DREY_RESTORE_GID": "1000"},
		"float":             {"DREY_RESTORE_UID": "1000.5", "DREY_RESTORE_GID": "1000"},
		"non-numeric value": {"DREY_RESTORE_UID": "secret-token-value", "DREY_RESTORE_GID": "1000"},
	}
	for name, values := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := loadConfigArgs(nil, envMap(values))
			if err == nil {
				t.Fatalf("loadConfigArgs(%s) error = nil, want error", name)
			}
			if strings.Contains(err.Error(), "secret-token-value") {
				t.Fatalf("error leaked raw env value: %v", err)
			}
		})
	}
}

func TestRunServerExposesDefaultSourceDirInState(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	root := t.TempDir()
	defaultSrc := filepath.Join(root, "sources")
	addrCh := make(chan string, 1)
	done := make(chan error, 1)
	env := envMap(map[string]string{
		secret.EnvEncryptionKey:   testMasterKeyHex(),
		"DREY_DATA_DIR":           filepath.Join(root, "data"),
		"DREY_LISTEN_ADDR":        "127.0.0.1:0",
		"DREY_DEFAULT_SOURCE_DIR": defaultSrc,
		"DREY_LOG_LEVEL":          "error",
	})
	cfg, err := loadConfigArgs(nil, env)
	if err != nil {
		t.Fatalf("loadConfigArgs() error = %v", err)
	}
	go func() {
		done <- runServer(ctx, cfg, appEnv{name: "drey-server", getenv: env, onListen: func(addr string) { addrCh <- addr }})
	}()
	var addr string
	select {
	case addr = <-addrCh:
	case err := <-done:
		t.Fatalf("runServer() exited early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for server to listen")
	}

	resp, err := http.Get("http://" + addr + "/api/v1/state")
	if err != nil {
		t.Fatalf("GET /api/v1/state error = %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", resp.StatusCode, string(raw))
	}
	var state struct {
		DefaultSourceDir string `json:"default_source_dir"`
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatalf("unmarshal state: %v", err)
	}
	if state.DefaultSourceDir != defaultSrc {
		t.Fatalf("default_source_dir = %q, want %q", state.DefaultSourceDir, defaultSrc)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runServer() shutdown error = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("runServer() did not shut down gracefully")
	}
}
