package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestLoadConfigMaxConcurrentBackupsEnv(t *testing.T) {
	t.Parallel()
	cfg, err := loadConfigArgs(nil, envMap(map[string]string{"DREY_MAX_CONCURRENT_BACKUPS": "8"}))
	if err != nil {
		t.Fatalf("loadConfigArgs(valid) error = %v", err)
	}
	if cfg.maxConcurrentEnv == nil || *cfg.maxConcurrentEnv != 8 {
		t.Fatalf("maxConcurrentEnv = %v, want 8", cfg.maxConcurrentEnv)
	}
	for _, invalid := range []string{"0", "17", "-1", "abc", "4.5"} {
		if _, err := loadConfigArgs(nil, envMap(map[string]string{"DREY_MAX_CONCURRENT_BACKUPS": invalid})); err == nil ||
			!strings.Contains(err.Error(), "DREY_MAX_CONCURRENT_BACKUPS") {
			t.Fatalf("loadConfigArgs(DREY_MAX_CONCURRENT_BACKUPS=%q) error = %v, want clear env error", invalid, err)
		}
	}
	defaultCfg, err := loadConfigArgs(nil, envMap(nil))
	if err != nil || defaultCfg.maxConcurrentEnv != nil {
		t.Fatalf("default maxConcurrentEnv = %v, %v, want nil", defaultCfg.maxConcurrentEnv, err)
	}
}

func TestProbeResticVersionFallsBackSafely(t *testing.T) {
	t.Parallel()
	if got := probeResticVersion(context.Background(), "/definitely/missing/restic"); got != "unknown" {
		t.Fatalf("probeResticVersion(missing) = %q, want unknown", got)
	}
	if got := probeResticVersion(context.Background(), ""); got != "unknown" {
		t.Fatalf("probeResticVersion(empty) = %q, want unknown", got)
	}
}

func TestSchedulerTestTickRequiresDreyTestModeGuard(t *testing.T) {
	t.Parallel()
	cfg, err := loadConfigArgs(nil, envMap(map[string]string{
		"DREY_SCHEDULER_TEST_TICK_INTERVAL": "1ms",
	}))
	if err != nil {
		t.Fatalf("loadConfigArgs(stray tick env) error = %v", err)
	}
	if cfg.schedulerTestTick != 0 {
		t.Fatalf("stray tick env without DREY_TEST_MODE was honored: %v", cfg.schedulerTestTick)
	}
	cfg, err = loadConfigArgs(nil, envMap(map[string]string{
		"DREY_TEST_MODE":                    "1",
		"DREY_SCHEDULER_TEST_TICK_INTERVAL": "200ms",
	}))
	if err != nil {
		t.Fatalf("loadConfigArgs(guarded tick env) error = %v", err)
	}
	if cfg.schedulerTestTick != 200*time.Millisecond {
		t.Fatalf("guarded schedulerTestTick = %v, want 200ms", cfg.schedulerTestTick)
	}
	if _, err := loadConfigArgs(nil, envMap(map[string]string{
		"DREY_TEST_MODE":                    "1",
		"DREY_SCHEDULER_TEST_TICK_INTERVAL": "not-a-duration",
	})); err == nil {
		t.Fatal("loadConfigArgs accepted invalid guarded tick interval")
	}
}
