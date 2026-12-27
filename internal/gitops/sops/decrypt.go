package sops

import (
	"bytes"
	"context"
	"crypto/subtle"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"filippo.io/age"
	sopsaes "github.com/getsops/sops/v3/aes"
	sopsage "github.com/getsops/sops/v3/age"
	"github.com/getsops/sops/v3/config"
	sopslogging "github.com/getsops/sops/v3/logging"
	yamlstore "github.com/getsops/sops/v3/stores/yaml"

	"github.com/haiquand/drey/internal/redact"
)

const (
	envAgeKey      = "SOPS_AGE_KEY"
	envAgeKeyFile  = "SOPS_AGE_KEY_FILE"
	maxAgeKeyBytes = 16 << 20 // 16 MiB, matching filippo.io/age
)

func init() {
	// Ensure SOPS SDK internal logrus loggers never emit unredacted messages to
	// stdout/stderr; all decryption tracing flows through internal/gitops/sops
	// using slog + internal/redact.
	for _, l := range sopslogging.Loggers {
		l.SetOutput(io.Discard)
	}
}

// decryptYAML decrypts a SOPS YAML v3 document (single or multi-document)
// purely in memory using the official github.com/getsops/sops/v3 SDK
// (stores/yaml + age + aes). It enforces age-only master keys, injects parsed
// identities directly in memory without mutating process env or touching user
// config directories, verifies the MAC in constant time, and never returns
// plaintext, ciphertext, or key material in errors.
func decryptYAML(ctx context.Context, raw []byte, opts Options) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDecrypt, err)
	}

	store := yamlstore.NewStore(&config.YAMLStoreConfig{Indent: 2})
	tree, err := store.LoadEncryptedFile(raw)
	if err != nil {
		// Never wrap raw SDK parse error text because it can echo YAML content.
		return nil, fmt.Errorf("%w: invalid SOPS YAML document", ErrDecrypt)
	}

	if tree.Metadata.ShamirThreshold > 1 {
		return nil, fmt.Errorf("%w: shamir_threshold > 1 is not supported (only age is supported)", ErrDecrypt)
	}

	var ageKeys []*sopsage.MasterKey
	for _, group := range tree.Metadata.KeyGroups {
		for _, mk := range group {
			ageKey, ok := mk.(*sopsage.MasterKey)
			if !ok {
				return nil, fmt.Errorf("%w: unsupported key backend %q (only age is supported)", ErrDecrypt, mk.TypeToIdentifier())
			}
			ageKeys = append(ageKeys, ageKey)
		}
	}
	if len(ageKeys) == 0 {
		return nil, fmt.Errorf("%w: no age recipients found in sops metadata", ErrDecrypt)
	}
	if tree.Metadata.LastModified.IsZero() {
		return nil, fmt.Errorf("%w: missing lastmodified metadata", ErrDecrypt)
	}
	if tree.Metadata.MessageAuthenticationCode == "" {
		return nil, fmt.Errorf("%w: missing mac metadata", ErrDecrypt)
	}

	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDecrypt, err)
	}

	identities, err := loadAgeIdentities(opts)
	if err != nil {
		return nil, err
	}
	parsed := sopsage.ParsedIdentities(identities)

	var dataKey []byte
	for _, mk := range ageKeys {
		parsed.ApplyToMasterKey(mk)
		key, err := mk.Decrypt()
		if err == nil && len(key) > 0 {
			dataKey = key
			break
		}
		if len(key) > 0 {
			clear(key)
		}
	}
	if len(dataKey) == 0 {
		return nil, fmt.Errorf("%w: failed to decrypt SOPS data key with configured age identities", ErrDecrypt)
	}
	defer clear(dataKey)

	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDecrypt, err)
	}

	cipher := sopsaes.NewCipher()
	computedMAC, err := tree.Decrypt(dataKey, cipher)
	if err != nil {
		return nil, fmt.Errorf("%w: failed to decrypt SOPS document values", ErrDecrypt)
	}

	macAAD := tree.Metadata.LastModified.Format(time.RFC3339)
	expectedMACVal, err := cipher.Decrypt(tree.Metadata.MessageAuthenticationCode, dataKey, macAAD)
	if err != nil {
		return nil, fmt.Errorf("%w: failed to decrypt mac", ErrDecrypt)
	}
	expectedMAC, ok := expectedMACVal.(string)
	if !ok || subtle.ConstantTimeCompare([]byte(expectedMAC), []byte(computedMAC)) != 1 {
		return nil, fmt.Errorf("%w: MAC integrity check failed", ErrDecrypt)
	}

	out, err := store.EmitPlainFile(tree.Branches)
	if err != nil {
		return nil, fmt.Errorf("%w: failed to encode decrypted YAML", ErrDecrypt)
	}
	return out, nil
}

// loadAgeIdentities loads and merges age identities from both SOPS_AGE_KEY and
// SOPS_AGE_KEY_FILE. Options.Env overrides the matching process environment
// variable per source (inline key identities are tried before key-file
// identities). SOPS_AGE_KEY_CMD and SSH keys are intentionally unsupported.
// Any configured source that is invalid or unreadable fails closed without
// echoing key material.
func loadAgeIdentities(opts Options) ([]age.Identity, error) {
	var identities []age.Identity

	var (
		inlineRaw    string
		inlineSource string
	)
	if val, ok := lookupEnvSlice(opts.Env, envAgeKey); ok {
		inlineRaw = val
		inlineSource = "Options.Env " + envAgeKey
	} else if val := strings.TrimSpace(os.Getenv(envAgeKey)); val != "" {
		inlineRaw = val
		inlineSource = envAgeKey
	}
	if inlineRaw != "" {
		ids, err := parseAgeIdentitiesString(inlineRaw, inlineSource)
		if err != nil {
			return nil, err
		}
		identities = append(identities, ids...)
	}

	var (
		filePath   string
		fileSource string
	)
	if val, ok := lookupEnvSlice(opts.Env, envAgeKeyFile); ok {
		filePath = val
		fileSource = "Options.Env " + envAgeKeyFile
	} else if val := strings.TrimSpace(os.Getenv(envAgeKeyFile)); val != "" {
		filePath = val
		fileSource = envAgeKeyFile
	}
	if filePath != "" {
		ids, err := parseAgeIdentitiesFile(filePath, fileSource)
		if err != nil {
			return nil, err
		}
		identities = append(identities, ids...)
	}

	if len(identities) == 0 {
		return nil, fmt.Errorf("%w: no age private key configured (%s or %s)", ErrDecrypt, envAgeKey, envAgeKeyFile)
	}
	return identities, nil
}

func lookupEnvSlice(entries []string, name string) (string, bool) {
	prefix := name + "="
	found := ""
	ok := false
	// Last matching non-empty entry wins (matching standard env override semantics).
	for _, entry := range entries {
		if strings.HasPrefix(entry, prefix) {
			val := strings.TrimSpace(strings.TrimPrefix(entry, prefix))
			if val != "" {
				found = val
				ok = true
			}
		}
	}
	return found, ok
}

func parseAgeIdentitiesString(raw, source string) ([]age.Identity, error) {
	buf := []byte(raw)
	defer clear(buf)
	ids, err := age.ParseIdentities(bytes.NewReader(buf))
	if err != nil {
		// Never wrap raw parser error text because it might echo invalid key input.
		return nil, fmt.Errorf("%w: invalid age identity in %s", ErrDecrypt, source)
	}
	return ids, nil
}

func parseAgeIdentitiesFile(path, source string) ([]age.Identity, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot read %s (%s)", ErrDecrypt, source, redact.Patterns(err.Error()))
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxAgeKeyBytes+1))
	defer clear(data)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot read %s", ErrDecrypt, source)
	}
	if len(data) > maxAgeKeyBytes {
		return nil, fmt.Errorf("%w: %s exceeds maximum size", ErrDecrypt, source)
	}
	ids, err := age.ParseIdentities(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: invalid age identity in %s", ErrDecrypt, source)
	}
	return ids, nil
}
