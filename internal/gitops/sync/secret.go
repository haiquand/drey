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
	if r == nil || message == "" {
		return message
	}
	r.mu.Lock()
	secrets := append([]string(nil), r.secrets...)
	r.mu.Unlock()
	sort.SliceStable(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	sanitized := message
	for _, secret := range secrets {
		if secret != "" {
			sanitized = strings.ReplaceAll(sanitized, secret, "***")
		}
	}
	// Also remove generic Authorization header values that could appear in
	// subprocess diagnostics.
	sanitized = gitHeaderSanitizer.ReplaceAllString(sanitized, `${1}***`)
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
