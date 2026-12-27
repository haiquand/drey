package declarative

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/core/job"
)

// Validation tuning mirrors internal/hooks without importing that package
// (which pulls net/http through its dispatcher).
const (
	hookMethodGet        = "GET"
	hookMethodPost       = "POST"
	hookMethodPut        = "PUT"
	hookDefaultMethod    = hookMethodPost
	hookDefaultHeader    = "Authorization"
	hookDefaultPrefix    = "Bearer "
	hookMaxBodySize      = 64 << 10
	hookMaxHeaders       = 32
	maxLocationLength    = 4096
	maxDescriptionLength = 4096
)

// ValidateBundle validates a Bundle using the default M3.9 secret resolver and
// no external reference lookup.
func ValidateBundle(bundle *Bundle) error {
	return ValidateBundleWithOptions(context.Background(), bundle, ValidationOptions{})
}

// LintBundle is an alias for ValidateBundle.
func LintBundle(bundle *Bundle) error { return ValidateBundle(bundle) }

// ValidateBundleWithOptions validates field values, duplicate names, secret
// references and cross-file references, optionally consulting an external/DB
// reference lookup for partial bundles.
func ValidateBundleWithOptions(ctx context.Context, bundle *Bundle, opts ValidationOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if bundle == nil {
		return fmt.Errorf("%w: bundle is nil", ErrInvalidBundle)
	}
	prepared, err := prepareBundle(bundle)
	if err != nil {
		return err
	}
	resolver := opts.Resolver
	if resolver == nil {
		resolver = DefaultSecretResolver{}
	}
	if prepared.Version != BundleYAMLSchemaVersion {
		return fmt.Errorf("%w: version must be %d (got %d)", ErrInvalidBundle, BundleYAMLSchemaVersion, prepared.Version)
	}
	if hasControlChars(prepared.Description) {
		return fmt.Errorf("%w: description must not contain control characters", ErrInvalidBundle)
	}
	if len(prepared.Description) > maxDescriptionLength {
		return fmt.Errorf("%w: description must be at most %d characters", ErrInvalidBundle, maxDescriptionLength)
	}
	if err := validateEntities(ctx, prepared, resolver); err != nil {
		return err
	}
	if err := validateDuplicateNames(prepared); err != nil {
		return err
	}
	return validateReferences(prepared, opts.Lookup)
}

// LintBundleWithOptions is an alias for ValidateBundleWithOptions.
func LintBundleWithOptions(ctx context.Context, bundle *Bundle, opts ValidationOptions) error {
	return ValidateBundleWithOptions(ctx, bundle, opts)
}

func prepareBundle(bundle *Bundle) (*Bundle, error) {
	if bundle == nil {
		return nil, fmt.Errorf("%w: bundle is nil", ErrInvalidBundle)
	}
	out := &Bundle{
		Version:      bundle.Version,
		Description:  strings.TrimSpace(bundle.Description),
		Repositories: cloneRepositories(bundle.Repositories),
		Sources:      cloneSources(bundle.Sources),
		Backups:      cloneBackups(bundle.Backups),
		Hooks:        cloneHooks(bundle.Hooks),
		Jobs:         cloneJobs(bundle.Jobs),
	}
	if out.Version == 0 {
		out.Version = BundleYAMLSchemaVersion
	}
	for i := range out.Repositories {
		spec := &out.Repositories[i]
		spec.Name = strings.TrimSpace(spec.Name)
		spec.Type = strings.TrimSpace(spec.Type)
		spec.Location = strings.TrimSpace(spec.Location)
		spec.RestUsername = strings.TrimSpace(spec.RestUsername)
	}
	for i := range out.Sources {
		spec := &out.Sources[i]
		spec.Name = strings.TrimSpace(spec.Name)
		for j := range spec.Paths {
			spec.Paths[j] = strings.TrimSpace(spec.Paths[j])
		}
		for j := range spec.Excludes {
			spec.Excludes[j] = strings.TrimSpace(spec.Excludes[j])
		}
	}
	for i := range out.Backups {
		spec := &out.Backups[i]
		spec.Name = strings.TrimSpace(spec.Name)
		spec.RepoName = strings.TrimSpace(spec.RepoName)
		spec.SourceName = strings.TrimSpace(spec.SourceName)
		for j := range spec.Paths {
			spec.Paths[j] = strings.TrimSpace(spec.Paths[j])
		}
		for j := range spec.Excludes {
			spec.Excludes[j] = strings.TrimSpace(spec.Excludes[j])
		}
		for j := range spec.IExcludes {
			spec.IExcludes[j] = strings.TrimSpace(spec.IExcludes[j])
		}
		for j := range spec.ExcludeFiles {
			spec.ExcludeFiles[j] = strings.TrimSpace(spec.ExcludeFiles[j])
		}
		for j := range spec.ExcludeIfPresent {
			spec.ExcludeIfPresent[j] = strings.TrimSpace(spec.ExcludeIfPresent[j])
		}
		spec.ExcludeLargerThan = strings.TrimSpace(spec.ExcludeLargerThan)
		spec.Host = strings.TrimSpace(spec.Host)
		spec.Compression = strings.TrimSpace(spec.Compression)
		for j := range spec.Tags {
			spec.Tags[j] = strings.TrimSpace(spec.Tags[j])
		}
		if spec.On != nil {
			normalized, err := job.NormalizeOn(spec.On)
			if err != nil {
				return nil, wrapAt(spec.SourceLocation, err)
			}
			spec.On = normalized
		}
	}
	for i := range out.Hooks {
		if err := normalizeHook(&out.Hooks[i]); err != nil {
			return nil, wrapAt(out.Hooks[i].SourceLocation, err)
		}
	}
	for i := range out.Jobs {
		spec := &out.Jobs[i]
		if spec.Version == 0 {
			spec.Version = BundleYAMLSchemaVersion
		}
		spec.Name = strings.TrimSpace(spec.Name)
		if spec.On != nil {
			normalized, err := job.NormalizeOn(spec.On)
			if err != nil {
				return nil, wrapAt(spec.SourceLocation, err)
			}
			on := *normalized
			spec.On = &on
		}
	}
	return out, nil
}

func normalizeHook(spec *HookSpec) error {
	spec.Name = strings.TrimSpace(spec.Name)
	http := &spec.HTTP
	http.URL = strings.TrimSpace(http.URL)
	http.Method = strings.ToUpper(strings.TrimSpace(http.Method))
	if http.Method == "" {
		http.Method = hookDefaultMethod
	}
	http.SecretHeader = strings.TrimSpace(http.SecretHeader)
	if http.SecretHeader == "" {
		http.SecretHeader = hookDefaultHeader
		if http.SecretPrefix == "" {
			http.SecretPrefix = hookDefaultPrefix
		}
	} else if canonical, ok := canonicalHeaderName(http.SecretHeader); ok {
		http.SecretHeader = canonical
	}
	if http.Headers != nil {
		names := make([]string, 0, len(http.Headers))
		for name := range http.Headers {
			names = append(names, name)
		}
		sort.Strings(names)
		normalized := make(map[string]string, len(http.Headers))
		canonicalSeen := make(map[string]string, len(http.Headers))
		for _, rawName := range names {
			value := http.Headers[rawName]
			canonical := rawName
			if normalizedName, ok := canonicalHeaderName(rawName); ok {
				canonical = normalizedName
				if first, duplicate := canonicalSeen[canonical]; duplicate {
					return fmt.Errorf("duplicate header %q conflicts with %q", rawName, first)
				}
				canonicalSeen[canonical] = rawName
			}
			normalized[canonical] = value
		}
		http.Headers = normalized
	}
	return nil
}

func canonicalHeaderName(name string) (string, bool) {
	if !validHeaderName(name) {
		return "", false
	}
	parts := strings.Split(strings.ToLower(name), "-")
	for i, part := range parts {
		if part == "" {
			continue
		}
		parts[i] = strings.ToUpper(part[:1]) + part[1:]
	}
	return strings.Join(parts, "-"), true
}

func validHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case strings.ContainsRune("!#$%&'*+-.^_`|~", rune(c)):
		default:
			return false
		}
	}
	return true
}

func validateEntities(ctx context.Context, bundle *Bundle, resolver SecretValueResolver) error {
	for _, spec := range bundle.Repositories {
		if err := validateRepository(ctx, spec, resolver); err != nil {
			return err
		}
	}
	for _, spec := range bundle.Sources {
		if err := validateSource(spec); err != nil {
			return err
		}
	}
	for _, spec := range bundle.Backups {
		if err := validateBackup(spec); err != nil {
			return err
		}
	}
	for _, spec := range bundle.Hooks {
		if err := validateHook(ctx, spec, resolver); err != nil {
			return err
		}
	}
	for _, spec := range bundle.Jobs {
		if err := validateJob(ctx, spec, resolver); err != nil {
			return err
		}
	}
	return nil
}

func validateRepository(ctx context.Context, spec RepositorySpec, resolver SecretValueResolver) error {
	if spec.Name == "" {
		return invalidAt(spec.SourceLocation, "repository name must not be empty")
	}
	if hasControlChars(spec.Name) {
		return invalidAt(spec.SourceLocation, "repository %q name must not contain control characters", spec.Name)
	}
	switch spec.Type {
	case RepositoryTypeLocal, RepositoryTypeREST:
	default:
		return invalidAt(spec.SourceLocation, "repository %q type %q must be local or rest", spec.Name, spec.Type)
	}
	if spec.Location == "" {
		return invalidAt(spec.SourceLocation, "repository %q location must not be empty", spec.Name)
	}
	if len(spec.Location) > maxLocationLength {
		return invalidAt(spec.SourceLocation, "repository %q location must be at most %d characters", spec.Name, maxLocationLength)
	}
	if hasControlChars(spec.Location) {
		return invalidAt(spec.SourceLocation, "repository %q location must not contain control characters", spec.Name)
	}
	if spec.Password != "" {
		if _, err := ResolveSecret(ctx, spec.Password, resolver); err != nil {
			return fmt.Errorf("%s: %w: repository %q password: %w", spec.SourceLocation.String(), ErrInvalidBundle, spec.Name, err)
		}
	}
	if spec.CopyChunkerParamsFrom != "" {
		if hasControlChars(spec.CopyChunkerParamsFrom) {
			return invalidAt(spec.SourceLocation, "repository %q copy_chunker_params_from must not contain control characters", spec.Name)
		}
		if spec.CopyChunkerParamsFrom == spec.Name {
			return invalidAt(spec.SourceLocation, "repository %q copy_chunker_params_from cannot reference itself", spec.Name)
		}
	}
	if hasControlChars(spec.RestUsername) {
		return invalidAt(spec.SourceLocation, "repository %q rest_username must not contain control characters", spec.Name)
	}
	if hasControlChars(spec.RestPassword) {
		return invalidAt(spec.SourceLocation, "repository %q rest_password must not contain control characters", spec.Name)
	}
	if spec.Type == RepositoryTypeLocal && (spec.RestAuthEnabled || spec.RestUsername != "" || spec.RestPassword != "") {
		return invalidAt(spec.SourceLocation, "repository %q of type local cannot configure REST auth", spec.Name)
	}
	if !spec.RestAuthEnabled && (spec.RestUsername != "" || spec.RestPassword != "") {
		return invalidAt(spec.SourceLocation, "repository %q rest_username/rest_password require rest_auth_enabled: true", spec.Name)
	}
	if spec.RestPassword != "" {
		if _, err := ResolveSecret(ctx, spec.RestPassword, resolver); err != nil {
			return fmt.Errorf("%s: %w: repository %q rest_password: %w", spec.SourceLocation.String(), ErrInvalidBundle, spec.Name, err)
		}
	}
	return nil
}

func validateSource(spec SourceSpec) error {
	if spec.Name == "" {
		return invalidAt(spec.SourceLocation, "source name must not be empty")
	}
	if len(spec.Paths) == 0 {
		return invalidAt(spec.SourceLocation, "source %q paths must not be empty", spec.Name)
	}
	for i, path := range spec.Paths {
		if path == "" {
			return invalidAt(spec.SourceLocation, "source %q paths[%d] must not be empty", spec.Name, i)
		}
		if hasControlChars(path) {
			return invalidAt(spec.SourceLocation, "source %q paths[%d] must not contain control characters", spec.Name, i)
		}
	}
	for i, exclude := range spec.Excludes {
		if exclude == "" {
			return invalidAt(spec.SourceLocation, "source %q excludes[%d] must not be empty", spec.Name, i)
		}
		if hasControlChars(exclude) {
			return invalidAt(spec.SourceLocation, "source %q excludes[%d] must not contain control characters", spec.Name, i)
		}
	}
	if spec.AgentName != "" {
		if strings.TrimSpace(spec.AgentName) == "" {
			return invalidAt(spec.SourceLocation, "source %q agent_name must not be empty", spec.Name)
		}
		if strings.TrimSpace(spec.AgentName) != spec.AgentName || hasControlChars(spec.AgentName) {
			return invalidAt(spec.SourceLocation, "source %q agent_name must not contain control characters or surrounding whitespace", spec.Name)
		}
	}
	return nil
}

func validateBackup(spec BackupSpec) error {
	if spec.Name == "" {
		return invalidAt(spec.SourceLocation, "backup name must not be empty")
	}
	if spec.RepoName == "" {
		return invalidAt(spec.SourceLocation, "backup %q repo_name must not be empty", spec.Name)
	}
	if spec.SourceName == "" && len(spec.Paths) == 0 {
		return invalidAt(spec.SourceLocation, "backup %q source_name or paths must not be empty", spec.Name)
	}
	if spec.SourceName != "" && len(spec.Paths) > 0 {
		return invalidAt(spec.SourceLocation, "backup %q cannot specify both source_name and paths", spec.Name)
	}
	for i, path := range spec.Paths {
		if path == "" {
			return invalidAt(spec.SourceLocation, "backup %q paths[%d] must not be empty", spec.Name, i)
		}
		if hasControlChars(path) {
			return invalidAt(spec.SourceLocation, "backup %q paths[%d] must not contain control characters", spec.Name, i)
		}
	}
	for _, listField := range []struct {
		name   string
		values []string
	}{
		{"excludes", spec.Excludes},
		{"iexcludes", spec.IExcludes},
		{"exclude_files", spec.ExcludeFiles},
		{"exclude_if_present", spec.ExcludeIfPresent},
	} {
		if _, err := core.ValidateBackupPatternList(listField.name, listField.values); err != nil {
			return invalidAt(spec.SourceLocation, "backup %q %s", spec.Name, err.Error())
		}
	}
	if hasControlChars(spec.Host) {
		return invalidAt(spec.SourceLocation, "backup %q host must not contain control characters", spec.Name)
	}
	if err := core.ValidateBackupOptions(core.BackupOptions{
		ExcludeLargerThan: spec.ExcludeLargerThan,
		Host:              spec.Host,
		Compression:       spec.Compression,
		LimitUpload:       spec.LimitUpload,
		LimitDownload:     spec.LimitDownload,
		ReadConcurrency:   spec.ReadConcurrency,
	}); err != nil {
		return invalidAt(spec.SourceLocation, "backup %q %s", spec.Name, strings.TrimPrefix(err.Error(), "backup: "))
	}
	if strings.TrimSpace(spec.AgentName) != spec.AgentName || hasControlChars(spec.AgentName) {
		return invalidAt(spec.SourceLocation, "backup %q agent_name must not contain control characters or surrounding whitespace", spec.Name)
	}
	for i, tag := range spec.Tags {
		if tag == "" {
			return invalidAt(spec.SourceLocation, "backup %q tags[%d] must not be empty", spec.Name, i)
		}
	}
	retention := spec.Retention
	if retention.KeepLast < 0 || retention.KeepDaily < 0 || retention.KeepWeekly < 0 || retention.KeepMonthly < 0 {
		return invalidAt(spec.SourceLocation, "backup %q retention values must not be negative", spec.Name)
	}
	if spec.On != nil {
		if _, err := job.NormalizeOn(spec.On); err != nil {
			return invalidAtWrapped(spec.SourceLocation, err)
		}
	}
	return nil
}

func validateHook(ctx context.Context, spec HookSpec, resolver SecretValueResolver) error {
	if spec.Name == "" {
		return invalidAt(spec.SourceLocation, "hook name must not be empty")
	}
	http := spec.HTTP
	switch http.Method {
	case hookMethodGet, hookMethodPost, hookMethodPut:
	default:
		return invalidAt(spec.SourceLocation, "hook %q http.method %q must be GET, POST or PUT", spec.Name, http.Method)
	}
	parsed, err := url.Parse(http.URL)
	if err != nil {
		return invalidAt(spec.SourceLocation, "hook %q http.url is not a valid URL", spec.Name)
	}
	switch parsed.Scheme {
	case "http", "https":
	default:
		return invalidAt(spec.SourceLocation, "hook %q http.url must use http or https", spec.Name)
	}
	if parsed.Hostname() == "" {
		return invalidAt(spec.SourceLocation, "hook %q http.url must include a host", spec.Name)
	}
	if parsed.User != nil {
		return invalidAt(spec.SourceLocation, "hook %q http.url must not embed credentials", spec.Name)
	}
	secretHeader := http.SecretHeader
	canonicalSecret, ok := canonicalHeaderName(secretHeader)
	if !ok {
		return invalidAt(spec.SourceLocation, "hook %q http.secret_header %q is not a valid header name", spec.Name, secretHeader)
	}
	if strings.ContainsAny(http.SecretPrefix, "\r\n") {
		return invalidAt(spec.SourceLocation, "hook %q http.secret_prefix must not contain line breaks", spec.Name)
	}
	if len(http.Headers) > hookMaxHeaders {
		return invalidAt(spec.SourceLocation, "hook %q http.headers must contain at most %d headers", spec.Name, hookMaxHeaders)
	}
	for name, value := range http.Headers {
		canonical, ok := canonicalHeaderName(name)
		if !ok {
			return invalidAt(spec.SourceLocation, "hook %q http.headers contains invalid header name %q", spec.Name, name)
		}
		if strings.ContainsAny(value, "\r\n") {
			return invalidAt(spec.SourceLocation, "hook %q http.headers.%s must not contain line breaks", spec.Name, canonical)
		}
		if canonical == canonicalSecret {
			return invalidAt(spec.SourceLocation, "hook %q http.headers.%s is reserved for the hook secret", spec.Name, canonical)
		}
	}
	if len(http.BodyTemplate) > hookMaxBodySize {
		return invalidAt(spec.SourceLocation, "hook %q http.body_template exceeds %d bytes", spec.Name, hookMaxBodySize)
	}
	if http.Secret != "" {
		if _, err := ResolveSecret(ctx, http.Secret, resolver); err != nil {
			return fmt.Errorf("%s: %w: hook %q http.secret: %w", spec.SourceLocation.String(), ErrInvalidBundle, spec.Name, err)
		}
	}
	return nil
}

func validateJob(ctx context.Context, spec JobSpec, resolver SecretValueResolver) error {
	if err := job.ValidateJobYAML(&spec.JobYAML); err != nil {
		return invalidAtWrapped(spec.SourceLocation, err)
	}
	if spec.Hooks != nil {
		for _, trigger := range []string{"on_start", "on_success", "on_failure"} {
			for _, item := range spec.Hooks.Items(trigger) {
				if item.Inline == nil || item.Inline.HTTP.Secret == "" {
					continue
				}
				if _, err := ResolveSecret(ctx, item.Inline.HTTP.Secret, resolver); err != nil {
					return fmt.Errorf("%s: %w: job %q hooks.%s inline hook secret: %w",
						spec.SourceLocation.String(), ErrInvalidBundle, spec.Name, trigger, err)
				}
			}
		}
	}
	for _, step := range spec.Steps {
		if strings.TrimSpace(step.Uses) != job.HTTPActionName || step.With == nil {
			continue
		}
		httpMap, ok := step.With["http"].(map[string]any)
		if !ok {
			continue
		}
		secret, _ := httpMap["secret"].(string)
		if secret == "" {
			continue
		}
		if _, err := ResolveSecret(ctx, secret, resolver); err != nil {
			return fmt.Errorf("%s: %w: job %q step %q inline http secret: %w",
				spec.SourceLocation.String(), ErrInvalidBundle, spec.Name, step.ID, err)
		}
	}
	return nil
}

func validateDuplicateNames(bundle *Bundle) error {
	check := func(kind string, names []string, locs []SourceLocation) error {
		seen := make(map[string]SourceLocation, len(names))
		for i, name := range names {
			if first, ok := seen[name]; ok {
				loc := locs[i]
				return fmt.Errorf("%s: %w: %w: duplicate %s name %q (conflicts with %s)",
					loc.String(), ErrInvalidBundle, ErrDuplicateName, kind, name, first.String())
			}
			seen[name] = locs[i]
		}
		return nil
	}
	repoNames := make([]string, len(bundle.Repositories))
	repoLocs := make([]SourceLocation, len(bundle.Repositories))
	for i, spec := range bundle.Repositories {
		repoNames[i] = spec.Name
		repoLocs[i] = spec.SourceLocation
	}
	if err := check("repository", repoNames, repoLocs); err != nil {
		return err
	}
	sourceNames := make([]string, len(bundle.Sources))
	sourceLocs := make([]SourceLocation, len(bundle.Sources))
	for i, spec := range bundle.Sources {
		sourceNames[i] = spec.Name
		sourceLocs[i] = spec.SourceLocation
	}
	if err := check("source", sourceNames, sourceLocs); err != nil {
		return err
	}
	backupNames := make([]string, len(bundle.Backups))
	backupLocs := make([]SourceLocation, len(bundle.Backups))
	for i, spec := range bundle.Backups {
		backupNames[i] = spec.Name
		backupLocs[i] = spec.SourceLocation
	}
	if err := check("backup", backupNames, backupLocs); err != nil {
		return err
	}
	hookNames := make([]string, len(bundle.Hooks))
	hookLocs := make([]SourceLocation, len(bundle.Hooks))
	for i, spec := range bundle.Hooks {
		hookNames[i] = spec.Name
		hookLocs[i] = spec.SourceLocation
	}
	if err := check("hook", hookNames, hookLocs); err != nil {
		return err
	}
	jobNames := make([]string, len(bundle.Jobs))
	jobLocs := make([]SourceLocation, len(bundle.Jobs))
	for i, spec := range bundle.Jobs {
		jobNames[i] = spec.Name
		jobLocs[i] = spec.SourceLocation
	}
	return check("job", jobNames, jobLocs)
}

func validateReferences(bundle *Bundle, lookup ReferenceLookupFunc) error {
	repoSet := make(map[string]struct{}, len(bundle.Repositories))
	for _, spec := range bundle.Repositories {
		repoSet[spec.Name] = struct{}{}
	}
	sourceSet := make(map[string]struct{}, len(bundle.Sources))
	sourceAgentByName := make(map[string]string, len(bundle.Sources))
	for _, spec := range bundle.Sources {
		sourceSet[spec.Name] = struct{}{}
		sourceAgentByName[spec.Name] = strings.TrimSpace(spec.AgentName)
	}
	backupSet := make(map[string]struct{}, len(bundle.Backups))
	for _, spec := range bundle.Backups {
		backupSet[spec.Name] = struct{}{}
	}
	hookSet := make(map[string]struct{}, len(bundle.Hooks))
	for _, spec := range bundle.Hooks {
		hookSet[spec.Name] = struct{}{}
	}
	exists := func(kind EntityKind, set map[string]struct{}, name string) bool {
		if _, ok := set[name]; ok {
			return true
		}
		return lookup != nil && lookup(kind, name)
	}

	for _, repo := range bundle.Repositories {
		if from := strings.TrimSpace(repo.CopyChunkerParamsFrom); from != "" {
			if !exists(EntityRepositories, repoSet, from) {
				return fmt.Errorf("%s: %w: repository %q copy_chunker_params_from references unknown repository %q",
					repo.SourceLocation.String(), ErrMissingReference, repo.Name, from)
			}
		}
	}
	if err := detectRepositoryChunkerCycles(bundle.Repositories); err != nil {
		return err
	}

	for _, backup := range bundle.Backups {
		if !exists(EntityRepositories, repoSet, backup.RepoName) {
			return fmt.Errorf("%s: %w: backup %q references unknown repository %q",
				backup.SourceLocation.String(), ErrMissingReference, backup.Name, backup.RepoName)
		}
		if backup.SourceName != "" {
			if !exists(EntitySources, sourceSet, backup.SourceName) {
				return fmt.Errorf("%s: %w: backup %q references unknown source %q",
					backup.SourceLocation.String(), ErrMissingReference, backup.Name, backup.SourceName)
			}
			if sourceAgent, ok := sourceAgentByName[backup.SourceName]; ok && sourceAgent != "" {
				if backupAgent := strings.TrimSpace(backup.AgentName); backupAgent != "" && backupAgent != sourceAgent {
					return invalidAt(backup.SourceLocation, "backup %q agent_name %q conflicts with source %q agent_name %q",
						backup.Name, backupAgent, backup.SourceName, sourceAgent)
				}
			}
		}
	}

	for _, spec := range bundle.Jobs {
		if spec.Hooks != nil {
			for trigger, names := range map[string][]string{
				"on_start":   spec.Hooks.OnStart,
				"on_success": spec.Hooks.OnSuccess,
				"on_failure": spec.Hooks.OnFailure,
			} {
				for _, raw := range names {
					name := strings.TrimSpace(raw)
					if name == "" {
						continue
					}
					if !exists(EntityHooks, hookSet, name) {
						return fmt.Errorf("%s: %w: job %q hooks.%s references unknown hook %q",
							spec.SourceLocation.String(), ErrMissingReference, spec.Name, trigger, name)
					}
				}
			}
		}
		for _, step := range spec.Steps {
			uses := strings.TrimSpace(step.Uses)
			with := step.With
			if with == nil {
				continue
			}
			switch uses {
			case "backup":
				if name := withString(with, "backup_name"); name != "" {
					if !exists(EntityBackups, backupSet, name) {
						return fmt.Errorf("%s: %w: job %q step %q references unknown backup %q",
							spec.SourceLocation.String(), ErrMissingReference, spec.Name, step.ID, name)
					}
				}
			case "check", "forget":
				if name := withString(with, "repo_name"); name != "" {
					if !exists(EntityRepositories, repoSet, name) {
						return fmt.Errorf("%s: %w: job %q step %q references unknown repository %q",
							spec.SourceLocation.String(), ErrMissingReference, spec.Name, step.ID, name)
					}
				}
			case "copy":
				for _, field := range []string{"from_repo", "to_repo"} {
					if name := withString(with, field); name != "" {
						if !exists(EntityRepositories, repoSet, name) {
							return fmt.Errorf("%s: %w: job %q step %q %s references unknown repository %q",
								spec.SourceLocation.String(), ErrMissingReference, spec.Name, step.ID, field, name)
						}
					}
				}
			}
		}
	}
	return nil
}

// SortRepositoriesByChunkerDeps returns a copy of repos topologically ordered
// so any copy_chunker_params_from source repository appears before its target.
// Cycles are rejected with ErrInvalidBundle.
func SortRepositoriesByChunkerDeps(repos []RepositorySpec) ([]RepositorySpec, error) {
	if len(repos) <= 1 {
		return append([]RepositorySpec(nil), repos...), nil
	}
	byName := make(map[string]int, len(repos))
	for i, r := range repos {
		byName[r.Name] = i
	}
	// 0 = unvisited, 1 = visiting, 2 = visited
	state := make([]uint8, len(repos))
	ordered := make([]RepositorySpec, 0, len(repos))
	var visit func(idx int) error
	visit = func(idx int) error {
		switch state[idx] {
		case 2:
			return nil
		case 1:
			return invalidAt(repos[idx].SourceLocation, "repository copy_chunker_params_from cycle involving %q", repos[idx].Name)
		}
		state[idx] = 1
		if dep := strings.TrimSpace(repos[idx].CopyChunkerParamsFrom); dep != "" {
			if depIdx, ok := byName[dep]; ok {
				if err := visit(depIdx); err != nil {
					return err
				}
			}
		}
		state[idx] = 2
		ordered = append(ordered, repos[idx])
		return nil
	}
	for i := range repos {
		if err := visit(i); err != nil {
			return nil, err
		}
	}
	return ordered, nil
}

func detectRepositoryChunkerCycles(repos []RepositorySpec) error {
	_, err := SortRepositoriesByChunkerDeps(repos)
	return err
}

func withString(with map[string]any, key string) string {
	value, ok := with[key]
	if !ok || value == nil {
		return ""
	}
	text, ok := value.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(text)
}

func invalidAt(loc SourceLocation, format string, args ...any) error {
	return fmt.Errorf("%s: %w: %s", loc.String(), ErrInvalidBundle, fmt.Sprintf(format, args...))
}

func invalidAtWrapped(loc SourceLocation, err error) error {
	return fmt.Errorf("%s: %w: %w", loc.String(), ErrInvalidBundle, err)
}

func wrapAt(loc SourceLocation, err error) error {
	return fmt.Errorf("%s: %w: %w", loc.String(), ErrInvalidBundle, err)
}

func hasControlChars(value string) bool {
	for i := 0; i < len(value); i++ {
		if b := value[i]; b < 0x20 || b == 0x7f {
			return true
		}
	}
	return false
}
