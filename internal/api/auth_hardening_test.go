package api

import (
	"strings"
	"testing"
)

func TestLoadSetupTokenFromEnvMinLength(t *testing.T) {
	t.Parallel()
	t.Run("unset and empty remain allowed", func(t *testing.T) {
		for _, raw := range []string{"", "   "} {
			got, err := LoadSetupTokenFromEnv(func(string) string { return raw })
			if err != nil || got != "" {
				t.Fatalf("LoadSetupTokenFromEnv(%q) = %q, %v; want empty, nil", raw, got, err)
			}
		}
	})

	t.Run("shorter than minimum is rejected without echoing value", func(t *testing.T) {
		for _, raw := range []string{"x", "short-secret-15", "123456789012345"} {
			_, err := LoadSetupTokenFromEnv(func(string) string { return raw })
			if err == nil {
				t.Fatalf("LoadSetupTokenFromEnv(%q) error = nil, want min-length error", raw)
			}
			msg := err.Error()
			if !strings.Contains(msg, EnvSetupToken) || !strings.Contains(msg, "16") {
				t.Fatalf("error = %q, want env name and minimum length", msg)
			}
			if strings.Contains(msg, raw) {
				t.Fatalf("error leaked setup token value: %q", msg)
			}
		}
	})

	t.Run("minimum accepted and trimmed", func(t *testing.T) {
		got, err := LoadSetupTokenFromEnv(func(string) string { return "  1234567890123456  " })
		if err != nil || got != "1234567890123456" {
			t.Fatalf("LoadSetupTokenFromEnv(valid) = %q, %v", got, err)
		}
	})

	t.Run("control characters still rejected", func(t *testing.T) {
		if _, err := LoadSetupTokenFromEnv(func(string) string { return "123456789012\n345" }); err == nil {
			t.Fatal("LoadSetupTokenFromEnv accepted control characters")
		}
	})
}

func TestParseTrustedProxiesValidation(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"", "   "} {
		got, err := ParseTrustedProxies(raw)
		if err != nil || got != nil {
			t.Fatalf("ParseTrustedProxies(%q) = %v, %v; want nil, nil", raw, got, err)
		}
	}
	valid, err := ParseTrustedProxies("127.0.0.1, 10.0.0.0/8, ::1, 2001:db8::/32")
	if err != nil {
		t.Fatalf("ParseTrustedProxies(valid) error = %v", err)
	}
	if len(valid) != 4 {
		t.Fatalf("ParseTrustedProxies(valid) len = %d, want 4", len(valid))
	}
	for _, raw := range []string{"not-an-ip", "10.0.0.0/99", "10.0.0.1,", ",10.0.0.1"} {
		_, err := ParseTrustedProxies(raw)
		if err == nil {
			t.Fatalf("ParseTrustedProxies(%q) error = nil, want error", raw)
		}
		if !strings.Contains(err.Error(), EnvTrustedProxies) {
			t.Fatalf("ParseTrustedProxies(%q) error = %v, want env name", raw, err)
		}
	}
	if _, err := LoadTrustedProxiesFromEnv(func(string) string { return "bad-entry" }); err == nil {
		t.Fatal("LoadTrustedProxiesFromEnv accepted malformed entry")
	}
}
