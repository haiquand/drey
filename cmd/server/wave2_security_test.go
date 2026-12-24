package main

import (
	"testing"

	"github.com/haiquand/drey/internal/hooks"
)

func TestLoadConfigHookAllowedHostsEnvironment(t *testing.T) {
	t.Parallel()
	cfg, err := loadConfig(nil, envMap(nil))
	if err != nil {
		t.Fatalf("loadConfig(default) error = %v", err)
	}
	if cfg.hookAllowedHosts != hooks.AllowedHostsExternal || cfg.hookAllowedHostWarn != "" {
		t.Fatalf("default hook allowed hosts = %q warning=%q", cfg.hookAllowedHosts, cfg.hookAllowedHostWarn)
	}

	loopback, err := loadConfig(nil, envMap(map[string]string{
		"DREY_HOOK_ALLOWED_HOSTS": "loopback",
	}))
	if err != nil {
		t.Fatalf("loadConfig(loopback) error = %v", err)
	}
	if loopback.hookAllowedHosts != hooks.AllowedHostsLoopback || loopback.hookAllowedHostWarn != "" {
		t.Fatalf("loopback hook allowed hosts = %q warning=%q", loopback.hookAllowedHosts, loopback.hookAllowedHostWarn)
	}

	unknown, err := loadConfig(nil, envMap(map[string]string{
		"DREY_HOOK_ALLOWED_HOSTS": "everywhere",
	}))
	if err != nil {
		t.Fatalf("loadConfig(unknown) error = %v", err)
	}
	if unknown.hookAllowedHosts != hooks.AllowedHostsExternal {
		t.Fatalf("unknown hook allowed hosts = %q, want fail-closed external", unknown.hookAllowedHosts)
	}
	if unknown.hookAllowedHostWarn == "" {
		t.Fatal("unknown DREY_HOOK_ALLOWED_HOSTS did not record a warning")
	}
}
