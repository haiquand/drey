package declarative

import (
	"regexp"
	"strings"
)

const (
	// EnvSecretPrefix is the only environment-variable namespace that env://
	// secret references may resolve. Matching is exact and uppercase, following
	// POSIX/Docker environment-variable conventions.
	EnvSecretPrefix = "DREY_SECRET_"
)

// forbiddenEnvSecretPrefixes are denied before the allowlist is considered so
// an env:// reference can never resolve Drey's own authority material
// (encryption key, setup token, Agent credentials, legacy admin token or SOPS
// age keys), even if a future allowlist change accidentally widens.
var forbiddenEnvSecretPrefixes = []string{
	"DREY_ENCRYPTION_KEY",
	"DREY_ADMIN_TOKEN",
	"SOPS_AGE_KEY",
	"DREY_SETUP_TOKEN",
	"DREY_AGENT_TOKEN",
	"DREY_AGENT_TOKEN_FILE",
}

// envSecretNamePattern enforces the exact uppercase DREY_SECRET_* namespace.
// Lowercase variants are rejected rather than folded so a reference cannot
// alias a differently-cased host environment variable.
var envSecretNamePattern = regexp.MustCompile(`^DREY_SECRET_[A-Z0-9_]+$`)

// IsAllowedEnvSecretName reports whether name may be resolved through an
// env:// secret reference. Only exact uppercase DREY_SECRET_* names are
// allowed and the hardcoded authority-variable blacklist is always denied.
func IsAllowedEnvSecretName(name string) bool {
	if !envNamePattern.MatchString(name) {
		return false
	}
	for _, prefix := range forbiddenEnvSecretPrefixes {
		if strings.HasPrefix(name, prefix) {
			return false
		}
	}
	return envSecretNamePattern.MatchString(name)
}
