package sops

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/haiquand/drey/internal/core/declarative"
	"github.com/haiquand/drey/internal/gitops/sops/sopstest"
)

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("ReadFile(testdata/%s) error = %v", name, err)
	}
	return data
}

func readAgeKey(t *testing.T, name string) string {
	t.Helper()
	raw := readTestdata(t, name)
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "AGE-SECRET-KEY-") {
			return trimmed
		}
	}
	t.Fatalf("testdata/%s did not contain AGE-SECRET-KEY-", name)
	return ""
}

func writeFixtureFile(t *testing.T, dir, name string, content []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll(%s) error = %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatalf("WriteFile(%s) error = %v", path, err)
	}
	return path
}

func clearAgeEnv(t *testing.T) {
	t.Helper()
	t.Setenv("SOPS_AGE_KEY", "")
	t.Setenv("SOPS_AGE_KEY_FILE", "")
}

func TestIsSOPSYAMLDetection(t *testing.T) {
	basic := string(readTestdata(t, "basic.sops.yaml"))
	tests := []struct {
		name string
		raw  string
		want bool
	}{
		{"full standard metadata", basic, true},
		{"minimal version metadata", "sops:\n  version: 3.8.1\nvalue: ENC[x]\n", true},
		{"key_groups metadata", "sops:\n  key_groups:\n    - age: []\nvalue: ENC[x]\n", true},
		{"plain bundle", "version: 1\nrepositories:\n  - name: r\n", false},
		{"sops scalar", "sops: true\n", false},
		{"sops mapping without metadata", "sops:\n  unrelated: x\n", false},
		{"nested only", "outer:\n  sops:\n    version: 3\n", false},
		{"malformed yaml", "version: [\n", false},
		{"empty", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsSOPSYAML([]byte(tc.raw)); got != tc.want {
				t.Fatalf("IsSOPSYAML() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDecryptBytesNonSOPYPassthrough(t *testing.T) {
	clearAgeEnv(t)
	raw := []byte("version: 1\nrepositories:\n  - name: plain\n")
	got, err := DecryptBytesWithOptions(context.Background(), "/does/not/matter.yaml", raw, Options{})
	if err != nil {
		t.Fatalf("DecryptBytes(non-SOPS) error = %v", err)
	}
	if string(got) != string(raw) {
		t.Fatalf("DecryptBytes(non-SOPS) = %q, want unchanged", got)
	}
	got[0] = 'X'
	if raw[0] == 'X' {
		t.Fatal("non-SOPS passthrough aliased the input slice")
	}

	dir := t.TempDir()
	path := writeFixtureFile(t, dir, "plain.yaml", raw)
	fileGot, err := DecryptFileWithOptions(context.Background(), path, Options{})
	if err != nil || string(fileGot) != string(raw) {
		t.Fatalf("DecryptFile(non-SOPS) = %q, %v", fileGot, err)
	}
}

func TestDecryptRealSopsFixturesInterop(t *testing.T) {
	clearAgeEnv(t)
	key1 := readAgeKey(t, "age-key-1.txt")
	key2 := readAgeKey(t, "age-key-2.txt")
	opts1 := Options{Env: []string{"SOPS_AGE_KEY=" + key1}}

	t.Run("basic nested types", func(t *testing.T) {
		raw := readTestdata(t, "basic.sops.yaml")
		if !IsSOPSYAML(raw) {
			t.Fatal("basic.sops.yaml not detected as SOPS YAML")
		}
		got, err := DecryptBytesWithOptions(context.Background(), "basic.sops.yaml", raw, opts1)
		if err != nil {
			t.Fatalf("DecryptBytesWithOptions(basic) error = %v", err)
		}
		if strings.Contains(string(got), "\nsops:") || strings.HasPrefix(string(got), "sops:") {
			t.Fatalf("decrypted output still contains sops metadata:\n%s", got)
		}
		var doc struct {
			Repositories struct {
				Password string `yaml:"password"`
			} `yaml:"repositories"`
			Hooks struct {
				Secret string `yaml:"secret"`
			} `yaml:"hooks"`
			Nested struct {
				List     []string `yaml:"list"`
				Number   int      `yaml:"number"`
				Ratio    float64  `yaml:"ratio"`
				Enabled  bool     `yaml:"enabled"`
				Disabled bool     `yaml:"disabled"`
				Empty    string   `yaml:"empty"`
				Nothing  *string  `yaml:"nothing"`
				Deep     struct {
					Token string `yaml:"token"`
				} `yaml:"deep"`
			} `yaml:"nested"`
		}
		if err := yaml.Unmarshal(got, &doc); err != nil {
			t.Fatalf("yaml.Unmarshal error = %v\n%s", err, got)
		}
		if doc.Repositories.Password != "s3cr3t-value" ||
			doc.Hooks.Secret != "hook-secret" ||
			len(doc.Nested.List) != 2 || doc.Nested.List[0] != "one" || doc.Nested.List[1] != "two" ||
			doc.Nested.Number != 42 ||
			doc.Nested.Ratio != 3.14 ||
			!doc.Nested.Enabled || doc.Nested.Disabled ||
			doc.Nested.Empty != "" ||
			doc.Nested.Nothing != nil ||
			doc.Nested.Deep.Token != "deep-token-value" {
			t.Fatalf("unexpected decoded basic doc: %+v\nraw:\n%s", doc, got)
		}
	})

	t.Run("multi recipient", func(t *testing.T) {
		raw := readTestdata(t, "multi-recipient.sops.yaml")
		for _, tc := range []struct {
			name string
			key  string
		}{
			{"key1", key1},
			{"key2", key2},
			{"wrong plus key2", sopstest.GenerateKeyPair(t).PrivateKey + "\n" + key2},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got, err := DecryptBytesWithOptions(context.Background(), "multi.sops.yaml", raw, Options{
					Env: []string{"SOPS_AGE_KEY=" + tc.key},
				})
				if err != nil {
					t.Fatalf("decrypt with %s error = %v", tc.name, err)
				}
				if !strings.Contains(string(got), "s3cr3t-value") {
					t.Fatalf("missing expected value in decrypted output:\n%s", got)
				}
			})
		}
		wrongKey := sopstest.GenerateKeyPair(t).PrivateKey
		if _, err := DecryptBytesWithOptions(context.Background(), "multi.sops.yaml", raw, Options{
			Env: []string{"SOPS_AGE_KEY=" + wrongKey},
		}); !errors.Is(err, ErrDecrypt) {
			t.Fatalf("wrong key error = %v, want ErrDecrypt", err)
		}
	})

	t.Run("encrypted_suffix", func(t *testing.T) {
		raw := readTestdata(t, "encrypted-suffix.sops.yaml")
		got, err := DecryptBytesWithOptions(context.Background(), "encrypted-suffix.sops.yaml", raw, opts1)
		if err != nil {
			t.Fatalf("decrypt error = %v", err)
		}
		var doc struct {
			Service struct {
				Name         string `yaml:"name"`
				APISecret    string `yaml:"api_secret"`
				Port         int    `yaml:"port"`
				NestedSecret struct {
					Token string `yaml:"token"`
					Count int    `yaml:"count"`
				} `yaml:"nested_secret"`
			} `yaml:"service"`
		}
		if err := yaml.Unmarshal(got, &doc); err != nil {
			t.Fatal(err)
		}
		if doc.Service.Name != "api" || doc.Service.Port != 8080 ||
			doc.Service.APISecret != "suffix-secret-value" ||
			doc.Service.NestedSecret.Token != "nested-under-secret" ||
			doc.Service.NestedSecret.Count != 7 {
			t.Fatalf("unexpected encrypted_suffix doc: %+v", doc)
		}
	})

	t.Run("unencrypted_suffix", func(t *testing.T) {
		raw := readTestdata(t, "unencrypted-suffix.sops.yaml")
		got, err := DecryptBytesWithOptions(context.Background(), "unencrypted-suffix.sops.yaml", raw, opts1)
		if err != nil {
			t.Fatalf("decrypt error = %v", err)
		}
		var doc struct {
			Service struct {
				NamePlain   string `yaml:"name_plain"`
				APIKey      string `yaml:"api_key"`
				ConfigPlain struct {
					Port int    `yaml:"port"`
					Mode string `yaml:"mode"`
				} `yaml:"config_plain"`
			} `yaml:"service"`
		}
		if err := yaml.Unmarshal(got, &doc); err != nil {
			t.Fatal(err)
		}
		if doc.Service.NamePlain != "api" || doc.Service.APIKey != "must-encrypt-value" ||
			doc.Service.ConfigPlain.Port != 8080 || doc.Service.ConfigPlain.Mode != "prod" {
			t.Fatalf("unexpected unencrypted_suffix doc: %+v", doc)
		}
	})

	t.Run("encrypted_regex", func(t *testing.T) {
		raw := readTestdata(t, "encrypted-regex.sops.yaml")
		got, err := DecryptBytesWithOptions(context.Background(), "encrypted-regex.sops.yaml", raw, opts1)
		if err != nil {
			t.Fatalf("decrypt error = %v", err)
		}
		var doc struct {
			Version int `yaml:"version"`
			App     struct {
				Name     string `yaml:"name"`
				Password string `yaml:"password"`
				Secret   string `yaml:"secret"`
				Token    string `yaml:"token"`
				Endpoint string `yaml:"endpoint"`
			} `yaml:"app"`
		}
		if err := yaml.Unmarshal(got, &doc); err != nil {
			t.Fatal(err)
		}
		if doc.Version != 1 || doc.App.Name != "drey" ||
			doc.App.Password != "regex-password-value" ||
			doc.App.Secret != "regex-secret-value" ||
			doc.App.Token != "regex-token-value" ||
			doc.App.Endpoint != "https://example.test" {
			t.Fatalf("unexpected encrypted_regex doc: %+v", doc)
		}
	})

	t.Run("unencrypted_regex", func(t *testing.T) {
		raw := readTestdata(t, "unencrypted-regex.sops.yaml")
		got, err := DecryptBytesWithOptions(context.Background(), "unencrypted-regex.sops.yaml", raw, opts1)
		if err != nil {
			t.Fatalf("decrypt error = %v", err)
		}
		var doc struct {
			Version  int    `yaml:"version"`
			Name     string `yaml:"name"`
			Type     string `yaml:"type"`
			Location string `yaml:"location"`
			Password string `yaml:"password"`
		}
		if err := yaml.Unmarshal(got, &doc); err != nil {
			t.Fatal(err)
		}
		if doc.Version != 1 || doc.Name != "drey" || doc.Type != "local" ||
			doc.Location != "/srv/repo" || doc.Password != "unenc-regex-password" {
			t.Fatalf("unexpected unencrypted_regex doc: %+v", doc)
		}
	})

	t.Run("mac_only_encrypted", func(t *testing.T) {
		raw := readTestdata(t, "mac-only-encrypted.sops.yaml")
		// Modifying an unencrypted field must still pass MAC validation when
		// mac_only_encrypted is true.
		mutated := strings.Replace(string(raw), "mutable-plain-label", "changed-plain-label", 1)
		got, err := DecryptBytesWithOptions(context.Background(), "mac-only-encrypted.sops.yaml", []byte(mutated), opts1)
		if err != nil {
			t.Fatalf("decrypt mac_only_encrypted error = %v", err)
		}
		if !strings.Contains(string(got), "mac-only-password") || !strings.Contains(string(got), "changed-plain-label") {
			t.Fatalf("unexpected mac_only_encrypted output:\n%s", got)
		}
	})

	t.Run("multidoc", func(t *testing.T) {
		raw := readTestdata(t, "multidoc.sops.yaml")
		got, err := DecryptBytesWithOptions(context.Background(), "multidoc.sops.yaml", raw, opts1)
		if err != nil {
			t.Fatalf("decrypt multidoc error = %v", err)
		}
		text := string(got)
		if !strings.Contains(text, "alpha-secret") || !strings.Contains(text, "beta-secret") || strings.Contains(text, "sops:") {
			t.Fatalf("unexpected multidoc output:\n%s", text)
		}
	})

	t.Run("bundle and scanner integration", func(t *testing.T) {
		raw := readTestdata(t, "bundle.sops.yaml")
		dir := t.TempDir()
		bundlePath := writeFixtureFile(t, dir, "bundle.yaml", raw)
		decrypted, err := DecryptFileWithOptions(context.Background(), bundlePath, opts1)
		if err != nil {
			t.Fatalf("DecryptFileWithOptions(bundle) error = %v", err)
		}
		parsed, err := declarative.ParseFile("decrypted.yaml", decrypted)
		if err != nil {
			t.Fatalf("ParseFile(bundle) error = %v\n%s", err, decrypted)
		}
		if len(parsed.Repositories) != 1 ||
			parsed.Repositories[0].Name != "real-sops-repo" ||
			parsed.Repositories[0].Password != "real-sops-password-123" {
			t.Fatalf("unexpected bundle repos: %+v", parsed.Repositories)
		}

		writeFixtureFile(t, dir, "resolver.sops.yaml", readTestdata(t, "resolver.sops.yaml"))
		resolver, err := NewResolver(dir, opts1)
		if err != nil {
			t.Fatalf("NewResolver error = %v", err)
		}
		if val, err := resolver.Resolve(context.Background(), "sops://resolver.sops.yaml#database.password"); err != nil || val != "real-sops-password-123" {
			t.Fatalf("Resolver(real sops fixture) = %q, %v", val, err)
		}

		scanDir := filepath.Join(dir, "scan")
		writeFixtureFile(t, scanDir, "bundle.yaml", raw)
		bundle, err := declarative.ScanDirWithOptions(scanDir, declarative.ValidationOptions{
			Resolver: resolver,
			FilePreprocessor: func(ctx context.Context, absPath string, data []byte) ([]byte, error) {
				return DecryptBytesWithOptions(ctx, absPath, data, opts1)
			},
		})
		if err != nil {
			t.Fatalf("ScanDirWithOptions(real SOPS bundle) error = %v", err)
		}
		if len(bundle.Repositories) != 1 || bundle.Repositories[0].Password != "real-sops-password-123" {
			t.Fatalf("ScanDirWithOptions unexpected bundle: %+v", bundle.Repositories)
		}
	})
}

func TestKeySourcePrecedenceAndNoEnvMutation(t *testing.T) {
	raw := readTestdata(t, "basic.sops.yaml")
	validKey := readAgeKey(t, "age-key-1.txt")
	validFile := filepath.Join("testdata", "age-key-1.txt")
	wrongKP := sopstest.GenerateKeyPair(t)
	wrongFile := writeFixtureFile(t, t.TempDir(), "wrong-key.txt", []byte(wrongKP.PrivateKey+"\n"))

	t.Run("Options.Env SOPS_AGE_KEY wins over Options.Env file and process env", func(t *testing.T) {
		t.Setenv("SOPS_AGE_KEY", wrongKP.PrivateKey)
		t.Setenv("SOPS_AGE_KEY_FILE", wrongFile)
		got, err := DecryptBytesWithOptions(context.Background(), "basic.sops.yaml", raw, Options{
			Env: []string{
				"SOPS_AGE_KEY=" + validKey,
				"SOPS_AGE_KEY_FILE=" + wrongFile,
			},
		})
		if err != nil || !strings.Contains(string(got), "s3cr3t-value") {
			t.Fatalf("expected Options.Env SOPS_AGE_KEY to win: err=%v", err)
		}
		if os.Getenv("SOPS_AGE_KEY") != wrongKP.PrivateKey {
			t.Fatal("DecryptBytesWithOptions mutated process SOPS_AGE_KEY")
		}
	})

	t.Run("Options.Env SOPS_AGE_KEY_FILE wins over process env", func(t *testing.T) {
		t.Setenv("SOPS_AGE_KEY", wrongKP.PrivateKey)
		t.Setenv("SOPS_AGE_KEY_FILE", wrongFile)
		got, err := DecryptBytesWithOptions(context.Background(), "basic.sops.yaml", raw, Options{
			Env: []string{"SOPS_AGE_KEY_FILE=" + validFile},
		})
		if err != nil || !strings.Contains(string(got), "s3cr3t-value") {
			t.Fatalf("expected Options.Env SOPS_AGE_KEY_FILE to win: err=%v", err)
		}
	})

	t.Run("process SOPS_AGE_KEY wins over process SOPS_AGE_KEY_FILE", func(t *testing.T) {
		t.Setenv("SOPS_AGE_KEY", validKey)
		t.Setenv("SOPS_AGE_KEY_FILE", wrongFile)
		got, err := DecryptBytesWithOptions(context.Background(), "basic.sops.yaml", raw, Options{})
		if err != nil || !strings.Contains(string(got), "s3cr3t-value") {
			t.Fatalf("expected process SOPS_AGE_KEY to win: err=%v", err)
		}
	})

	t.Run("process SOPS_AGE_KEY_FILE fallback", func(t *testing.T) {
		t.Setenv("SOPS_AGE_KEY", "")
		t.Setenv("SOPS_AGE_KEY_FILE", validFile)
		got, err := DecryptBytesWithOptions(context.Background(), "basic.sops.yaml", raw, Options{})
		if err != nil || !strings.Contains(string(got), "s3cr3t-value") {
			t.Fatalf("expected process SOPS_AGE_KEY_FILE to work: err=%v", err)
		}
	})

	t.Run("missing key returns ErrDecrypt without leaking", func(t *testing.T) {
		clearAgeEnv(t)
		_, err := DecryptBytesWithOptions(context.Background(), "basic.sops.yaml", raw, Options{})
		if !errors.Is(err, ErrDecrypt) {
			t.Fatalf("missing key error = %v, want ErrDecrypt", err)
		}
		if strings.Contains(err.Error(), "AGE-SECRET-KEY-") || strings.Contains(err.Error(), "ENC[") {
			t.Fatalf("missing key error leaked sensitive data: %v", err)
		}
	})
}

func TestMACIntegrityCheckIsStrict(t *testing.T) {
	clearAgeEnv(t)
	opts := Options{Env: []string{"SOPS_AGE_KEY=" + readAgeKey(t, "age-key-1.txt")}}

	t.Run("tampered mac", func(t *testing.T) {
		raw := string(readTestdata(t, "basic.sops.yaml"))
		idx := strings.Index(raw, "mac: ENC[AES256_GCM,data:")
		if idx < 0 {
			t.Fatal("fixture missing mac field")
		}
		pos := idx + len("mac: ENC[AES256_GCM,data:")
		mutated := []byte(raw)
		if mutated[pos] == 'A' {
			mutated[pos] = 'B'
		} else {
			mutated[pos] = 'A'
		}
		if _, err := DecryptBytesWithOptions(context.Background(), "basic.sops.yaml", mutated, opts); !errors.Is(err, ErrDecrypt) {
			t.Fatalf("tampered mac error = %v, want ErrDecrypt", err)
		}
	})

	t.Run("tampered encrypted leaf", func(t *testing.T) {
		raw := string(readTestdata(t, "basic.sops.yaml"))
		idx := strings.Index(raw, "password: ENC[AES256_GCM,data:")
		if idx < 0 {
			t.Fatal("fixture missing password field")
		}
		pos := idx + len("password: ENC[AES256_GCM,data:")
		mutated := []byte(raw)
		if mutated[pos] == 'A' {
			mutated[pos] = 'B'
		} else {
			mutated[pos] = 'A'
		}
		if _, err := DecryptBytesWithOptions(context.Background(), "basic.sops.yaml", mutated, opts); !errors.Is(err, ErrDecrypt) {
			t.Fatalf("tampered leaf error = %v, want ErrDecrypt", err)
		}
	})

	t.Run("tampered unencrypted value fails full MAC", func(t *testing.T) {
		raw := string(readTestdata(t, "encrypted-regex.sops.yaml"))
		mutated := strings.Replace(raw, "name: drey", "name: tampered", 1)
		if mutated == raw {
			t.Fatal("failed to mutate unencrypted field")
		}
		if _, err := DecryptBytesWithOptions(context.Background(), "encrypted-regex.sops.yaml", []byte(mutated), opts); !errors.Is(err, ErrDecrypt) {
			t.Fatalf("tampered unencrypted field error = %v, want ErrDecrypt", err)
		}
	})

	t.Run("tampered lastmodified fails mac AAD", func(t *testing.T) {
		raw := string(readTestdata(t, "basic.sops.yaml"))
		mutated := strings.Replace(raw, "lastmodified: \"2026-", "lastmodified: \"2025-", 1)
		if mutated == raw {
			t.Fatal("failed to mutate lastmodified")
		}
		if _, err := DecryptBytesWithOptions(context.Background(), "basic.sops.yaml", []byte(mutated), opts); !errors.Is(err, ErrDecrypt) {
			t.Fatalf("tampered lastmodified error = %v, want ErrDecrypt", err)
		}
	})
}

func TestUnsupportedBackendsRejected(t *testing.T) {
	clearAgeEnv(t)
	opts := Options{Env: []string{"SOPS_AGE_KEY=" + readAgeKey(t, "age-key-1.txt")}}
	for _, tc := range []struct {
		name string
		yaml string
	}{
		{"kms", "secret: ENC[x]\nsops:\n  kms:\n    - arn: arn:aws:kms:us-east-1:123:key/abc\n  lastmodified: \"2026-01-01T00:00:00Z\"\n  mac: ENC[x]\n"},
		{"gcp_kms", "secret: ENC[x]\nsops:\n  gcp_kms:\n    - resource_id: projects/p/locations/l/keyRings/r/cryptoKeys/k\n  lastmodified: \"2026-01-01T00:00:00Z\"\n  mac: ENC[x]\n"},
		{"azure_keyvault", "secret: ENC[x]\nsops:\n  azure_keyvault:\n    - vault_url: https://v.vault.azure.net/\n  lastmodified: \"2026-01-01T00:00:00Z\"\n  mac: ENC[x]\n"},
		{"hc_vault", "secret: ENC[x]\nsops:\n  hc_vault:\n    - vault_address: https://vault.example.test\n  lastmodified: \"2026-01-01T00:00:00Z\"\n  mac: ENC[x]\n"},
		{"pgp", "secret: ENC[x]\nsops:\n  pgp:\n    - fp: ABCDEF123456\n  lastmodified: \"2026-01-01T00:00:00Z\"\n  mac: ENC[x]\n"},
		{"key_groups_multi", "secret: ENC[x]\nsops:\n  shamir_threshold: 2\n  key_groups:\n    - age: []\n    - age: []\n  lastmodified: \"2026-01-01T00:00:00Z\"\n  mac: ENC[x]\n"},
		{"key_groups_kms", "secret: ENC[x]\nsops:\n  key_groups:\n    - kms:\n        - arn: arn:aws:kms:us-east-1:123:key/abc\n  lastmodified: \"2026-01-01T00:00:00Z\"\n  mac: ENC[x]\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecryptBytesWithOptions(context.Background(), tc.name+".yaml", []byte(tc.yaml), opts)
			if !errors.Is(err, ErrDecrypt) {
				t.Fatalf("%s error = %v, want ErrDecrypt", tc.name, err)
			}
			if strings.Contains(err.Error(), "ENC[") || strings.Contains(err.Error(), "AGE-SECRET-KEY-") {
				t.Fatalf("%s error leaked sensitive data: %v", tc.name, err)
			}
		})
	}
}

func TestDecryptRequiresNoWritableTempDir(t *testing.T) {
	clearAgeEnv(t)
	t.Setenv("TMPDIR", "/nonexistent/drey-no-temp-dir-allowed")
	raw := readTestdata(t, "basic.sops.yaml")
	got, err := DecryptBytesWithOptions(context.Background(), "basic.sops.yaml", raw, Options{
		Env: []string{"SOPS_AGE_KEY=" + readAgeKey(t, "age-key-1.txt")},
	})
	if err != nil {
		t.Fatalf("DecryptBytesWithOptions with unwritable TMPDIR error = %v", err)
	}
	if !strings.Contains(string(got), "s3cr3t-value") {
		t.Fatalf("unexpected decrypted output:\n%s", got)
	}
}

func TestDecryptErrorRedactsSecretsAndSentinels(t *testing.T) {
	clearAgeEnv(t)
	const (
		ageSentinel  = "AGE-SECRET-KEY-1INVALIDKEYSENTINEL123"
		repoSentinel = "drey_rp_error_redaction_sentinel"
		agSentinel   = "drey_ag_error_redaction_sentinel"
		epSentinel   = "drey_ep_error_redaction_sentinel"
		ghpSentinel  = "ghp_1234567890abcdefghijklmnosent"
	)
	raw := readTestdata(t, "basic.sops.yaml")
	_, err := DecryptBytesWithOptions(context.Background(), "secret-"+ghpSentinel+".yaml", raw, Options{
		Env: []string{"SOPS_AGE_KEY=" + ageSentinel + repoSentinel + agSentinel + epSentinel},
	})
	if !errors.Is(err, ErrDecrypt) {
		t.Fatalf("invalid key error = %v, want ErrDecrypt", err)
	}
	msg := err.Error()
	for _, s := range []string{ageSentinel, repoSentinel, agSentinel, epSentinel, ghpSentinel, "s3cr3t-value", "ENC["} {
		if strings.Contains(msg, s) {
			t.Fatalf("DecryptBytesWithOptions error leaked %q: %v", s, err)
		}
	}
}

func TestResolverSOPSSDotPathCacheAndValidation(t *testing.T) {
	clearAgeEnv(t)
	dir := t.TempDir()
	raw := readTestdata(t, "basic.sops.yaml")
	writeFixtureFile(t, dir, "secrets/app.yaml", raw)
	writeFixtureFile(t, dir, "secrets/second.yaml", raw)
	var logs bytes.Buffer
	opts := Options{
		Env:    []string{"SOPS_AGE_KEY=" + readAgeKey(t, "age-key-1.txt")},
		Logger: slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	}
	resolver, err := NewResolver(dir, opts)
	if err != nil {
		t.Fatalf("NewResolver() error = %v", err)
	}
	ctx := context.Background()

	got, err := resolver.Resolve(ctx, "sops://secrets/app.yaml#repositories.password")
	if err != nil || got != "s3cr3t-value" {
		t.Fatalf("Resolve(password) = %q, %v", got, err)
	}
	got, err = resolver.Resolve(ctx, "sops://secrets/app.yaml#hooks.secret")
	if err != nil || got != "hook-secret" {
		t.Fatalf("Resolve(hooks.secret) = %q, %v", got, err)
	}
	got, err = resolver.Resolve(ctx, "sops://./secrets/app.yaml#nested.number")
	if err != nil || got != "42" {
		t.Fatalf("Resolve(nested.number) = %q, %v", got, err)
	}
	if count := strings.Count(logs.String(), `"msg":"sops.decrypt"`); count != 1 {
		t.Fatalf("decrypt count for one cached file = %d, want 1\nlogs:\n%s", count, logs.String())
	}

	// A different file is decrypted once and cached independently.
	if got, err := resolver.Resolve(ctx, "sops://secrets/second.yaml#repositories.password"); err != nil || got != "s3cr3t-value" {
		t.Fatalf("Resolve(second file) = %q, %v", got, err)
	}
	if got, err := resolver.Resolve(ctx, "sops://secrets/second.yaml#hooks.secret"); err != nil || got != "hook-secret" {
		t.Fatalf("cached Resolve(second file) = %q, %v", got, err)
	}
	if count := strings.Count(logs.String(), `"msg":"sops.decrypt"`); count != 2 {
		t.Fatalf("decrypt count after second file = %d, want 2\nlogs:\n%s", count, logs.String())
	}

	tests := []struct {
		ref  string
		want error
	}{
		{"sops://secrets/app.yaml#missing.path", ErrSecretNotFound},
		{"sops://secrets/app.yaml#nested.list", ErrSecretValue},
		{"sops://secrets/app.yaml#nested.empty", ErrSecretValue},
		{"sops://secrets/app.yaml#nested.nothing", ErrSecretValue},
		{"sops://secrets/app.yaml#", ErrInvalidReference},
		{"sops://#repositories.password", ErrInvalidReference},
		{"sops://secrets/app.yaml", ErrInvalidReference},
		{"sops://secrets/app.yaml#nested..number", ErrInvalidReference},
		{"sops://secrets/app.yaml#nested.missing", ErrSecretNotFound},
	}
	for _, tc := range tests {
		t.Run(tc.ref, func(t *testing.T) {
			_, err := resolver.Resolve(ctx, tc.ref)
			if err == nil || !errors.Is(err, tc.want) {
				t.Fatalf("Resolve(%q) error = %v, want %v", tc.ref, err, tc.want)
			}
			if !errors.Is(err, declarative.ErrSecretResolution) {
				t.Fatalf("Resolve(%q) error = %v, want declarative.ErrSecretResolution", tc.ref, err)
			}
		})
	}
}

func TestResolverConcurrentCacheSingleEntry(t *testing.T) {
	clearAgeEnv(t)
	dir := t.TempDir()
	writeFixtureFile(t, dir, "secrets/app.yaml", readTestdata(t, "basic.sops.yaml"))
	resolver, err := NewResolver(dir, Options{Env: []string{"SOPS_AGE_KEY=" + readAgeKey(t, "age-key-1.txt")}})
	if err != nil {
		t.Fatalf("NewResolver() error = %v", err)
	}
	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			value, err := resolver.Resolve(context.Background(), "sops://secrets/app.yaml#repositories.password")
			if err == nil && value != "s3cr3t-value" {
				err = errors.New("unexpected secret value")
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Resolve() error = %v", err)
		}
	}
	resolver.mu.Lock()
	cacheLen := len(resolver.cache)
	resolver.mu.Unlock()
	if cacheLen != 1 {
		t.Fatalf("resolver cache entries = %d, want 1", cacheLen)
	}
}

func TestResolverEnvPlaintextAndUnsupportedScheme(t *testing.T) {
	dir := t.TempDir()
	env := map[string]string{
		"DREY_SECRET_PASSWORD":     "env-secret",
		"DREY_SECRET_EMPTY":        "   ",
		"DREY_ENCRYPTION_KEY":      "master-secret",
		"DREY_ENCRYPTION_KEY_FILE": "/tmp/master-key",
		"DREY_SETUP_TOKEN":         "setup-secret-token-2026",
		"SOPS_AGE_KEY":             "age-secret",
		"DREY_ADMIN_TOKEN":         "admin-secret",
		"PATH":                     "/usr/bin",
		"drey_secret_lower":        "lower-secret",
		"DREY_SECRET_lower_suffix": "mixed-secret",
	}
	resolver, err := NewResolver(dir, Options{Getenv: func(name string) string { return env[name] }})
	if err != nil {
		t.Fatalf("NewResolver() error = %v", err)
	}
	ctx := context.Background()

	if got, err := resolver.Resolve(ctx, "env://DREY_SECRET_PASSWORD"); err != nil || got != "env-secret" {
		t.Fatalf("Resolve(env://DREY_SECRET_PASSWORD) = %q, %v", got, err)
	}
	if got, err := resolver.Resolve(ctx, "plain-dev-secret"); err != nil || got != "plain-dev-secret" {
		t.Fatalf("Resolve(plaintext) = %q, %v", got, err)
	}
	for _, tc := range []struct {
		ref  string
		want error
	}{
		{"env://DREY_SECRET_MISSING", ErrEnvMissing},
		{"env://DREY_SECRET_EMPTY", ErrEnvMissing},
		{"env://DREY_ENCRYPTION_KEY", ErrInvalidReference},
		{"env://DREY_ENCRYPTION_KEY_FILE", ErrInvalidReference},
		{"env://DREY_ADMIN_TOKEN", ErrInvalidReference},
		{"env://SOPS_AGE_KEY", ErrInvalidReference},
		{"env://DREY_SETUP_TOKEN", ErrInvalidReference},
		{"env://PATH", ErrInvalidReference},
		{"env://drey_secret_lower", ErrInvalidReference},
		{"env://DREY_SECRET_lower_suffix", ErrInvalidReference},
		{"env://DREY_SECRET_BAD-NAME", ErrInvalidReference},
		{"env://", ErrInvalidReference},
		{"file:///run/secret", ErrUnsupportedScheme},
	} {
		t.Run(tc.ref, func(t *testing.T) {
			_, err := resolver.Resolve(ctx, tc.ref)
			if err == nil || !errors.Is(err, tc.want) {
				t.Fatalf("Resolve(%q) error = %v, want %v", tc.ref, err, tc.want)
			}
			if msg := err.Error(); strings.Contains(msg, "env-secret") || strings.Contains(msg, "plain-dev-secret") {
				t.Fatalf("Resolve(%q) error leaked a secret: %v", tc.ref, err)
			}
		})
	}
}

func TestResolverRejectsPathTraversalAndSymlinkEscape(t *testing.T) {
	clearAgeEnv(t)
	base := t.TempDir()
	repoDir := filepath.Join(base, "repo")
	outsideDir := filepath.Join(base, "outside")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(repo) error = %v", err)
	}
	raw := readTestdata(t, "basic.sops.yaml")
	writeFixtureFile(t, outsideDir, "secret.yaml", raw)
	writeFixtureFile(t, repoDir, "secrets/inside.yaml", raw)
	outsideFile := filepath.Join(outsideDir, "secret.yaml")
	if err := os.Symlink(outsideFile, filepath.Join(repoDir, "secrets", "link.yaml")); err != nil {
		t.Fatalf("Symlink(file) error = %v", err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(repoDir, "linked-dir")); err != nil {
		t.Fatalf("Symlink(dir) error = %v", err)
	}

	resolver, err := NewResolver(repoDir, Options{Env: []string{"SOPS_AGE_KEY=" + readAgeKey(t, "age-key-1.txt")}})
	if err != nil {
		t.Fatalf("NewResolver() error = %v", err)
	}
	ctx := context.Background()

	if got, err := resolver.Resolve(ctx, "sops://secrets/inside.yaml#repositories.password"); err != nil || got != "s3cr3t-value" {
		t.Fatalf("Resolve(in-root) = %q, %v", got, err)
	}
	for _, ref := range []string{
		"sops://../outside/secret.yaml#repositories.password",
		"sops://secrets/../../outside/secret.yaml#repositories.password",
		"sops:///etc/passwd#x",
		"sops://" + outsideFile + "#repositories.password",
		"sops://secrets/link.yaml#repositories.password",
		"sops://linked-dir/secret.yaml#repositories.password",
		"sops://secrets\\inside.yaml#repositories.password",
	} {
		t.Run(ref, func(t *testing.T) {
			_, err := resolver.Resolve(ctx, ref)
			if err == nil || !errors.Is(err, ErrPathEscape) {
				t.Fatalf("Resolve(%q) error = %v, want ErrPathEscape", ref, err)
			}
			if !errors.Is(err, declarative.ErrSecretResolution) {
				t.Fatalf("Resolve(%q) error = %v, want declarative.ErrSecretResolution", ref, err)
			}
		})
	}
}

func TestResolverRedactsSopsFailure(t *testing.T) {
	clearAgeEnv(t)
	dir := t.TempDir()
	writeFixtureFile(t, dir, "secret.yaml", readTestdata(t, "basic.sops.yaml"))
	wrongKP := sopstest.GenerateKeyPair(t)
	resolver, err := NewResolver(dir, Options{Env: []string{"SOPS_AGE_KEY=" + wrongKP.PrivateKey}})
	if err != nil {
		t.Fatalf("NewResolver() error = %v", err)
	}
	_, err = resolver.Resolve(context.Background(), "sops://secret.yaml#repositories.password")
	if err == nil || !errors.Is(err, ErrDecrypt) || !errors.Is(err, declarative.ErrSecretResolution) {
		t.Fatalf("Resolve(wrong key) error = %v, want ErrDecrypt + ErrSecretResolution", err)
	}
	if msg := err.Error(); strings.Contains(msg, wrongKP.PrivateKey) || strings.Contains(msg, "s3cr3t-value") || strings.Contains(msg, "ENC[") {
		t.Fatalf("Resolve error leaked secret/key/ciphertext: %v", err)
	}
}

func TestSopstestRoundTrip(t *testing.T) {
	clearAgeEnv(t)
	kp1 := sopstest.GenerateKeyPair(t)
	kp2 := sopstest.GenerateKeyPair(t)
	plain := []byte("alpha: \"one\"\nnum: 7\nflag: true\nempty: \"\"\nnullval: null\n")
	enc := sopstest.EncryptYAML(t, plain, kp1.Recipient, kp2.Recipient)
	if !IsSOPSYAML(enc) {
		t.Fatal("sopstest output not detected as SOPS YAML")
	}
	dec, err := DecryptBytesWithOptions(context.Background(), "roundtrip.yaml", enc, Options{
		Env: []string{"SOPS_AGE_KEY=" + kp2.PrivateKey},
	})
	if err != nil {
		t.Fatalf("DecryptBytesWithOptions(sopstest) error = %v", err)
	}
	if !strings.Contains(string(dec), "alpha: one") || !strings.Contains(string(dec), "num: 7") || !strings.Contains(string(dec), "flag: true") {
		t.Fatalf("unexpected round-trip output:\n%s", dec)
	}
}

func TestDecryptYAMLSpecialCharactersAndEscapes(t *testing.T) {
	clearAgeEnv(t)
	kp := sopstest.GenerateKeyPair(t)
	special := "line1\nline2\t\"quoted\" 'single' \\slash: #hash $var p@ss!%20"
	rawMap := map[string]any{
		"special": special,
		"unicode": "中文-日本語-🔐",
		"url":     "https://user:p@ss:word@example.com/path?a=1&b=2",
	}
	plain, err := yaml.Marshal(rawMap)
	if err != nil {
		t.Fatal(err)
	}
	enc := sopstest.EncryptYAML(t, plain, kp.Recipient)
	dec, err := DecryptBytesWithOptions(context.Background(), "special.sops.yaml", enc, Options{
		Env: []string{"SOPS_AGE_KEY=" + kp.PrivateKey},
	})
	if err != nil {
		t.Fatalf("DecryptBytesWithOptions(special) error = %v", err)
	}
	var got map[string]string
	if err := yaml.Unmarshal(dec, &got); err != nil {
		t.Fatalf("yaml.Unmarshal(decrypted) error = %v\n%s", err, dec)
	}
	if got["special"] != special || got["unicode"] != "中文-日本語-🔐" || got["url"] != "https://user:p@ss:word@example.com/path?a=1&b=2" {
		t.Fatalf("special character round-trip mismatch: %#v", got)
	}
}

func TestIsSOPSYAMLMultiDocument(t *testing.T) {
	t.Parallel()
	kp := sopstest.GenerateKeyPair(t)
	sopsDoc := string(sopstest.EncryptYAML(t, []byte("secret: value\n"), kp.Recipient))
	plainDoc := "kind: plain\nname: first\n"

	tests := []struct {
		name string
		raw  string
		want bool
	}{
		{"first plain second sops", plainDoc + "---\n" + sopsDoc, true},
		{"only first sops", sopsDoc, true},
		{"multiple plain docs", plainDoc + "---\nkind: plain\nname: second\n", false},
		{"empty input", "", false},
		{"empty doc before sops", "---\n---\n" + sopsDoc, true},
		{"malformed yaml", ":\n  - [unclosed", false},
		{"malformed after plain", plainDoc + "---\n: [unclosed", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsSOPSYAML([]byte(tc.raw)); got != tc.want {
				t.Fatalf("IsSOPSYAML(%s) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

func TestLoadAgeIdentitiesMergesInlineAndFile(t *testing.T) {
	kp1 := sopstest.GenerateKeyPair(t)
	kp2 := sopstest.GenerateKeyPair(t)
	kpWrong := sopstest.GenerateKeyPair(t)
	enc1 := sopstest.EncryptYAML(t, []byte("owner: kp1\n"), kp1.Recipient)
	enc2 := sopstest.EncryptYAML(t, []byte("owner: kp2\n"), kp2.Recipient)

	file1 := writeFixtureFile(t, t.TempDir(), "kp1.txt", []byte(kp1.PrivateKey+"\n"))
	file2 := writeFixtureFile(t, t.TempDir(), "kp2.txt", []byte(kp2.PrivateKey+"\n"))

	t.Run("both Options.Env sources merge", func(t *testing.T) {
		clearAgeEnv(t)
		opts := Options{Env: []string{
			"SOPS_AGE_KEY=" + kp1.PrivateKey,
			"SOPS_AGE_KEY_FILE=" + file2,
		}}
		if got, err := DecryptBytesWithOptions(context.Background(), "one.sops.yaml", enc1, opts); err != nil || !strings.Contains(string(got), "kp1") {
			t.Fatalf("decrypt enc1 failed: err=%v out=%s", err, got)
		}
		if got, err := DecryptBytesWithOptions(context.Background(), "two.sops.yaml", enc2, opts); err != nil || !strings.Contains(string(got), "kp2") {
			t.Fatalf("decrypt enc2 failed: err=%v out=%s", err, got)
		}
	})

	t.Run("Options.Env inline overrides process inline while merging process file", func(t *testing.T) {
		t.Setenv("SOPS_AGE_KEY", kpWrong.PrivateKey)
		t.Setenv("SOPS_AGE_KEY_FILE", file2)
		opts := Options{Env: []string{
			"SOPS_AGE_KEY=" + kp1.PrivateKey,
		}}
		if got, err := DecryptBytesWithOptions(context.Background(), "one.sops.yaml", enc1, opts); err != nil || !strings.Contains(string(got), "kp1") {
			t.Fatalf("decrypt enc1 failed: err=%v out=%s", err, got)
		}
		if got, err := DecryptBytesWithOptions(context.Background(), "two.sops.yaml", enc2, opts); err != nil || !strings.Contains(string(got), "kp2") {
			t.Fatalf("decrypt enc2 failed: err=%v out=%s", err, got)
		}
	})

	t.Run("Options.Env file overrides process file while merging process inline", func(t *testing.T) {
		t.Setenv("SOPS_AGE_KEY", kp2.PrivateKey)
		t.Setenv("SOPS_AGE_KEY_FILE", writeFixtureFile(t, t.TempDir(), "wrong.txt", []byte(kpWrong.PrivateKey+"\n")))
		opts := Options{Env: []string{
			"SOPS_AGE_KEY_FILE=" + file1,
		}}
		if got, err := DecryptBytesWithOptions(context.Background(), "one.sops.yaml", enc1, opts); err != nil || !strings.Contains(string(got), "kp1") {
			t.Fatalf("decrypt enc1 failed: err=%v out=%s", err, got)
		}
		if got, err := DecryptBytesWithOptions(context.Background(), "two.sops.yaml", enc2, opts); err != nil || !strings.Contains(string(got), "kp2") {
			t.Fatalf("decrypt enc2 failed: err=%v out=%s", err, got)
		}
	})

	t.Run("invalid second source fails closed without leaking", func(t *testing.T) {
		clearAgeEnv(t)
		const badKey = "AGE-SECRET-KEY-NOT-VALID-DO-NOT-ECHO"
		opts := Options{Env: []string{
			"SOPS_AGE_KEY=" + badKey,
			"SOPS_AGE_KEY_FILE=" + file1,
		}}
		_, err := DecryptBytesWithOptions(context.Background(), "one.sops.yaml", enc1, opts)
		if !errors.Is(err, ErrDecrypt) {
			t.Fatalf("expected ErrDecrypt when one source is invalid, got %v", err)
		}
		if strings.Contains(err.Error(), badKey) {
			t.Fatalf("error leaked invalid key: %v", err)
		}
	})

	t.Run("valid inline key with invalid or unreadable file fails closed without leaking", func(t *testing.T) {
		clearAgeEnv(t)
		missingFile := filepath.Join(t.TempDir(), "does-not-exist.txt")
		opts := Options{Env: []string{
			"SOPS_AGE_KEY=" + kp1.PrivateKey,
			"SOPS_AGE_KEY_FILE=" + missingFile,
		}}
		_, err := DecryptBytesWithOptions(context.Background(), "one.sops.yaml", enc1, opts)
		if !errors.Is(err, ErrDecrypt) {
			t.Fatalf("expected ErrDecrypt when SOPS_AGE_KEY_FILE is missing, got %v", err)
		}
		if strings.Contains(err.Error(), kp1.PrivateKey) {
			t.Fatalf("error leaked inline key: %v", err)
		}
	})
}
