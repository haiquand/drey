package secret

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
)

// Envelope layout of a sealed value:
//
//	version (1 byte) || nonce (12 bytes) || AES-256-GCM ciphertext + tag
//
// The version byte is authenticated as additional data, so a ciphertext cannot
// be reinterpreted under a different envelope version.
const (
	envelopeVersion1   byte = 0x01
	envelopeHeaderSize      = 1 + NonceSize
	// minCiphertextSize is the smallest possible sealed value (empty plaintext).
	minCiphertextSize = envelopeHeaderSize + TagSize
)

// Ciphertext is an authenticated, encrypted secret as stored in the database.
//
// It deliberately redacts itself when printed or JSON-encoded: ciphertext blobs
// must never leak into logs or API responses by accident.
type Ciphertext []byte

// Redacted is the placeholder used for every masked secret representation.
const Redacted = "[redacted]"

const encryptedPlaceholder = "[encrypted]"

// String implements fmt.Stringer and redacts the ciphertext.
func (c Ciphertext) String() string { return encryptedPlaceholder }

// GoString implements fmt.GoStringer and redacts the ciphertext.
func (c Ciphertext) GoString() string { return "secret.Ciphertext" + encryptedPlaceholder }

// Format implements fmt.Formatter so every verb (%v, %s, %x, %q, ...) redacts.
func (c Ciphertext) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, encryptedPlaceholder) }

// MarshalJSON implements json.Marshaler and redacts the ciphertext.
func (c Ciphertext) MarshalJSON() ([]byte, error) { return json.Marshal(encryptedPlaceholder) }

// Empty reports whether the ciphertext has no content.
func (c Ciphertext) Empty() bool { return len(c) == 0 }

// Plaintext is a secret that has not been sealed yet. Like Ciphertext it
// redacts itself when printed or JSON-encoded so plaintext tokens and passwords
// do not leak through logging or serialization.
type Plaintext []byte

// String implements fmt.Stringer and redacts the plaintext.
func (p Plaintext) String() string { return Redacted }

// GoString implements fmt.GoStringer and redacts the plaintext.
func (p Plaintext) GoString() string { return "secret.Plaintext" + Redacted }

// Format implements fmt.Formatter so every verb redacts.
func (p Plaintext) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, Redacted) }

// MarshalJSON implements json.Marshaler and redacts the plaintext.
func (p Plaintext) MarshalJSON() ([]byte, error) { return json.Marshal(Redacted) }

// Encrypt seals plaintext with AES-256-GCM under a fresh random nonce. The
// returned envelope is safe to persist; without the key it reveals nothing.
func (k *Key) Encrypt(plaintext []byte) (Ciphertext, error) {
	if k == nil || k.aead == nil {
		return nil, ErrKeyMissing
	}
	nonce := make([]byte, NonceSize)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("secret: nonce generation failed: %w", err)
	}
	// out already holds the header (version + nonce); Seal appends the
	// ciphertext and tag after it.
	out := make([]byte, envelopeHeaderSize, envelopeHeaderSize+len(plaintext)+TagSize)
	out[0] = envelopeVersion1
	copy(out[1:], nonce)
	sealed := k.aead.Seal(out, nonce, plaintext, out[:1])
	return Ciphertext(sealed), nil
}

// Decrypt opens an envelope produced by Encrypt. Tampered, truncated, or
// foreign ciphertexts fail authentication and return ErrDecrypt; the plaintext
// is never returned partially.
func (k *Key) Decrypt(ciphertext Ciphertext) ([]byte, error) {
	if k == nil || k.aead == nil {
		return nil, ErrKeyMissing
	}
	if len(ciphertext) < minCiphertextSize {
		return nil, fmt.Errorf("%w: %d bytes, need at least %d", ErrCiphertextTruncated, len(ciphertext), minCiphertextSize)
	}
	if ciphertext[0] != envelopeVersion1 {
		return nil, fmt.Errorf("%w: 0x%02x", ErrUnsupportedVersion, ciphertext[0])
	}
	nonce := ciphertext[1:envelopeHeaderSize]
	plaintext, err := k.aead.Open(nil, nonce, ciphertext[envelopeHeaderSize:], ciphertext[:1])
	if err != nil {
		return nil, ErrDecrypt
	}
	return plaintext, nil
}
