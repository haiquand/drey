package declarative

import (
	"bytes"
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/core/job"
)

// FormatBundleYAML validates a Bundle and renders its canonical YAML form.
// It accepts a *Bundle or Bundle value.
func FormatBundleYAML(input any) ([]byte, error) {
	var bundle *Bundle
	switch typed := input.(type) {
	case *Bundle:
		bundle = typed
	case Bundle:
		copy := typed
		bundle = &copy
	case nil:
		return nil, fmt.Errorf("%w: bundle is nil", ErrInvalidBundle)
	default:
		return nil, fmt.Errorf("%w: unsupported bundle type %T", ErrInvalidBundle, input)
	}
	prepared, err := prepareBundle(bundle)
	if err != nil {
		return nil, err
	}
	if err := ValidateBundleWithOptions(context.Background(), prepared, ValidationOptions{}); err != nil {
		return nil, err
	}
	return encodeBundle(prepared)
}

// RenderBundleYAML canonically renders an already-parsed/normalized Bundle
// without re-resolving secret references. Callers that render masked copies use
// this to avoid needing the original secret resolver.
func RenderBundleYAML(bundle *Bundle) ([]byte, error) {
	prepared, err := prepareBundle(bundle)
	if err != nil {
		return nil, err
	}
	if prepared.Version == 0 {
		prepared.Version = BundleYAMLSchemaVersion
	}
	return encodeBundle(prepared)
}

// FormatBundleYAMLString is the string-returning convenience wrapper.
func FormatBundleYAMLString(input any) (string, error) {
	out, err := FormatBundleYAML(input)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// FormatSingleEntityYAML renders a single declarative entity canonically.
// It accepts either (kind, entity) or a single typed entity argument whose
// kind is inferred.
func FormatSingleEntityYAML(args ...any) ([]byte, error) {
	kind, entity, err := normalizeSingleEntityArgs(args)
	if err != nil {
		return nil, err
	}
	return formatSingleEntity(kind, entity)
}

// FormatEntityYAML is an alias for FormatSingleEntityYAML.
func FormatEntityYAML(args ...any) ([]byte, error) { return FormatSingleEntityYAML(args...) }

// FormatRepositoryYAML renders a single repository YAML document.
func FormatRepositoryYAML(spec *RepositorySpec) ([]byte, error) {
	if spec == nil {
		return nil, fmt.Errorf("%w: repository spec is nil", ErrInvalidBundle)
	}
	return formatSingleEntity(string(EntityRepositories), spec)
}

// FormatSourceYAML renders a single source YAML document.
func FormatSourceYAML(spec *SourceSpec) ([]byte, error) {
	if spec == nil {
		return nil, fmt.Errorf("%w: source spec is nil", ErrInvalidBundle)
	}
	return formatSingleEntity(string(EntitySources), spec)
}

// FormatBackupYAML renders a single backup YAML document.
func FormatBackupYAML(spec *BackupSpec) ([]byte, error) {
	if spec == nil {
		return nil, fmt.Errorf("%w: backup spec is nil", ErrInvalidBundle)
	}
	return formatSingleEntity(string(EntityBackups), spec)
}

// FormatHookYAML renders a single hook YAML document.
func FormatHookYAML(spec *HookSpec) ([]byte, error) {
	if spec == nil {
		return nil, fmt.Errorf("%w: hook spec is nil", ErrInvalidBundle)
	}
	return formatSingleEntity(string(EntityHooks), spec)
}

// FormatJobYAML renders a single Job YAML document using the shared Job YAML
// v1 canonical renderer.
func FormatJobYAML(spec *JobSpec) ([]byte, error) {
	if spec == nil {
		return nil, fmt.Errorf("%w: job spec is nil", ErrInvalidBundle)
	}
	return formatSingleEntity(string(EntityJobs), spec)
}

func normalizeSingleEntityArgs(args []any) (string, any, error) {
	switch len(args) {
	case 1:
		return inferEntityKind(args[0])
	case 2:
		kind, ok := args[0].(string)
		if !ok {
			if typed, ok := args[0].(EntityKind); ok {
				kind = string(typed)
			} else {
				return "", nil, fmt.Errorf("%w: entity kind must be a string", ErrInvalidBundle)
			}
		}
		return kind, args[1], nil
	default:
		return "", nil, fmt.Errorf("%w: FormatSingleEntityYAML expects (entity) or (kind, entity)", ErrInvalidBundle)
	}
}

func inferEntityKind(entity any) (string, any, error) {
	switch entity.(type) {
	case *RepositorySpec, RepositorySpec:
		return string(EntityRepositories), entity, nil
	case *SourceSpec, SourceSpec:
		return string(EntitySources), entity, nil
	case *BackupSpec, BackupSpec:
		return string(EntityBackups), entity, nil
	case *HookSpec, HookSpec:
		return string(EntityHooks), entity, nil
	case *JobSpec, JobSpec, *job.JobYAML, job.JobYAML:
		return string(EntityJobs), entity, nil
	default:
		return "", nil, fmt.Errorf("%w: %T", ErrUnsupportedKind, entity)
	}
}

func canonicalKind(kind string) (EntityKind, error) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "repositories", "repository", "repos", "repo":
		return EntityRepositories, nil
	case "sources", "source":
		return EntitySources, nil
	case "backups", "backup":
		return EntityBackups, nil
	case "hooks", "hook":
		return EntityHooks, nil
	case "jobs", "job":
		return EntityJobs, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrUnsupportedKind, kind)
	}
}

func allowAllReferences(EntityKind, string) bool { return true }

func formatSingleEntity(kind string, entity any) ([]byte, error) {
	canonical, err := canonicalKind(kind)
	if err != nil {
		return nil, err
	}
	bundle := &Bundle{Version: BundleYAMLSchemaVersion}
	switch canonical {
	case EntityRepositories:
		spec, err := asRepositorySpec(entity)
		if err != nil {
			return nil, err
		}
		bundle.Repositories = []RepositorySpec{spec}
	case EntitySources:
		spec, err := asSourceSpec(entity)
		if err != nil {
			return nil, err
		}
		bundle.Sources = []SourceSpec{spec}
	case EntityBackups:
		spec, err := asBackupSpec(entity)
		if err != nil {
			return nil, err
		}
		bundle.Backups = []BackupSpec{spec}
	case EntityHooks:
		spec, err := asHookSpec(entity)
		if err != nil {
			return nil, err
		}
		bundle.Hooks = []HookSpec{spec}
	case EntityJobs:
		spec, err := asJobSpec(entity)
		if err != nil {
			return nil, err
		}
		prepared, err := prepareBundle(&Bundle{Version: BundleYAMLSchemaVersion, Jobs: []JobSpec{spec}})
		if err != nil {
			return nil, err
		}
		if err := ValidateBundleWithOptions(context.Background(), prepared, ValidationOptions{Lookup: allowAllReferences}); err != nil {
			return nil, err
		}
		return renderJobDocument(&prepared.Jobs[0])
	}
	prepared, err := prepareBundle(bundle)
	if err != nil {
		return nil, err
	}
	if err := ValidateBundleWithOptions(context.Background(), prepared, ValidationOptions{Lookup: allowAllReferences}); err != nil {
		return nil, err
	}
	root := newMappingNode()
	addMapKey(root, "version", intNode(BundleYAMLSchemaVersion))
	switch canonical {
	case EntityRepositories:
		addMapKey(root, "name", stringNode(prepared.Repositories[0].Name))
		addMapKey(root, "type", stringNode(prepared.Repositories[0].Type))
		addMapKey(root, "location", stringNode(prepared.Repositories[0].Location))
		if prepared.Repositories[0].Password != "" {
			addMapKey(root, "password", stringNode(prepared.Repositories[0].Password))
		}
		if prepared.Repositories[0].CopyChunkerParamsFrom != "" {
			addMapKey(root, "copy_chunker_params_from", stringNode(prepared.Repositories[0].CopyChunkerParamsFrom))
		}
		appendRepositoryRestFields(root, prepared.Repositories[0])
	case EntitySources:
		addMapKey(root, "name", stringNode(prepared.Sources[0].Name))
		addMapKey(root, "paths", blockStringListNode(prepared.Sources[0].Paths))
		if len(prepared.Sources[0].Excludes) > 0 {
			addMapKey(root, "excludes", blockStringListNode(prepared.Sources[0].Excludes))
		}
		if prepared.Sources[0].AgentName != "" {
			addMapKey(root, "agent_name", stringNode(prepared.Sources[0].AgentName))
		}
	case EntityBackups:
		appendBackupFields(root, prepared.Backups[0])
	case EntityHooks:
		appendHookFields(root, prepared.Hooks[0])
	}
	return encodeNode(root)
}

func asRepositorySpec(entity any) (RepositorySpec, error) {
	switch typed := entity.(type) {
	case *RepositorySpec:
		if typed == nil {
			return RepositorySpec{}, fmt.Errorf("%w: repository spec is nil", ErrInvalidBundle)
		}
		return *typed, nil
	case RepositorySpec:
		return typed, nil
	default:
		return RepositorySpec{}, fmt.Errorf("%w: expected repository spec, got %T", ErrInvalidBundle, entity)
	}
}
func asSourceSpec(entity any) (SourceSpec, error) {
	switch typed := entity.(type) {
	case *SourceSpec:
		if typed == nil {
			return SourceSpec{}, fmt.Errorf("%w: source spec is nil", ErrInvalidBundle)
		}
		return *typed, nil
	case SourceSpec:
		return typed, nil
	default:
		return SourceSpec{}, fmt.Errorf("%w: expected source spec, got %T", ErrInvalidBundle, entity)
	}
}
func asBackupSpec(entity any) (BackupSpec, error) {
	switch typed := entity.(type) {
	case *BackupSpec:
		if typed == nil {
			return BackupSpec{}, fmt.Errorf("%w: backup spec is nil", ErrInvalidBundle)
		}
		return *typed, nil
	case BackupSpec:
		return typed, nil
	default:
		return BackupSpec{}, fmt.Errorf("%w: expected backup spec, got %T", ErrInvalidBundle, entity)
	}
}
func asHookSpec(entity any) (HookSpec, error) {
	switch typed := entity.(type) {
	case *HookSpec:
		if typed == nil {
			return HookSpec{}, fmt.Errorf("%w: hook spec is nil", ErrInvalidBundle)
		}
		return *typed, nil
	case HookSpec:
		return typed, nil
	default:
		return HookSpec{}, fmt.Errorf("%w: expected hook spec, got %T", ErrInvalidBundle, entity)
	}
}
func asJobSpec(entity any) (JobSpec, error) {
	switch typed := entity.(type) {
	case *JobSpec:
		if typed == nil {
			return JobSpec{}, fmt.Errorf("%w: job spec is nil", ErrInvalidBundle)
		}
		return *typed, nil
	case JobSpec:
		return typed, nil
	case *job.JobYAML:
		if typed == nil {
			return JobSpec{}, fmt.Errorf("%w: job definition is nil", ErrInvalidBundle)
		}
		return JobSpec{JobYAML: *typed}, nil
	case job.JobYAML:
		return JobSpec{JobYAML: typed}, nil
	default:
		return JobSpec{}, fmt.Errorf("%w: expected job spec, got %T", ErrInvalidBundle, entity)
	}
}

func encodeBundle(bundle *Bundle) ([]byte, error) {
	root := newMappingNode()
	addMapKey(root, "version", intNode(bundle.Version))
	if bundle.Description != "" {
		addMapKey(root, "description", stringNode(bundle.Description))
	}
	if len(bundle.Repositories) > 0 {
		seq := sequenceNode()
		for _, spec := range bundle.Repositories {
			node := newMappingNode()
			addMapKey(node, "name", stringNode(spec.Name))
			addMapKey(node, "type", stringNode(spec.Type))
			addMapKey(node, "location", stringNode(spec.Location))
			if spec.Password != "" {
				addMapKey(node, "password", stringNode(spec.Password))
			}
			if spec.CopyChunkerParamsFrom != "" {
				addMapKey(node, "copy_chunker_params_from", stringNode(spec.CopyChunkerParamsFrom))
			}
			appendRepositoryRestFields(node, spec)
			seq.Content = append(seq.Content, node)
		}
		addMapKey(root, "repositories", seq)
	}
	if len(bundle.Sources) > 0 {
		seq := sequenceNode()
		for _, spec := range bundle.Sources {
			node := newMappingNode()
			addMapKey(node, "name", stringNode(spec.Name))
			addMapKey(node, "paths", blockStringListNode(spec.Paths))
			if len(spec.Excludes) > 0 {
				addMapKey(node, "excludes", blockStringListNode(spec.Excludes))
			}
			if spec.AgentName != "" {
				addMapKey(node, "agent_name", stringNode(spec.AgentName))
			}
			seq.Content = append(seq.Content, node)
		}
		addMapKey(root, "sources", seq)
	}
	if len(bundle.Backups) > 0 {
		seq := sequenceNode()
		for _, spec := range bundle.Backups {
			node := newMappingNode()
			appendBackupFields(node, spec)
			seq.Content = append(seq.Content, node)
		}
		addMapKey(root, "backups", seq)
	}
	if len(bundle.Hooks) > 0 {
		seq := sequenceNode()
		for _, spec := range bundle.Hooks {
			node := newMappingNode()
			appendHookFields(node, spec)
			seq.Content = append(seq.Content, node)
		}
		addMapKey(root, "hooks", seq)
	}
	if len(bundle.Jobs) > 0 {
		seq := sequenceNode()
		for i := range bundle.Jobs {
			jobNode, err := renderJobMappingNode(&bundle.Jobs[i])
			if err != nil {
				return nil, err
			}
			seq.Content = append(seq.Content, jobNode)
		}
		addMapKey(root, "jobs", seq)
	}
	return encodeNode(root)
}

func appendRepositoryRestFields(node *yaml.Node, spec RepositorySpec) {
	if spec.RestAuthEnabled {
		addMapKey(node, "rest_auth_enabled", boolNode(true))
	}
	if spec.RestUsername != "" {
		addMapKey(node, "rest_username", stringNode(spec.RestUsername))
	}
	if spec.RestPassword != "" {
		addMapKey(node, "rest_password", stringNode(spec.RestPassword))
	}
}

func appendBackupFields(node *yaml.Node, spec BackupSpec) {
	addMapKey(node, "name", stringNode(spec.Name))
	addMapKey(node, "repo_name", stringNode(spec.RepoName))
	if spec.SourceName != "" {
		addMapKey(node, "source_name", stringNode(spec.SourceName))
	} else if len(spec.Paths) > 0 {
		addMapKey(node, "paths", blockStringListNode(spec.Paths))
	}
	if len(spec.Excludes) > 0 {
		addMapKey(node, "excludes", blockStringListNode(spec.Excludes))
	}
	if len(spec.IExcludes) > 0 {
		addMapKey(node, "iexcludes", blockStringListNode(spec.IExcludes))
	}
	if len(spec.ExcludeFiles) > 0 {
		addMapKey(node, "exclude_files", blockStringListNode(spec.ExcludeFiles))
	}
	if spec.ExcludeCaches {
		addMapKey(node, "exclude_caches", boolNode(true))
	}
	if len(spec.ExcludeIfPresent) > 0 {
		addMapKey(node, "exclude_if_present", blockStringListNode(spec.ExcludeIfPresent))
	}
	if spec.ExcludeLargerThan != "" {
		addMapKey(node, "exclude_larger_than", stringNode(spec.ExcludeLargerThan))
	}
	if spec.OneFileSystem {
		addMapKey(node, "one_file_system", boolNode(true))
	}
	if spec.Host != "" {
		addMapKey(node, "host", stringNode(spec.Host))
	}
	if spec.Compression != "" && spec.Compression != core.DefaultCompression {
		addMapKey(node, "compression", stringNode(spec.Compression))
	}
	if spec.SkipIfUnchanged {
		addMapKey(node, "skip_if_unchanged", boolNode(true))
	}
	if spec.LimitUpload > 0 {
		addMapKey(node, "limit_upload", intNode(spec.LimitUpload))
	}
	if spec.LimitDownload > 0 {
		addMapKey(node, "limit_download", intNode(spec.LimitDownload))
	}
	if spec.ReadConcurrency > 0 {
		addMapKey(node, "read_concurrency", intNode(spec.ReadConcurrency))
	}
	if spec.AgentName != "" {
		addMapKey(node, "agent_name", stringNode(spec.AgentName))
	}
	if len(spec.Tags) > 0 {
		addMapKey(node, "tags", flowStringListNode(spec.Tags))
	}
	if !spec.Retention.IsZero() {
		retention := newMappingNode()
		if spec.Retention.KeepLast > 0 {
			addMapKey(retention, "keep_last", intNode(spec.Retention.KeepLast))
		}
		if spec.Retention.KeepDaily > 0 {
			addMapKey(retention, "keep_daily", intNode(spec.Retention.KeepDaily))
		}
		if spec.Retention.KeepWeekly > 0 {
			addMapKey(retention, "keep_weekly", intNode(spec.Retention.KeepWeekly))
		}
		if spec.Retention.KeepMonthly > 0 {
			addMapKey(retention, "keep_monthly", intNode(spec.Retention.KeepMonthly))
		}
		addMapKey(node, "retention", retention)
	}
	if spec.On != nil {
		addMapKey(node, "on", renderOnNode(spec.On))
	}
}

func appendHookFields(node *yaml.Node, spec HookSpec) {
	addMapKey(node, "name", stringNode(spec.Name))
	addMapKey(node, "enabled", boolNode(spec.Enabled))
	httpNode := newMappingNode()
	addMapKey(httpNode, "url", stringNode(spec.HTTP.URL))
	addMapKey(httpNode, "method", stringNode(spec.HTTP.Method))
	if len(spec.HTTP.Headers) > 0 {
		headers := newMappingNode()
		keys := make([]string, 0, len(spec.HTTP.Headers))
		for key := range spec.HTTP.Headers {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			addMapKey(headers, key, stringNode(spec.HTTP.Headers[key]))
		}
		addMapKey(httpNode, "headers", headers)
	}
	if spec.HTTP.BodyTemplate != "" {
		addMapKey(httpNode, "body_template", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: spec.HTTP.BodyTemplate, Style: yaml.SingleQuotedStyle})
	}
	if spec.HTTP.SecretHeader != "" {
		addMapKey(httpNode, "secret_header", stringNode(spec.HTTP.SecretHeader))
	}
	if spec.HTTP.SecretPrefix != "" {
		addMapKey(httpNode, "secret_prefix", stringNode(spec.HTTP.SecretPrefix))
	}
	if spec.HTTP.Secret != "" {
		addMapKey(httpNode, "secret", stringNode(spec.HTTP.Secret))
	}
	addMapKey(node, "http", httpNode)
}

func renderOnNode(on *job.JobOn) *yaml.Node {
	node := newMappingNode()
	addMapKey(node, "cron", quotedStringNode(on.Cron))
	if strings.TrimSpace(on.Timezone) != "" {
		addMapKey(node, "timezone", stringNode(on.Timezone))
	}
	if strings.TrimSpace(on.Overlap) != "" {
		addMapKey(node, "overlap", stringNode(on.Overlap))
	}
	return node
}

func renderJobDocument(spec *JobSpec) ([]byte, error) {
	def := spec.JobYAML
	if def.Version == 0 {
		def.Version = BundleYAMLSchemaVersion
	}
	return job.FormatJobYAML(&def)
}

func renderJobMappingNode(spec *JobSpec) (*yaml.Node, error) {
	rendered, err := renderJobDocument(spec)
	if err != nil {
		return nil, invalidAtWrapped(spec.SourceLocation, err)
	}
	node, err := decodeRenderedNode(rendered)
	if err != nil {
		return nil, invalidAtWrapped(spec.SourceLocation, err)
	}
	root := derefNode(node)
	if root == nil || root.Kind != yaml.MappingNode {
		return nil, invalidAt(spec.SourceLocation, "rendered job is not a mapping")
	}
	out := newMappingNode()
	for i := 0; i+1 < len(root.Content); i += 2 {
		key := root.Content[i]
		value := root.Content[i+1]
		if key.Value == "version" {
			continue
		}
		out.Content = append(out.Content, key, value)
	}
	return out, nil
}

func decodeRenderedNode(src []byte) (*yaml.Node, error) {
	var document yaml.Node
	if err := yaml.Unmarshal(src, &document); err != nil {
		return nil, fmt.Errorf("%w: decode rendered YAML: %v", ErrInvalidBundle, err)
	}
	if len(document.Content) == 0 {
		return nil, fmt.Errorf("%w: rendered YAML is empty", ErrInvalidBundle)
	}
	return document.Content[0], nil
}

// FormatYAML auto-detects Bundle v1 versus legacy single-Job YAML and returns
// the canonical formatted document.
func FormatYAML(src any) ([]byte, error) {
	raw, err := sourceBytes(src)
	if err != nil {
		return nil, err
	}
	return FormatYAMLFile("<stdin>", raw)
}

// FormatYAMLFile is FormatYAML with an explicit file label for diagnostics.
func FormatYAMLFile(file string, src []byte) ([]byte, error) {
	document, err := parseDocumentOnly(file, src)
	if err != nil {
		return nil, err
	}
	if document.LegacyJob {
		formatted, err := job.FormatYAML(src)
		if err != nil {
			return nil, fmt.Errorf("%s: %w: %w", file, ErrInvalidBundle, err)
		}
		return formatted, nil
	}
	if document.EntityKind != "" {
		prepared, err := prepareBundle(document.Bundle)
		if err != nil {
			return nil, err
		}
		if err := ValidateBundleWithOptions(context.Background(), prepared, ValidationOptions{Lookup: allowAllReferences}); err != nil {
			return nil, err
		}
		switch document.EntityKind {
		case EntityRepositories:
			return FormatRepositoryYAML(&prepared.Repositories[0])
		case EntitySources:
			return FormatSourceYAML(&prepared.Sources[0])
		case EntityBackups:
			return FormatBackupYAML(&prepared.Backups[0])
		case EntityHooks:
			return FormatHookYAML(&prepared.Hooks[0])
		}
	}
	return FormatBundleYAML(document.Bundle)
}

func encodeNode(root *yaml.Node) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := yaml.NewEncoder(&buffer)
	encoder.SetIndent(2)
	if err := encoder.Encode(root); err != nil {
		return nil, fmt.Errorf("%w: encode YAML: %v", ErrInvalidBundle, err)
	}
	if err := encoder.Close(); err != nil {
		return nil, fmt.Errorf("%w: encode YAML: %v", ErrInvalidBundle, err)
	}
	return buffer.Bytes(), nil
}

func newMappingNode() *yaml.Node {
	return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
}

func sequenceNode() *yaml.Node {
	return &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
}

func addMapKey(mapping *yaml.Node, key string, value *yaml.Node) {
	mapping.Content = append(mapping.Content, stringNode(key), value)
}

func stringNode(value string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
}

func quotedStringNode(value string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value, Style: yaml.DoubleQuotedStyle}
}

func intNode(value int) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(value)}
}

func boolNode(value bool) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(value)}
}

func blockStringListNode(values []string) *yaml.Node {
	node := sequenceNode()
	for _, value := range values {
		node.Content = append(node.Content, stringNode(value))
	}
	return node
}

func flowStringListNode(values []string) *yaml.Node {
	node := sequenceNode()
	node.Style = yaml.FlowStyle
	for _, value := range values {
		node.Content = append(node.Content, stringNode(value))
	}
	return node
}
