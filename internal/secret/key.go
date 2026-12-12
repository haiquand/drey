// Package secret provides authenticated encryption for Drey secrets at rest.
//
// Secrets (repository passwords, Agent tokens, webhook secrets) are sealed with
// AES-256-GCM under a master key supplied through the DREY_MASTER_KEY or
// DREY_MASTER_KEY_FILE environment variable. Key material and plaintext never
// appear in log output, error messages, or on disk: errors wrap the sentinel
// values below with static context only, and ciphertext is wrapped in a
// versioned envelope so the wire format can evolve without ambiguity.
package secret

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	// EnvMasterKey holds the master key material directly.
	EnvMasterKey = "DREY_MASTER_KEY"
	// EnvMasterKeyFile points at a file holding the master key material.
	EnvMasterKeyFile = "DREY_MASTER_KEY_FILE"

	// KeySize is the required AES-256 key length in bytes.
	KeySize = 32
	// NonceSize is the AES-GCM nonce length in bytes.
	NonceSize = 12
	// TagSize is the AES-GCM authentication tag length in bytes.
	TagSize = 16
	// MinPassphraseSize is the minimum passphrase length accepted by DeriveKey.
	MinPassphraseSize = 16

	// maxKeyFileSize bounds how much data is read from EnvMasterKeyFile.
	maxKeyFileSize = 4096

	// keyDerivationContext domain-separates derived keys from raw keys.
	keyDerivationContext = "drey/master-key/v1\x00"
)

// Errors returned by this package. They describe *what* is wrong, never the
// offending value.
var (
	// ErrKeyMissing reports that no master key was configured.
	ErrKeyMissing = errors.New("secret: no master key configured")
	// ErrKeyInvalid reports that the configured master key is unusable.
	ErrKeyInvalid = errors.New("secret: invalid master key")
	// ErrDecrypt reports that a ciphertext failed authentication.
	ErrDecrypt = errors.New("secret: decryption failed")
	// ErrCiphertextTruncated reports a ciphertext shorter than the envelope.
	ErrCiphertextTruncated = errors.New("secret: ciphertext truncated")
	// ErrUnsupportedVersion reports an unknown envelope version byte.
	ErrUnsupportedVersion = errors.New("secret: unsupported envelope version")
)

// Key is an AES-256-GCM master key. The zero value is not usable.
type Key struct {
	aead        cipher.AEAD
	fingerprint string
}

// NewKey builds a Key from key material. Accepted forms are the 32 raw bytes, a
// 64-character hex string, or a base64 encoding (standard or URL alphabet, with
// or without padding) of the 32 key bytes. Surrounding whitespace and a trailing
// newline (as produced by `openssl rand -hex 32 > key.txt`) are ignored.
func NewKey(material []byte) (*Key, error) {
	raw, err := decodeKeyMaterial(material)
	if err != nil {
		return nil, err
	}
	return newKeyFromRaw(raw)
}

// LoadKeyFromEnv loads the master key from DREY_MASTER_KEY or
// DREY_MASTER_KEY_FILE. Configuring both is rejected rather than guessed.
func LoadKeyFromEnv() (*Key, error) {
	return loadKeyFromEnv(os.Getenv, func(path string) (io.ReadCloser, error) {
		return os.Open(path)
	})
}

// LoadKeyFromEnvFunc is LoadKeyFromEnv with an injectable environment and key
// file opener. It exists so cmd/server can resolve the master key from the same
// environment used for its other settings (and be tested without touching the
// process environment). Nil arguments fall back to the real ones.
func LoadKeyFromEnvFunc(getenv func(string) string, openFile func(string) (io.ReadCloser, error)) (*Key, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if openFile == nil {
		openFile = func(path string) (io.ReadCloser, error) { return os.Open(path) }
	}
	return loadKeyFromEnv(getenv, openFile)
}

// DeriveKey deterministically derives a master key from a passphrase.
//
// This is a single SHA-256 pass with domain separation, not a memory-hard KDF:
// it exists for deployments that cannot provision a 32-byte key, and it derives
// the same key from the same passphrase on every start. Prefer NewKey or
// LoadKeyFromEnv with high-entropy key material. Passphrases shorter than
// MinPassphraseSize bytes are rejected.
func DeriveKey(passphrase string) (*Key, error) {
	if len(passphrase) < MinPassphraseSize {
		return nil, fmt.Errorf("%w: passphrase must be at least %d characters", ErrKeyInvalid, MinPassphraseSize)
	}
	h := sha256.New()
	h.Write([]byte(keyDerivationContext))
	h.Write([]byte(passphrase))
	return newKeyFromRaw(h.Sum(nil))
}

// Fingerprint returns a short, non-reversible identifier for the key. It is safe
// to log (useful for auditing which key sealed a ciphertext) and never reveals
// the key itself.
func (k *Key) Fingerprint() string {
	if k == nil {
		return "none"
	}
	return k.fingerprint
}

// String implements fmt.Stringer and redacts the key. It is defined on *Key so
// a nil *Key also has a safe, redacted representation.
func (k *Key) String() string {
	fingerprint := "none"
	if k != nil {
		fingerprint = k.fingerprint
	}
	return "secret.Key{fingerprint: " + fingerprint + "}"
}

// GoString implements fmt.GoStringer and redacts the key.
func (k *Key) GoString() string { return k.String() }

// Format implements fmt.Formatter and redacts the key for every verb.
//
// The value receiver is essential: Stringer/GoStringer defined on *Key are not
// in the method set of a Key value, so without this `fmt.Sprintf("%s", *key)`
// would fall back to struct printing and dump the unexported aead field, i.e.
// the AES key schedule. Format is in the method set of both Key and *Key, so it
// covers every formatting path.
func (k Key) Format(f fmt.State, _ rune) {
	_, _ = io.WriteString(f, k.String())
}

func newKeyFromRaw(raw []byte) (*Key, error) {
	if len(raw) != KeySize {
		return nil, fmt.Errorf("%w: decoded length %d, want %d", ErrKeyInvalid, len(raw), KeySize)
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrKeyInvalid, err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrKeyInvalid, err)
	}
	sum := sha256.Sum256(raw)
	return &Key{
		aead:        gcm,
		fingerprint: hex.EncodeToString(sum[:8]),
	}, nil
}

func decodeKeyMaterial(material []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(material)
	switch {
	case len(trimmed) == 0:
		return nil, fmt.Errorf("%w: empty key material", ErrKeyInvalid)
	case len(trimmed) == KeySize:
		// Raw bytes take precedence: a 32-byte string is a valid key as-is even
		// when it also happens to be parseable as base64.
		return trimmed, nil
	case len(trimmed) == hex.EncodedLen(KeySize):
		if raw, err := hex.DecodeString(string(trimmed)); err == nil {
			return raw, nil
		}
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if raw, err := enc.DecodeString(string(trimmed)); err == nil && len(raw) == KeySize {
			return raw, nil
		}
	}
	return nil, fmt.Errorf("%w: expected %d raw bytes, %d hex characters, or base64-encoded %d bytes",
		ErrKeyInvalid, KeySize, hex.EncodedLen(KeySize), KeySize)
}

type keyFileOpener func(string) (io.ReadCloser, error)

func loadKeyFromEnv(getenv func(string) string, openFile keyFileOpener) (*Key, error) {
	inline := strings.TrimSpace(getenv(EnvMasterKey))
	path := strings.TrimSpace(getenv(EnvMasterKeyFile))
	switch {
	case inline == "" && path == "":
		return nil, fmt.Errorf("%w: set %s or %s", ErrKeyMissing, EnvMasterKey, EnvMasterKeyFile)
	case inline != "" && path != "":
		return nil, fmt.Errorf("%w: %s and %s are mutually exclusive", ErrKeyInvalid, EnvMasterKey, EnvMasterKeyFile)
	case inline != "":
		return NewKey([]byte(inline))
	}

	file, err := openFile(path)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot open key file: %v", ErrKeyInvalid, err)
	}
	defer func() { _ = file.Close() }()

	// Check the advertised size before reading so a huge or special file cannot
	// be loaded into memory just to reject it afterwards. The LimitReader is the
	// hard bound for files whose size is unknown or changes after Stat.
	if statter, ok := file.(interface{ Stat() (os.FileInfo, error) }); ok {
		info, statErr := statter.Stat()
		if statErr != nil {
			return nil, fmt.Errorf("%w: cannot stat key file: %v", ErrKeyInvalid, statErr)
		}
		if info.Size() > maxKeyFileSize {
			return nil, fmt.Errorf("%w: key file exceeds %d bytes", ErrKeyInvalid, maxKeyFileSize)
		}
	}
	material, err := io.ReadAll(io.LimitReader(file, maxKeyFileSize+1))
	if err != nil {
		return nil, fmt.Errorf("%w: cannot read key file: %v", ErrKeyInvalid, err)
	}
	if len(material) > maxKeyFileSize {
		return nil, fmt.Errorf("%w: key file exceeds %d bytes", ErrKeyInvalid, maxKeyFileSize)
	}
	return NewKey(material)
}
