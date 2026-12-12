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
// Version 1 authenticated only the version byte. Version 2 authenticates
// version || purpose || rowID, binding a ciphertext to the row it belongs to.
// Version 1 remains decryption-only for existing databases.
const (
	envelopeVersion1   byte = 0x01
	envelopeVersion2   byte = 0x02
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

// Encrypt seals plaintext with AES-256-GCM using an empty context. It is
// equivalent to EncryptWithContext(plaintext, "", "").
func (k *Key) Encrypt(plaintext []byte) (Ciphertext, error) {
	return k.EncryptWithContext(plaintext, "", "")
}

// EncryptWithContext seals plaintext while binding it to purpose and rowID.
// The AAD is version || purpose || rowID, so ciphertext moved to another row
// fails authentication instead of decrypting successfully.
func (k *Key) EncryptWithContext(plaintext []byte, purpose, rowID string) (Ciphertext, error) {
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
	out[0] = envelopeVersion2
	copy(out[1:], nonce)
	sealed := k.aead.Seal(out, nonce, plaintext, buildAAD(envelopeVersion2, purpose, rowID))
	return Ciphertext(sealed), nil
}

// Decrypt opens an envelope produced by Encrypt or EncryptWithContext. Version
// 1 legacy envelopes decrypt without row binding; version 2 envelopes require
// the same purpose and rowID that were used to seal them.
func (k *Key) Decrypt(ciphertext Ciphertext) ([]byte, error) {
	return k.DecryptWithContext(ciphertext, "", "")
}

// DecryptWithContext opens a ciphertext sealed for purpose and rowID. Tampered,
// truncated, or transplanted ciphertexts fail authentication and return
// ErrDecrypt; plaintext is never returned partially.
func (k *Key) DecryptWithContext(ciphertext Ciphertext, purpose, rowID string) ([]byte, error) {
	if k == nil || k.aead == nil {
		return nil, ErrKeyMissing
	}
	if len(ciphertext) < minCiphertextSize {
		return nil, fmt.Errorf("%w: %d bytes, need at least %d", ErrCiphertextTruncated, len(ciphertext), minCiphertextSize)
	}

	var aad []byte
	switch ciphertext[0] {
	case envelopeVersion1:
		// Legacy envelopes used only the version byte as AAD, so they remain
		// readable during the transition to row-bound ciphertexts.
		aad = ciphertext[:1]
	case envelopeVersion2:
		aad = buildAAD(envelopeVersion2, purpose, rowID)
	default:
		return nil, fmt.Errorf("%w: 0x%02x", ErrUnsupportedVersion, ciphertext[0])
	}

	nonce := ciphertext[1:envelopeHeaderSize]
	plaintext, err := k.aead.Open(nil, nonce, ciphertext[envelopeHeaderSize:], aad)
	if err != nil {
		return nil, ErrDecrypt
	}
	return plaintext, nil
}

func buildAAD(version byte, purpose, rowID string) []byte {
	aad := make([]byte, 0, 1+len(purpose)+len(rowID))
	aad = append(aad, version)
	aad = append(aad, purpose...)
	aad = append(aad, rowID...)
	return aad
}
