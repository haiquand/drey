// Package sops implements pure-Go, in-memory SOPS+age decryption for whole-file
// YAML documents and declarative SecretValueResolver references. Decrypted
// bytes never leave memory: no external sops/age binary is executed, no temp
// files are written, and plaintext/keys are never logged or included in errors.
package sops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/haiquand/drey/internal/redact"
)

// Package errors. Messages never include decrypted values, ciphertext, or keys.
var (
	// ErrDecrypt reports that SOPS decryption or integrity verification failed.
	ErrDecrypt = errors.New("sops: decrypt failed")
	// ErrInvalidReference reports a malformed sops:// or env:// reference.
	ErrInvalidReference = errors.New("sops: invalid secret reference")
	// ErrPathEscape reports a sops:// path outside the configured repository root.
	ErrPathEscape = errors.New("sops: secret path escapes repository root")
	// ErrSecretNotFound reports a missing dot-path in a decrypted document.
	ErrSecretNotFound = errors.New("sops: secret path not found")
	// ErrSecretValue reports a null, non-scalar or empty secret value.
	ErrSecretValue = errors.New("sops: secret value is not a non-empty scalar")
	// ErrEnvMissing reports an unset or empty env:// environment variable.
	ErrEnvMissing = errors.New("sops: environment variable is missing or empty")
	// ErrUnsupportedScheme reports a reserved but unsupported URI scheme.
	ErrUnsupportedScheme = errors.New("sops: unsupported secret URI scheme")
)

// Options configures in-process SOPS/age decryption and environment lookup.
// The zero value reads age identities from the process environment
// (SOPS_AGE_KEY / SOPS_AGE_KEY_FILE) and uses os.Getenv for env:// lookups.
//
// Age identity loading merges SOPS_AGE_KEY and SOPS_AGE_KEY_FILE (with
// Options.Env overriding the matching process environment variable per source,
// and never calling os.Setenv). SOPS_AGE_KEY_CMD and SSH keys are intentionally
// not supported.
type Options struct {
	// Env provides in-process KEY=VALUE overrides (for example
	// "SOPS_AGE_KEY=AGE-SECRET-KEY-..." or "SOPS_AGE_KEY_FILE=/path/keys.txt").
	// Entries take precedence over the process environment and never mutate
	// os.Environ. Values are never logged or returned in errors.
	Env []string
	// Getenv overrides os.Getenv for env:// resolution.
	Getenv func(string) string
	// Logger receives DEBUG-level sanitized decryption traces when enabled.
	// Nil disables tracing. Plaintext, ciphertext, key material, and env
	// values are never logged.
	Logger *slog.Logger
}

// sopsMetadataKeys are standard top-level keys under a SOPS `sops` mapping.
var sopsMetadataKeys = map[string]struct{}{
	"age":                       {},
	"version":                   {},
	"mac":                       {},
	"lastmodified":              {},
	"pgp":                       {},
	"kms":                       {},
	"gcp_kms":                   {},
	"azure_keyvault":            {},
	"hc_vault":                  {},
	"hckms":                     {},
	"unencrypted_regex":         {},
	"encrypted_regex":           {},
	"encrypted_suffix":          {},
	"unencrypted_suffix":        {},
	"encrypted_comment_regex":   {},
	"unencrypted_comment_regex": {},
	"mac_only_encrypted":        {},
	"shamir_threshold":          {},
	"key_groups":                {},
}

// IsSOPSYAML reports whether any document in raw YAML contains a top-level sops
// mapping with standard SOPS metadata. It parses YAML structurally across all
// documents until io.EOF instead of substring matching, and returns false for
// malformed or non-SOPS documents.
func IsSOPSYAML(raw []byte) bool {
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	for {
		var document yaml.Node
		if err := decoder.Decode(&document); err != nil {
			if errors.Is(err, io.EOF) {
				return false
			}
			return false
		}
		if hasTopLevelSOPSMetadata(&document) {
			return true
		}
	}
}

func hasTopLevelSOPSMetadata(document *yaml.Node) bool {
	root := document
	if root.Kind == yaml.DocumentNode {
		if len(root.Content) == 0 {
			return false
		}
		root = root.Content[0]
	}
	root = derefAlias(root)
	if root == nil || root.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		key := derefAlias(root.Content[i])
		if key == nil || key.Kind != yaml.ScalarNode || key.Value != "sops" {
			continue
		}
		value := derefAlias(root.Content[i+1])
		if value == nil || value.Kind != yaml.MappingNode {
			return false
		}
		for j := 0; j+1 < len(value.Content); j += 2 {
			metaKey := derefAlias(value.Content[j])
			if metaKey != nil && metaKey.Kind == yaml.ScalarNode {
				if _, ok := sopsMetadataKeys[metaKey.Value]; ok {
					return true
				}
			}
		}
		return false
	}
	return false
}

// DecryptFile reads a YAML file and decrypts it in memory when it is SOPS
// encrypted. Non-SOPS files are returned unchanged.
func DecryptFile(ctx context.Context, filePath string) ([]byte, error) {
	return DecryptFileWithOptions(ctx, filePath, Options{})
}

// DecryptFileWithOptions is DecryptFile with explicit options.
func DecryptFileWithOptions(ctx context.Context, filePath string, opts Options) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	raw, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("sops: read %s: %w", redact.Patterns(filepath.Base(filePath)), err)
	}
	return DecryptBytesWithOptions(ctx, filePath, raw, opts)
}

// DecryptBytes decrypts raw SOPS YAML bytes in memory. filePath is used only
// for sanitized DEBUG trace labels (base filename). Non-SOPS input is returned
// as a copy unchanged.
func DecryptBytes(ctx context.Context, filePath string, raw []byte) ([]byte, error) {
	return DecryptBytesWithOptions(ctx, filePath, raw, Options{})
}

// DecryptBytesWithOptions is DecryptBytes with explicit options.
func DecryptBytesWithOptions(ctx context.Context, filePath string, raw []byte, opts Options) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !IsSOPSYAML(raw) {
		out := make([]byte, len(raw))
		copy(out, raw)
		return out, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDecrypt, err)
	}
	started := time.Now()
	baseName := sanitizeFileLabel(filePath)
	out, err := decryptYAML(ctx, raw, opts)
	logDecryptTrace(ctx, opts.Logger, baseName, time.Since(started), err)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("%w: %w", ErrDecrypt, ctxErr)
		}
		return nil, err
	}
	return out, nil
}

func sanitizeFileLabel(filePath string) string {
	trimmed := strings.TrimSpace(filePath)
	if trimmed == "" {
		return ""
	}
	return redact.Patterns(filepath.Base(trimmed))
}

func logDecryptTrace(ctx context.Context, logger *slog.Logger, fileLabel string, elapsed time.Duration, err error) {
	if logger == nil || !logger.Enabled(ctx, slog.LevelDebug) {
		return
	}
	attrs := []slog.Attr{
		slog.String("file", fileLabel),
		slog.Int64("duration_ms", elapsed.Milliseconds()),
		slog.Bool("ok", err == nil),
	}
	if err != nil {
		// Error messages produced by decryptYAML are already redacted and free
		// of secret/key/ciphertext material; pass through redact.Patterns as a
		// defense-in-depth guarantee.
		attrs = append(attrs, slog.String("error", redact.Patterns(err.Error())))
	}
	logger.LogAttrs(ctx, slog.LevelDebug, "sops.decrypt", attrs...)
}

func derefAlias(node *yaml.Node) *yaml.Node {
	// Guard against cyclic aliases in adversarial YAML inputs.
	for i := 0; i < 64 && node != nil && node.Kind == yaml.AliasNode && node.Alias != nil; i++ {
		node = node.Alias
	}
	return node
}
