package sops

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/haiquand/drey/internal/core/declarative"
)

const encryptedFixture = `repositories:
  password: ENC[AES256_GCM,data:abc,type:str]
sops:
  age:
    - recipient: age1example
      enc: |
        -----BEGIN AGE ENCRYPTED FILE-----
        example
        -----END AGE ENCRYPTED FILE-----
  version: 3.8.1
  lastmodified: "2026-01-01T00:00:00Z"
  mac: ENC[AES256_GCM,data:mac,type:str]
`

const decryptedFixture = `repositories:
  password: "s3cr3t-value"
hooks:
  secret: "hook-secret"
nested:
  list:
    - one
  number: 42
  empty: ""
  nothing: null
`

func writeMockSops(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mock-sops")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("WriteFile(mock sops) error = %v", err)
	}
	return path
}

func successScript() string {
	return `#!/bin/sh
printf '%s\n' "$1|$2|$3" >> "$MOCK_SOPS_LOG"
cat "$MOCK_SOPS_OUTPUT"
`
}

func failureScript() string {
	return `#!/bin/sh
printf '%s\n' "$1|$2|$3" >> "$MOCK_SOPS_LOG"
printf 'DECRYPTED_STDOUT_SECRET_DO_NOT_LEAK\n'
printf 'DECRYPTED_STDERR_SECRET_DO_NOT_LEAK\n' >&2
exit 7
`
}

func writeFixtureFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll(%s) error = %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(%s) error = %v", path, err)
	}
	return path
}

func TestIsSOPSYAMLDetection(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want bool
	}{
		{"full standard metadata", encryptedFixture, true},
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
	raw := []byte("version: 1\nrepositories:\n  - name: plain\n")
	got, err := DecryptBytesWithOptions(context.Background(), "/does/not/matter.yaml", raw, Options{SopsBinary: "/nonexistent/sops"})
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
	path := writeFixtureFile(t, dir, "plain.yaml", string(raw))
	fileGot, err := DecryptFileWithOptions(context.Background(), path, Options{SopsBinary: "/nonexistent/sops"})
	if err != nil || string(fileGot) != string(raw) {
		t.Fatalf("DecryptFile(non-SOPS) = %q, %v", fileGot, err)
	}
}

func TestDecryptFileInMemoryAndRedactsErrors(t *testing.T) {
	dir := t.TempDir()
	encryptedPath := writeFixtureFile(t, dir, "secrets.yaml", encryptedFixture)
	outputPath := writeFixtureFile(t, dir, "decrypted.out", decryptedFixture)
	logPath := filepath.Join(dir, "invocations.log")

	okScript := writeMockSops(t, successScript())
	opts := Options{
		SopsBinary: okScript,
		Env: []string{
			"MOCK_SOPS_LOG=" + logPath,
			"MOCK_SOPS_OUTPUT=" + outputPath,
		},
	}
	got, err := DecryptFileWithOptions(context.Background(), encryptedPath, opts)
	if err != nil {
		t.Fatalf("DecryptFileWithOptions() error = %v", err)
	}
	if string(got) != decryptedFixture {
		t.Fatalf("decrypted output mismatch:\n%s", got)
	}
	logData, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile(log) error = %v", err)
	}
	wantLog := "-d|--|" + encryptedPath + "\n"
	if string(logData) != wantLog {
		t.Fatalf("mock sops args log = %q, want %q", logData, wantLog)
	}

	badScript := writeMockSops(t, failureScript())
	_, err = DecryptBytesWithOptions(context.Background(), encryptedPath, []byte(encryptedFixture), Options{
		SopsBinary: badScript,
		Env:        []string{"MOCK_SOPS_LOG=" + logPath},
	})
	if err == nil {
		t.Fatal("DecryptBytesWithOptions(failing sops) unexpectedly succeeded")
	}
	if !errors.Is(err, ErrDecrypt) {
		t.Fatalf("failing sops error = %v, want ErrDecrypt", err)
	}
	if msg := err.Error(); strings.Contains(msg, "DECRYPTED_STDOUT_SECRET") ||
		strings.Contains(msg, "DECRYPTED_STDERR_SECRET") || strings.Contains(msg, "s3cr3t-value") {
		t.Fatalf("failing sops error leaked decrypted/stderr content: %v", err)
	}
}

func TestResolverSOPSSDotPathCacheAndValidation(t *testing.T) {
	dir := t.TempDir()
	writeFixtureFile(t, dir, "secrets/app.yaml", encryptedFixture)
	writeFixtureFile(t, dir, "secrets/second.yaml", encryptedFixture)
	outputPath := writeFixtureFile(t, dir, "decrypted.out", decryptedFixture)
	logPath := filepath.Join(dir, "invocations.log")
	script := writeMockSops(t, successScript())
	opts := Options{
		SopsBinary: script,
		Env: []string{
			"MOCK_SOPS_LOG=" + logPath,
			"MOCK_SOPS_OUTPUT=" + outputPath,
		},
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
	logData, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile(log) error = %v", err)
	}
	if lines := strings.Count(string(logData), "\n"); lines != 1 {
		t.Fatalf("sops invocations for one cached file = %d, want 1\nlog: %s", lines, logData)
	}

	// A different file is decrypted once and cached independently.
	if got, err := resolver.Resolve(ctx, "sops://secrets/second.yaml#repositories.password"); err != nil || got != "s3cr3t-value" {
		t.Fatalf("Resolve(second file) = %q, %v", got, err)
	}
	logData, err = os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile(log) error = %v", err)
	}
	if lines := strings.Count(string(logData), "\n"); lines != 2 {
		t.Fatalf("sops invocations after second file = %d, want 2\nlog: %s", lines, logData)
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

func TestResolverConcurrentCacheSingleInvocation(t *testing.T) {
	dir := t.TempDir()
	writeFixtureFile(t, dir, "secrets/app.yaml", encryptedFixture)
	outputPath := writeFixtureFile(t, dir, "decrypted.out", decryptedFixture)
	logPath := filepath.Join(dir, "invocations.log")
	script := writeMockSops(t, successScript())
	resolver, err := NewResolver(dir, Options{
		SopsBinary: script,
		Env: []string{
			"MOCK_SOPS_LOG=" + logPath,
			"MOCK_SOPS_OUTPUT=" + outputPath,
		},
	})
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
	logData, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile(log) error = %v", err)
	}
	if lines := strings.Count(string(logData), "\n"); lines != 1 {
		t.Fatalf("concurrent sops invocations = %d, want 1\nlog: %s", lines, logData)
	}
}

func TestResolverEnvPlaintextAndUnsupportedScheme(t *testing.T) {
	dir := t.TempDir()
	env := map[string]string{
		"DREY_SECRET_PASSWORD":     "env-secret",
		"DREY_SECRET_EMPTY":        "   ",
		"DREY_MASTER_KEY":          "master-secret",
		"DREY_MASTER_KEY_FILE":     "/tmp/master-key",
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
		{"env://DREY_MASTER_KEY", ErrInvalidReference},
		{"env://DREY_MASTER_KEY_FILE", ErrInvalidReference},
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
	base := t.TempDir()
	repoDir := filepath.Join(base, "repo")
	outsideDir := filepath.Join(base, "outside")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(repo) error = %v", err)
	}
	writeFixtureFile(t, outsideDir, "secret.yaml", encryptedFixture)
	writeFixtureFile(t, repoDir, "secrets/inside.yaml", encryptedFixture)
	outsideFile := filepath.Join(outsideDir, "secret.yaml")
	if err := os.Symlink(outsideFile, filepath.Join(repoDir, "secrets", "link.yaml")); err != nil {
		t.Fatalf("Symlink(file) error = %v", err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(repoDir, "linked-dir")); err != nil {
		t.Fatalf("Symlink(dir) error = %v", err)
	}

	logPath := filepath.Join(base, "invocations.log")
	outputPath := writeFixtureFile(t, base, "decrypted.out", decryptedFixture)
	script := writeMockSops(t, successScript())
	resolver, err := NewResolver(repoDir, Options{
		SopsBinary: script,
		Env: []string{
			"MOCK_SOPS_LOG=" + logPath,
			"MOCK_SOPS_OUTPUT=" + outputPath,
		},
	})
	if err != nil {
		t.Fatalf("NewResolver() error = %v", err)
	}
	ctx := context.Background()

	// Sanity check the in-root path works.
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
	logData, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile(log) error = %v", err)
	}
	if lines := strings.Count(string(logData), "\n"); lines != 1 {
		t.Fatalf("escaped paths should be rejected before sops: invocations = %d, want 1\nlog: %s", lines, logData)
	}
}

func TestResolverRedactsSopsFailure(t *testing.T) {
	dir := t.TempDir()
	writeFixtureFile(t, dir, "secret.yaml", encryptedFixture)
	badScript := writeMockSops(t, failureScript())
	logPath := filepath.Join(dir, "invocations.log")
	resolver, err := NewResolver(dir, Options{
		SopsBinary: badScript,
		Env:        []string{"MOCK_SOPS_LOG=" + logPath},
	})
	if err != nil {
		t.Fatalf("NewResolver() error = %v", err)
	}
	_, err = resolver.Resolve(context.Background(), "sops://secret.yaml#repositories.password")
	if err == nil || !errors.Is(err, ErrDecrypt) || !errors.Is(err, declarative.ErrSecretResolution) {
		t.Fatalf("Resolve(failing sops) error = %v, want ErrDecrypt + ErrSecretResolution", err)
	}
	if msg := err.Error(); strings.Contains(msg, "DECRYPTED_STDOUT_SECRET") ||
		strings.Contains(msg, "DECRYPTED_STDERR_SECRET") || strings.Contains(msg, "s3cr3t-value") {
		t.Fatalf("Resolve error leaked decrypted/stderr content: %v", err)
	}
}

func TestRealSopsAndAgeIntegration(t *testing.T) {
	sopsPath, err := exec.LookPath("sops")
	if err != nil {
		t.Skip("sops not available")
	}
	if _, err := exec.LookPath("age"); err != nil {
		t.Skip("age not available")
	}
	ageKeygen, err := exec.LookPath("age-keygen")
	if err != nil {
		t.Skip("age-keygen not available")
	}

	dir := t.TempDir()
	keyPath := filepath.Join(dir, "age-key.txt")
	gen := exec.CommandContext(context.Background(), ageKeygen, "-o", keyPath)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("age-keygen error = %v: %s", err, out)
	}
	identity, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatalf("read age key error = %v", err)
	}
	recipientCmd := exec.CommandContext(context.Background(), ageKeygen, "-y", keyPath)
	recipientBytes, err := recipientCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("age-keygen -y error = %v: %s", err, recipientBytes)
	}
	recipient := strings.TrimSpace(string(recipientBytes))

	const plainYAML = `version: 1
repositories:
  - name: real-sops-repo
    type: local
    location: /srv/real-sops
    password: real-sops-password-123
`
	plainPath := writeFixtureFile(t, dir, "plain.yaml", plainYAML)
	encryptedPath := filepath.Join(dir, "encrypted.yaml")
	encrypt := exec.CommandContext(context.Background(), sopsPath,
		"--encrypt", "--age", recipient, "--input-type", "yaml", "--output-type", "yaml", plainPath)
	encryptedBytes, err := encrypt.CombinedOutput()
	if err != nil {
		t.Fatalf("sops encrypt error = %v: %s", err, encryptedBytes)
	}
	if err := os.WriteFile(encryptedPath, encryptedBytes, 0o644); err != nil {
		t.Fatalf("write encrypted file error = %v", err)
	}
	if !IsSOPSYAML(encryptedBytes) {
		t.Fatalf("real sops output was not detected as SOPS YAML:\n%s", encryptedBytes)
	}

	opts := Options{
		SopsBinary: sopsPath,
		Env:        []string{"SOPS_AGE_KEY=" + strings.TrimSpace(string(identity))},
	}
	decrypted, err := DecryptFileWithOptions(context.Background(), encryptedPath, opts)
	if err != nil {
		t.Fatalf("DecryptFileWithOptions(real sops) error = %v", err)
	}
	if strings.Contains(string(decrypted), "sops:") {
		t.Fatalf("real sops decrypted output still contains sops metadata:\n%s", decrypted)
	}
	parsedDecrypted, err := declarative.ParseFile("decrypted.yaml", decrypted)
	if err != nil {
		t.Fatalf("ParseFile(real sops decrypted output) error = %v\n%s", err, decrypted)
	}
	if len(parsedDecrypted.Repositories) != 1 ||
		parsedDecrypted.Repositories[0].Name != "real-sops-repo" ||
		parsedDecrypted.Repositories[0].Password != "real-sops-password-123" {
		t.Fatalf("real sops decrypted bundle = %+v", parsedDecrypted.Repositories)
	}
	resolverPlainPath := writeFixtureFile(t, dir, "resolver-plain.yaml", "database:\n  password: real-sops-password-123\n")
	resolverEncryptedPath := filepath.Join(dir, "resolver-encrypted.yaml")
	resolverEncrypt := exec.CommandContext(context.Background(), sopsPath,
		"--encrypt", "--age", recipient, "--input-type", "yaml", "--output-type", "yaml", resolverPlainPath)
	resolverEncryptedBytes, err := resolverEncrypt.CombinedOutput()
	if err != nil {
		t.Fatalf("sops encrypt resolver fixture error = %v: %s", err, resolverEncryptedBytes)
	}
	if err := os.WriteFile(resolverEncryptedPath, resolverEncryptedBytes, 0o644); err != nil {
		t.Fatalf("write resolver encrypted file error = %v", err)
	}
	resolver, err := NewResolver(dir, Options{
		SopsBinary: sopsPath,
		Env:        []string{"SOPS_AGE_KEY=" + strings.TrimSpace(string(identity))},
	})
	if err != nil {
		t.Fatalf("NewResolver() error = %v", err)
	}
	if got, err := resolver.Resolve(context.Background(), "sops://resolver-encrypted.yaml#database.password"); err != nil || got != "real-sops-password-123" {
		t.Fatalf("Resolver(real sops/age) = %q, %v", got, err)
	}

	// Whole-file preprocessor integration with declarative scanner.
	scanDir := filepath.Join(dir, "bundle")
	if err := os.MkdirAll(scanDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(bundle) error = %v", err)
	}
	bundleEncrypted := writeFixtureFile(t, scanDir, "bundle.yaml", string(encryptedBytes))
	_ = bundleEncrypted
	bundle, err := declarative.ScanDirWithOptions(scanDir, declarative.ValidationOptions{
		Resolver: resolver,
		FilePreprocessor: func(ctx context.Context, absPath string, raw []byte) ([]byte, error) {
			return DecryptBytesWithOptions(ctx, absPath, raw, opts)
		},
	})
	if err != nil {
		t.Fatalf("ScanDirWithOptions(real SOPS bundle) error = %v", err)
	}
	if len(bundle.Repositories) != 1 || bundle.Repositories[0].Name != "real-sops-repo" ||
		bundle.Repositories[0].Password != "real-sops-password-123" {
		t.Fatalf("bundle from real SOPS file = %+v", bundle.Repositories)
	}
}
