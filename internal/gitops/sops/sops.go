// Package sops implements in-memory SOPS/age decryption for whole-file YAML and
// declarative SecretValueResolver references. Decrypted bytes never leave
// memory: they are never written to temp files, logged, or included in errors.
package sops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/haiquand/drey/internal/execobs"
)

// DefaultSopsBinary is the sops executable looked up on PATH.
const DefaultSopsBinary = "sops"

// Package errors. Messages never include decrypted values or raw stderr.
var (
	// ErrDecrypt reports that sops failed or produced undecodable output.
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

// Options configures sops execution and environment lookup. The zero value uses
// the sops binary on PATH and the process environment plus os.Getenv.
type Options struct {
	// SopsBinary overrides the sops executable path (useful in tests).
	SopsBinary string
	// Env entries are appended to the process environment for sops child
	// processes, for example "SOPS_AGE_KEY=AGE-SECRET-KEY-...".
	Env []string
	// Getenv overrides os.Getenv for env:// resolution.
	Getenv func(string) string
	// Logger receives DEBUG-level sanitized exec traces when enabled. Nil
	// disables command tracing. Environment values are never logged.
	Logger *slog.Logger
}

func (o Options) binary() string {
	if value := strings.TrimSpace(o.SopsBinary); value != "" {
		return value
	}
	return DefaultSopsBinary
}

// sopsMetadataKeys are standard top-level keys under a SOPS `sops` mapping.
var sopsMetadataKeys = map[string]struct{}{
	"age":               {},
	"version":           {},
	"mac":               {},
	"lastmodified":      {},
	"pgp":               {},
	"kms":               {},
	"gcp_kms":           {},
	"azure_keyvault":    {},
	"hc_vault":          {},
	"unencrypted_regex": {},
	"encrypted_regex":   {},
	"encrypted_suffix":  {},
	"shamir_threshold":  {},
	"key_groups":        {},
}

// IsSOPSYAML reports whether raw YAML contains a top-level sops mapping with
// standard SOPS metadata. It parses YAML structurally instead of substring
// matching and returns false for malformed or non-SOPS documents.
func IsSOPSYAML(raw []byte) bool {
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		return false
	}
	root := &document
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

// DecryptFileWithOptions is DecryptFile with explicit sops options.
func DecryptFileWithOptions(ctx context.Context, filePath string, opts Options) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	raw, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("sops: read %s: %w", filepath.Base(filePath), err)
	}
	return DecryptBytesWithOptions(ctx, filePath, raw, opts)
}

// DecryptBytes decrypts raw SOPS YAML bytes in memory using filePath as the
// on-disk input to `sops -d`. Non-SOPS input is returned as a copy unchanged.
func DecryptBytes(ctx context.Context, filePath string, raw []byte) ([]byte, error) {
	return DecryptBytesWithOptions(ctx, filePath, raw, Options{})
}

// DecryptBytesWithOptions is DecryptBytes with explicit sops options.
func DecryptBytesWithOptions(ctx context.Context, filePath string, raw []byte, opts Options) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !IsSOPSYAML(raw) {
		out := make([]byte, len(raw))
		copy(out, raw)
		return out, nil
	}
	if strings.TrimSpace(filePath) == "" {
		return nil, fmt.Errorf("%w: file path is empty", ErrDecrypt)
	}
	// Explicit argument slice: no shell interpolation.
	bin := opts.binary()
	args := []string{"-d", "--", filePath}
	trace := execobs.Begin(ctx, opts.Logger, bin, args, "")
	cmd := exec.CommandContext(ctx, bin, args...)
	if len(opts.Env) > 0 {
		cmd.Env = append(os.Environ(), opts.Env...)
	}
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	// Discard stderr entirely: sops diagnostics may contain encrypted metadata
	// or decrypted snippets, and must never reach logs or returned errors.
	cmd.Stderr = io.Discard
	err := cmd.Run()
	trace.Done(cmd, err)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("%w: %w", ErrDecrypt, ctxErr)
		}
		// Only the process exit status is surfaced; no stderr or stdout.
		return nil, fmt.Errorf("%w: %v", ErrDecrypt, err)
	}
	out := make([]byte, stdout.Len())
	copy(out, stdout.Bytes())
	return out, nil
}

func derefAlias(node *yaml.Node) *yaml.Node {
	for node != nil && node.Kind == yaml.AliasNode && node.Alias != nil {
		node = node.Alias
	}
	return node
}
