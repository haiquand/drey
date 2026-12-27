package secret

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func testRawKey(b byte) []byte {
	raw := make([]byte, KeySize)
	for i := range raw {
		raw[i] = b + byte(i)
	}
	return raw
}

func mustKey(t *testing.T, material []byte) *Key {
	t.Helper()
	key, err := NewKey(material)
	if err != nil {
		t.Fatalf("NewKey() error = %v", err)
	}
	return key
}

func TestNewKeyAcceptedEncodings(t *testing.T) {
	raw := testRawKey('a')
	hexEncoded := []byte(hex.EncodeToString(raw))
	want := mustKey(t, raw).Fingerprint()

	tests := map[string][]byte{
		"raw 32 bytes":            raw,
		"hex":                     hexEncoded,
		"hex with trailing crlf":  []byte(hex.EncodeToString(raw) + "\r\n"),
		"hex with padding spaces": []byte("  " + hex.EncodeToString(raw) + "\n"),
		"base64 std":              []byte(base64.StdEncoding.EncodeToString(raw)),
		"base64 raw std":          []byte(base64.RawStdEncoding.EncodeToString(raw)),
		"base64 url":              []byte(base64.URLEncoding.EncodeToString(raw)),
		"base64 raw url":          []byte(base64.RawURLEncoding.EncodeToString(raw)),
	}
	for name, material := range tests {
		t.Run(name, func(t *testing.T) {
			got := mustKey(t, material)
			if got.Fingerprint() != want {
				t.Fatalf("Fingerprint() = %q, want %q", got.Fingerprint(), want)
			}
		})
	}
}

func TestNewKeyRejectsInvalidMaterial(t *testing.T) {
	tests := map[string][]byte{
		"nil":                 nil,
		"empty":               {},
		"whitespace":          []byte("   \n\t"),
		"16 raw bytes":        testRawKey(0)[:16],
		"31 raw bytes":        testRawKey(0)[:31],
		"33 raw bytes":        append(testRawKey(0), 0xff),
		"63 hex chars":        []byte(strings.Repeat("a", 63)),
		"non hex 64 chars":    []byte(strings.Repeat("z", 64)),
		"short base64":        []byte(base64.StdEncoding.EncodeToString(testRawKey(0)[:16])),
		"invalid base64":      []byte("!!!!not-base64!!!!"),
		"arbitrary pem block": []byte("-----BEGIN KEY-----\nabc\n-----END KEY-----"),
	}
	for name, material := range tests {
		t.Run(name, func(t *testing.T) {
			key, err := NewKey(material)
			if !errors.Is(err, ErrKeyInvalid) {
				t.Fatalf("NewKey() error = %v, want ErrKeyInvalid", err)
			}
			if key != nil {
				t.Fatalf("NewKey() returned %v, want nil key", key)
			}
		})
	}
}

// A 32-byte string is a valid raw key even when it is also syntactically valid
// base64; the raw interpretation must win so a key never changes meaning between
// deployments. The same bytes expressed explicitly as base64 must agree.
func TestNewKeyPrefersRawBytes(t *testing.T) {
	raw := testRawKey('A')
	rawKey := mustKey(t, raw)

	b64 := base64.RawStdEncoding.EncodeToString(raw)
	if len(b64) != 43 {
		t.Fatalf("precondition failed: base64(RawStd, 32 bytes) length = %d, want 43", len(b64))
	}
	if got, want := mustKey(t, []byte(b64)).Fingerprint(), rawKey.Fingerprint(); got != want {
		t.Fatalf("base64 of raw key decoded to %q, want %q", got, want)
	}

	// 32 base64 characters decode to 24 bytes, which is not a valid key: such
	// material must be taken literally as 32 raw bytes instead.
	short := base64.RawStdEncoding.EncodeToString(testRawKey(0)[:24])
	if len(short) != KeySize {
		t.Fatalf("precondition failed: fixture length = %d, want %d", len(short), KeySize)
	}
	shortKey, err := NewKey([]byte(short))
	if err != nil {
		t.Fatalf("NewKey(32 ASCII characters) error = %v, want raw key acceptance", err)
	}
	if shortKey.Fingerprint() == "" {
		t.Fatal("fingerprint must not be empty")
	}
}

func TestKeyParseErrorsDoNotLeakMaterial(t *testing.T) {
	secretMaterial := "super-secret-master-key-material-do-not-print"
	_, err := NewKey([]byte(secretMaterial))
	if err == nil {
		t.Fatal("NewKey() error = nil, want error")
	}
	if strings.Contains(err.Error(), secretMaterial) {
		t.Fatalf("error message leaks key material: %q", err.Error())
	}
	if strings.Contains(err.Error(), base64.StdEncoding.EncodeToString([]byte(secretMaterial))) {
		t.Fatalf("error message leaks encoded key material: %q", err.Error())
	}
}

func TestKeyStringRedacts(t *testing.T) {
	raw := testRawKey('k')
	key := mustKey(t, raw)
	value := *key // a Key value, not a pointer: String/GoString are not in its method set

	rendered := map[string]string{
		"*Key %v":         fmt.Sprintf("%v", key),
		"*Key %s":         fmt.Sprintf("%s", key),
		"*Key %q":         fmt.Sprintf("%q", key),
		"*Key %#v":        fmt.Sprintf("%#v", key),
		"*Key %x":         fmt.Sprintf("%x", key),
		"Key %v":          fmt.Sprintf("%v", value),
		"Key %s":          fmt.Sprintf("%s", value),
		"Key %q":          fmt.Sprintf("%q", value),
		"Key %#v":         fmt.Sprintf("%#v", value),
		"Key %x":          fmt.Sprintf("%x", value),
		"*Key.String":     key.String(),
		"*Key.GoString":   key.GoString(),
		"Key.String":      value.String(),
		"Key.GoString":    value.GoString(),
		"variadic values": fmt.Sprint(value),
	}
	for form, out := range rendered {
		// Every form must render exactly the redacted form, never struct fields.
		if want := "secret.Key{fingerprint: " + key.Fingerprint() + "}"; out != want {
			t.Fatalf("%s = %q, want %q", form, out, want)
		}
		if strings.Contains(out, hex.EncodeToString(raw)) || strings.Contains(out, string(raw)) {
			t.Fatalf("%s leaks key material: %q", form, out)
		}
		// The old failure mode printed the struct, i.e. the aead interface and
		// its AES key schedule.
		if strings.Contains(out, "aead") || strings.Contains(out, "cipher") || strings.Contains(out, "{") && !strings.Contains(out, "fingerprint") {
			t.Fatalf("%s leaks key internals: %q", form, out)
		}
	}

	if (&Key{}).Fingerprint() != "" {
		t.Fatal("new(Key) fingerprint must be empty")
	}
	var nilKey *Key
	if got := nilKey.Fingerprint(); got != "none" {
		t.Fatalf("nil Key.Fingerprint() = %q, want none", got)
	}
	if got := nilKey.String(); got != "secret.Key{fingerprint: none}" {
		t.Fatalf("(*Key)(nil).String() = %q, want redacted nil form", got)
	}
	if got := nilKey.GoString(); got != "secret.Key{fingerprint: none}" {
		t.Fatalf("(*Key)(nil).GoString() = %q, want redacted nil form", got)
	}
	// Formatting must not expose a nil key's internals either (fmt catches the
	// panic and prints a marker; what matters is that no key material appears).
	if out := fmt.Sprintf("%v", nilKey); strings.Contains(out, "aead") {
		t.Fatalf("nil Key formatting leaks internals: %q", out)
	}
}

func TestFingerprintIsStableAndKeyDependent(t *testing.T) {
	a1 := mustKey(t, testRawKey('a')).Fingerprint()
	a2 := mustKey(t, testRawKey('a')).Fingerprint()
	b := mustKey(t, testRawKey('b')).Fingerprint()
	if a1 != a2 {
		t.Fatalf("fingerprint not stable: %q != %q", a1, a2)
	}
	if a1 == b {
		t.Fatalf("fingerprint collision between different keys: %q", a1)
	}
	if len(a1) != 16 {
		t.Fatalf("fingerprint length = %d, want 16 hex characters", len(a1))
	}
}

func TestLoadKeyFromEnvInline(t *testing.T) {
	raw := testRawKey('i')
	want := mustKey(t, raw).Fingerprint()
	getenv := envMap(map[string]string{EnvEncryptionKey: hex.EncodeToString(raw)})
	got, err := loadKeyFromEnv(getenv, failingOpenFile(t))
	if err != nil {
		t.Fatalf("loadKeyFromEnv() error = %v", err)
	}
	if got.Fingerprint() != want {
		t.Fatalf("loaded fingerprint = %q, want %q", got.Fingerprint(), want)
	}
}

func TestLoadKeyFromEnvFile(t *testing.T) {
	raw := testRawKey('f')
	want := mustKey(t, raw).Fingerprint()
	getenv := envMap(map[string]string{EnvEncryptionKeyFile: "/etc/drey/master.key"})
	openFile := func(path string) (io.ReadCloser, error) {
		if path != "/etc/drey/master.key" {
			t.Fatalf("openFile(%q) called with unexpected path", path)
		}
		return io.NopCloser(bytes.NewReader([]byte(hex.EncodeToString(raw) + "\n"))), nil
	}
	got, err := loadKeyFromEnv(getenv, openFile)
	if err != nil {
		t.Fatalf("loadKeyFromEnv() error = %v", err)
	}
	if got.Fingerprint() != want {
		t.Fatalf("loaded fingerprint = %q, want %q", got.Fingerprint(), want)
	}
}

func TestLoadKeyFromEnvFailures(t *testing.T) {
	raw := testRawKey('e')
	tests := []struct {
		name     string
		env      map[string]string
		openFile keyFileOpener
		want     error
	}{
		{
			name:     "missing",
			env:      map[string]string{},
			openFile: failingOpenFile(t),
			want:     ErrKeyMissing,
		},
		{
			name:     "blank values",
			env:      map[string]string{EnvEncryptionKey: "  ", EnvEncryptionKeyFile: "\n"},
			openFile: failingOpenFile(t),
			want:     ErrKeyMissing,
		},
		{
			name:     "both configured",
			env:      map[string]string{EnvEncryptionKey: hex.EncodeToString(raw), EnvEncryptionKeyFile: "/tmp/k"},
			openFile: failingOpenFile(t),
			want:     ErrKeyInvalid,
		},
		{
			name: "unreadable file",
			env:  map[string]string{EnvEncryptionKeyFile: "/tmp/missing.k"},
			openFile: func(string) (io.ReadCloser, error) {
				return nil, errors.New("permission denied")
			},
			want: ErrKeyInvalid,
		},
		{
			name: "oversized file",
			env:  map[string]string{EnvEncryptionKeyFile: "/tmp/big.k"},
			openFile: func(string) (io.ReadCloser, error) {
				return io.NopCloser(bytes.NewReader(bytes.Repeat([]byte("a"), maxKeyFileSize+1))), nil
			},
			want: ErrKeyInvalid,
		},
		{
			name: "empty file",
			env:  map[string]string{EnvEncryptionKeyFile: "/tmp/empty.k"},
			openFile: func(string) (io.ReadCloser, error) {
				return io.NopCloser(bytes.NewReader([]byte("\n"))), nil
			},
			want: ErrKeyInvalid,
		},
		{
			name:     "invalid inline material",
			env:      map[string]string{EnvEncryptionKey: "too-short"},
			openFile: failingOpenFile(t),
			want:     ErrKeyInvalid,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			key, err := loadKeyFromEnv(envMap(tc.env), tc.openFile)
			if !errors.Is(err, tc.want) {
				t.Fatalf("loadKeyFromEnv() error = %v, want %v", err, tc.want)
			}
			if key != nil {
				t.Fatalf("loadKeyFromEnv() returned %v, want nil key", key)
			}
		})
	}
}

type countingReadCloser struct {
	io.ReadCloser
	reads int
}

func (c *countingReadCloser) Read(p []byte) (int, error) {
	c.reads++
	return c.ReadCloser.Read(p)
}

func (c *countingReadCloser) Stat() (os.FileInfo, error) {
	return c.ReadCloser.(*os.File).Stat()
}

func TestLoadKeyFromEnvRejectsOversizedFileBeforeReading(t *testing.T) {
	path := filepath.Join(t.TempDir(), "large.key")
	if err := os.WriteFile(path, bytes.Repeat([]byte("a"), maxKeyFileSize+1), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	var opened *countingReadCloser
	openFile := func(gotPath string) (io.ReadCloser, error) {
		if gotPath != path {
			t.Fatalf("openFile(%q) called with unexpected path", gotPath)
		}
		file, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		opened = &countingReadCloser{ReadCloser: file}
		return opened, nil
	}

	key, err := loadKeyFromEnv(envMap(map[string]string{EnvEncryptionKeyFile: path}), openFile)
	if !errors.Is(err, ErrKeyInvalid) {
		t.Fatalf("loadKeyFromEnv() error = %v, want ErrKeyInvalid", err)
	}
	if key != nil {
		t.Fatalf("loadKeyFromEnv() returned %v, want nil key", key)
	}
	if opened == nil {
		t.Fatal("openFile seam was not used")
	}
	if opened.reads != 0 {
		t.Fatalf("oversized key file was read %d time(s) before rejection", opened.reads)
	}
}

func TestDeriveKey(t *testing.T) {
	const passphrase = "correct horse battery staple 24"
	first, err := DeriveKey(passphrase)
	if err != nil {
		t.Fatalf("DeriveKey() error = %v", err)
	}
	second, err := DeriveKey(passphrase)
	if err != nil {
		t.Fatalf("DeriveKey() error = %v", err)
	}
	if first.Fingerprint() != second.Fingerprint() {
		t.Fatalf("DeriveKey not deterministic: %q != %q", first.Fingerprint(), second.Fingerprint())
	}
	other, err := DeriveKey(passphrase + "x")
	if err != nil {
		t.Fatalf("DeriveKey() error = %v", err)
	}
	if other.Fingerprint() == first.Fingerprint() {
		t.Fatal("different passphrases derived the same key")
	}
	if _, err := DeriveKey(passphrase[:MinPassphraseSize-1]); !errors.Is(err, ErrKeyInvalid) {
		t.Fatalf("DeriveKey(short) error = %v, want ErrKeyInvalid", err)
	}
}

func envMap(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func failingOpenFile(t *testing.T) func(string) (io.ReadCloser, error) {
	t.Helper()
	return func(path string) (io.ReadCloser, error) {
		t.Fatalf("openFile(%q) must not be called", path)
		return nil, nil
	}
}

func TestLoadKeyFromEnvFuncMatchesLoadKeyFromEnv(t *testing.T) {
	raw := testRawKey('w')
	want := mustKey(t, raw).Fingerprint()

	got, err := LoadKeyFromEnvFunc(envMap(map[string]string{EnvEncryptionKey: hex.EncodeToString(raw)}), nil)
	if err != nil {
		t.Fatalf("LoadKeyFromEnvFunc() error = %v", err)
	}
	if got.Fingerprint() != want {
		t.Fatalf("fingerprint = %q, want %q", got.Fingerprint(), want)
	}

	if _, err := LoadKeyFromEnvFunc(envMap(nil), nil); !errors.Is(err, ErrKeyMissing) {
		t.Fatalf("LoadKeyFromEnvFunc(empty env) error = %v, want ErrKeyMissing", err)
	}
}

func TestResolveKeyAutoGenerateAndReuse(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dataDir := filepath.Join(root, "data-root")
	dbPath := filepath.Join(dataDir, "data", "drey.db")

	first, err := ResolveKey(ResolveOptions{
		DataDir: dataDir,
		DBPath:  dbPath,
		Getenv:  envMap(nil),
	})
	if err != nil {
		t.Fatalf("ResolveKey(first) error = %v", err)
	}
	if first.Source != KeySourceAutoGenerated {
		t.Fatalf("first.Source = %q, want %q", first.Source, KeySourceAutoGenerated)
	}
	if len(first.Warnings) != 0 {
		t.Fatalf("unexpected warnings on fresh key: %v", first.Warnings)
	}

	keyPath := filepath.Join(dataDir, DefaultKeyFileName)
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("Stat(%s) error = %v", keyPath, err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("encryption.key mode = %04o, want 0600", perm)
	}
	content, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(content) != 65 || content[64] != '\n' {
		t.Fatalf("key file length = %d, want 65 (64 lowercase hex + newline)", len(content))
	}
	if string(content[:64]) != strings.ToLower(string(content[:64])) {
		t.Fatalf("key file hex is not lowercase")
	}
	reloaded, err := NewKey(content)
	if err != nil || reloaded.Fingerprint() != first.Key.Fingerprint() {
		t.Fatalf("key file does not match generated key: err=%v", err)
	}

	// Second resolution reuses the exact file without rewriting it.
	second, err := ResolveKey(ResolveOptions{
		DataDir: dataDir,
		DBPath:  dbPath,
		Getenv:  envMap(nil),
	})
	if err != nil {
		t.Fatalf("ResolveKey(second) error = %v", err)
	}
	if second.Source != KeySourceDataDirFile {
		t.Fatalf("second.Source = %q, want %q", second.Source, KeySourceDataDirFile)
	}
	if second.Key.Fingerprint() != first.Key.Fingerprint() {
		t.Fatalf("fingerprint changed on reuse: %q != %q", second.Key.Fingerprint(), first.Key.Fingerprint())
	}
	afterContent, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(afterContent, content) {
		t.Fatal("encryption.key content changed on second resolve")
	}
}

func TestResolveKeyExistingDBGuardrail(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dataDir := filepath.Join(root, "data-root")
	dbPath := filepath.Join(root, "existing.db")
	if err := os.WriteFile(dbPath, []byte("sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := ResolveKey(ResolveOptions{
		DataDir: dataDir,
		DBPath:  dbPath,
		Getenv:  envMap(nil),
	})
	if !errors.Is(err, ErrKeyMissing) {
		t.Fatalf("ResolveKey(existing DB) error = %v, want ErrKeyMissing", err)
	}
	if res != nil {
		t.Fatalf("expected nil result, got %+v", res)
	}
	if !strings.Contains(err.Error(), EnvEncryptionKey) || !strings.Contains(err.Error(), EnvEncryptionKeyFile) || !strings.Contains(err.Error(), DefaultKeyFileName) {
		t.Fatalf("error missing guidance: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dataDir, DefaultKeyFileName)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("encryption.key must not be created when DB exists, stat err = %v", statErr)
	}
}

func TestResolveKeyEnvPrecedenceAndNoFallback(t *testing.T) {
	t.Parallel()
	raw := testRawKey('p')
	hexKey := hex.EncodeToString(raw)
	b64Key := base64.StdEncoding.EncodeToString(raw)
	wantFP := mustKey(t, raw).Fingerprint()

	// All 3 encodings with surrounding whitespace succeed without creating encryption.key.
	for name, val := range map[string]string{
		"raw":    string(raw),
		"hex":    "  " + hexKey + "\n",
		"base64": "\n" + b64Key + "  ",
	} {
		t.Run("valid_"+name, func(t *testing.T) {
			dataDir := filepath.Join(t.TempDir(), "data")
			res, err := ResolveKey(ResolveOptions{
				DataDir: dataDir,
				DBPath:  filepath.Join(dataDir, "data", "drey.db"),
				Getenv:  envMap(map[string]string{EnvEncryptionKey: val}),
			})
			if err != nil {
				t.Fatalf("ResolveKey(%s) error = %v", name, err)
			}
			if res.Source != KeySourceEnv || res.Key.Fingerprint() != wantFP {
				t.Fatalf("ResolveKey(%s) = source:%q fp:%q, want env/%q", name, res.Source, res.Key.Fingerprint(), wantFP)
			}
			if _, statErr := os.Stat(filepath.Join(dataDir, DefaultKeyFileName)); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("env key must not create encryption.key")
			}
		})
	}

	// Invalid / mutually exclusive env vars fail fast without fallback or leakage.
	badCases := []struct {
		name   string
		env    map[string]string
		secret string
	}{
		{"both set", map[string]string{EnvEncryptionKey: hexKey, EnvEncryptionKeyFile: "/tmp/other"}, hexKey},
		{"placeholder", map[string]string{EnvEncryptionKey: "CHANGE_ME"}, "CHANGE_ME"},
		{"bad length", map[string]string{EnvEncryptionKey: "super-secret-short-value"}, "super-secret-short-value"},
		{"bad base64", map[string]string{EnvEncryptionKey: "not-valid-base64-!!!-secret-value"}, "not-valid-base64-!!!-secret-value"},
		{"missing file", map[string]string{EnvEncryptionKeyFile: filepath.Join(t.TempDir(), "missing.key")}, ""},
	}
	for _, tc := range badCases {
		t.Run("invalid_"+tc.name, func(t *testing.T) {
			dataDir := filepath.Join(t.TempDir(), "data")
			_, err := ResolveKey(ResolveOptions{
				DataDir: dataDir,
				DBPath:  filepath.Join(dataDir, "data", "drey.db"),
				Getenv:  envMap(tc.env),
			})
			if !errors.Is(err, ErrKeyInvalid) {
				t.Fatalf("ResolveKey(%s) error = %v, want ErrKeyInvalid", tc.name, err)
			}
			if tc.secret != "" && strings.Contains(err.Error(), tc.secret) {
				t.Fatalf("ResolveKey(%s) error leaked raw value: %v", tc.name, err)
			}
			if _, statErr := os.Stat(filepath.Join(dataDir, DefaultKeyFileName)); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("invalid env must not fall back to creating encryption.key")
			}
		})
	}
}

func TestResolveKeyDataDirPermissionsAndInvalidFile(t *testing.T) {
	t.Parallel()
	raw := testRawKey('d')
	wantFP := mustKey(t, raw).Fingerprint()

	t.Run("permissive mode warns without blocking or overwriting", func(t *testing.T) {
		dataDir := t.TempDir()
		keyPath := filepath.Join(dataDir, DefaultKeyFileName)
		content := []byte(hex.EncodeToString(raw) + "\n")
		if err := os.WriteFile(keyPath, content, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(keyPath, 0o644); err != nil {
			t.Fatal(err)
		}
		res, err := ResolveKey(ResolveOptions{
			DataDir: dataDir,
			DBPath:  filepath.Join(dataDir, "data", "drey.db"),
			Getenv:  envMap(nil),
		})
		if err != nil {
			t.Fatalf("ResolveKey(0644) unexpected error = %v", err)
		}
		if res.Source != KeySourceDataDirFile || res.Key.Fingerprint() != wantFP {
			t.Fatalf("unexpected resolved key: source=%q fp=%q", res.Source, res.Key.Fingerprint())
		}
		if len(res.Warnings) == 0 || !strings.Contains(res.Warnings[0], "0600") {
			t.Fatalf("expected 0600 permission warning, got %v", res.Warnings)
		}
	})

	t.Run("invalid data_dir file fails without overwriting", func(t *testing.T) {
		dataDir := t.TempDir()
		keyPath := filepath.Join(dataDir, DefaultKeyFileName)
		const badContent = "corrupt-key-material-must-not-be-echoed"
		if err := os.WriteFile(keyPath, []byte(badContent), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := ResolveKey(ResolveOptions{
			DataDir: dataDir,
			DBPath:  filepath.Join(dataDir, "data", "drey.db"),
			Getenv:  envMap(nil),
		})
		if !errors.Is(err, ErrKeyInvalid) {
			t.Fatalf("ResolveKey(corrupt) error = %v, want ErrKeyInvalid", err)
		}
		if strings.Contains(err.Error(), badContent) {
			t.Fatalf("error echoed corrupt key content: %v", err)
		}
		got, readErr := os.ReadFile(keyPath)
		if readErr != nil || string(got) != badContent {
			t.Fatalf("corrupt encryption.key was modified: got=%q err=%v", got, readErr)
		}
	})
}

func TestResolveKeyConcurrentAndAtomic(t *testing.T) {
	t.Parallel()
	dataDir := filepath.Join(t.TempDir(), "concurrent")
	dbPath := filepath.Join(dataDir, "data", "drey.db")

	ready := make(chan struct{}, 2)
	release := make(chan struct{})
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		results []*ResolvedKey
		errs    []error
	)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := ResolveKey(ResolveOptions{
				DataDir: dataDir,
				DBPath:  dbPath,
				Getenv:  envMap(nil),
				BeforeCommit: func(_, _ string) error {
					ready <- struct{}{}
					<-release
					return nil
				},
			})
			mu.Lock()
			results = append(results, res)
			errs = append(errs, err)
			mu.Unlock()
		}()
	}
	<-ready
	<-ready
	close(release)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent ResolveKey[%d] error = %v", i, err)
		}
	}
	if results[0].Key.Fingerprint() != results[1].Key.Fingerprint() {
		t.Fatalf("concurrent starters diverged: %q != %q", results[0].Key.Fingerprint(), results[1].Key.Fingerprint())
	}
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != DefaultKeyFileName {
		t.Fatalf("unexpected files in dataDir after concurrent init: %+v", entries)
	}
	raw, err := os.ReadFile(filepath.Join(dataDir, DefaultKeyFileName))
	if err != nil || len(raw) != 65 || raw[64] != '\n' {
		t.Fatalf("final key file invalid: len=%d err=%v", len(raw), err)
	}

	// Empty DBPath must fail closed instead of auto-generating.
	emptyDBDir := filepath.Join(t.TempDir(), "empty-db")
	if _, err := ResolveKey(ResolveOptions{DataDir: emptyDBDir, DBPath: "", Getenv: envMap(nil)}); !errors.Is(err, ErrKeyInvalid) {
		t.Fatalf("ResolveKey(empty DBPath) error = %v, want ErrKeyInvalid", err)
	}

	// Atomicity: failure before commit leaves no encryption.key or temp file behind.
	atomicDir := filepath.Join(t.TempDir(), "atomic")
	_, err = ResolveKey(ResolveOptions{
		DataDir: atomicDir,
		DBPath:  filepath.Join(atomicDir, "data", "drey.db"),
		Getenv:  envMap(nil),
		BeforeCommit: func(tmpPath, targetPath string) error {
			if _, statErr := os.Stat(targetPath); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("target existed before commit: %v", statErr)
			}
			return errors.New("simulated crash before commit")
		},
	})
	if err == nil {
		t.Fatal("expected error from BeforeCommit")
	}
	entries, err = os.ReadDir(atomicDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("temp/partial key file left behind after failed commit: %+v", entries)
	}
}
