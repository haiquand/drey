package declarative

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/haiquand/drey/internal/core/job"
)

type docParser struct {
	file string
}

func formatLine(line int) string { return strconv.Itoa(line) }

func (p *docParser) location(node *yaml.Node) SourceLocation {
	return SourceLocation{File: p.file, Line: nodeLine(node)}
}

func (p *docParser) invalid(node *yaml.Node, format string, args ...any) error {
	loc := p.location(node)
	return fmt.Errorf("%s: %w: %s", loc.String(), ErrInvalidBundle, fmt.Sprintf(format, args...))
}

func (p *docParser) invalidWrapped(node *yaml.Node, err error) error {
	loc := p.location(node)
	return fmt.Errorf("%s: %w: %w", loc.String(), ErrInvalidBundle, err)
}

func nodeLine(node *yaml.Node) int {
	node = derefNode(node)
	if node == nil || node.Line <= 0 {
		return 1
	}
	return node.Line
}

func derefNode(node *yaml.Node) *yaml.Node {
	for node != nil && node.Kind == yaml.AliasNode && node.Alias != nil {
		node = node.Alias
	}
	return node
}

func (p *docParser) parseRoot(src []byte) (*yaml.Node, error) {
	if len(bytes.TrimSpace(src)) == 0 {
		return nil, fmt.Errorf("%s: %w: empty YAML document", p.file, ErrInvalidBundle)
	}
	decoder := yaml.NewDecoder(bytes.NewReader(src))
	// KnownFields is enabled alongside the explicit yaml.Node whitelist below;
	// the node walker enforces the same strictness while preserving file:line.
	decoder.KnownFields(true)
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		return nil, fmt.Errorf("%s: %w: parse YAML: %v", p.file, ErrInvalidBundle, err)
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: %w: parse YAML: %v", p.file, ErrInvalidBundle, err)
	} else if err == nil {
		return nil, fmt.Errorf("%s: %w: multiple YAML documents are not supported", p.file, ErrInvalidBundle)
	}
	if len(document.Content) == 0 {
		return nil, fmt.Errorf("%s: %w: empty YAML document", p.file, ErrInvalidBundle)
	}
	root := derefNode(document.Content[0])
	if root == nil {
		return nil, fmt.Errorf("%s: %w: empty YAML document", p.file, ErrInvalidBundle)
	}
	return root, nil
}

func (p *docParser) mapping(node *yaml.Node, context string, allowed ...string) (map[string]*yaml.Node, []string, error) {
	node = derefNode(node)
	if node == nil || node.Kind != yaml.MappingNode {
		return nil, nil, p.invalid(node, "%s must be a mapping", context)
	}
	if len(node.Content)%2 != 0 {
		return nil, nil, p.invalid(node, "%s is not a valid mapping", context)
	}
	known := make(map[string]struct{}, len(allowed))
	for _, key := range allowed {
		known[key] = struct{}{}
	}
	values := make(map[string]*yaml.Node, len(node.Content)/2)
	order := make([]string, 0, len(node.Content)/2)
	for i := 0; i < len(node.Content); i += 2 {
		keyNode := derefNode(node.Content[i])
		valueNode := node.Content[i+1]
		if keyNode == nil || keyNode.Kind != yaml.ScalarNode {
			return nil, nil, p.invalid(keyNode, "%s keys must be strings", context)
		}
		key := keyNode.Value
		if _, duplicate := values[key]; duplicate {
			return nil, nil, p.invalid(keyNode, "duplicate field %q in %s", key, context)
		}
		if len(known) > 0 {
			if _, ok := known[key]; !ok {
				return nil, nil, p.invalid(keyNode, "unknown field %q in %s", key, context)
			}
		}
		values[key] = valueNode
		order = append(order, key)
	}
	return values, order, nil
}

func (p *docParser) nodeString(node *yaml.Node, field string) (string, error) {
	node = derefNode(node)
	if node == nil || node.Kind != yaml.ScalarNode {
		return "", p.invalid(node, "%s must be a string", field)
	}
	switch node.Tag {
	case "!!null", "!!bool", "!!int", "!!float":
		return "", p.invalid(node, "%s must be a string", field)
	}
	return node.Value, nil
}

func (p *docParser) nodeInt(node *yaml.Node, field string) (int, error) {
	node = derefNode(node)
	if node == nil || node.Kind != yaml.ScalarNode || node.Tag != "!!int" {
		return 0, p.invalid(node, "%s must be an integer", field)
	}
	value, err := strconv.Atoi(strings.TrimSpace(node.Value))
	if err != nil {
		return 0, p.invalid(node, "%s must be an integer", field)
	}
	return value, nil
}

func (p *docParser) nodeBool(node *yaml.Node, field string) (bool, error) {
	node = derefNode(node)
	if node == nil || node.Kind != yaml.ScalarNode || node.Tag != "!!bool" {
		return false, p.invalid(node, "%s must be a boolean", field)
	}
	value, err := strconv.ParseBool(strings.ToLower(strings.TrimSpace(node.Value)))
	if err != nil {
		return false, p.invalid(node, "%s must be a boolean", field)
	}
	return value, nil
}

func (p *docParser) nodeStringList(node *yaml.Node, field string) ([]string, error) {
	node = derefNode(node)
	if node == nil || node.Kind != yaml.SequenceNode {
		return nil, p.invalid(node, "%s must be a list of strings", field)
	}
	out := make([]string, 0, len(node.Content))
	for i, item := range node.Content {
		text, err := p.nodeString(item, fmt.Sprintf("%s[%d]", field, i))
		if err != nil {
			return nil, err
		}
		out = append(out, text)
	}
	return out, nil
}

func (p *docParser) nodeTrimmedStringList(node *yaml.Node, field string) ([]string, error) {
	node = derefNode(node)
	if node == nil || node.Kind != yaml.SequenceNode {
		return nil, p.invalid(node, "%s must be a list of strings", field)
	}
	out := make([]string, 0, len(node.Content))
	for i, item := range node.Content {
		text, err := p.nodeString(item, fmt.Sprintf("%s[%d]", field, i))
		if err != nil {
			return nil, err
		}
		trimmed := strings.TrimSpace(text)
		if trimmed == "" {
			return nil, p.invalid(item, "%s[%d] must not be empty", field, i)
		}
		out = append(out, trimmed)
	}
	return out, nil
}

func (p *docParser) nodeAny(node *yaml.Node) (any, error) {
	node = derefNode(node)
	if node == nil {
		return nil, nil
	}
	switch node.Kind {
	case yaml.ScalarNode:
		switch node.Tag {
		case "!!null":
			return nil, nil
		case "!!bool":
			value, err := strconv.ParseBool(strings.ToLower(strings.TrimSpace(node.Value)))
			if err != nil {
				return nil, p.invalid(node, "invalid boolean %q", node.Value)
			}
			return value, nil
		case "!!int":
			value, err := strconv.ParseInt(strings.TrimSpace(node.Value), 0, 64)
			if err != nil {
				return nil, p.invalid(node, "invalid integer %q", node.Value)
			}
			return value, nil
		case "!!float":
			value, err := strconv.ParseFloat(strings.TrimSpace(node.Value), 64)
			if err != nil {
				return nil, p.invalid(node, "invalid float %q", node.Value)
			}
			return value, nil
		default:
			return node.Value, nil
		}
	case yaml.SequenceNode:
		out := make([]any, 0, len(node.Content))
		for _, item := range node.Content {
			value, err := p.nodeAny(item)
			if err != nil {
				return nil, err
			}
			out = append(out, value)
		}
		return out, nil
	case yaml.MappingNode:
		values, _, err := p.mapping(node, "value")
		if err != nil {
			return nil, err
		}
		out := make(map[string]any, len(values))
		for key, item := range values {
			value, err := p.nodeAny(item)
			if err != nil {
				return nil, err
			}
			out[key] = value
		}
		return out, nil
	default:
		return nil, p.invalid(node, "unsupported YAML node")
	}
}

// parsedDocument is the result of parsing one YAML file before logical merge.
type parsedDocument struct {
	Bundle     *Bundle
	LegacyJob  bool
	EntityKind EntityKind
}

func parseDocumentOnly(file string, src []byte) (*parsedDocument, error) {
	if strings.TrimSpace(file) == "" {
		file = "<input>"
	}
	p := &docParser{file: file}
	root, err := p.parseRoot(src)
	if err != nil {
		return nil, err
	}
	raw, _, err := p.mapping(root, "document")
	if err != nil {
		return nil, err
	}
	if isBundleDocument(raw) {
		bundle, err := p.parseBundleRoot(root)
		if err != nil {
			return nil, err
		}
		return &parsedDocument{Bundle: bundle}, nil
	}
	if kind, ok := singleEntityKind(raw); ok {
		bundle, err := p.parseSingleEntityRoot(root, kind)
		if err != nil {
			return nil, err
		}
		return &parsedDocument{Bundle: bundle, EntityKind: kind}, nil
	}
	jobDef, err := p.parseJobMapping(root, "job", true)
	if err != nil {
		return nil, err
	}
	spec := JobSpec{JobYAML: *jobDef, SourceLocation: p.location(root)}
	bundle := &Bundle{Version: BundleYAMLSchemaVersion, Jobs: []JobSpec{spec}}
	return &parsedDocument{Bundle: bundle, LegacyJob: true}, nil
}

func isBundleDocument(raw map[string]*yaml.Node) bool {
	for _, key := range []string{"repositories", "sources", "backups", "jobs"} {
		if _, ok := raw[key]; ok {
			return true
		}
	}
	if hooks, ok := raw["hooks"]; ok {
		if node := derefNode(hooks); node != nil && node.Kind == yaml.SequenceNode {
			return true
		}
	}
	if _, ok := raw["name"]; ok {
		return false
	}
	if _, ok := raw["steps"]; ok {
		return false
	}
	if hooks, ok := raw["hooks"]; ok {
		if node := derefNode(hooks); node != nil && node.Kind == yaml.MappingNode {
			return false
		}
	}
	// A version-only or unknown-key document is parsed as a bundle so top-level
	// unknown fields produce bundle diagnostics.
	return true
}

// singleEntityKind recognizes the concise single-object YAML documents emitted
// by the entity YAML APIs (Repository/Source/Backup/Hook). Legacy single-Job
// documents always carry steps and are left to parseJobMapping.
func singleEntityKind(raw map[string]*yaml.Node) (EntityKind, bool) {
	if _, ok := raw["steps"]; ok {
		return "", false
	}
	if _, ok := raw["http"]; ok {
		return EntityHooks, true
	}
	if _, ok := raw["repo_name"]; ok {
		return EntityBackups, true
	}
	if _, ok := raw["source_name"]; ok {
		return EntityBackups, true
	}
	if _, ok := raw["paths"]; ok {
		return EntitySources, true
	}
	for _, key := range []string{"type", "location", "password"} {
		if _, ok := raw[key]; ok {
			return EntityRepositories, true
		}
	}
	return "", false
}

func (p *docParser) parseSingleEntityRoot(root *yaml.Node, kind EntityKind) (*Bundle, error) {
	top, _, err := p.mapping(root, "document")
	if err != nil {
		return nil, err
	}
	versionNode, ok := top["version"]
	if !ok {
		return nil, p.invalid(root, "version is required")
	}
	version, err := p.nodeInt(versionNode, "version")
	if err != nil {
		return nil, err
	}
	if version != BundleYAMLSchemaVersion {
		return nil, p.invalid(versionNode, "version must be %d (got %d)", BundleYAMLSchemaVersion, version)
	}
	// Strip the document version before delegating to the shared entity parsers.
	stripped := &yaml.Node{Kind: yaml.MappingNode, Tag: root.Tag, Line: root.Line, Column: root.Column}
	for i := 0; i+1 < len(root.Content); i += 2 {
		key := derefNode(root.Content[i])
		if key != nil && key.Value == "version" {
			continue
		}
		stripped.Content = append(stripped.Content, root.Content[i], root.Content[i+1])
	}
	bundle := &Bundle{Version: BundleYAMLSchemaVersion}
	switch kind {
	case EntityRepositories:
		spec, err := p.parseRepository(stripped, "repository")
		if err != nil {
			return nil, err
		}
		bundle.Repositories = []RepositorySpec{spec}
	case EntitySources:
		spec, err := p.parseSource(stripped, "source")
		if err != nil {
			return nil, err
		}
		bundle.Sources = []SourceSpec{spec}
	case EntityBackups:
		spec, err := p.parseBackup(stripped, "backup")
		if err != nil {
			return nil, err
		}
		bundle.Backups = []BackupSpec{spec}
	case EntityHooks:
		spec, err := p.parseHook(stripped, "hook")
		if err != nil {
			return nil, err
		}
		bundle.Hooks = []HookSpec{spec}
	default:
		return nil, p.invalid(root, "unsupported single entity kind %q", kind)
	}
	return bundle, nil
}

func (p *docParser) parseBundleRoot(root *yaml.Node) (*Bundle, error) {
	top, _, err := p.mapping(root, "bundle", "version", "description", "repositories", "sources", "backups", "hooks", "jobs")
	if err != nil {
		return nil, err
	}
	bundle := &Bundle{Version: BundleYAMLSchemaVersion}
	versionNode, ok := top["version"]
	if !ok {
		return nil, p.invalid(root, "version is required")
	}
	version, err := p.nodeInt(versionNode, "version")
	if err != nil {
		return nil, err
	}
	if version != BundleYAMLSchemaVersion {
		return nil, p.invalid(versionNode, "version must be %d (got %d)", BundleYAMLSchemaVersion, version)
	}
	bundle.Version = version
	if node, ok := top["description"]; ok {
		description, err := p.nodeString(node, "bundle.description")
		if err != nil {
			return nil, err
		}
		if hasControlChars(description) {
			return nil, p.invalid(node, "bundle.description must not contain control characters")
		}
		bundle.Description = strings.TrimSpace(description)
	}

	if node, ok := top["repositories"]; ok {
		items, err := p.sequenceItems(node, "repositories")
		if err != nil {
			return nil, err
		}
		bundle.Repositories = make([]RepositorySpec, 0, len(items))
		for i, item := range items {
			spec, err := p.parseRepository(item, fmt.Sprintf("repositories[%d]", i))
			if err != nil {
				return nil, err
			}
			bundle.Repositories = append(bundle.Repositories, spec)
		}
	}
	if node, ok := top["sources"]; ok {
		items, err := p.sequenceItems(node, "sources")
		if err != nil {
			return nil, err
		}
		bundle.Sources = make([]SourceSpec, 0, len(items))
		for i, item := range items {
			spec, err := p.parseSource(item, fmt.Sprintf("sources[%d]", i))
			if err != nil {
				return nil, err
			}
			bundle.Sources = append(bundle.Sources, spec)
		}
	}
	if node, ok := top["backups"]; ok {
		items, err := p.sequenceItems(node, "backups")
		if err != nil {
			return nil, err
		}
		bundle.Backups = make([]BackupSpec, 0, len(items))
		for i, item := range items {
			spec, err := p.parseBackup(item, fmt.Sprintf("backups[%d]", i))
			if err != nil {
				return nil, err
			}
			bundle.Backups = append(bundle.Backups, spec)
		}
	}
	if node, ok := top["hooks"]; ok {
		items, err := p.sequenceItems(node, "hooks")
		if err != nil {
			return nil, err
		}
		bundle.Hooks = make([]HookSpec, 0, len(items))
		for i, item := range items {
			spec, err := p.parseHook(item, fmt.Sprintf("hooks[%d]", i))
			if err != nil {
				return nil, err
			}
			bundle.Hooks = append(bundle.Hooks, spec)
		}
	}
	if node, ok := top["jobs"]; ok {
		items, err := p.sequenceItems(node, "jobs")
		if err != nil {
			return nil, err
		}
		bundle.Jobs = make([]JobSpec, 0, len(items))
		for i, item := range items {
			context := fmt.Sprintf("jobs[%d]", i)
			def, err := p.parseJobMapping(item, context, false)
			if err != nil {
				return nil, err
			}
			bundle.Jobs = append(bundle.Jobs, JobSpec{
				JobYAML:        *def,
				SourceLocation: p.location(item),
			})
		}
	}
	return bundle, nil
}

func (p *docParser) sequenceItems(node *yaml.Node, context string) ([]*yaml.Node, error) {
	node = derefNode(node)
	if node == nil {
		return nil, nil
	}
	if node.Kind == yaml.ScalarNode && node.Tag == "!!null" {
		return nil, nil
	}
	if node.Kind != yaml.SequenceNode {
		return nil, p.invalid(node, "%s must be a list", context)
	}
	return node.Content, nil
}

func (p *docParser) parseRepository(item *yaml.Node, context string) (RepositorySpec, error) {
	fields, _, err := p.mapping(item, context, "name", "type", "location", "password",
		"copy_chunker_params_from", "rest_auth_enabled", "rest_username", "rest_password")
	if err != nil {
		return RepositorySpec{}, err
	}
	spec := RepositorySpec{SourceLocation: p.location(item)}
	nameNode, ok := fields["name"]
	if !ok {
		return spec, p.invalid(item, "%s.name is required", context)
	}
	name, err := p.nodeString(nameNode, context+".name")
	if err != nil {
		return spec, err
	}
	spec.Name = strings.TrimSpace(name)
	if spec.Name == "" {
		return spec, p.invalid(nameNode, "%s.name must not be empty", context)
	}
	typeNode, ok := fields["type"]
	if !ok {
		return spec, p.invalid(item, "%s.type is required", context)
	}
	repoType, err := p.nodeString(typeNode, context+".type")
	if err != nil {
		return spec, err
	}
	spec.Type = strings.TrimSpace(repoType)
	locationNode, ok := fields["location"]
	if !ok {
		return spec, p.invalid(item, "%s.location is required", context)
	}
	location, err := p.nodeString(locationNode, context+".location")
	if err != nil {
		return spec, err
	}
	spec.Location = strings.TrimSpace(location)
	if spec.Location == "" {
		return spec, p.invalid(locationNode, "%s.location must not be empty", context)
	}
	if node, ok := fields["password"]; ok {
		password, err := p.nodeString(node, context+".password")
		if err != nil {
			return spec, err
		}
		spec.Password = password
	}
	if node, ok := fields["copy_chunker_params_from"]; ok {
		from, err := p.nodeString(node, context+".copy_chunker_params_from")
		if err != nil {
			return spec, err
		}
		spec.CopyChunkerParamsFrom = strings.TrimSpace(from)
		if spec.CopyChunkerParamsFrom == "" {
			return spec, p.invalid(node, "%s.copy_chunker_params_from must not be empty", context)
		}
	}
	if node, ok := fields["rest_auth_enabled"]; ok {
		enabled, err := p.nodeBool(node, context+".rest_auth_enabled")
		if err != nil {
			return spec, err
		}
		spec.RestAuthEnabled = enabled
	}
	if node, ok := fields["rest_username"]; ok {
		username, err := p.nodeString(node, context+".rest_username")
		if err != nil {
			return spec, err
		}
		spec.RestUsername = username
	}
	if node, ok := fields["rest_password"]; ok {
		password, err := p.nodeString(node, context+".rest_password")
		if err != nil {
			return spec, err
		}
		spec.RestPassword = password
	}
	return spec, nil
}

func (p *docParser) parseSource(item *yaml.Node, context string) (SourceSpec, error) {
	fields, _, err := p.mapping(item, context, "name", "paths", "excludes", "agent_name")
	if err != nil {
		return SourceSpec{}, err
	}
	spec := SourceSpec{SourceLocation: p.location(item)}
	nameNode, ok := fields["name"]
	if !ok {
		return spec, p.invalid(item, "%s.name is required", context)
	}
	name, err := p.nodeString(nameNode, context+".name")
	if err != nil {
		return spec, err
	}
	spec.Name = strings.TrimSpace(name)
	if spec.Name == "" {
		return spec, p.invalid(nameNode, "%s.name must not be empty", context)
	}
	pathsNode, ok := fields["paths"]
	if !ok {
		return spec, p.invalid(item, "%s.paths is required", context)
	}
	paths, err := p.nodeTrimmedStringList(pathsNode, context+".paths")
	if err != nil {
		return spec, err
	}
	if len(paths) == 0 {
		return spec, p.invalid(pathsNode, "%s.paths must not be empty", context)
	}
	spec.Paths = paths
	if node, ok := fields["excludes"]; ok {
		excludes, err := p.nodeTrimmedStringList(node, context+".excludes")
		if err != nil {
			return spec, err
		}
		spec.Excludes = excludes
	}
	if node, ok := fields["agent_name"]; ok {
		text, err := p.nodeString(node, context+".agent_name")
		if err != nil {
			return spec, err
		}
		if strings.TrimSpace(text) == "" {
			return spec, p.invalid(node, "%s.agent_name must not be empty", context)
		}
		if hasControlChars(text) || strings.TrimSpace(text) != text {
			return spec, p.invalid(node, "%s.agent_name must not contain control characters or surrounding whitespace", context)
		}
		spec.AgentName = text
	}
	return spec, nil
}

func (p *docParser) parseBackup(item *yaml.Node, context string) (BackupSpec, error) {
	fields, _, err := p.mapping(item, context,
		"name", "repo_name", "source_name", "paths",
		"excludes", "iexcludes", "exclude_files", "exclude_caches",
		"exclude_if_present", "exclude_larger_than", "one_file_system",
		"host", "compression", "skip_if_unchanged",
		"limit_upload", "limit_download", "read_concurrency",
		"agent_name", "tags", "retention", "on",
	)
	if err != nil {
		return BackupSpec{}, err
	}
	spec := BackupSpec{SourceLocation: p.location(item)}
	for _, field := range []struct {
		key string
		dst *string
	}{
		{"name", &spec.Name},
		{"repo_name", &spec.RepoName},
	} {
		node, ok := fields[field.key]
		if !ok {
			return spec, p.invalid(item, "%s.%s is required", context, field.key)
		}
		text, err := p.nodeString(node, context+"."+field.key)
		if err != nil {
			return spec, err
		}
		*field.dst = strings.TrimSpace(text)
		if *field.dst == "" {
			return spec, p.invalid(node, "%s.%s must not be empty", context, field.key)
		}
	}
	if node, ok := fields["source_name"]; ok {
		text, err := p.nodeString(node, context+".source_name")
		if err != nil {
			return spec, err
		}
		spec.SourceName = strings.TrimSpace(text)
		if spec.SourceName == "" {
			return spec, p.invalid(node, "%s.source_name must not be empty", context)
		}
	}
	if node, ok := fields["paths"]; ok {
		paths, err := p.nodeTrimmedStringList(node, context+".paths")
		if err != nil {
			return spec, err
		}
		if len(paths) == 0 {
			return spec, p.invalid(node, "%s.paths must not be empty", context)
		}
		spec.Paths = paths
	}
	if spec.SourceName == "" && len(spec.Paths) == 0 {
		return spec, p.invalid(item, "%s.source_name or paths is required", context)
	}
	if node, ok := fields["excludes"]; ok {
		excludes, err := p.nodeTrimmedStringList(node, context+".excludes")
		if err != nil {
			return spec, err
		}
		spec.Excludes = excludes
	}
	for _, listField := range []struct {
		key string
		dst *[]string
	}{
		{"iexcludes", &spec.IExcludes},
		{"exclude_files", &spec.ExcludeFiles},
		{"exclude_if_present", &spec.ExcludeIfPresent},
	} {
		if node, ok := fields[listField.key]; ok {
			values, err := p.nodeTrimmedStringList(node, context+"."+listField.key)
			if err != nil {
				return spec, err
			}
			*listField.dst = values
		}
	}
	for _, boolField := range []struct {
		key string
		dst *bool
	}{
		{"exclude_caches", &spec.ExcludeCaches},
		{"one_file_system", &spec.OneFileSystem},
		{"skip_if_unchanged", &spec.SkipIfUnchanged},
	} {
		if node, ok := fields[boolField.key]; ok {
			value, err := p.nodeBool(node, context+"."+boolField.key)
			if err != nil {
				return spec, err
			}
			*boolField.dst = value
		}
	}
	for _, strField := range []struct {
		key string
		dst *string
	}{
		{"exclude_larger_than", &spec.ExcludeLargerThan},
		{"host", &spec.Host},
		{"compression", &spec.Compression},
	} {
		if node, ok := fields[strField.key]; ok {
			text, err := p.nodeString(node, context+"."+strField.key)
			if err != nil {
				return spec, err
			}
			*strField.dst = strings.TrimSpace(text)
		}
	}
	for _, intField := range []struct {
		key string
		dst *int
	}{
		{"limit_upload", &spec.LimitUpload},
		{"limit_download", &spec.LimitDownload},
		{"read_concurrency", &spec.ReadConcurrency},
	} {
		if node, ok := fields[intField.key]; ok {
			value, err := p.nodeInt(node, context+"."+intField.key)
			if err != nil {
				return spec, err
			}
			*intField.dst = value
		}
	}
	if node, ok := fields["agent_name"]; ok {
		text, err := p.nodeString(node, context+".agent_name")
		if err != nil {
			return spec, err
		}
		spec.AgentName = strings.TrimSpace(text)
		if spec.AgentName == "" {
			return spec, p.invalid(node, "%s.agent_name must not be empty", context)
		}
	}
	if node, ok := fields["tags"]; ok {
		tags, err := p.nodeTrimmedStringList(node, context+".tags")
		if err != nil {
			return spec, err
		}
		spec.Tags = tags
	}
	if node, ok := fields["retention"]; ok {
		retention, err := p.parseRetention(node, context+".retention")
		if err != nil {
			return spec, err
		}
		spec.Retention = retention
	}
	if node, ok := fields["on"]; ok {
		on, err := p.parseOn(node, context+".on")
		if err != nil {
			return spec, err
		}
		spec.On = on
	}
	return spec, nil
}

func (p *docParser) parseRetention(node *yaml.Node, context string) (RetentionSpec, error) {
	fields, _, err := p.mapping(node, context, "keep_last", "keep_daily", "keep_weekly", "keep_monthly")
	if err != nil {
		return RetentionSpec{}, err
	}
	retention := RetentionSpec{}
	for _, field := range []struct {
		key string
		dst *int
	}{
		{"keep_last", &retention.KeepLast},
		{"keep_daily", &retention.KeepDaily},
		{"keep_weekly", &retention.KeepWeekly},
		{"keep_monthly", &retention.KeepMonthly},
	} {
		valueNode, ok := fields[field.key]
		if !ok {
			continue
		}
		value, err := p.nodeInt(valueNode, context+"."+field.key)
		if err != nil {
			return RetentionSpec{}, err
		}
		if value < 0 {
			return RetentionSpec{}, p.invalid(valueNode, "%s.%s must not be negative", context, field.key)
		}
		*field.dst = value
	}
	return retention, nil
}

func (p *docParser) parseOn(node *yaml.Node, context string) (*job.JobOn, error) {
	fields, _, err := p.mapping(node, context, "cron", "timezone", "overlap")
	if err != nil {
		return nil, err
	}
	on := &job.JobOn{}
	for _, field := range []struct {
		key string
		dst *string
	}{
		{"cron", &on.Cron},
		{"timezone", &on.Timezone},
		{"overlap", &on.Overlap},
	} {
		valueNode, ok := fields[field.key]
		if !ok {
			continue
		}
		value, err := p.nodeString(valueNode, context+"."+field.key)
		if err != nil {
			return nil, err
		}
		*field.dst = value
	}
	normalized, err := job.NormalizeOn(on)
	if err != nil {
		return nil, p.invalidWrapped(node, err)
	}
	return normalized, nil
}

func (p *docParser) parseHook(item *yaml.Node, context string) (HookSpec, error) {
	fields, _, err := p.mapping(item, context, "name", "enabled", "http")
	if err != nil {
		return HookSpec{}, err
	}
	spec := HookSpec{Enabled: true, SourceLocation: p.location(item)}
	nameNode, ok := fields["name"]
	if !ok {
		return spec, p.invalid(item, "%s.name is required", context)
	}
	name, err := p.nodeString(nameNode, context+".name")
	if err != nil {
		return spec, err
	}
	spec.Name = strings.TrimSpace(name)
	if spec.Name == "" {
		return spec, p.invalid(nameNode, "%s.name must not be empty", context)
	}
	if node, ok := fields["enabled"]; ok {
		enabled, err := p.nodeBool(node, context+".enabled")
		if err != nil {
			return spec, err
		}
		spec.Enabled = enabled
	}
	httpNode, ok := fields["http"]
	if !ok {
		return spec, p.invalid(item, "%s.http is required", context)
	}
	httpFields, _, err := p.mapping(httpNode, context+".http",
		"url", "method", "headers", "body_template", "secret_header", "secret_prefix", "secret")
	if err != nil {
		return spec, err
	}
	urlNode, ok := httpFields["url"]
	if !ok {
		return spec, p.invalid(httpNode, "%s.http.url is required", context)
	}
	url, err := p.nodeString(urlNode, context+".http.url")
	if err != nil {
		return spec, err
	}
	spec.HTTP.URL = strings.TrimSpace(url)
	if spec.HTTP.URL == "" {
		return spec, p.invalid(urlNode, "%s.http.url must not be empty", context)
	}
	for _, field := range []struct {
		key string
		dst *string
	}{
		{"method", &spec.HTTP.Method},
		{"body_template", &spec.HTTP.BodyTemplate},
		{"secret_header", &spec.HTTP.SecretHeader},
		{"secret_prefix", &spec.HTTP.SecretPrefix},
		{"secret", &spec.HTTP.Secret},
	} {
		valueNode, ok := httpFields[field.key]
		if !ok {
			continue
		}
		value, err := p.nodeString(valueNode, context+".http."+field.key)
		if err != nil {
			return spec, err
		}
		*field.dst = value
	}
	if headersNode, ok := httpFields["headers"]; ok {
		node := derefNode(headersNode)
		if node == nil || node.Kind != yaml.MappingNode {
			return spec, p.invalid(node, "%s.http.headers must be a mapping", context)
		}
		if len(node.Content)%2 != 0 {
			return spec, p.invalid(node, "%s.http.headers is not a valid mapping", context)
		}
		spec.HTTP.Headers = make(map[string]string, len(node.Content)/2)
		rawSeen := make(map[string]struct{}, len(node.Content)/2)
		canonicalSeen := make(map[string]string, len(node.Content)/2)
		for i := 0; i < len(node.Content); i += 2 {
			keyNode := derefNode(node.Content[i])
			valueNode := node.Content[i+1]
			if keyNode == nil || keyNode.Kind != yaml.ScalarNode {
				return spec, p.invalid(keyNode, "%s.http.headers keys must be strings", context)
			}
			key := keyNode.Value
			if _, duplicate := rawSeen[key]; duplicate {
				return spec, p.invalid(keyNode, "duplicate field %q in %s.http.headers", key, context)
			}
			rawSeen[key] = struct{}{}
			value, err := p.nodeString(valueNode, context+".http.headers."+key)
			if err != nil {
				return spec, err
			}
			canonical := key
			if normalizedName, ok := canonicalHeaderName(key); ok {
				canonical = normalizedName
			}
			if first, duplicate := canonicalSeen[canonical]; duplicate {
				return spec, p.invalid(keyNode, "duplicate header %q in %s.http.headers (conflicts with %q)", key, context, first)
			}
			canonicalSeen[canonical] = key
			spec.HTTP.Headers[canonical] = value
		}
	}
	if err := normalizeHook(&spec); err != nil {
		return spec, p.invalidWrapped(item, err)
	}
	return spec, nil
}

func (p *docParser) parseJobHTTP(node *yaml.Node, context string) (job.HookHTTP, error) {
	fields, _, err := p.mapping(node, context,
		"url", "method", "headers", "body_template", "secret_header", "secret_prefix", "secret")
	if err != nil {
		return job.HookHTTP{}, err
	}
	var http job.HookHTTP
	urlNode, ok := fields["url"]
	if !ok {
		return http, p.invalid(node, "%s.url is required", context)
	}
	if http.URL, err = p.nodeString(urlNode, context+".url"); err != nil {
		return http, err
	}
	http.URL = strings.TrimSpace(http.URL)
	for _, item := range []struct {
		key string
		dst *string
	}{
		{"method", &http.Method},
		{"body_template", &http.BodyTemplate},
		{"secret_header", &http.SecretHeader},
		{"secret_prefix", &http.SecretPrefix},
		{"secret", &http.Secret},
	} {
		if raw, ok := fields[item.key]; ok {
			if *item.dst, err = p.nodeString(raw, context+"."+item.key); err != nil {
				return http, err
			}
		}
	}
	if raw, ok := fields["headers"]; ok {
		node := derefNode(raw)
		if node == nil || node.Kind != yaml.MappingNode {
			return http, p.invalid(node, "%s.headers must be a mapping", context)
		}
		if len(node.Content)%2 != 0 {
			return http, p.invalid(node, "%s.headers is not a valid mapping", context)
		}
		http.Headers = make(map[string]string, len(node.Content)/2)
		for i := 0; i < len(node.Content); i += 2 {
			keyNode := derefNode(node.Content[i])
			if keyNode == nil || keyNode.Kind != yaml.ScalarNode {
				return http, p.invalid(keyNode, "%s.headers keys must be strings", context)
			}
			value, err := p.nodeString(node.Content[i+1], context+".headers."+keyNode.Value)
			if err != nil {
				return http, err
			}
			http.Headers[keyNode.Value] = value
		}
	}
	return http, nil
}

func jobHTTPToMap(http job.HookHTTP) map[string]any {
	out := map[string]any{"url": http.URL}
	if strings.TrimSpace(http.Method) != "" {
		out["method"] = http.Method
	}
	if len(http.Headers) > 0 {
		headers := make(map[string]any, len(http.Headers))
		for key, value := range http.Headers {
			headers[key] = value
		}
		out["headers"] = headers
	}
	if http.BodyTemplate != "" {
		out["body_template"] = http.BodyTemplate
	}
	if http.SecretHeader != "" {
		out["secret_header"] = http.SecretHeader
	}
	if http.SecretPrefix != "" {
		out["secret_prefix"] = http.SecretPrefix
	}
	if http.Secret != "" {
		out["secret"] = http.Secret
	}
	return out
}

func (p *docParser) parseJobHookList(node *yaml.Node, context string) ([]string, []job.HookItem, error) {
	node = derefNode(node)
	if node == nil || node.Kind != yaml.SequenceNode {
		return nil, nil, p.invalid(node, "%s must be a list", context)
	}
	refs := make([]string, 0, len(node.Content))
	items := make([]job.HookItem, 0, len(node.Content))
	for index, raw := range node.Content {
		itemContext := fmt.Sprintf("%s[%d]", context, index)
		item := derefNode(raw)
		if item == nil {
			return nil, nil, p.invalid(item, "%s must be a string or inline http hook", itemContext)
		}
		if item.Kind == yaml.ScalarNode && item.Tag == "!!str" {
			ref := strings.TrimSpace(item.Value)
			if ref == "" {
				return nil, nil, p.invalid(item, "%s must not be empty", itemContext)
			}
			refs = append(refs, ref)
			items = append(items, job.HookItem{Ref: ref})
			continue
		}
		if item.Kind != yaml.MappingNode {
			return nil, nil, p.invalid(item, "%s must be a string or inline http hook", itemContext)
		}
		fields, _, err := p.mapping(item, itemContext, "name", "http", "enabled")
		if err != nil {
			return nil, nil, err
		}
		httpNode, ok := fields["http"]
		if !ok {
			return nil, nil, p.invalid(item, "%s.http is required", itemContext)
		}
		httpSpec, err := p.parseJobHTTP(httpNode, itemContext+".http")
		if err != nil {
			return nil, nil, err
		}
		inline := &job.InlineHook{HTTP: httpSpec}
		if rawName, ok := fields["name"]; ok {
			if inline.Name, err = p.nodeString(rawName, itemContext+".name"); err != nil {
				return nil, nil, err
			}
			inline.Name = strings.TrimSpace(inline.Name)
		}
		if rawEnabled, ok := fields["enabled"]; ok {
			enabled, err := p.nodeBool(rawEnabled, itemContext+".enabled")
			if err != nil {
				return nil, nil, err
			}
			inline.Enabled = &enabled
		}
		items = append(items, job.HookItem{Inline: inline})
	}
	return refs, items, nil
}

func setDeclarativeHookItems(hooks *job.JobHooks, trigger string, items []job.HookItem) {
	refs := make([]string, 0, len(items))
	for _, item := range items {
		if item.Inline == nil && strings.TrimSpace(item.Ref) != "" {
			refs = append(refs, item.Ref)
		}
	}
	switch trigger {
	case "on_start":
		hooks.OnStart, hooks.OnStartItems = refs, items
	case "on_success":
		hooks.OnSuccess, hooks.OnSuccessItems = refs, items
	case "on_failure":
		hooks.OnFailure, hooks.OnFailureItems = refs, items
	}
}

func (p *docParser) parseJobMapping(node *yaml.Node, context string, allowVersion bool) (*job.JobYAML, error) {
	allowed := []string{"name", "on", "hooks", "steps"}
	if allowVersion {
		allowed = append([]string{"version"}, allowed...)
	}
	fields, _, err := p.mapping(node, context, allowed...)
	if err != nil {
		return nil, err
	}
	def := &job.JobYAML{}
	if allowVersion {
		if versionNode, ok := fields["version"]; ok {
			version, err := p.nodeInt(versionNode, context+".version")
			if err != nil {
				return nil, err
			}
			def.Version = version
		}
	} else {
		def.Version = BundleYAMLSchemaVersion
	}
	if nameNode, ok := fields["name"]; ok {
		name, err := p.nodeString(nameNode, context+".name")
		if err != nil {
			return nil, err
		}
		def.Name = strings.TrimSpace(name)
	}
	if onNode, ok := fields["on"]; ok {
		onFields, _, err := p.mapping(onNode, context+".on", "cron", "timezone", "overlap")
		if err != nil {
			return nil, err
		}
		on := &job.JobOn{}
		if item, ok := onFields["cron"]; ok {
			if on.Cron, err = p.nodeString(item, context+".on.cron"); err != nil {
				return nil, err
			}
		}
		if item, ok := onFields["timezone"]; ok {
			if on.Timezone, err = p.nodeString(item, context+".on.timezone"); err != nil {
				return nil, err
			}
		}
		if item, ok := onFields["overlap"]; ok {
			if on.Overlap, err = p.nodeString(item, context+".on.overlap"); err != nil {
				return nil, err
			}
		}
		def.On = on
	}
	if hooksNode, ok := fields["hooks"]; ok {
		hookFields, _, err := p.mapping(hooksNode, context+".hooks", "on_start", "on_success", "on_failure")
		if err != nil {
			return nil, err
		}
		hooks := &job.JobHooks{}
		for _, trigger := range []string{"on_start", "on_success", "on_failure"} {
			item, ok := hookFields[trigger]
			if !ok {
				continue
			}
			_, items, err := p.parseJobHookList(item, context+".hooks."+trigger)
			if err != nil {
				return nil, err
			}
			setDeclarativeHookItems(hooks, trigger, items)
		}
		def.Hooks = hooks
	}
	if stepsNode, ok := fields["steps"]; ok {
		stepSeq := derefNode(stepsNode)
		if stepSeq == nil || stepSeq.Kind != yaml.SequenceNode {
			return nil, p.invalid(stepSeq, "%s.steps must be a list", context)
		}
		def.Steps = make([]job.YAMLStep, 0, len(stepSeq.Content))
		for index, item := range stepSeq.Content {
			stepContext := fmt.Sprintf("%s.steps[%d]", context, index)
			stepFields, _, err := p.mapping(item, stepContext,
				"id", "uses", "needs", "with", "timeout", "retry", "continue_on", "http")
			if err != nil {
				return nil, err
			}
			step := job.YAMLStep{}
			if value, ok := stepFields["id"]; ok {
				if step.ID, err = p.nodeString(value, stepContext+".id"); err != nil {
					return nil, err
				}
			}
			if value, ok := stepFields["uses"]; ok {
				if step.Uses, err = p.nodeString(value, stepContext+".uses"); err != nil {
					return nil, err
				}
			}
			if value, ok := stepFields["http"]; ok {
				httpSpec, err := p.parseJobHTTP(value, stepContext+".http")
				if err != nil {
					return nil, err
				}
				if strings.TrimSpace(step.Uses) == "" {
					step.Uses = job.HTTPActionName
				}
				if strings.TrimSpace(step.Uses) != job.HTTPActionName {
					return nil, p.invalid(value, "%s.http can only be used with uses: http or omitted uses", stepContext)
				}
				if step.With == nil {
					step.With = map[string]any{}
				}
				step.With["http"] = jobHTTPToMap(httpSpec)
			}
			if value, ok := stepFields["needs"]; ok {
				if step.Needs, err = p.nodeStringList(value, stepContext+".needs"); err != nil {
					return nil, err
				}
				if step.Needs == nil {
					step.Needs = []string{}
				}
				step.NeedsSet = true
			}
			if value, ok := stepFields["with"]; ok {
				withNode, _, err := p.mapping(value, stepContext+".with")
				if err != nil {
					return nil, err
				}
				if step.With == nil {
					step.With = make(map[string]any, len(withNode))
				}
				for key, raw := range withNode {
					decoded, err := p.nodeAny(raw)
					if err != nil {
						return nil, err
					}
					step.With[key] = decoded
				}
			}
			if value, ok := stepFields["timeout"]; ok {
				if step.Timeout, err = p.nodeString(value, stepContext+".timeout"); err != nil {
					return nil, err
				}
			}
			if value, ok := stepFields["retry"]; ok {
				retryFields, _, err := p.mapping(value, stepContext+".retry", "limit", "interval", "backoff")
				if err != nil {
					return nil, err
				}
				retry := &job.YAMLRetry{}
				if raw, ok := retryFields["limit"]; ok {
					if retry.Limit, err = p.nodeInt(raw, stepContext+".retry.limit"); err != nil {
						return nil, err
					}
				}
				if raw, ok := retryFields["interval"]; ok {
					if retry.Interval, err = p.nodeString(raw, stepContext+".retry.interval"); err != nil {
						return nil, err
					}
				}
				if raw, ok := retryFields["backoff"]; ok {
					if retry.Backoff, err = p.nodeString(raw, stepContext+".retry.backoff"); err != nil {
						return nil, err
					}
				}
				step.Retry = retry
			}
			if value, ok := stepFields["continue_on"]; ok {
				if step.ContinueOn, err = job.ParseContinueOnNode(value, stepContext+".continue_on"); err != nil {
					return nil, p.invalidWrapped(value, err)
				}
			}
			def.Steps = append(def.Steps, step)
		}
	}
	if err := job.ValidateJobYAML(def); err != nil {
		return nil, p.invalidWrapped(node, err)
	}
	return def, nil
}
