package declarative

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
)

// SecretValueResolver abstracts repository password and hook secret resolution.
// M3.9 supports plaintext values; reserved URI schemes are recognized and
// rejected with an explicit "reserved for M5" message until GitOps/SOPS lands.
type SecretValueResolver interface {
	Resolve(ctx context.Context, raw string) (string, error)
}

// SecretValueResolverFunc adapts a function to SecretValueResolver.
type SecretValueResolverFunc func(ctx context.Context, raw string) (string, error)

// Resolve implements SecretValueResolver.
func (f SecretValueResolverFunc) Resolve(ctx context.Context, raw string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return f(ctx, raw)
}

// DefaultSecretResolver treats plaintext values as pass-through, resolves
// env:// references restricted to the DREY_SECRET_* allowlist, and recognizes
// the reserved sops:// and file:// URI schemes. Reserved URI schemes return a
// clear error instead of leaking the raw value into a backend.
type DefaultSecretResolver struct{}

// Resolve implements SecretValueResolver.
func (DefaultSecretResolver) Resolve(ctx context.Context, raw string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	lower := strings.ToLower(raw)
	switch {
	case strings.HasPrefix(lower, "sops://"):
		target := raw[len("sops://"):]
		if strings.TrimSpace(target) == "" {
			return "", fmt.Errorf("%w: %w: sops:// reference is missing a target; SOPS decryption is reserved for M5 (待 M5 启用)",
				ErrSecretResolution, ErrInvalidSecretURI)
		}
		if strings.ContainsAny(target, "\r\n\x00") {
			return "", fmt.Errorf("%w: %w: sops:// reference contains control characters; SOPS decryption is reserved for M5 (待 M5 启用)",
				ErrSecretResolution, ErrInvalidSecretURI)
		}
		return "", fmt.Errorf("%w: %w: sops:// decryption is reserved for M5 (待 M5 启用)",
			ErrSecretResolution, ErrSecretReserved)
	case strings.HasPrefix(lower, "env://"):
		name := raw[len("env://"):]
		if !IsAllowedEnvSecretName(name) {
			return "", fmt.Errorf("%w: %w: env:// reference must name an allowed uppercase %s* environment variable",
				ErrSecretResolution, ErrInvalidSecretURI, EnvSecretPrefix)
		}
		value := os.Getenv(name)
		if strings.TrimSpace(value) == "" {
			return "", fmt.Errorf("%w: %w: env:// environment variable is missing or empty",
				ErrSecretResolution, ErrInvalidSecretURI)
		}
		return value, nil
	case strings.HasPrefix(lower, "file://"):
		path := raw[len("file://"):]
		if strings.TrimSpace(path) == "" || strings.ContainsAny(path, "\r\n\x00") {
			return "", fmt.Errorf("%w: %w: file:// reference must point to a valid file",
				ErrSecretResolution, ErrInvalidSecretURI)
		}
		return "", fmt.Errorf("%w: %w: file:// secret resolution is reserved for M5 (待 M5 启用)",
			ErrSecretResolution, ErrSecretReserved)
	default:
		return raw, nil
	}
}

// ResolveSecret resolves a raw secret value through resolver (or the default
// M3.9 resolver when nil). Callers must treat the returned plaintext as
// transient and never log or persist it unsealed.
func ResolveSecret(ctx context.Context, raw string, resolver SecretValueResolver) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if resolver == nil {
		resolver = DefaultSecretResolver{}
	}
	return resolver.Resolve(ctx, raw)
}

var envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
