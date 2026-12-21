package sops

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"github.com/haiquand/drey/internal/core/declarative"
)

var envVarPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Resolver implements declarative.SecretValueResolver for sops://<relpath>#<dot.path>
// references, env://<VAR>, and plaintext pass-through. Decrypted documents are
// cached per canonical file path for the lifetime of the resolver.
type Resolver struct {
	repoRoot string
	opts     Options
	getenv   func(string) string

	mu    sync.Mutex
	cache map[string]*yaml.Node
}

var _ declarative.SecretValueResolver = (*Resolver)(nil)

// NewResolver creates a Resolver confined to repoRoot.
func NewResolver(repoRoot string, opts ...Options) (*Resolver, error) {
	if strings.TrimSpace(repoRoot) == "" {
		return nil, fmt.Errorf("%w: repository root must not be empty", ErrInvalidReference)
	}
	absRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		return nil, fmt.Errorf("sops: resolve repository root: %w", err)
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return nil, fmt.Errorf("sops: resolve repository root symlinks: %w", err)
	}
	info, err := os.Stat(realRoot)
	if err != nil {
		return nil, fmt.Errorf("sops: stat repository root: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("sops: repository root is not a directory")
	}
	var cfg Options
	if len(opts) > 0 {
		cfg = opts[0]
	}
	getenv := cfg.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	return &Resolver{
		repoRoot: realRoot,
		opts:     cfg,
		getenv:   getenv,
		cache:    make(map[string]*yaml.Node),
	}, nil
}

// Resolve implements declarative.SecretValueResolver.
func (r *Resolver) Resolve(ctx context.Context, raw string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	lower := strings.ToLower(raw)
	switch {
	case strings.HasPrefix(lower, "sops://"):
		return r.resolveSOPS(ctx, raw[len("sops://"):])
	case strings.HasPrefix(lower, "env://"):
		return r.resolveEnv(raw[len("env://"):])
	case strings.HasPrefix(lower, "file://"):
		return "", fmt.Errorf("%w: %w: file:// secrets are not supported", declarative.ErrSecretResolution, ErrUnsupportedScheme)
	default:
		return raw, nil
	}
}

func (r *Resolver) resolveSOPS(ctx context.Context, target string) (string, error) {
	if strings.ContainsAny(target, "\r\n\x00") {
		return "", invalidReference("reference contains control characters")
	}
	hash := strings.IndexByte(target, '#')
	if hash < 0 {
		return "", invalidReference("reference must be sops://<relpath>#<dot.path>")
	}
	relPath := target[:hash]
	dotPath := target[hash+1:]
	if strings.TrimSpace(relPath) == "" || strings.TrimSpace(dotPath) == "" {
		return "", invalidReference("reference requires both a file path and a dot path")
	}
	if strings.ContainsRune(relPath, '\\') || filepath.IsAbs(relPath) ||
		strings.HasPrefix(relPath, "/") || filepath.VolumeName(relPath) != "" {
		return "", fmt.Errorf("%w: %w: %w", declarative.ErrSecretResolution, declarative.ErrInvalidSecretURI, ErrPathEscape)
	}
	cleanRel := filepath.Clean(filepath.FromSlash(relPath))
	if cleanRel == "." || cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %w: %w", declarative.ErrSecretResolution, declarative.ErrInvalidSecretURI, ErrPathEscape)
	}
	candidate := filepath.Join(r.repoRoot, cleanRel)
	if !pathInsideRoot(r.repoRoot, candidate) {
		return "", fmt.Errorf("%w: %w: %w", declarative.ErrSecretResolution, declarative.ErrInvalidSecretURI, ErrPathEscape)
	}
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", fmt.Errorf("%w: %w: sops file could not be resolved", declarative.ErrSecretResolution, ErrSecretNotFound)
	}
	if !pathInsideRoot(r.repoRoot, resolved) {
		return "", fmt.Errorf("%w: %w: %w", declarative.ErrSecretResolution, declarative.ErrInvalidSecretURI, ErrPathEscape)
	}
	info, err := os.Stat(resolved)
	if err != nil || info.IsDir() {
		return "", fmt.Errorf("%w: %w: sops file could not be resolved", declarative.ErrSecretResolution, ErrSecretNotFound)
	}

	doc, err := r.loadDocument(ctx, resolved)
	if err != nil {
		return "", err
	}
	value, err := extractDotPath(doc, dotPath)
	if err != nil {
		return "", fmt.Errorf("%w: %w", declarative.ErrSecretResolution, err)
	}
	return value, nil
}

func (r *Resolver) resolveEnv(name string) (string, error) {
	if !envVarPattern.MatchString(name) {
		return "", invalidReference("env:// reference must name a valid environment variable")
	}
	value := r.getenv(name)
	if strings.TrimSpace(value) == "" {
		return "", fmt.Errorf("%w: %w", declarative.ErrSecretResolution, ErrEnvMissing)
	}
	return value, nil
}

func (r *Resolver) loadDocument(ctx context.Context, canonicalPath string) (*yaml.Node, error) {
	// Hold the mutex across decryption so concurrent Resolve calls for the same
	// file share a single sops invocation and cache entry.
	r.mu.Lock()
	defer r.mu.Unlock()
	if doc, ok := r.cache[canonicalPath]; ok {
		return doc, nil
	}
	decrypted, err := DecryptFileWithOptions(ctx, canonicalPath, r.opts)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", declarative.ErrSecretResolution, err)
	}
	decoder := yaml.NewDecoder(bytes.NewReader(decrypted))
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		// Do not include parser details that could quote decrypted content.
		return nil, fmt.Errorf("%w: %w: decrypted YAML could not be parsed", declarative.ErrSecretResolution, ErrDecrypt)
	}
	root := &document
	if root.Kind == yaml.DocumentNode {
		if len(root.Content) == 0 {
			return nil, fmt.Errorf("%w: %w: decrypted YAML is empty", declarative.ErrSecretResolution, ErrDecrypt)
		}
		root = root.Content[0]
	}
	r.cache[canonicalPath] = root
	return root, nil
}

func extractDotPath(doc *yaml.Node, dotPath string) (string, error) {
	segments := strings.Split(dotPath, ".")
	for _, segment := range segments {
		if strings.TrimSpace(segment) == "" {
			return "", fmt.Errorf("%w: %w: dot path contains an empty segment", declarative.ErrInvalidSecretURI, ErrInvalidReference)
		}
	}
	node := derefAlias(doc)
	for _, segment := range segments {
		node = derefAlias(node)
		if node == nil || node.Kind != yaml.MappingNode {
			return "", fmt.Errorf("%w: secret path is missing", ErrSecretNotFound)
		}
		var next *yaml.Node
		for i := 0; i+1 < len(node.Content); i += 2 {
			key := derefAlias(node.Content[i])
			if key != nil && key.Kind == yaml.ScalarNode && key.Value == segment {
				next = node.Content[i+1]
				break
			}
		}
		if next == nil {
			return "", fmt.Errorf("%w: secret path is missing", ErrSecretNotFound)
		}
		node = next
	}
	node = derefAlias(node)
	if node == nil || node.Kind != yaml.ScalarNode || node.Tag == "!!null" {
		return "", fmt.Errorf("%w: secret value is missing, null, or non-scalar", ErrSecretValue)
	}
	if strings.TrimSpace(node.Value) == "" {
		return "", fmt.Errorf("%w: secret value is empty", ErrSecretValue)
	}
	return node.Value, nil
}

func invalidReference(message string) error {
	return fmt.Errorf("%w: %w: %w: %s", declarative.ErrSecretResolution, declarative.ErrInvalidSecretURI, ErrInvalidReference, message)
}

func pathInsideRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." || filepath.IsAbs(rel) {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
