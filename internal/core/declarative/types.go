package declarative

import (
	"context"

	"github.com/haiquand/drey/internal/core/job"
)

// BundleYAMLSchemaVersion is the only supported Bundle/Job YAML schema version.
const BundleYAMLSchemaVersion = 1

// EntityKind identifies one of the five declarative entity collections.
type EntityKind string

const (
	EntityRepositories EntityKind = "repositories"
	EntitySources      EntityKind = "sources"
	EntityBackups      EntityKind = "backups"
	EntityHooks        EntityKind = "hooks"
	EntityJobs         EntityKind = "jobs"
)

// Repository type values allowed in RepositorySpec.
const (
	RepositoryTypeLocal = "local"
	RepositoryTypeREST  = "rest"
)

// SourceLocation records the file and 1-based line where an entity was
// declared. It is preserved across the logical merge so duplicate and
// reference errors can point at every participating declaration.
type SourceLocation struct {
	File string
	Line int
}

func (l SourceLocation) String() string {
	if l.File == "" {
		if l.Line <= 0 {
			return "<unknown>"
		}
		return formatLine(l.Line)
	}
	if l.Line <= 0 {
		return l.File
	}
	return l.File + ":" + formatLine(l.Line)
}

// IsZero reports whether the location carries no position information.
func (l SourceLocation) IsZero() bool { return l.File == "" && l.Line == 0 }

// RepositorySpec is the declarative YAML representation of a restic repository.
// Password is optional on update/export paths; when present it may be plaintext
// or a reserved secret URI (validated through SecretValueResolver).
type RepositorySpec struct {
	Name                  string         `yaml:"name" json:"name"`
	Type                  string         `yaml:"type" json:"type"`
	Location              string         `yaml:"location" json:"location"`
	Password              string         `yaml:"password,omitempty" json:"password,omitempty"`
	CopyChunkerParamsFrom string         `yaml:"copy_chunker_params_from,omitempty" json:"copy_chunker_params_from,omitempty"`
	RestAuthEnabled       bool           `yaml:"rest_auth_enabled,omitempty" json:"rest_auth_enabled,omitempty"`
	RestUsername          string         `yaml:"rest_username,omitempty" json:"rest_username,omitempty"`
	RestPassword          string         `yaml:"rest_password,omitempty" json:"rest_password,omitempty"`
	SourceLocation        SourceLocation `yaml:"-" json:"-"`
}

// SourceSpec is the declarative representation of reusable backup source paths
// and exclude patterns.
type SourceSpec struct {
	Name           string         `yaml:"name" json:"name"`
	Paths          []string       `yaml:"paths" json:"paths"`
	Excludes       []string       `yaml:"excludes,omitempty" json:"excludes,omitempty"`
	AgentName      string         `yaml:"agent_name,omitempty" json:"agent_name,omitempty"`
	SourceLocation SourceLocation `yaml:"-" json:"-"`
}

// RetentionSpec mirrors the restic forget retention keys supported by Drey.
type RetentionSpec struct {
	KeepLast    int `yaml:"keep_last,omitempty" json:"keep_last,omitempty"`
	KeepDaily   int `yaml:"keep_daily,omitempty" json:"keep_daily,omitempty"`
	KeepWeekly  int `yaml:"keep_weekly,omitempty" json:"keep_weekly,omitempty"`
	KeepMonthly int `yaml:"keep_monthly,omitempty" json:"keep_monthly,omitempty"`
}

// IsZero reports whether no retention counter is set.
func (r RetentionSpec) IsZero() bool {
	return r.KeepLast == 0 && r.KeepDaily == 0 && r.KeepWeekly == 0 && r.KeepMonthly == 0
}

// BackupSpec is the declarative representation of a backup pipeline target.
// On uses the exact same schedule schema and canonicalization as Job on.
type BackupSpec struct {
	Name              string         `yaml:"name" json:"name"`
	RepoName          string         `yaml:"repo_name" json:"repo_name"`
	SourceName        string         `yaml:"source_name,omitempty" json:"source_name,omitempty"`
	Paths             []string       `yaml:"paths,omitempty" json:"paths,omitempty"`
	Excludes          []string       `yaml:"excludes,omitempty" json:"excludes,omitempty"`
	IExcludes         []string       `yaml:"iexcludes,omitempty" json:"iexcludes,omitempty"`
	ExcludeFiles      []string       `yaml:"exclude_files,omitempty" json:"exclude_files,omitempty"`
	ExcludeCaches     bool           `yaml:"exclude_caches,omitempty" json:"exclude_caches,omitempty"`
	ExcludeIfPresent  []string       `yaml:"exclude_if_present,omitempty" json:"exclude_if_present,omitempty"`
	ExcludeLargerThan string         `yaml:"exclude_larger_than,omitempty" json:"exclude_larger_than,omitempty"`
	OneFileSystem     bool           `yaml:"one_file_system,omitempty" json:"one_file_system,omitempty"`
	Host              string         `yaml:"host,omitempty" json:"host,omitempty"`
	Compression       string         `yaml:"compression,omitempty" json:"compression,omitempty"`
	SkipIfUnchanged   bool           `yaml:"skip_if_unchanged,omitempty" json:"skip_if_unchanged,omitempty"`
	LimitUpload       int            `yaml:"limit_upload,omitempty" json:"limit_upload,omitempty"`
	LimitDownload     int            `yaml:"limit_download,omitempty" json:"limit_download,omitempty"`
	ReadConcurrency   int            `yaml:"read_concurrency,omitempty" json:"read_concurrency,omitempty"`
	AgentName         string         `yaml:"agent_name,omitempty" json:"agent_name,omitempty"`
	Tags              []string       `yaml:"tags,omitempty" json:"tags,omitempty"`
	Retention         RetentionSpec  `yaml:"retention,omitempty" json:"retention,omitempty"`
	On                *job.JobOn     `yaml:"on,omitempty" json:"on,omitempty"`
	SourceLocation    SourceLocation `yaml:"-" json:"-"`
}

// HookHTTPSpec is the HTTP transport configuration of a declarative hook.
type HookHTTPSpec struct {
	URL          string            `yaml:"url" json:"url"`
	Method       string            `yaml:"method,omitempty" json:"method,omitempty"`
	Headers      map[string]string `yaml:"headers,omitempty" json:"headers,omitempty"`
	BodyTemplate string            `yaml:"body_template,omitempty" json:"body_template,omitempty"`
	SecretHeader string            `yaml:"secret_header,omitempty" json:"secret_header,omitempty"`
	SecretPrefix string            `yaml:"secret_prefix,omitempty" json:"secret_prefix,omitempty"`
	Secret       string            `yaml:"secret,omitempty" json:"secret,omitempty"`
}

// HookSpec is the declarative representation of an HTTP webhook hook.
// Enabled defaults to true when omitted from YAML.
type HookSpec struct {
	Name           string         `yaml:"name" json:"name"`
	Enabled        bool           `yaml:"enabled" json:"enabled"`
	HTTP           HookHTTPSpec   `yaml:"http" json:"http"`
	SourceLocation SourceLocation `yaml:"-" json:"-"`
}

// JobSpec wraps the shared Job YAML v1 model with declaration location
// metadata. In a Bundle each job item omits its own version field; Version is
// populated with BundleYAMLSchemaVersion for compatibility with job helpers.
type JobSpec struct {
	job.JobYAML
	SourceLocation SourceLocation `yaml:"-" json:"-"`
}

// ToJobYAML returns a copy of the embedded Job YAML definition.
func (j JobSpec) ToJobYAML() job.JobYAML {
	out := j.JobYAML
	return out
}

// Bundle is the unified logical document produced by merging one or more YAML
// files. Entity slices preserve deterministic scan/declaration order.
type Bundle struct {
	Version      int
	Description  string
	Repositories []RepositorySpec
	Sources      []SourceSpec
	Backups      []BackupSpec
	Hooks        []HookSpec
	Jobs         []JobSpec
}

// ApplyPlan groups a Bundle into its dependency-ordered apply phases:
// repositories/sources/hooks, then backups, then jobs.
type ApplyPlan struct {
	Repositories []RepositorySpec
	Sources      []SourceSpec
	Hooks        []HookSpec
	Backups      []BackupSpec
	Jobs         []JobSpec
}

// ApplyStage is one phase of a topological apply plan.
type ApplyStage struct {
	Name         string
	Repositories []RepositorySpec
	Sources      []SourceSpec
	Hooks        []HookSpec
	Backups      []BackupSpec
	Jobs         []JobSpec
}

// ApplyPlan returns the dependency-ordered apply plan for the bundle.
func (b *Bundle) ApplyPlan() ApplyPlan { return BuildApplyPlan(b) }

// BuildApplyPlan returns the dependency-ordered apply plan for the bundle.
func BuildApplyPlan(b *Bundle) ApplyPlan {
	if b == nil {
		return ApplyPlan{}
	}
	return ApplyPlan{
		Repositories: cloneRepositories(b.Repositories),
		Sources:      cloneSources(b.Sources),
		Hooks:        cloneHooks(b.Hooks),
		Backups:      cloneBackups(b.Backups),
		Jobs:         cloneJobs(b.Jobs),
	}
}

// TopologicalApplyOrder is an alias for BuildApplyPlan.
func TopologicalApplyOrder(b *Bundle) ApplyPlan { return BuildApplyPlan(b) }

// ApplyStages returns the three topological stages explicitly.
func ApplyStages(b *Bundle) []ApplyStage {
	if b == nil {
		return nil
	}
	plan := BuildApplyPlan(b)
	return []ApplyStage{
		{Name: "repositories/sources/hooks", Repositories: plan.Repositories, Sources: plan.Sources, Hooks: plan.Hooks},
		{Name: "backups", Backups: plan.Backups},
		{Name: "jobs", Jobs: plan.Jobs},
	}
}

// ReferenceLookupFunc is an optional external/DB lookup used when validating a
// partial Bundle (for example a single entity YAML update in Wave 2). It is
// consulted only when a name is not declared inside the Bundle itself.
type ReferenceLookupFunc func(kind EntityKind, name string) bool

// YAMLSource is one in-memory YAML file fed into the multi-file parse/merge
// pipeline. Path is used only for file:line diagnostics.
type YAMLSource struct {
	Path    string
	Content []byte
}

// FilePreprocessor transforms raw YAML bytes in memory before the scanner
// parses them. It is optional and keeps decryption (for example whole-file SOPS
// YAML) out of internal/core while preserving the discovered file path for
// file:line diagnostics. absPath is resolved with filepath.Abs.
type FilePreprocessor func(ctx context.Context, absPath string, raw []byte) ([]byte, error)

// ValidationOptions controls Bundle validation and optional file preprocessing.
type ValidationOptions struct {
	// Resolver resolves or validates repository passwords and hook secrets.
	// nil uses DefaultSecretResolver.
	Resolver SecretValueResolver
	// Lookup optionally resolves references against persisted state.
	Lookup ReferenceLookupFunc
	// FilePreprocessor optionally transforms each discovered file's bytes
	// before parsing. nil leaves the raw bytes untouched.
	FilePreprocessor FilePreprocessor
}

func cloneRepositories(in []RepositorySpec) []RepositorySpec {
	if in == nil {
		return nil
	}
	return append([]RepositorySpec(nil), in...)
}
func cloneSources(in []SourceSpec) []SourceSpec {
	if in == nil {
		return nil
	}
	out := make([]SourceSpec, len(in))
	for i, s := range in {
		out[i] = s
		out[i].Paths = append([]string(nil), s.Paths...)
		out[i].Excludes = append([]string(nil), s.Excludes...)
	}
	return out
}
func cloneBackups(in []BackupSpec) []BackupSpec {
	if in == nil {
		return nil
	}
	out := make([]BackupSpec, len(in))
	for i, b := range in {
		out[i] = b
		out[i].Paths = append([]string(nil), b.Paths...)
		out[i].Excludes = append([]string(nil), b.Excludes...)
		out[i].IExcludes = append([]string(nil), b.IExcludes...)
		out[i].ExcludeFiles = append([]string(nil), b.ExcludeFiles...)
		out[i].ExcludeIfPresent = append([]string(nil), b.ExcludeIfPresent...)
		out[i].Tags = append([]string(nil), b.Tags...)
		if b.On != nil {
			on := *b.On
			out[i].On = &on
		}
	}
	return out
}
func cloneHooks(in []HookSpec) []HookSpec {
	if in == nil {
		return nil
	}
	out := make([]HookSpec, len(in))
	for i, h := range in {
		out[i] = h
		if h.HTTP.Headers != nil {
			out[i].HTTP.Headers = make(map[string]string, len(h.HTTP.Headers))
			for k, v := range h.HTTP.Headers {
				out[i].HTTP.Headers[k] = v
			}
		}
	}
	return out
}
func cloneJobs(in []JobSpec) []JobSpec {
	if in == nil {
		return nil
	}
	out := make([]JobSpec, len(in))
	for i := range in {
		out[i] = in[i]
	}
	return out
}
