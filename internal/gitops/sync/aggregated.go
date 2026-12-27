package sync

import (
	"strings"

	"github.com/haiquand/drey/internal/core/declarative"
	"github.com/haiquand/drey/internal/core/job"
	"github.com/haiquand/drey/internal/redact"
)

const maskedSecretPlaceholder = "***"
const maskedInlineSecretPlaceholder = "env://DREY_SECRET_REDACTED"

// renderAggregatedBundleYAML returns the canonical aggregated bundle YAML with
// only secret-bearing fields masked and any resolved secret values scrubbed.
func renderAggregatedBundleYAML(bundle *declarative.Bundle, red *redactor) (string, error) {
	if bundle == nil {
		return "", nil
	}
	masked := maskBundleSecrets(bundle)
	raw, err := declarative.RenderBundleYAML(masked)
	if err != nil {
		return "", err
	}
	text := string(raw)
	text = strings.ReplaceAll(text, maskedInlineSecretPlaceholder, `"`+maskedSecretPlaceholder+`"`)
	if red != nil {
		text = red.scrub(text)
	}
	return text, nil
}

func maskBundleSecrets(bundle *declarative.Bundle) *declarative.Bundle {
	out := &declarative.Bundle{
		Version:      bundle.Version,
		Description:  bundle.Description,
		Repositories: make([]declarative.RepositorySpec, len(bundle.Repositories)),
		Sources:      make([]declarative.SourceSpec, len(bundle.Sources)),
		Backups:      make([]declarative.BackupSpec, len(bundle.Backups)),
		Hooks:        make([]declarative.HookSpec, len(bundle.Hooks)),
		Jobs:         make([]declarative.JobSpec, len(bundle.Jobs)),
	}
	for i, spec := range bundle.Repositories {
		if spec.Password != "" {
			spec.Password = maskedSecretPlaceholder
		}
		if spec.RestPassword != "" {
			spec.RestPassword = maskedSecretPlaceholder
		}
		out.Repositories[i] = spec
	}
	for i, spec := range bundle.Sources {
		spec.Paths = append([]string(nil), spec.Paths...)
		spec.Excludes = append([]string(nil), spec.Excludes...)
		out.Sources[i] = spec
	}
	for i, spec := range bundle.Backups {
		spec.Paths = append([]string(nil), spec.Paths...)
		spec.Excludes = append([]string(nil), spec.Excludes...)
		spec.IExcludes = append([]string(nil), spec.IExcludes...)
		spec.ExcludeFiles = append([]string(nil), spec.ExcludeFiles...)
		spec.ExcludeIfPresent = append([]string(nil), spec.ExcludeIfPresent...)
		spec.Tags = append([]string(nil), spec.Tags...)
		if spec.On != nil {
			on := *spec.On
			spec.On = &on
		}
		out.Backups[i] = spec
	}
	for i, spec := range bundle.Hooks {
		spec.HTTP = maskHookHTTPSpec(spec.HTTP)
		out.Hooks[i] = spec
	}
	for i, spec := range bundle.Jobs {
		spec.JobYAML = maskJobYAML(spec.JobYAML)
		out.Jobs[i] = spec
	}
	return out
}

func sanitizeAggregatedURL(raw string) string {
	return redact.URLOrigin(raw)
}

func maskHookHTTPSpec(http declarative.HookHTTPSpec) declarative.HookHTTPSpec {
	if http.Headers != nil {
		headers := make(map[string]string, len(http.Headers))
		for k := range http.Headers {
			headers[k] = maskedSecretPlaceholder
		}
		http.Headers = headers
	}
	if http.BodyTemplate != "" {
		http.BodyTemplate = maskedSecretPlaceholder
	}
	if http.URL != "" {
		http.URL = sanitizeAggregatedURL(http.URL)
	}
	if http.Secret != "" {
		http.Secret = maskedSecretPlaceholder
	}
	return http
}

func maskJobYAML(in job.JobYAML) job.JobYAML {
	out := in
	if in.On != nil {
		on := *in.On
		out.On = &on
	}
	if in.Hooks != nil {
		hooks := *in.Hooks
		maskHookItems := func(items []job.HookItem) []job.HookItem {
			if items == nil {
				return nil
			}
			copied := make([]job.HookItem, len(items))
			for i, item := range items {
				if item.Inline != nil {
					inlineCopy := *item.Inline
					inlineCopy.HTTP = maskHookHTTP(inlineCopy.HTTP)
					item.Inline = &inlineCopy
				}
				copied[i] = item
			}
			return copied
		}
		hooks.OnStartItems = maskHookItems(hooks.OnStartItems)
		hooks.OnSuccessItems = maskHookItems(hooks.OnSuccessItems)
		hooks.OnFailureItems = maskHookItems(hooks.OnFailureItems)
		hooks.OnStart = append([]string(nil), hooks.OnStart...)
		hooks.OnSuccess = append([]string(nil), hooks.OnSuccess...)
		hooks.OnFailure = append([]string(nil), hooks.OnFailure...)
		out.Hooks = &hooks
	}
	if in.Steps != nil {
		steps := make([]job.YAMLStep, len(in.Steps))
		for i, step := range in.Steps {
			if step.Needs != nil {
				step.Needs = append([]string(nil), step.Needs...)
			}
			if step.Retry != nil {
				retry := *step.Retry
				step.Retry = &retry
			}
			if step.With != nil {
				step.With = maskJobWithMap(step.With)
			}
			steps[i] = step
		}
		out.Steps = steps
	}
	return out
}

func maskHookHTTP(http job.HookHTTP) job.HookHTTP {
	if http.Headers != nil {
		headers := make(map[string]string, len(http.Headers))
		for k := range http.Headers {
			headers[k] = maskedSecretPlaceholder
		}
		http.Headers = headers
	}
	if http.BodyTemplate != "" {
		http.BodyTemplate = maskedSecretPlaceholder
	}
	if http.URL != "" {
		http.URL = sanitizeAggregatedURL(http.URL)
	}
	if http.Secret != "" {
		http.Secret = maskedInlineSecretPlaceholder
	}
	return http
}

func maskJobWithMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for key, value := range in {
		if key == "http" {
			switch typed := value.(type) {
			case map[string]any:
				httpCopy := make(map[string]any, len(typed))
				for k, v := range typed {
					switch k {
					case "url":
						if text, ok := v.(string); ok && text != "" {
							httpCopy[k] = sanitizeAggregatedURL(text)
							continue
						}
					case "secret":
						if text, ok := v.(string); ok && text != "" {
							httpCopy[k] = maskedInlineSecretPlaceholder
							continue
						}
					case "body_template":
						if text, ok := v.(string); ok && text != "" {
							httpCopy[k] = maskedSecretPlaceholder
							continue
						}
					case "headers":
						if headers, ok := v.(map[string]any); ok {
							masked := make(map[string]any, len(headers))
							for hk := range headers {
								masked[hk] = maskedSecretPlaceholder
							}
							httpCopy[k] = masked
							continue
						}
						if headers, ok := v.(map[string]string); ok {
							masked := make(map[string]any, len(headers))
							for hk := range headers {
								masked[hk] = maskedSecretPlaceholder
							}
							httpCopy[k] = masked
							continue
						}
					}
					httpCopy[k] = maskNestedAny(v)
				}
				out[key] = httpCopy
				continue
			case job.HookHTTP:
				out[key] = maskHookHTTP(typed)
				continue
			}
		}
		out[key] = maskNestedAny(value)
	}
	return out
}

func maskNestedAny(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for k, v := range typed {
			if k == "secret" {
				if text, ok := v.(string); ok && text != "" {
					out[k] = maskedInlineSecretPlaceholder
					continue
				}
			}
			out[k] = maskNestedAny(v)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = maskNestedAny(item)
		}
		return out
	case []string:
		return append([]string(nil), typed...)
	default:
		return value
	}
}
