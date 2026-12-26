// Package sopstest provides test-only helpers for generating ephemeral age
// identities and encrypting YAML documents into SOPS v3 YAML format in memory.
// It must only be imported by tests.
package sopstest

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"fmt"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"filippo.io/age/armor"
	"gopkg.in/yaml.v3"
)

const (
	dataKeyLen = 32
	nonceLen   = 32
	tagLen     = 16
)

// KeyPair holds a generated test-only age identity and its public recipient.
type KeyPair struct {
	PrivateKey string
	Recipient  string
	identity   *age.X25519Identity
}

// GenerateKeyPair returns a fresh ephemeral X25519 age keypair for tests.
func GenerateKeyPair(t testing.TB) KeyPair {
	t.Helper()
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatalf("sopstest: generate age identity: %v", err)
	}
	return KeyPair{
		PrivateKey: id.String(),
		Recipient:  id.Recipient().String(),
		identity:   id,
	}
}

// EncryptYAML encrypts a plaintext YAML document into SOPS v3 YAML format for
// the supplied age recipient strings. All leaf values are encrypted with
// AES-256-GCM and protected with a SHA-512 MAC.
func EncryptYAML(t testing.TB, plaintext []byte, recipients ...string) []byte {
	t.Helper()
	out, err := EncryptYAMLWithError(plaintext, recipients...)
	if err != nil {
		t.Fatalf("sopstest: encrypt YAML: %v", err)
	}
	return out
}

// EncryptYAMLWithError is EncryptYAML returning any error instead of calling t.Fatalf.
func EncryptYAMLWithError(plaintext []byte, recipients ...string) ([]byte, error) {
	if len(recipients) == 0 {
		return nil, fmt.Errorf("sopstest: at least one recipient is required")
	}
	parsedRecipients := make([]age.Recipient, 0, len(recipients))
	for _, raw := range recipients {
		r, err := age.ParseX25519Recipient(strings.TrimSpace(raw))
		if err != nil {
			return nil, fmt.Errorf("sopstest: parse recipient: %w", err)
		}
		parsedRecipients = append(parsedRecipients, r)
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(plaintext, &doc); err != nil {
		return nil, fmt.Errorf("sopstest: parse YAML: %w", err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return nil, fmt.Errorf("sopstest: empty YAML document")
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("sopstest: top-level YAML document must be a mapping")
	}

	dataKey := make([]byte, dataKeyLen)
	if _, err := rand.Read(dataKey); err != nil {
		return nil, fmt.Errorf("sopstest: generate data key: %w", err)
	}
	block, err := aes.NewCipher(dataKey)
	if err != nil {
		return nil, fmt.Errorf("sopstest: create AES cipher: %w", err)
	}

	macHash := sha512.New()
	if err := encryptMapping(root, nil, block, macHash); err != nil {
		return nil, err
	}
	lastModified := time.Now().UTC().Truncate(time.Second)
	macHex := fmt.Sprintf("%X", macHash.Sum(nil))
	encMAC, err := encryptValue(macHex, block, lastModified.Format(time.RFC3339))
	if err != nil {
		return nil, err
	}

	ageEntries := make([]*yaml.Node, 0, len(parsedRecipients))
	for i, r := range parsedRecipients {
		encKey, err := encryptDataKey(dataKey, r)
		if err != nil {
			return nil, err
		}
		entry := &yaml.Node{
			Kind: yaml.MappingNode,
			Content: []*yaml.Node{
				{Kind: yaml.ScalarNode, Value: "recipient"},
				{Kind: yaml.ScalarNode, Value: recipients[i]},
				{Kind: yaml.ScalarNode, Value: "enc"},
				{Kind: yaml.ScalarNode, Style: yaml.LiteralStyle, Value: encKey},
			},
		}
		ageEntries = append(ageEntries, entry)
	}

	sopsNode := &yaml.Node{
		Kind: yaml.MappingNode,
		Content: []*yaml.Node{
			{Kind: yaml.ScalarNode, Value: "age"},
			{Kind: yaml.SequenceNode, Content: ageEntries},
			{Kind: yaml.ScalarNode, Value: "lastmodified"},
			{Kind: yaml.ScalarNode, Style: yaml.DoubleQuotedStyle, Value: lastModified.Format(time.RFC3339)},
			{Kind: yaml.ScalarNode, Value: "mac"},
			{Kind: yaml.ScalarNode, Value: encMAC},
			{Kind: yaml.ScalarNode, Value: "version"},
			{Kind: yaml.ScalarNode, Value: "3.13.3"},
		},
	}
	root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "sops"}, sopsNode)

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		_ = enc.Close()
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func encryptDataKey(dataKey []byte, recipient age.Recipient) (string, error) {
	var buf bytes.Buffer
	aw := armor.NewWriter(&buf)
	w, err := age.Encrypt(aw, recipient)
	if err != nil {
		return "", err
	}
	if _, err := w.Write(dataKey); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	if err := aw.Close(); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func encryptMapping(node *yaml.Node, path []string, block cipher.Block, macHash io.Writer) error {
	for i := 0; i+1 < len(node.Content); i += 2 {
		keyNode := node.Content[i]
		valNode := node.Content[i+1]
		var key string
		if err := keyNode.Decode(&key); err != nil {
			return err
		}
		if err := encryptNode(valNode, append(path, key), block, macHash); err != nil {
			return err
		}
	}
	return nil
}

func encryptNode(node *yaml.Node, path []string, block cipher.Block, macHash io.Writer) error {
	switch node.Kind {
	case yaml.MappingNode:
		return encryptMapping(node, path, block, macHash)
	case yaml.SequenceNode:
		for _, elem := range node.Content {
			if err := encryptNode(elem, path, block, macHash); err != nil {
				return err
			}
		}
		return nil
	case yaml.ScalarNode:
		var val any
		if err := node.Decode(&val); err != nil {
			return err
		}
		if val == nil {
			return nil
		}
		macBytes, err := toMACBytes(val)
		if err != nil {
			return err
		}
		macHash.Write(macBytes)
		if s, ok := val.(string); ok && s == "" {
			return nil
		}
		aad := strings.Join(path, ":") + ":"
		enc, err := encryptValue(val, block, aad)
		if err != nil {
			return err
		}
		*node = yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: enc}
		return nil
	default:
		return fmt.Errorf("sopstest: unsupported YAML node kind %v", node.Kind)
	}
}

func encryptValue(val any, block cipher.Block, aad string) (string, error) {
	var plain []byte
	var dataType string
	switch v := val.(type) {
	case string:
		dataType = "str"
		plain = []byte(v)
	case int:
		dataType = "int"
		plain = []byte(strconv.Itoa(v))
	case int64:
		dataType = "int"
		plain = []byte(strconv.FormatInt(v, 10))
	case float64:
		dataType = "float"
		plain = []byte(strconv.FormatFloat(v, 'f', -1, 64))
	case bool:
		dataType = "bool"
		if v {
			plain = []byte("True")
		} else {
			plain = []byte("False")
		}
	case time.Time:
		dataType = "time"
		var err error
		plain, err = v.MarshalText()
		if err != nil {
			return "", err
		}
	default:
		return "", fmt.Errorf("sopstest: unsupported scalar type %T", val)
	}

	iv := make([]byte, nonceLen)
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCMWithNonceSize(block, nonceLen)
	if err != nil {
		return "", err
	}
	sealed := gcm.Seal(nil, iv, plain, []byte(aad))
	data := sealed[:len(sealed)-tagLen]
	tag := sealed[len(sealed)-tagLen:]
	return fmt.Sprintf("ENC[AES256_GCM,data:%s,iv:%s,tag:%s,type:%s]",
		base64.StdEncoding.EncodeToString(data),
		base64.StdEncoding.EncodeToString(iv),
		base64.StdEncoding.EncodeToString(tag),
		dataType), nil
}

func toMACBytes(val any) ([]byte, error) {
	switch v := val.(type) {
	case string:
		return []byte(v), nil
	case int:
		return []byte(strconv.Itoa(v)), nil
	case int64:
		return []byte(strconv.FormatInt(v, 10)), nil
	case uint64:
		return []byte(strconv.FormatUint(v, 10)), nil
	case float64:
		return []byte(strconv.FormatFloat(v, 'f', -1, 64)), nil
	case bool:
		if v {
			return []byte("True"), nil
		}
		return []byte("False"), nil
	case time.Time:
		return v.MarshalText()
	default:
		return nil, fmt.Errorf("sopstest: unsupported MAC type %T", val)
	}
}
