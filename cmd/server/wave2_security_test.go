package main

import (
	"testing"

	"github.com/haiquand/drey/internal/hooks"
)

func TestLoadConfigHookAllowedHostsEnvironment(t *testing.T) {
	t.Parallel()
	cfg, err := loadConfigArgs(nil, envMap(nil))
	if err != nil {
		t.Fatalf("loadConfigArgs(default) error = %v", err)
	}
	if cfg.hookAllowedHosts != hooks.AllowedHostsExternal {
		t.Fatalf("default hook allowed hosts = %q, want %q", cfg.hookAllowedHosts, hooks.AllowedHostsExternal)
	}

	loopback, err := loadConfigArgs(nil, envMap(map[string]string{
		"DREY_HOOK_ALLOWED_HOSTS": "loopback",
	}))
	if err != nil {
		t.Fatalf("loadConfigArgs(loopback) error = %v", err)
	}
	if loopback.hookAllowedHosts != hooks.AllowedHostsLoopback {
		t.Fatalf("loopback hook allowed hosts = %q, want %q", loopback.hookAllowedHosts, hooks.AllowedHostsLoopback)
	}

	if _, err := loadConfigArgs(nil, envMap(map[string]string{
		"DREY_HOOK_ALLOWED_HOSTS": "everywhere",
	})); err == nil {
		t.Fatal("unknown DREY_HOOK_ALLOWED_HOSTS error = nil, want fail-fast error")
	}
}
