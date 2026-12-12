package secret

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
)

func TestEncryptDecryptRoundTrip(t *testing.T) {
	key := mustKey(t, testRawKey('r'))
	tests := map[string][]byte{
		"empty":            {},
		"short":            []byte("hunter2"),
		"utf8":             []byte("pässwörd-🔐"),
		"binary":           {0x00, 0xff, 0x10, 0x7f, 0x00},
		"64KiB":            bytes.Repeat([]byte("a"), 64*1024),
		"newlines and nul": []byte("line1\nline2\x00line3"),
	}
	for name, plaintext := range tests {
		t.Run(name, func(t *testing.T) {
			ciphertext, err := key.Encrypt(plaintext)
			if err != nil {
				t.Fatalf("Encrypt() error = %v", err)
			}
			if len(ciphertext) != envelopeHeaderSize+len(plaintext)+TagSize {
				t.Fatalf("ciphertext length = %d, want %d", len(ciphertext), envelopeHeaderSize+len(plaintext)+TagSize)
			}
			if len(plaintext) > 0 && bytes.Contains(ciphertext, plaintext) {
				t.Fatal("ciphertext contains plaintext")
			}
			got, err := key.Decrypt(ciphertext)
			if err != nil {
				t.Fatalf("Decrypt() error = %v", err)
			}
			if !bytes.Equal(got, plaintext) {
				t.Fatalf("Decrypt() = %q, want %q", got, plaintext)
			}
		})
	}
}

func TestEncryptUsesFreshNonce(t *testing.T) {
	key := mustKey(t, testRawKey('n'))
	seen := make(map[string]struct{}, 64)
	for i := 0; i < 64; i++ {
		ciphertext, err := key.Encrypt([]byte("same plaintext"))
		if err != nil {
			t.Fatalf("Encrypt() error = %v", err)
		}
		nonce := string(ciphertext[1:envelopeHeaderSize])
		if _, dup := seen[nonce]; dup {
			t.Fatalf("nonce reused on iteration %d", i)
		}
		seen[nonce] = struct{}{}
	}
}

func TestDecryptRejectsTampering(t *testing.T) {
	key := mustKey(t, testRawKey('t'))
	ciphertext, err := key.Encrypt([]byte("repository password"))
	if err != nil {
		t.Fatalf("Encrypt() error = %v", err)
	}

	mutate := func(name string, fn func([]byte) []byte) {
		t.Run(name, func(t *testing.T) {
			tampered := fn(append(Ciphertext(nil), ciphertext...))
			if _, err := key.Decrypt(Ciphertext(tampered)); !errors.Is(err, ErrDecrypt) {
				t.Fatalf("Decrypt(tampered) error = %v, want ErrDecrypt", err)
			}
		})
	}
	mutate("nonce", func(b []byte) []byte { b[1] ^= 0x01; return b })
	mutate("body", func(b []byte) []byte { b[envelopeHeaderSize] ^= 0x80; return b })
	mutate("tag", func(b []byte) []byte { b[len(b)-1] ^= 0x01; return b })
	mutate("truncated body", func(b []byte) []byte { return b[:len(b)-1] })

	t.Run("version byte", func(t *testing.T) {
		tampered := append(Ciphertext(nil), ciphertext...)
		tampered[0] = 0xff
		if _, err := key.Decrypt(tampered); !errors.Is(err, ErrUnsupportedVersion) {
			t.Fatalf("Decrypt(bad version) error = %v, want ErrUnsupportedVersion", err)
		}
	})

	t.Run("too short", func(t *testing.T) {
		for _, n := range []int{0, 1, NonceSize, minCiphertextSize - 1} {
			if _, err := key.Decrypt(ciphertext[:n]); !errors.Is(err, ErrCiphertextTruncated) {
				t.Fatalf("Decrypt(%d bytes) error = %v, want ErrCiphertextTruncated", n, err)
			}
		}
	})
}

func TestEncryptWithContextBindsPurposeAndRow(t *testing.T) {
	key := mustKey(t, testRawKey('b'))
	const plaintext = "row-bound-repository-password"
	ciphertext, err := key.EncryptWithContext([]byte(plaintext), "repository-password", "row-a")
	if err != nil {
		t.Fatalf("EncryptWithContext() error = %v", err)
	}
	if ciphertext[0] != envelopeVersion2 {
		t.Fatalf("envelope version = 0x%02x, want 0x%02x", ciphertext[0], envelopeVersion2)
	}

	got, err := key.DecryptWithContext(ciphertext, "repository-password", "row-a")
	if err != nil {
		t.Fatalf("DecryptWithContext(correct context) error = %v", err)
	}
	if string(got) != plaintext {
		t.Fatalf("DecryptWithContext() = %q, want %q", got, plaintext)
	}

	tests := map[string]struct {
		purpose string
		rowID   string
	}{
		"wrong row":     {purpose: "repository-password", rowID: "row-b"},
		"wrong purpose": {purpose: "webhook-secret", rowID: "row-a"},
		"empty context": {},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := key.DecryptWithContext(ciphertext, tc.purpose, tc.rowID); !errors.Is(err, ErrDecrypt) {
				t.Fatalf("DecryptWithContext(%q, %q) error = %v, want ErrDecrypt", tc.purpose, tc.rowID, err)
			}
		})
	}
	if _, err := key.Decrypt(ciphertext); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("Decrypt() without context error = %v, want ErrDecrypt", err)
	}
}

func TestDecryptLegacyV1Envelope(t *testing.T) {
	key := mustKey(t, testRawKey('l'))
	const plaintext = "legacy-password-before-row-binding"
	nonce := make([]byte, NonceSize)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		t.Fatalf("nonce generation error = %v", err)
	}
	out := make([]byte, envelopeHeaderSize, envelopeHeaderSize+len(plaintext)+TagSize)
	out[0] = envelopeVersion1
	copy(out[1:], nonce)
	legacy := Ciphertext(key.aead.Seal(out, nonce, []byte(plaintext), out[:1]))

	got, err := key.Decrypt(legacy)
	if err != nil {
		t.Fatalf("Decrypt(legacy v1) error = %v", err)
	}
	if string(got) != plaintext {
		t.Fatalf("Decrypt(legacy v1) = %q, want %q", got, plaintext)
	}
	// Legacy envelopes are not bound to a row, so context is ignored.
	if _, err := key.DecryptWithContext(legacy, "repository-password", "row-a"); err != nil {
		t.Fatalf("DecryptWithContext(legacy v1) error = %v, want nil", err)
	}
}

func TestDecryptWithWrongKey(t *testing.T) {
	ciphertext, err := mustKey(t, testRawKey('x')).Encrypt([]byte("secret value"))
	if err != nil {
		t.Fatalf("Encrypt() error = %v", err)
	}
	if _, err := mustKey(t, testRawKey('y')).Decrypt(ciphertext); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("Decrypt(wrong key) error = %v, want ErrDecrypt", err)
	}
	if _, err := mustKey(t, testRawKey('x')).Decrypt(ciphertext); err != nil {
		t.Fatalf("Decrypt(correct key) error = %v", err)
	}
}

func TestNilKey(t *testing.T) {
	var nilKey *Key
	if _, err := nilKey.Encrypt([]byte("x")); !errors.Is(err, ErrKeyMissing) {
		t.Fatalf("nil.Encrypt() error = %v, want ErrKeyMissing", err)
	}
	zero := &Key{}
	if _, err := zero.Encrypt([]byte("x")); !errors.Is(err, ErrKeyMissing) {
		t.Fatalf("zero.Encrypt() error = %v, want ErrKeyMissing", err)
	}
	if _, err := zero.Decrypt(Ciphertext(make([]byte, minCiphertextSize))); !errors.Is(err, ErrKeyMissing) {
		t.Fatalf("zero.Decrypt() error = %v, want ErrKeyMissing", err)
	}
}

func TestCiphertextRedactsItself(t *testing.T) {
	key := mustKey(t, testRawKey('c'))
	const plaintext = "restic-password-must-not-leak"
	ciphertext, err := key.Encrypt([]byte(plaintext))
	if err != nil {
		t.Fatalf("Encrypt() error = %v", err)
	}

	encoded, err := json.Marshal(ciphertext)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	payload := struct {
		Password Ciphertext `json:"password"`
	}{Password: ciphertext}
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("json.Marshal(payload) error = %v", err)
	}

	rendered := map[string]string{
		"%v":       fmt.Sprintf("%v", ciphertext),
		"%s":       fmt.Sprintf("%s", ciphertext),
		"%x":       fmt.Sprintf("%x", ciphertext),
		"%q":       fmt.Sprintf("%q", ciphertext),
		"%#v":      fmt.Sprintf("%#v", ciphertext),
		"String":   ciphertext.String(),
		"GoString": ciphertext.GoString(),
		"json":     string(encoded),
		"payload":  string(payloadJSON),
	}
	for name, out := range rendered {
		if strings.Contains(out, plaintext) {
			t.Fatalf("%s renders plaintext: %q", name, out)
		}
		if strings.Contains(out, fmt.Sprintf("%x", []byte(ciphertext))) {
			t.Fatalf("%s renders ciphertext bytes: %q", name, out)
		}
	}
	if string(encoded) != `"[encrypted]"` {
		t.Fatalf("json.Marshal(Ciphertext) = %s, want \"[encrypted]\"", encoded)
	}
	if !strings.Contains(string(payloadJSON), `"password":"[encrypted]"`) {
		t.Fatalf("payload JSON = %s, want redacted password field", payloadJSON)
	}
	if !Ciphertext(nil).Empty() || ciphertext.Empty() {
		t.Fatal("Empty() misreports ciphertext content")
	}
}

func TestPlaintextRedactsItself(t *testing.T) {
	const plaintext = "drey_token_plaintext_value"
	value := Plaintext(plaintext)
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	rendered := map[string]string{
		"%v":       fmt.Sprintf("%v", value),
		"%s":       fmt.Sprintf("%s", value),
		"%x":       fmt.Sprintf("%x", value),
		"%q":       fmt.Sprintf("%q", value),
		"%#v":      fmt.Sprintf("%#v", value),
		"String":   value.String(),
		"GoString": value.GoString(),
		"json":     string(encoded),
	}
	for name, out := range rendered {
		if strings.Contains(out, plaintext) || strings.Contains(out, fmt.Sprintf("%x", []byte(plaintext))) {
			t.Fatalf("%s renders plaintext: %q", name, out)
		}
	}
	if string(encoded) != `"[redacted]"` {
		t.Fatalf("json.Marshal(Plaintext) = %s, want \"[redacted]\"", encoded)
	}
}

func TestDecryptErrorsDoNotLeakPlaintext(t *testing.T) {
	const plaintext = "database-password-do-not-log"
	key := mustKey(t, testRawKey('d'))
	ciphertext, err := key.Encrypt([]byte(plaintext))
	if err != nil {
		t.Fatalf("Encrypt() error = %v", err)
	}
	tampered := append(Ciphertext(nil), ciphertext...)
	tampered[len(tampered)-1] ^= 0xff
	_, err = key.Decrypt(tampered)
	if err == nil {
		t.Fatal("Decrypt(tampered) error = nil, want error")
	}
	if strings.Contains(err.Error(), plaintext) {
		t.Fatalf("error leaks plaintext: %q", err)
	}
}
