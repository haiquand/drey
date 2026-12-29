package main

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadConfigRejectsEmptyAndWhitespaceFlags(t *testing.T) {
	t.Parallel()
	cases := map[string][]string{
		"empty listen-addr":      {"--listen-addr", ""},
		"whitespace listen-addr": {"--listen-addr", "   "},
		"empty data-dir":         {"--data-dir", ""},
		"whitespace data-dir":    {"--data-dir", "   "},
		"empty db":               {"--db", ""},
		"whitespace db":          {"--db", "   "},
		"empty restic":           {"--restic", ""},
		"whitespace restic":      {"--restic", "   "},
		"empty public-url":       {"--public-url", ""},
		"whitespace public-url":  {"--public-url", "   "},
		"empty log-level":        {"--log-level", ""},
		"whitespace log-level":   {"--log-level", "   "},
		"empty log-format":       {"--log-format", ""},
		"whitespace log-format":  {"--log-format", "   "},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := loadConfigArgs(args, envMap(nil)); err == nil {
				t.Fatalf("loadConfigArgs(%v) error = nil, want empty-flag rejection", args)
			}
		})
	}
}

func TestLoadConfigRejectsSQLiteMemoryAndFileURIs(t *testing.T) {
	t.Parallel()
	dataDir := filepath.Join(t.TempDir(), "drey-data")

	for _, bad := range []string{
		":memory:",
		"file::memory:?mode=memory",
		"file:memdb1?mode=memory&cache=shared",
		"file:/tmp/existing.db",
		"file:relative.db",
		"file::memory:?cache=shared",
		"file:/tmp/mode=memory.db",
		"file:/tmp/x.db?x=mode=memory",
	} {
		if _, err := loadConfigArgs([]string{"--data-dir", dataDir, "--db", bad}, envMap(nil)); err == nil {
			t.Fatalf("loadConfigArgs(--db %q) error = nil, want rejection", bad)
		}
		if _, err := loadConfigArgs([]string{"--data-dir", dataDir}, envMap(map[string]string{EnvDBPath: bad})); err == nil {
			t.Fatalf("loadConfigArgs(%s=%q) error = nil, want rejection", EnvDBPath, bad)
		}
	}
}

func TestLoadConfigMalformedPublicURLDoesNotLeakCredentials(t *testing.T) {
	t.Parallel()
	const secret = "topsecret-pw-99"
	malformed := []string{
		"http://user:" + secret + "@host:bad/x",
		"http://user:" + secret + "@host/%zz",
		"http://user:" + secret + "@[::1",
		"https://user:" + secret + "@example.com",
	}
	for _, raw := range malformed {
		_, envErr := loadConfigArgs(nil, envMap(map[string]string{EnvPublicURL: raw}))
		if envErr == nil {
			t.Fatalf("env %q accepted, want error", raw)
		}
		if strings.Contains(envErr.Error(), secret) {
			t.Fatalf("env error leaked credentials: %v", envErr)
		}
		_, flagErr := loadConfigArgs([]string{"--public-url", raw}, envMap(nil))
		if flagErr == nil {
			t.Fatalf("flag %q accepted, want error", raw)
		}
		if strings.Contains(flagErr.Error(), secret) {
			t.Fatalf("flag error leaked credentials: %v", flagErr)
		}
	}
}

func TestLoadConfigStageGatekeeperErrors(t *testing.T) {
	t.Parallel()
	// Invalid ENV stops before applyFlags; valid flag cannot mask bad ENV.
	_, err := loadConfigArgs([]string{"--log-level", "info"}, envMap(map[string]string{
		EnvLogLevel: "bogus",
	}))
	if err == nil || !strings.Contains(err.Error(), EnvLogLevel) {
		t.Fatalf("loadConfigArgs(invalid env + valid flag) error = %v, want %s error", err, EnvLogLevel)
	}

	// Stage gatekeeper: when ENV fails, applyFlags does not run yet.
	_, err = loadConfigArgs([]string{"--log-format", "xml"}, envMap(map[string]string{
		EnvLogLevel: "bogus",
	}))
	if err == nil || !strings.Contains(err.Error(), EnvLogLevel) || strings.Contains(err.Error(), flagLogFormat) {
		t.Fatalf("loadConfigArgs(invalid env + invalid flag) error = %v, want only %s error from env stage", err, EnvLogLevel)
	}

	// Multiple errors within the ENV stage are aggregated together.
	_, err = loadConfigArgs(nil, envMap(map[string]string{
		EnvLogLevel: "bogus",
		EnvDBPath:   "file:/tmp/bad.db",
	}))
	if err == nil || !strings.Contains(err.Error(), EnvLogLevel) || !strings.Contains(err.Error(), EnvDBPath) {
		t.Fatalf("loadConfigArgs(multiple invalid env) error = %v, want both %s and %s", err, EnvLogLevel, EnvDBPath)
	}

	// Multiple errors within the flag stage are aggregated together.
	_, err = loadConfigArgs([]string{"--log-format", "xml", "--db", "file:/tmp/bad.db"}, envMap(nil))
	if err == nil || !strings.Contains(err.Error(), flagLogFormat) || !strings.Contains(err.Error(), flagDB) {
		t.Fatalf("loadConfigArgs(multiple invalid flags) error = %v, want both %s and %s", err, flagLogFormat, flagDB)
	}

	// Invalid DREY_DB_PATH file: URI also fails fast even when --db overrides it.
	_, err = loadConfigArgs([]string{"--db", "/tmp/ok.db"}, envMap(map[string]string{
		EnvDBPath: "file:/tmp/bad.db",
	}))
	if err == nil || !strings.Contains(err.Error(), EnvDBPath) {
		t.Fatalf("loadConfigArgs(invalid DREY_DB_PATH + valid --db) error = %v, want %s error", err, EnvDBPath)
	}
}

func TestHealthcheckRejectsEmptyAndWhitespaceAddrFlag(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"", "   "} {
		err := runTestCmd(context.Background(), []string{"healthcheck", "--addr", raw}, envMap(nil), strings.NewReader(""), io.Discard)
		if err == nil || !strings.Contains(err.Error(), "--addr") {
			t.Fatalf("healthcheck --addr %q error = %v, want --addr empty rejection", raw, err)
		}
	}
}
