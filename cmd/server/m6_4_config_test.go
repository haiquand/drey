package main

import (
	"context"
	"strings"
	"testing"
)

func TestLoadConfigMaxConcurrentBackupsEnv(t *testing.T) {
	cfg, err := loadConfig(nil, envMap(map[string]string{"DREY_MAX_CONCURRENT_BACKUPS": "8"}))
	if err != nil {
		t.Fatalf("loadConfig(valid) error = %v", err)
	}
	if cfg.maxConcurrentEnv == nil || *cfg.maxConcurrentEnv != 8 {
		t.Fatalf("maxConcurrentEnv = %v, want 8", cfg.maxConcurrentEnv)
	}
	for _, invalid := range []string{"0", "17", "-1", "abc", "4.5"} {
		if _, err := loadConfig(nil, envMap(map[string]string{"DREY_MAX_CONCURRENT_BACKUPS": invalid})); err == nil ||
			!strings.Contains(err.Error(), "DREY_MAX_CONCURRENT_BACKUPS") {
			t.Fatalf("loadConfig(DREY_MAX_CONCURRENT_BACKUPS=%q) error = %v, want clear env error", invalid, err)
		}
	}
	defaultCfg, err := loadConfig(nil, envMap(nil))
	if err != nil || defaultCfg.maxConcurrentEnv != nil {
		t.Fatalf("default maxConcurrentEnv = %v, %v, want nil", defaultCfg.maxConcurrentEnv, err)
	}
}

func TestProbeResticVersionFallsBackSafely(t *testing.T) {
	if got := probeResticVersion(context.Background(), "/definitely/missing/restic"); got != "unknown" {
		t.Fatalf("probeResticVersion(missing) = %q, want unknown", got)
	}
	if got := probeResticVersion(context.Background(), ""); got != "unknown" {
		t.Fatalf("probeResticVersion(empty) = %q, want unknown", got)
	}
}
