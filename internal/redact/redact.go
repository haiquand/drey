// Package redact centralizes secret, credential, token, and URL redaction
// across Drey. It uses only the Go standard library so it can be imported by
// internal/core, cmd/agent, internal/execobs, internal/api, internal/agenthub,
// internal/gitops/*, and cmd/server without violating architecture boundaries.
package redact

import (
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// Mask is the canonical replacement string for redacted values.
const Mask = "***"

// TokenPrefixes lists all Drey bearer/session/repo/agent token schemes that
// must never appear unredacted in logs, errors, or persisted diagnostics.
var TokenPrefixes = []string{
	"drey_ag_",
	"drey_ep_",
	"drey_rp_",
	"drey_pat_",
	"drey_sess_",
	"drey_join_",
}

var (
	urlUserInfoPattern = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.\-]*://)[^\s/@'"` + "`" + `]+@`)
	tokenPattern       = regexp.MustCompile(`(?i)(drey_(?:ag|ep|rp|pat|sess|join)_[A-Za-z0-9._~+/=%\-]+|gh[pousr]_[A-Za-z0-9]{16,}|github_pat_[A-Za-z0-9_]{16,}|glpat-[A-Za-z0-9_\-]{16,}|AGE-SECRET-KEY-[A-Z0-9]+)`)
	authHeaderPattern  = regexp.MustCompile(`(?i)(authorization\s*:\s*)[^\r\n]+`)
	gitConfigPattern   = regexp.MustCompile(`(?i)(git_config_value_0=)[^\r\n]+`)
	secretEnvPattern   = regexp.MustCompile(`(?i)([A-Z0-9_]*(?:PASSWORD|TOKEN|SECRET|AGE_KEY|MASTER_KEY|ENCRYPTION_KEY)[A-Z0-9_]*=)[^\s"',;]+`)
	sopsRefPattern     = regexp.MustCompile(`(?i)sops://[^\s"']+`)
)

// Patterns removes credential-shaped substrings from text: URL userinfo,
// known Drey/GitHub/GitLab/age tokens, full-line Authorization headers,
// git_config_value_0 values, sensitive env assignments, and sops:// references.
// Fast marker checks skip regex scans when large outputs (for example 16+ MB
// restic logs) contain none of a pattern's required literals.
func Patterns(text string) string {
	if text == "" {
		return text
	}
	out := text
	hasScheme := strings.Contains(out, "://")
	if hasScheme && strings.Contains(out, "@") {
		out = urlUserInfoPattern.ReplaceAllString(out, "${1}"+Mask+"@")
	}
	if hasTokenCandidate(out) {
		out = tokenPattern.ReplaceAllString(out, Mask)
	}
	if strings.Contains(out, ":") && containsFoldASCII(out, "authorization") {
		out = authHeaderPattern.ReplaceAllString(out, "${1}"+Mask)
	}
	hasEq := strings.Contains(out, "=")
	if hasEq && containsFoldASCII(out, "git_config_value_0=") {
		out = gitConfigPattern.ReplaceAllString(out, "${1}"+Mask)
	}
	if hasEq && hasSecretEnvCandidate(out) {
		out = secretEnvPattern.ReplaceAllString(out, "${1}"+Mask)
	}
	if hasScheme && containsFoldASCII(out, "sops://") {
		out = sopsRefPattern.ReplaceAllString(out, Mask)
	}
	return out
}

func hasTokenCandidate(s string) bool {
	return containsFoldASCII(s, "drey_") ||
		containsFoldASCII(s, "ghp_") ||
		containsFoldASCII(s, "gho_") ||
		containsFoldASCII(s, "ghu_") ||
		containsFoldASCII(s, "ghs_") ||
		containsFoldASCII(s, "ghr_") ||
		containsFoldASCII(s, "github_pat_") ||
		containsFoldASCII(s, "glpat-") ||
		containsFoldASCII(s, "age-secret-key-")
}

func hasSecretEnvCandidate(s string) bool {
	return containsFoldASCII(s, "password") ||
		containsFoldASCII(s, "token") ||
		containsFoldASCII(s, "secret") ||
		containsFoldASCII(s, "age_key") ||
		containsFoldASCII(s, "master_key") ||
		containsFoldASCII(s, "encryption_key")
}

// containsFoldASCII reports whether s contains needle (ASCII lowercase) using
// case-insensitive ASCII matching without allocating a lowercased copy of s.
func containsFoldASCII(s, needle string) bool {
	n := len(needle)
	if n == 0 {
		return true
	}
	if len(s) < n {
		return false
	}
	first := needle[0]
	firstUpper := first
	if first >= 'a' && first <= 'z' {
		firstUpper = first - ('a' - 'A')
	}
	limit := len(s) - n
	for i := 0; i <= limit; i++ {
		c := s[i]
		if c != first && c != firstUpper {
			continue
		}
		match := true
		for j := 1; j < n; j++ {
			sc := s[i+j]
			if sc >= 'A' && sc <= 'Z' {
				sc += 'a' - 'A'
			}
			if sc != needle[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// Values replaces every non-empty exact secret in text with Mask after
// de-duplicating and sorting by descending length. Replacing longest values
// first ensures overlapping secrets never leave fragments behind.
func Values(text string, secrets ...string) string {
	if text == "" || len(secrets) == 0 {
		return text
	}
	ordered := uniqueLongestFirst(secrets)
	out := text
	for _, secret := range ordered {
		out = strings.ReplaceAll(out, secret, Mask)
	}
	return out
}

// Secrets removes both exact secret values (longest-first after deduplication)
// and credential-shaped patterns. Exact values are replaced before pattern
// matching so a secret that embeds a token-like substring is masked as a whole.
func Secrets(text string, secrets ...string) string {
	if text == "" {
		return text
	}
	out := Values(text, secrets...)
	return Patterns(out)
}

// SecretsBytes is the []byte convenience form of Secrets.
func SecretsBytes(text string, secrets ...[]byte) string {
	if text == "" {
		return text
	}
	if len(secrets) == 0 {
		return Patterns(text)
	}
	values := make([]string, 0, len(secrets))
	for _, secret := range secrets {
		if len(secret) > 0 {
			values = append(values, string(secret))
		}
	}
	return Secrets(text, values...)
}

// ExpandedSecrets returns each non-empty secret together with its common
// URL-escaped and URL-userinfo encoded representations so encoded credentials
// are also caught by exact replacement.
func ExpandedSecrets(secrets ...string) []string {
	expanded := make([]string, 0, len(secrets)*4)
	seen := make(map[string]struct{}, len(secrets)*4)
	add := func(value string) {
		if value == "" {
			return
		}
		if _, dup := seen[value]; dup {
			return
		}
		seen[value] = struct{}{}
		expanded = append(expanded, value)
	}
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		add(secret)
		add(url.PathEscape(secret))
		add(url.QueryEscape(secret))
		userInfo := url.UserPassword("u", secret).String()
		if encoded, ok := strings.CutPrefix(userInfo, "u:"); ok {
			add(encoded)
		}
	}
	return expanded
}

// URLOrigin returns scheme://host (dropping userinfo, path, query, and
// fragment), or an empty string if raw cannot be parsed as an absolute URL.
func URLOrigin(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	return parsed.Scheme + "://" + parsed.Host
}

// SanitizeURLError redacts rawURL (stripping userinfo, path, and query to its
// origin only), any supplied exact secrets (longest-first), and standard
// credential-shaped patterns from message. Unlike naive global path
// replacement, short URL paths (e.g. "/a") will not corrupt unrelated text
// such as "/api/v1/...".
func SanitizeURLError(message, rawURL string, secrets ...string) string {
	if message == "" {
		return message
	}
	out := message
	trimmedURL := strings.TrimSpace(rawURL)
	extraSecrets := append([]string(nil), secrets...)

	if trimmedURL != "" {
		origin := URLOrigin(trimmedURL)
		if origin != "" {
			// Replace the exact rawURL first, then collapse any variant sharing
			// the same scheme://host plus path/query/fragment (without touching
			// unrelated occurrences of a short path elsewhere in the message).
			out = strings.ReplaceAll(out, trimmedURL, origin)
			originPrefix := regexp.QuoteMeta(origin)
			if parsed, err := url.Parse(trimmedURL); err == nil {
				if parsed.User != nil {
					withUser := regexp.MustCompile(regexp.QuoteMeta(parsed.Scheme+"://") + `[^\s/'"` + "`" + `]+@` + regexp.QuoteMeta(parsed.Host) + `[^\s"'<>)]*`)
					out = withUser.ReplaceAllString(out, origin)
				}
				if parsed.Path != "" && parsed.Path != "/" || parsed.RawQuery != "" || parsed.Fragment != "" {
					// Redact origin followed by path/query/fragment.
					urlWithSuffix := regexp.MustCompile(originPrefix + `(?:/[^\s"'<>)]*|\?[^\s"'<>)]*|#[^\s"'<>)]*)`)
					out = urlWithSuffix.ReplaceAllString(out, origin)
				}
				// Include substantial standalone query strings (or queries with
				// key=value pairs) as exact secrets so Go net/url errors that
				// separate the query still get scrubbed without corrupting short
				// unrelated tokens.
				if q := parsed.RawQuery; len(q) >= 8 || (q != "" && strings.Contains(q, "=")) {
					extraSecrets = append(extraSecrets, q)
				}
			}
		} else {
			extraSecrets = append(extraSecrets, trimmedURL)
		}
	}

	return Secrets(out, extraSecrets...)
}

type redactedError struct {
	msg   string
	cause error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.cause }

// Error returns an error whose Error() string has been scrubbed with Secrets
// while preserving errors.Is / errors.As traversal via Unwrap().
func Error(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	raw := err.Error()
	clean := Secrets(raw, secrets...)
	if clean == raw {
		return err
	}
	return &redactedError{msg: clean, cause: err}
}

func uniqueLongestFirst(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	ordered := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" {
			continue
		}
		if _, dup := seen[value]; dup {
			continue
		}
		seen[value] = struct{}{}
		ordered = append(ordered, value)
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		return len(ordered[i]) > len(ordered[j])
	})
	return ordered
}
