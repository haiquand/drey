package declarative

import "errors"

// Domain sentinel errors. Callers branch with errors.Is while still receiving
// file:line context in the human-readable message.
var (
	ErrInvalidBundle      = errors.New("declarative: invalid bundle")
	ErrDuplicateName      = errors.New("declarative: duplicate name")
	ErrMissingReference   = errors.New("declarative: missing reference")
	ErrSecretResolution   = errors.New("declarative: secret resolution failed")
	ErrSecretReserved     = errors.New("declarative: secret resolution is reserved for M5")
	ErrInvalidSecretURI   = errors.New("declarative: invalid secret URI")
	ErrUnsupportedKind    = errors.New("declarative: unsupported entity kind")
	ErrUnsupportedResolve = errors.New("declarative: secret URI scheme not supported")
)
