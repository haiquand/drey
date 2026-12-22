package hooks

import "errors"

// Package errors. Callers match them with errors.Is. Messages describe what
// failed, never the offending values (and never a hook secret).
var (
	// ErrInvalidConfig reports a hook config object that failed validation.
	ErrInvalidConfig = errors.New("hooks: invalid hook config")
	// ErrUnsupportedMethod reports a method outside GET/POST/PUT.
	ErrUnsupportedMethod = errors.New("hooks: unsupported HTTP method")
	// ErrUnsupportedScheme reports a URL that is not http or https.
	ErrUnsupportedScheme = errors.New("hooks: unsupported URL scheme")
	// ErrMissingHost reports a URL without a host.
	ErrMissingHost = errors.New("hooks: hook URL has no host")
	// ErrURLCredentials reports a URL that embeds credentials; hook secrets
	// must be supplied through the sealed secret, not the URL.
	ErrURLCredentials = errors.New("hooks: hook URL must not embed credentials")
	// ErrInvalidHeader reports an invalid header name or value.
	ErrInvalidHeader = errors.New("hooks: invalid hook header")
	// ErrInvalidTrigger reports an unknown lifecycle trigger.
	ErrInvalidTrigger = errors.New("hooks: invalid trigger")
	// ErrClosed reports a Dispatch call after Close.
	ErrClosed = errors.New("hooks: dispatcher closed")
	// ErrTimeout reports a hook request that exceeded the per-call timeout.
	ErrTimeout = errors.New("hooks: hook request timed out")
	// ErrCanceled reports a hook request canceled by dispatcher shutdown.
	ErrCanceled = errors.New("hooks: hook request canceled")
	// ErrTransport reports a request that never produced an HTTP response.
	ErrTransport = errors.New("hooks: hook request failed")
	// ErrBlockedHost reports a destination IP rejected by the SSRF egress
	// policy (loopback/private/link-local/metadata/unspecified/multicast).
	ErrBlockedHost = errors.New("hooks: destination host is blocked")
	// ErrRedirectBlocked reports an HTTP redirect, which hooks never follow so
	// a sealed secret header cannot be forwarded to another hop.
	ErrRedirectBlocked = errors.New("hooks: redirects are not followed")
	// ErrUnexpectedStatus reports a non-2xx hook response.
	ErrUnexpectedStatus = errors.New("hooks: hook returned a non-2xx status")
	// ErrHookNotFound reports a hook id that the store does not know.
	ErrHookNotFound = errors.New("hooks: hook not found")
	// ErrHookUnavailable reports that a hook could not be loaded.
	ErrHookUnavailable = errors.New("hooks: hook unavailable")
	// ErrSecretUnavailable reports that a sealed hook secret could not be read.
	ErrSecretUnavailable = errors.New("hooks: hook secret unavailable")
)
