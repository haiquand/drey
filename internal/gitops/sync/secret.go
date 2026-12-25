package sync

import (
	"context"
	"strings"
	stdsync "sync"

	"github.com/haiquand/drey/internal/core/declarative"
	"github.com/haiquand/drey/internal/redact"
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
// path) in one longest-first pass via internal/redact.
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
	return redact.Secrets(message, secrets...)
}

// scrubSecretValues replaces every registered value (longest-first) and known
// credential shapes via the unified internal/redact package.
func scrubSecretValues(message string, values []string) string {
	return redact.Secrets(message, values...)
}

func wrapRedactedError(err error, clean string) error {
	if err == nil || clean == err.Error() {
		return err
	}
	return &redactedError{msg: clean, cause: err}
}

type redactedError struct {
	msg   string
	cause error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.cause }

func (r *redactor) err(err error) error {
	if err == nil {
		return nil
	}
	return wrapRedactedError(err, r.scrub(err.Error()))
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
