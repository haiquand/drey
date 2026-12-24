package sync

import (
	"context"
	"regexp"
	"sort"
	"strings"
	stdsync "sync"

	"github.com/haiquand/drey/internal/core/declarative"
)

// redactor collects transient plaintext secrets resolved during a plan/apply
// and scrubs them from persisted errors and audit messages. It never writes
// secrets anywhere.
type redactor struct {
	mu      stdsync.Mutex
	secrets []string
}

func (r *redactor) add(secret string) {
	if r == nil || strings.TrimSpace(secret) == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, existing := range r.secrets {
		if existing == secret {
			return
		}
	}
	r.secrets = append(r.secrets, secret)
}

func (r *redactor) scrub(message string) string {
	return r.scrubWith(message, nil)
}

// scrubWith scrubs the redactor's registered secrets plus extra values
// (for example every scalar parsed from a SOPS document on the parse-error
// path) in one longest-first pass. Combining both lists before sorting prevents
// a shorter value from corrupting a longer overlapping secret before it can be
// matched.
func (r *redactor) scrubWith(message string, extras []string) string {
	if message == "" {
		return message
	}
	var secrets []string
	if r != nil {
		r.mu.Lock()
		secrets = append(secrets, r.secrets...)
		r.mu.Unlock()
	}
	secrets = append(secrets, extras...)
	sanitized := scrubSecretValues(message, secrets)
	// Also remove generic Authorization header values that could appear in
	// subprocess diagnostics.
	sanitized = gitHeaderSanitizer.ReplaceAllString(sanitized, `${1}***`)
	return sanitized
}

// scrubSecretValues replaces every registered value with "***" after
// de-duplicating and sorting by descending length so overlapping secrets are
// always matched as a whole, longest value first.
func scrubSecretValues(message string, values []string) string {
	if message == "" || len(values) == 0 {
		return message
	}
	seen := make(map[string]struct{}, len(values))
	ordered := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" {
			continue
		}
		if _, duplicate := seen[value]; duplicate {
			continue
		}
		seen[value] = struct{}{}
		ordered = append(ordered, value)
	}
	sort.SliceStable(ordered, func(i, j int) bool { return len(ordered[i]) > len(ordered[j]) })
	sanitized := message
	for _, value := range ordered {
		sanitized = strings.ReplaceAll(sanitized, value, "***")
	}
	return sanitized
}

var gitHeaderSanitizer = regexp.MustCompile(`(?i)(authorization\s*:\s*)([^\r\n]+)`)

// redactedError carries a sanitized message while preserving errors.Is/As
// traversal to the original error via Unwrap.
type redactedError struct {
	msg   string
	cause error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.cause }

func wrapRedactedError(err error, clean string) error {
	if err == nil || clean == err.Error() {
		return err
	}
	return &redactedError{msg: clean, cause: err}
}

func (r *redactor) err(err error) error {
	if err == nil {
		return nil
	}
	message := err.Error()
	clean := r.scrub(message)
	return wrapRedactedError(err, clean)
}

// recordingResolver wraps declarative.SecretValueResolver so every resolved
// plaintext is registered with the redactor before it can be used transiently.
type recordingResolver struct {
	base     declarative.SecretValueResolver
	redactor *redactor
}

func (r recordingResolver) Resolve(ctx context.Context, raw string) (string, error) {
	if r.base == nil {
		return declarative.ResolveSecret(ctx, raw, nil)
	}
	value, err := r.base.Resolve(ctx, raw)
	if err == nil {
		r.redactor.add(value)
	}
	return value, err
}
