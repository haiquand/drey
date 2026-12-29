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

func TestLoadConfigSQLiteMemoryAndFileURIPolicy(t *testing.T) {
	t.Parallel()
	dataDir := filepath.Join(t.TempDir(), "drey-data")

	for _, memDSN := range []string{":memory:", "file::memory:?mode=memory"} {
		cfg, err := loadConfigArgs([]string{"--data-dir", dataDir, "--db", memDSN}, envMap(nil))
		if err != nil {
			t.Fatalf("loadConfigArgs(%q) error = %v", memDSN, err)
		}
		if cfg.dbPath != memDSN {
			t.Fatalf("dbPath = %q, want unchanged %q", cfg.dbPath, memDSN)
		}
	}

	for _, badURI := range []string{"file:/tmp/existing.db", "file:relative.db", "file::memory:?cache=shared"} {
		if _, err := loadConfigArgs([]string{"--data-dir", dataDir, "--db", badURI}, envMap(nil)); err == nil {
			t.Fatalf("loadConfigArgs(%q) error = nil, want file: URI rejection", badURI)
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

func TestLoadConfigInvalidEnvFailsFastAndAggregatesFlagErrors(t *testing.T) {
	t.Parallel()
	// Option B contract: invalid ENV fails fast even when a valid flag is supplied.
	_, err := loadConfigArgs([]string{"--log-level", "info"}, envMap(map[string]string{
		EnvLogLevel: "bogus",
	}))
	if err == nil || !strings.Contains(err.Error(), EnvLogLevel) {
		t.Fatalf("loadConfigArgs(invalid env + valid flag) error = %v, want %s error", err, EnvLogLevel)
	}

	// Both ENV and flag errors are aggregated together via errors.Join.
	_, err = loadConfigArgs([]string{"--log-format", "xml"}, envMap(map[string]string{
		EnvLogLevel: "bogus",
	}))
	if err == nil || !strings.Contains(err.Error(), EnvLogLevel) || !strings.Contains(err.Error(), flagLogFormat) {
		t.Fatalf("loadConfigArgs(invalid env + invalid flag) error = %v, want both %s and %s", err, EnvLogLevel, flagLogFormat)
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
