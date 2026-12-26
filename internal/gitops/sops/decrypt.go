package sops

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"filippo.io/age"
	"filippo.io/age/armor"
	"gopkg.in/yaml.v3"

	"github.com/haiquand/drey/internal/redact"
)

const (
	envAgeKey      = "SOPS_AGE_KEY"
	envAgeKeyFile  = "SOPS_AGE_KEY_FILE"
	sopsDataKeyLen = 32
	aesGCMTagSize  = 16
	maxAgeKeyBytes = 16 << 20 // 16 MiB, matching filippo.io/age
	maxAliasDepth  = 64
)

// macOnlyEncryptedInit matches SOPS v3's fixed 32-byte SHA-512 initializer
// used when sops.mac_only_encrypted is true.
var macOnlyEncryptedInit = []byte{
	0x8a, 0x3f, 0xd2, 0xad, 0x54, 0xce, 0x66, 0x52,
	0x7b, 0x10, 0x34, 0xf3, 0xd1, 0x47, 0xbe, 0x0b,
	0x0b, 0x97, 0x5b, 0x3b, 0xf4, 0x4f, 0x72, 0xc6,
	0xfd, 0xad, 0xec, 0x81, 0x76, 0xf2, 0x7d, 0x69,
}

var encValuePattern = regexp.MustCompile(`^ENC\[AES256_GCM,data:(.+),iv:(.+),tag:(.+),type:(.+)\]$`)

var unsupportedBackends = []string{
	"kms",
	"gcp_kms",
	"azure_keyvault",
	"hc_vault",
	"hckms",
	"pgp",
}

type ageEntry struct {
	recipient string
	enc       string
}

type sopsMetadata struct {
	ageEntries              []ageEntry
	lastModified            time.Time
	hasLastModified         bool
	mac                     string
	unencryptedSuffix       string
	encryptedSuffix         string
	unencryptedRegex        string
	encryptedRegex          string
	unencryptedCommentRegex string
	encryptedCommentRegex   string
	macOnlyEncrypted        bool
	shamirThreshold         int
	hasKeyGroups            bool
	unsupportedBackend      string

	// Compiled regexes populated by compileRules.
	unencRe        *regexp.Regexp
	encRe          *regexp.Regexp
	unencCommentRe *regexp.Regexp
	encCommentRe   *regexp.Regexp
}

func (m *sopsMetadata) compileRules() error {
	var err error
	if m.unencryptedRegex != "" {
		if m.unencRe, err = regexp.Compile(m.unencryptedRegex); err != nil {
			return fmt.Errorf("%w: invalid unencrypted_regex metadata", ErrDecrypt)
		}
	}
	if m.encryptedRegex != "" {
		if m.encRe, err = regexp.Compile(m.encryptedRegex); err != nil {
			return fmt.Errorf("%w: invalid encrypted_regex metadata", ErrDecrypt)
		}
	}
	if m.unencryptedCommentRegex != "" {
		if m.unencCommentRe, err = regexp.Compile(m.unencryptedCommentRegex); err != nil {
			return fmt.Errorf("%w: invalid unencrypted_comment_regex metadata", ErrDecrypt)
		}
	}
	if m.encryptedCommentRegex != "" {
		if m.encCommentRe, err = regexp.Compile(m.encryptedCommentRegex); err != nil {
			return fmt.Errorf("%w: invalid encrypted_comment_regex metadata", ErrDecrypt)
		}
	}
	return nil
}

func (m *sopsMetadata) shouldBeEncrypted(path []string, commentsStack [][]string, isComment bool) bool {
	encrypted := true
	if m.unencryptedSuffix != "" {
		for _, segment := range path {
			if strings.HasSuffix(segment, m.unencryptedSuffix) {
				encrypted = false
				break
			}
		}
	}
	if m.encryptedSuffix != "" {
		encrypted = false
		for _, segment := range path {
			if strings.HasSuffix(segment, m.encryptedSuffix) {
				encrypted = true
				break
			}
		}
	}
	if m.unencRe != nil {
		for _, segment := range path {
			if m.unencRe.MatchString(segment) {
				encrypted = false
				break
			}
		}
	}
	if m.encRe != nil {
		encrypted = false
		for _, segment := range path {
			if m.encRe.MatchString(segment) {
				encrypted = true
				break
			}
		}
	}
	if m.unencCommentRe != nil {
	unencComments:
		for _, cs := range commentsStack {
			for _, c := range cs {
				if m.unencCommentRe.MatchString(c) {
					encrypted = false
					break unencComments
				}
			}
		}
	}
	if m.encCommentRe != nil {
		lenStack := len(commentsStack)
		lenLast := len(commentsStack[lenStack-1])
		encrypted = false
	encComments:
		for i, cs := range commentsStack {
			for j, c := range cs {
				if isComment && i == lenStack-1 && j == lenLast-1 {
					continue
				}
				if m.encCommentRe.MatchString(c) {
					encrypted = true
					break encComments
				}
			}
		}
	}
	return encrypted
}

// decryptYAML decrypts a SOPS YAML v3 document (single or multi-document)
// purely in memory using filippo.io/age and standard library AES-256-GCM +
// SHA-512 MAC verification.
func decryptYAML(ctx context.Context, raw []byte, opts Options) ([]byte, error) {
	// Validate uniqueness of YAML mapping keys before walking yaml.Node trees.
	if err := validateYAMLUniqueKeys(raw); err != nil {
		return nil, fmt.Errorf("%w: invalid YAML document", ErrDecrypt)
	}

	var docs []*yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	for {
		var doc yaml.Node
		err := dec.Decode(&doc)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: invalid YAML document", ErrDecrypt)
		}
		docs = append(docs, &doc)
	}
	if len(docs) == 0 {
		return nil, fmt.Errorf("%w: empty YAML document", ErrDecrypt)
	}

	var meta *sopsMetadata
	for _, doc := range docs {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrDecrypt, err)
		}
		docMeta, err := extractAndStripMetadata(doc)
		if err != nil {
			return nil, err
		}
		if docMeta != nil && meta == nil {
			meta = docMeta
		}
	}
	if meta == nil {
		return nil, fmt.Errorf("%w: missing sops metadata", ErrDecrypt)
	}
	if meta.unsupportedBackend != "" {
		return nil, fmt.Errorf("%w: unsupported key backend %q (only age is supported)", ErrDecrypt, meta.unsupportedBackend)
	}
	if meta.shamirThreshold > 1 {
		return nil, fmt.Errorf("%w: shamir_threshold > 1 is not supported (only age is supported)", ErrDecrypt)
	}
	if len(meta.ageEntries) == 0 {
		return nil, fmt.Errorf("%w: no age recipients found in sops metadata", ErrDecrypt)
	}
	if !meta.hasLastModified {
		return nil, fmt.Errorf("%w: missing lastmodified metadata", ErrDecrypt)
	}
	if meta.mac == "" {
		return nil, fmt.Errorf("%w: missing mac metadata", ErrDecrypt)
	}
	if err := meta.compileRules(); err != nil {
		return nil, err
	}

	identities, err := loadAgeIdentities(opts)
	if err != nil {
		return nil, err
	}
	dataKey, err := decryptDataKeyWithAge(meta.ageEntries, identities)
	if err != nil {
		return nil, err
	}
	defer clear(dataKey)

	block, err := aes.NewCipher(dataKey)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid data key", ErrDecrypt)
	}

	macHash := sha512.New()
	if meta.macOnlyEncrypted {
		macHash.Write(macOnlyEncryptedInit)
	}

	for _, doc := range docs {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrDecrypt, err)
		}
		if err := decryptDocumentNode(doc, block, meta, macHash); err != nil {
			return nil, err
		}
	}

	computedMAC := fmt.Sprintf("%X", macHash.Sum(nil))
	macAAD := meta.lastModified.Format(time.RFC3339)
	expectedMACVal, err := decryptEncryptedValue(meta.mac, block, macAAD)
	if err != nil {
		return nil, fmt.Errorf("%w: failed to decrypt mac", ErrDecrypt)
	}
	expectedMAC, ok := expectedMACVal.(string)
	if !ok || subtle.ConstantTimeCompare([]byte(expectedMAC), []byte(computedMAC)) != 1 {
		return nil, fmt.Errorf("%w: MAC integrity check failed", ErrDecrypt)
	}

	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	for _, doc := range docs {
		if err := enc.Encode(doc); err != nil {
			_ = enc.Close()
			return nil, fmt.Errorf("%w: failed to encode decrypted YAML", ErrDecrypt)
		}
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("%w: failed to finalize decrypted YAML", ErrDecrypt)
	}
	return out.Bytes(), nil
}

func validateYAMLUniqueKeys(raw []byte) error {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	for {
		var tmp map[string]any
		err := dec.Decode(&tmp)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func extractAndStripMetadata(doc *yaml.Node) (*sopsMetadata, error) {
	if doc == nil {
		return nil, nil
	}
	root := doc
	if root.Kind == yaml.DocumentNode {
		if len(root.Content) == 0 {
			return nil, nil
		}
		root = root.Content[0]
	}
	root = derefAlias(root)
	if root == nil {
		return nil, nil
	}
	if root.Kind == yaml.ScalarNode && root.ShortTag() == "!!null" {
		return nil, nil
	}
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%w: top-level YAML document must be a mapping", ErrDecrypt)
	}

	sopsIdx := -1
	for i := 0; i+1 < len(root.Content); i += 2 {
		k := derefAlias(root.Content[i])
		if k != nil && k.Kind == yaml.ScalarNode && k.Value == "sops" {
			if sopsIdx >= 0 {
				return nil, fmt.Errorf("%w: duplicate sops metadata entry", ErrDecrypt)
			}
			sopsIdx = i
		}
	}
	if sopsIdx < 0 {
		return nil, nil
	}

	metaNode := derefAlias(root.Content[sopsIdx+1])
	if metaNode == nil || metaNode.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%w: sops metadata must be a mapping", ErrDecrypt)
	}

	meta, err := parseMetadata(metaNode)
	if err != nil {
		return nil, err
	}

	// Remove the sops key/value pair from the emitted document.
	root.Content = append(root.Content[:sopsIdx], root.Content[sopsIdx+2:]...)
	return meta, nil
}

func parseMetadata(node *yaml.Node) (*sopsMetadata, error) {
	meta := &sopsMetadata{}
	for i := 0; i+1 < len(node.Content); i += 2 {
		k := derefAlias(node.Content[i])
		v := derefAlias(node.Content[i+1])
		if k == nil || k.Kind != yaml.ScalarNode || v == nil {
			continue
		}
		switch k.Value {
		case "age":
			entries, err := parseAgeEntries(v)
			if err != nil {
				return nil, err
			}
			meta.ageEntries = append(meta.ageEntries, entries...)
		case "key_groups":
			meta.hasKeyGroups = true
			if err := parseKeyGroups(v, meta); err != nil {
				return nil, err
			}
		case "kms", "gcp_kms", "azure_keyvault", "hc_vault", "hckms", "pgp":
			if hasNonEmptyBackendValue(v) && meta.unsupportedBackend == "" {
				meta.unsupportedBackend = k.Value
			}
		case "lastmodified":
			var raw string
			if err := v.Decode(&raw); err != nil || strings.TrimSpace(raw) == "" {
				return nil, fmt.Errorf("%w: invalid lastmodified metadata", ErrDecrypt)
			}
			parsed, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				parsed, err = time.Parse(time.RFC3339Nano, raw)
				if err != nil {
					return nil, fmt.Errorf("%w: invalid lastmodified timestamp", ErrDecrypt)
				}
			}
			meta.lastModified = parsed
			meta.hasLastModified = true
		case "mac":
			if err := v.Decode(&meta.mac); err != nil {
				return nil, fmt.Errorf("%w: invalid mac metadata", ErrDecrypt)
			}
		case "unencrypted_suffix":
			if err := v.Decode(&meta.unencryptedSuffix); err != nil {
				return nil, fmt.Errorf("%w: invalid unencrypted_suffix metadata", ErrDecrypt)
			}
		case "encrypted_suffix":
			if err := v.Decode(&meta.encryptedSuffix); err != nil {
				return nil, fmt.Errorf("%w: invalid encrypted_suffix metadata", ErrDecrypt)
			}
		case "unencrypted_regex":
			if err := v.Decode(&meta.unencryptedRegex); err != nil {
				return nil, fmt.Errorf("%w: invalid unencrypted_regex metadata", ErrDecrypt)
			}
		case "encrypted_regex":
			if err := v.Decode(&meta.encryptedRegex); err != nil {
				return nil, fmt.Errorf("%w: invalid encrypted_regex metadata", ErrDecrypt)
			}
		case "unencrypted_comment_regex":
			if err := v.Decode(&meta.unencryptedCommentRegex); err != nil {
				return nil, fmt.Errorf("%w: invalid unencrypted_comment_regex metadata", ErrDecrypt)
			}
		case "encrypted_comment_regex":
			if err := v.Decode(&meta.encryptedCommentRegex); err != nil {
				return nil, fmt.Errorf("%w: invalid encrypted_comment_regex metadata", ErrDecrypt)
			}
		case "mac_only_encrypted":
			if err := v.Decode(&meta.macOnlyEncrypted); err != nil {
				return nil, fmt.Errorf("%w: invalid mac_only_encrypted metadata", ErrDecrypt)
			}
		case "shamir_threshold":
			if err := v.Decode(&meta.shamirThreshold); err != nil {
				return nil, fmt.Errorf("%w: invalid shamir_threshold metadata", ErrDecrypt)
			}
		}
	}
	return meta, nil
}

func hasNonEmptyBackendValue(node *yaml.Node) bool {
	if node == nil {
		return false
	}
	switch node.Kind {
	case yaml.SequenceNode:
		return len(node.Content) > 0
	case yaml.MappingNode:
		return len(node.Content) > 0
	case yaml.ScalarNode:
		return node.ShortTag() != "!!null" && strings.TrimSpace(node.Value) != ""
	default:
		return false
	}
}

func parseAgeEntries(node *yaml.Node) ([]ageEntry, error) {
	if node.Kind == yaml.ScalarNode && node.ShortTag() == "!!null" {
		return nil, nil
	}
	if node.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("%w: sops.age must be a sequence", ErrDecrypt)
	}
	entries := make([]ageEntry, 0, len(node.Content))
	for _, item := range node.Content {
		item = derefAlias(item)
		if item == nil || item.Kind != yaml.MappingNode {
			return nil, fmt.Errorf("%w: sops.age entry must be a mapping", ErrDecrypt)
		}
		var e ageEntry
		for i := 0; i+1 < len(item.Content); i += 2 {
			k := derefAlias(item.Content[i])
			v := derefAlias(item.Content[i+1])
			if k == nil || k.Kind != yaml.ScalarNode || v == nil {
				continue
			}
			switch k.Value {
			case "recipient":
				_ = v.Decode(&e.recipient)
			case "enc":
				_ = v.Decode(&e.enc)
			}
		}
		if strings.TrimSpace(e.enc) == "" {
			continue
		}
		entries = append(entries, e)
	}
	return entries, nil
}

func parseKeyGroups(node *yaml.Node, meta *sopsMetadata) error {
	if node.Kind == yaml.ScalarNode && node.ShortTag() == "!!null" {
		return nil
	}
	if node.Kind != yaml.SequenceNode {
		return fmt.Errorf("%w: sops.key_groups must be a sequence", ErrDecrypt)
	}
	if len(node.Content) > 1 {
		meta.unsupportedBackend = "key_groups"
		return nil
	}
	for _, group := range node.Content {
		group = derefAlias(group)
		if group == nil || group.Kind != yaml.MappingNode {
			return fmt.Errorf("%w: sops.key_groups entry must be a mapping", ErrDecrypt)
		}
		for i := 0; i+1 < len(group.Content); i += 2 {
			k := derefAlias(group.Content[i])
			v := derefAlias(group.Content[i+1])
			if k == nil || k.Kind != yaml.ScalarNode || v == nil {
				continue
			}
			if k.Value == "age" {
				entries, err := parseAgeEntries(v)
				if err != nil {
					return err
				}
				meta.ageEntries = append(meta.ageEntries, entries...)
				continue
			}
			for _, unsupported := range unsupportedBackends {
				if k.Value == unsupported && hasNonEmptyBackendValue(v) {
					meta.unsupportedBackend = unsupported
					return nil
				}
			}
		}
	}
	return nil
}

func loadAgeIdentities(opts Options) ([]age.Identity, error) {
	// Precedence:
	// 1. Options.Env SOPS_AGE_KEY
	// 2. Options.Env SOPS_AGE_KEY_FILE
	// 3. Process env SOPS_AGE_KEY
	// 4. Process env SOPS_AGE_KEY_FILE
	if rawKey, ok := lookupEnvSlice(opts.Env, envAgeKey); ok {
		return parseAgeIdentitiesString(rawKey, "Options.Env "+envAgeKey)
	}
	if keyFile, ok := lookupEnvSlice(opts.Env, envAgeKeyFile); ok {
		return parseAgeIdentitiesFile(keyFile, "Options.Env "+envAgeKeyFile)
	}
	if rawKey := strings.TrimSpace(os.Getenv(envAgeKey)); rawKey != "" {
		return parseAgeIdentitiesString(rawKey, envAgeKey)
	}
	if keyFile := strings.TrimSpace(os.Getenv(envAgeKeyFile)); keyFile != "" {
		return parseAgeIdentitiesFile(keyFile, envAgeKeyFile)
	}
	return nil, fmt.Errorf("%w: no age private key configured (%s or %s)", ErrDecrypt, envAgeKey, envAgeKeyFile)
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
	// Support literal "\n" escapes? No, standard sops passes newline-separated
	// keys; ParseIdentities already ignores blank lines and "#" comments.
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

func decryptDataKeyWithAge(entries []ageEntry, identities []age.Identity) ([]byte, error) {
	for _, entry := range entries {
		// Try each identity individually so a matching identity succeeds even if
		// another recipient entry or identity is unrelated.
		for _, id := range identities {
			key, err := tryDecryptAgeBlob(entry.enc, id)
			if err != nil {
				continue
			}
			if len(key) != sopsDataKeyLen {
				clear(key)
				return nil, fmt.Errorf("%w: decrypted data key has unexpected length", ErrDecrypt)
			}
			return key, nil
		}
	}
	return nil, fmt.Errorf("%w: failed to decrypt data key with configured age identities", ErrDecrypt)
}

func tryDecryptAgeBlob(enc string, id age.Identity) ([]byte, error) {
	trimmed := strings.TrimSpace(enc)
	var src io.Reader = strings.NewReader(trimmed)
	if strings.HasPrefix(trimmed, "-----BEGIN AGE ENCRYPTED FILE-----") {
		src = armor.NewReader(src)
	}
	r, err := age.Decrypt(src, id)
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(r, sopsDataKeyLen+1))
	if err != nil {
		clear(data)
		return nil, err
	}
	return data, nil
}

func decryptDocumentNode(doc *yaml.Node, block cipher.Block, meta *sopsMetadata, macHash io.Writer) error {
	if doc == nil {
		return nil
	}
	root := doc
	if root.Kind == yaml.DocumentNode {
		if len(root.Content) == 0 {
			return nil
		}
		root = root.Content[0]
	}
	root = derefAlias(root)
	if root == nil || (root.Kind == yaml.ScalarNode && root.ShortTag() == "!!null") {
		return nil
	}
	return walkMappingNode(root, nil, [][]string{{}}, block, meta, macHash, 0)
}

func walkMappingNode(node *yaml.Node, path []string, commentsStack [][]string, block cipher.Block, meta *sopsMetadata, macHash io.Writer, depth int) error {
	if depth > maxAliasDepth {
		return fmt.Errorf("%w: YAML nesting or alias depth exceeded", ErrDecrypt)
	}
	node = derefAlias(node)
	if node == nil || node.Kind != yaml.MappingNode {
		return fmt.Errorf("%w: expected YAML mapping node", ErrDecrypt)
	}
	// Copy stack slice header so nested mutations do not leak to siblings.
	localStack := append(append([][]string(nil), commentsStack...), nil)
	addComments := func(comment string) {
		for _, line := range splitCommentLines(comment) {
			localStack[len(localStack)-1] = append(localStack[len(localStack)-1], line)
		}
	}
	clearActiveComments := func() {
		localStack[len(localStack)-1] = nil
	}

	addComments(node.HeadComment)
	addComments(node.LineComment)

	for i := 0; i+1 < len(node.Content); i += 2 {
		keyNode := derefAlias(node.Content[i])
		valNode := node.Content[i+1]
		if keyNode == nil || keyNode.Kind != yaml.ScalarNode {
			return fmt.Errorf("%w: mapping contains non-scalar key", ErrDecrypt)
		}
		var keyAny any
		if err := keyNode.Decode(&keyAny); err != nil {
			return fmt.Errorf("%w: invalid mapping key", ErrDecrypt)
		}
		keyStr, ok := keyAny.(string)
		if !ok {
			return fmt.Errorf("%w: non-string mapping key is not supported", ErrDecrypt)
		}

		addComments(keyNode.HeadComment)
		addComments(keyNode.LineComment)
		resolvedVal := derefAlias(valNode)
		if resolvedVal != nil && resolvedVal.Kind == yaml.ScalarNode {
			addComments(valNode.HeadComment)
			addComments(valNode.LineComment)
		}

		nextPath := append(path, keyStr)
		if err := walkValueNode(valNode, nextPath, localStack, block, meta, macHash, depth+1); err != nil {
			return err
		}
		clearActiveComments()

		if resolvedVal != nil && resolvedVal.Kind == yaml.ScalarNode {
			addComments(valNode.FootComment)
		}
		addComments(keyNode.FootComment)
	}
	addComments(node.FootComment)
	return nil
}

func walkSequenceNode(node *yaml.Node, path []string, commentsStack [][]string, block cipher.Block, meta *sopsMetadata, macHash io.Writer, depth int) error {
	if depth > maxAliasDepth {
		return fmt.Errorf("%w: YAML nesting or alias depth exceeded", ErrDecrypt)
	}
	localStack := append(append([][]string(nil), commentsStack...), nil)
	addComments := func(comment string) {
		for _, line := range splitCommentLines(comment) {
			localStack[len(localStack)-1] = append(localStack[len(localStack)-1], line)
		}
	}
	addComments(node.HeadComment)
	addComments(node.LineComment)
	for _, elem := range node.Content {
		addComments(elem.HeadComment)
		addComments(elem.LineComment)
		if err := walkValueNode(elem, path, localStack, block, meta, macHash, depth+1); err != nil {
			return err
		}
		localStack[len(localStack)-1] = nil
		addComments(elem.FootComment)
	}
	addComments(node.FootComment)
	return nil
}

func walkValueNode(node *yaml.Node, path []string, commentsStack [][]string, block cipher.Block, meta *sopsMetadata, macHash io.Writer, depth int) error {
	if depth > maxAliasDepth {
		return fmt.Errorf("%w: YAML nesting or alias depth exceeded", ErrDecrypt)
	}
	target := derefAlias(node)
	if target == nil {
		return nil
	}
	switch target.Kind {
	case yaml.MappingNode:
		return walkMappingNode(target, path, commentsStack, block, meta, macHash, depth)
	case yaml.SequenceNode:
		return walkSequenceNode(target, path, commentsStack, block, meta, macHash, depth)
	case yaml.ScalarNode:
		// If the node is an alias, replace in-place only after checking its value.
		var val any
		if err := target.Decode(&val); err != nil {
			return fmt.Errorf("%w: invalid YAML scalar", ErrDecrypt)
		}
		if val == nil {
			return nil
		}
		encrypted := meta.shouldBeEncrypted(path, commentsStack, false)
		var plain any = val
		if encrypted {
			strVal, ok := val.(string)
			if !ok {
				return fmt.Errorf("%w: expected encrypted string value", ErrDecrypt)
			}
			if strVal == "" {
				plain = ""
			} else {
				aad := strings.Join(path, ":") + ":"
				dec, err := decryptEncryptedValue(strVal, block, aad)
				if err != nil {
					return err
				}
				plain = dec
			}
			var encoded yaml.Node
			if err := encoded.Encode(plain); err != nil {
				return fmt.Errorf("%w: failed to encode decrypted value", ErrDecrypt)
			}
			// Preserve existing comments on the scalar node.
			encoded.HeadComment = node.HeadComment
			encoded.LineComment = node.LineComment
			encoded.FootComment = node.FootComment
			*node = encoded
		}
		if !meta.macOnlyEncrypted || encrypted {
			if _, isComment := plain.(sopsComment); !isComment {
				b, err := valueToMACBytes(plain)
				if err != nil {
					return err
				}
				macHash.Write(b)
			}
		}
		return nil
	default:
		return fmt.Errorf("%w: unsupported YAML node kind", ErrDecrypt)
	}
}

type sopsComment struct {
	value string
}

func splitCommentLines(comment string) []string {
	if comment == "" {
		return nil
	}
	lines := strings.Split(comment, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			line = line[1:]
		}
		out = append(out, line)
	}
	return out
}

func decryptEncryptedValue(ciphertext string, block cipher.Block, aad string) (any, error) {
	if ciphertext == "" {
		return "", nil
	}
	matches := encValuePattern.FindStringSubmatch(ciphertext)
	if matches == nil {
		return nil, fmt.Errorf("%w: invalid encrypted value format", ErrDecrypt)
	}
	data, err := base64.StdEncoding.DecodeString(matches[1])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid encrypted value data encoding", ErrDecrypt)
	}
	iv, err := base64.StdEncoding.DecodeString(matches[2])
	if err != nil || len(iv) == 0 {
		return nil, fmt.Errorf("%w: invalid encrypted value iv encoding", ErrDecrypt)
	}
	tag, err := base64.StdEncoding.DecodeString(matches[3])
	if err != nil || len(tag) != aesGCMTagSize {
		return nil, fmt.Errorf("%w: invalid encrypted value tag encoding", ErrDecrypt)
	}
	datatype := matches[4]

	gcm, err := cipher.NewGCMWithNonceSize(block, len(iv))
	if err != nil {
		return nil, fmt.Errorf("%w: invalid AES-GCM nonce size", ErrDecrypt)
	}
	combined := make([]byte, len(data)+len(tag))
	copy(combined, data)
	copy(combined[len(data):], tag)
	plaintext, err := gcm.Open(nil, iv, combined, []byte(aad))
	if err != nil {
		return nil, fmt.Errorf("%w: AES-GCM authentication failed", ErrDecrypt)
	}
	text := string(plaintext)
	switch datatype {
	case "str":
		return text, nil
	case "int":
		v, err := strconv.Atoi(text)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid decrypted int value", ErrDecrypt)
		}
		return v, nil
	case "float":
		v, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid decrypted float value", ErrDecrypt)
		}
		return v, nil
	case "bool":
		v, err := strconv.ParseBool(text)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid decrypted bool value", ErrDecrypt)
		}
		return v, nil
	case "bytes":
		return plaintext, nil
	case "time":
		var ts time.Time
		if err := ts.UnmarshalText(plaintext); err != nil {
			return nil, fmt.Errorf("%w: invalid decrypted time value", ErrDecrypt)
		}
		return ts, nil
	case "comment":
		return sopsComment{value: text}, nil
	default:
		return nil, fmt.Errorf("%w: unsupported encrypted datatype", ErrDecrypt)
	}
}

func valueToMACBytes(in any) ([]byte, error) {
	switch v := in.(type) {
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
	case []byte:
		return v, nil
	case time.Time:
		return v.MarshalText()
	case sopsComment:
		return []byte(v.value), nil
	default:
		return nil, fmt.Errorf("%w: unsupported value type for MAC calculation", ErrDecrypt)
	}
}
