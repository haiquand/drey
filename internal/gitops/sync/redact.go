package sync

import (
	"errors"
	"fmt"
	"strings"

	"github.com/haiquand/drey/internal/core/declarative"
)

// combineErrors preserves the primary error for errors.Is while surfacing
// secondary audit/state persistence failures instead of discarding them.
func combineErrors(primary error, extras ...error) error {
	var parts []string
	for _, extra := range extras {
		if extra != nil {
			parts = append(parts, extra.Error())
		}
	}
	if len(parts) == 0 {
		return primary
	}
	suffix := strings.Join(parts, "; ")
	if primary != nil {
		return fmt.Errorf("%w (additionally: %s)", primary, suffix)
	}
	return errors.New(suffix)
}

// finalizeFields applies SOPS-file redaction. Only fields carrying explicit
// secret metadata or secret field names are masked; non-secret fields stay
// readable, while scrubPlanSecrets still removes any exact decrypted secret
// values that happen to appear inside otherwise-readable fields.
func (b *planBuilder) finalizeFields(loc declarative.SourceLocation, fields []FieldDiff) []FieldDiff {
	if b == nil || b.sopsFiles == nil || !b.sopsFiles[loc.File] {
		return fields
	}
	return redactFieldsForSOPS(fields)
}

func redactFieldsForSOPS(fields []FieldDiff) []FieldDiff {
	if fields == nil {
		return nil
	}
	out := make([]FieldDiff, len(fields))
	for i, field := range fields {
		out[i] = field
		if field.Secret || isSecretFieldPath(field.Field) {
			if out[i].Old != nil {
				out[i].Old = "***"
			}
			if out[i].New != nil {
				out[i].New = "***"
			}
			out[i].Secret = true
			continue
		}
		// Complex fields such as job steps/hooks can embed SOPS-sourced
		// secrets. Redact only nested secret-keyed values (and free-text
		// approval messages) while keeping structural/non-secret values
		// readable.
		switch strings.ToLower(strings.TrimSpace(field.Field)) {
		case "steps", "hooks":
			out[i].Old = redactNestedSOPSValue(out[i].Old)
			out[i].New = redactNestedSOPSValue(out[i].New)
		}
	}
	return out
}

func isSecretFieldPath(field string) bool {
	for _, part := range strings.Split(field, ".") {
		if isSecretFieldKey(part) {
			return true
		}
	}
	return false
}

func redactNestedSOPSValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			if isSecretFieldKey(key) || strings.EqualFold(strings.TrimSpace(key), "message") {
				if item != nil {
					out[key] = "***"
				} else {
					out[key] = nil
				}
				continue
			}
			out[key] = redactNestedSOPSValue(item)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = redactNestedSOPSValue(item)
		}
		return out
	case map[string]string:
		out := make(map[string]string, len(typed))
		for key, item := range typed {
			if isSecretFieldKey(key) || strings.EqualFold(strings.TrimSpace(key), "message") {
				out[key] = "***"
				continue
			}
			out[key] = item
		}
		return out
	case []string:
		// String-only lists such as paths/tags remain readable.
		return typed
	default:
		return value
	}
}

// maskHeadersValue redacts every header value while keeping header names so
// the UI can still show which headers changed.
func maskHeadersValue(value any) any {
	if value == nil {
		return nil
	}
	out := map[string]any{}
	switch typed := value.(type) {
	case map[string]any:
		for key := range typed {
			out[key] = "***"
		}
	case map[string]string:
		for key := range typed {
			out[key] = "***"
		}
	default:
		return "***"
	}
	return out
}

func maskBodyTemplateValue(value any) any {
	if value == nil {
		return nil
	}
	if text, ok := value.(string); ok && text == "" {
		return ""
	}
	return "***"
}

// scrubPlanSecrets scrubs registered secret values from returned/persisted plan
// field diffs and reasons before the plan can be serialized.
func scrubPlanSecrets(plan *SyncPlan, red *redactor) {
	if plan == nil || red == nil {
		return
	}
	plan.Description = red.scrub(plan.Description)
	for i := range plan.Items {
		plan.Items[i].Reason = red.scrub(plan.Items[i].Reason)
		for j := range plan.Items[i].Fields {
			field := &plan.Items[i].Fields[j]
			field.Old = scrubAnyValue(field.Old, red)
			field.New = scrubAnyValue(field.New, red)
			if field.Field == "http.url" {
				if text, ok := field.Old.(string); ok && text != "" {
					field.Old = sanitizeAggregatedURL(text)
				}
				if text, ok := field.New.(string); ok && text != "" {
					field.New = sanitizeAggregatedURL(text)
				}
			}
		}
	}
}

func scrubAnyValue(value any, red *redactor) any {
	switch typed := value.(type) {
	case string:
		return red.scrub(typed)
	case []string:
		out := make([]string, len(typed))
		for i, item := range typed {
			out[i] = red.scrub(item)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = scrubAnyValue(item, red)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			if key == "http" {
				if httpMap, ok := item.(map[string]any); ok {
					httpCopy := make(map[string]any, len(httpMap))
					for hk, hv := range httpMap {
						if hk == "url" {
							if rawURL, ok := hv.(string); ok {
								httpCopy[hk] = sanitizeAggregatedURL(rawURL)
								continue
							}
						}
						httpCopy[hk] = scrubAnyValue(hv, red)
					}
					out[key] = httpCopy
					continue
				}
			}
			out[key] = scrubAnyValue(item, red)
		}
		return out
	case map[string]string:
		out := make(map[string]string, len(typed))
		for key, item := range typed {
			out[key] = red.scrub(item)
		}
		return out
	default:
		return value
	}
}
