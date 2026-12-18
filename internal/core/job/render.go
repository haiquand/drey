package job

import (
	"bytes"
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type renderStep struct {
	ID            string
	Uses          string
	Needs         []string
	NeedsExplicit bool
	With          map[string]any
	Timeout       time.Duration
	Retry         *RetryPolicy
	ContinueOn    []ContinueCondition
}

type renderJob struct {
	Version  int
	Name     string
	On       *JobOn
	Hooks    JobHooks
	HasHooks bool
	Steps    []renderStep
}

// FormatYAML parses a Job YAML document, validates it offline and renders the
// canonical normalized form. It accepts a string or []byte.
func FormatYAML(src any) ([]byte, error) {
	raw, err := yamlSourceBytes(src)
	if err != nil {
		return nil, err
	}
	parsed, err := ParseJobYAML(raw)
	if err != nil {
		return nil, err
	}
	return FormatJobYAML(parsed)
}

// FormatJobYAML validates an already-parsed Job YAML v1 definition offline and
// renders its canonical normalized form. Unlike RenderYAML it never resolves
// ids through a ReverseResolver: supplied names and ids (including backup_id
// and repo_id) are preserved as given.
func FormatJobYAML(def *JobYAML) ([]byte, error) {
	prepared, err := validateJobYAML(def, DefaultRegistry())
	if err != nil {
		return nil, err
	}
	model := renderJob{
		Version:  prepared.Version,
		Name:     prepared.Name,
		On:       prepared.On,
		Hooks:    prepared.Hooks,
		HasHooks: prepared.HasHook,
		Steps:    make([]renderStep, 0, len(prepared.Steps)),
	}
	for _, step := range prepared.Steps {
		model.Steps = append(model.Steps, renderStep{
			ID:            step.ID,
			Uses:          step.Uses,
			Needs:         append([]string(nil), step.Needs...),
			NeedsExplicit: step.NeedsExplicit,
			With:          cloneAnyMap(step.With),
			Timeout:       step.Timeout,
			Retry:         cloneRetryPolicy(step.Retry),
			ContinueOn:    append([]ContinueCondition(nil), step.ContinueOn...),
		})
	}
	return encodeRenderJob(model)
}

// FormatYAMLString is the string-returning convenience wrapper around
// FormatYAML.
func FormatYAMLString(src any) (string, error) {
	out, err := FormatYAML(src)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// RenderYAML compiles a stored/compiled job back to canonical YAML, resolving
// backup ids and hook ids live through reverse. def accepts *CompiledJob,
// CompiledJob, *JobYAML or JobYAML.
func RenderYAML(ctx context.Context, def any, reverse ReverseResolver) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	compiled, hooksAreNames, err := normalizeRenderInput(def)
	if err != nil {
		return nil, err
	}
	registry := DefaultRegistry()
	model := renderJob{
		Version:  compiled.Version,
		Name:     strings.TrimSpace(compiled.Name),
		On:       compiled.On,
		HasHooks: true,
		Steps:    make([]renderStep, 0, len(compiled.Steps)),
	}
	if model.Version == 0 {
		model.Version = JobYAMLSchemaVersion
	}
	if strings.TrimSpace(model.Name) == "" {
		return nil, fmt.Errorf("%w: name must not be empty", ErrInvalidDefinition)
	}

	var hooksErr error
	renderHooks := func(trigger string, values []string) []string {
		if hooksErr != nil || len(values) == 0 {
			return []string{}
		}
		names := make([]string, 0, len(values))
		for _, value := range values {
			trimmed := strings.TrimSpace(value)
			if trimmed == "" {
				continue
			}
			if hooksAreNames {
				names = append(names, trimmed)
				continue
			}
			if reverse == nil {
				hooksErr = fmt.Errorf("%w: reverse resolver is required to render hooks.%s", ErrInvalidDefinition, trigger)
				return nil
			}
			name, err := reverse.ResolveHookNameByID(ctx, trimmed)
			if err != nil {
				hooksErr = fmt.Errorf("%w: resolve hook id %q: %w", ErrInvalidDefinition, trimmed, err)
				return nil
			}
			name = strings.TrimSpace(name)
			if name == "" {
				hooksErr = fmt.Errorf("%w: hook id %q resolved to an empty name", ErrInvalidDefinition, trimmed)
				return nil
			}
			names = append(names, name)
		}
		return names
	}
	model.Hooks.OnStart = renderHooks("on_start", compiled.Hooks.OnStart)
	model.Hooks.OnSuccess = renderHooks("on_success", compiled.Hooks.OnSuccess)
	model.Hooks.OnFailure = renderHooks("on_failure", compiled.Hooks.OnFailure)
	if hooksErr != nil {
		return nil, hooksErr
	}

	for _, step := range compiled.Steps {
		uses := strings.TrimSpace(step.Uses)
		if uses == "" {
			uses = string(step.Action)
		}
		if uses == "" {
			return nil, fmt.Errorf("%w: step %q has no action", ErrInvalidDefinition, step.ID)
		}
		spec, ok := registry.Get(uses)
		if !ok {
			return nil, fmt.Errorf("%w: step %q uses unregistered action %q", ErrInvalidAction, step.ID, uses)
		}
		params := step.Params
		if params == nil {
			params = step.With
		}
		resolvedInput := ResolvedStep{
			ID:              step.ID,
			Uses:            uses,
			Action:          Action(uses),
			Needs:           append([]string(nil), step.Needs...),
			With:            cloneAnyMap(params),
			Params:          cloneAnyMap(params),
			Timeout:         step.Timeout,
			ApprovalTimeout: step.ApprovalTimeout,
			Retry:           cloneRetryPolicy(step.Retry),
			ContinueOn:      append([]ContinueCondition(nil), step.ContinueOn...),
		}
		renderedWith, err := spec.RenderParams(ctx, resolvedInput, reverse)
		if err != nil {
			return nil, fmt.Errorf("step %q: %w", step.ID, err)
		}
		model.Steps = append(model.Steps, renderStep{
			ID:            strings.TrimSpace(step.ID),
			Uses:          uses,
			Needs:         append([]string(nil), step.Needs...),
			NeedsExplicit: step.NeedsExplicit,
			With:          renderedWith,
			Timeout:       step.Timeout,
			Retry:         cloneRetryPolicy(step.Retry),
			ContinueOn:    append([]ContinueCondition(nil), step.ContinueOn...),
		})
	}
	if len(model.Steps) == 0 {
		return nil, fmt.Errorf("%w: definition has no steps", ErrInvalidDefinition)
	}
	return encodeRenderJob(model)
}

func normalizeRenderInput(def any) (*CompiledJob, bool, error) {
	switch typed := def.(type) {
	case nil:
		return nil, false, fmt.Errorf("%w: job definition is nil", ErrInvalidDefinition)
	case *CompiledJob:
		if typed == nil {
			return nil, false, fmt.Errorf("%w: job definition is nil", ErrInvalidDefinition)
		}
		return typed, false, nil
	case CompiledJob:
		copy := typed
		return &copy, false, nil
	case *JobYAML:
		if typed == nil {
			return nil, false, fmt.Errorf("%w: job definition is nil", ErrInvalidDefinition)
		}
		compiled, err := compiledFromYAML(typed)
		return compiled, true, err
	case JobYAML:
		compiled, err := compiledFromYAML(&typed)
		return compiled, true, err
	default:
		return nil, false, fmt.Errorf("%w: unsupported render input %T", ErrInvalidDefinition, def)
	}
}

func compiledFromYAML(def *JobYAML) (*CompiledJob, error) {
	prepared, err := validateJobYAML(def, DefaultRegistry())
	if err != nil {
		return nil, err
	}
	compiled := &CompiledJob{Version: prepared.Version, Name: prepared.Name, On: prepared.On, Hooks: prepared.Hooks}
	for _, step := range prepared.Steps {
		params := cloneAnyMap(step.With)
		compiled.Steps = append(compiled.Steps, CompiledStep{
			ID:            step.ID,
			Uses:          step.Uses,
			Action:        Action(step.Uses),
			Needs:         append([]string(nil), step.Needs...),
			NeedsExplicit: step.NeedsExplicit,
			With:          params,
			Params:        params,
			Timeout:       step.Timeout,
			Retry:         cloneRetryPolicy(step.Retry),
			ContinueOn:    append([]ContinueCondition(nil), step.ContinueOn...),
		})
	}
	return compiled, nil
}

func encodeRenderJob(model renderJob) ([]byte, error) {
	root := newMappingNode()
	addMapKey(root, "version", intNode(model.Version))
	if model.Name != "" {
		addMapKey(root, "name", stringNode(model.Name))
	}
	if model.On != nil {
		on := newMappingNode()
		addMapKey(on, "cron", quotedStringNode(model.On.Cron))
		if strings.TrimSpace(model.On.Timezone) != "" {
			addMapKey(on, "timezone", stringNode(model.On.Timezone))
		}
		if strings.TrimSpace(model.On.Overlap) != "" {
			addMapKey(on, "overlap", stringNode(model.On.Overlap))
		}
		addMapKey(root, "on", on)
	}
	if model.HasHooks && hasAnyHooks(model.Hooks) {
		hooks := newMappingNode()
		if len(model.Hooks.OnStart) > 0 {
			addMapKey(hooks, "on_start", flowStringListNode(model.Hooks.OnStart))
		}
		if len(model.Hooks.OnSuccess) > 0 {
			addMapKey(hooks, "on_success", flowStringListNode(model.Hooks.OnSuccess))
		}
		if len(model.Hooks.OnFailure) > 0 {
			addMapKey(hooks, "on_failure", flowStringListNode(model.Hooks.OnFailure))
		}
		addMapKey(root, "hooks", hooks)
	}

	steps := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for index, step := range model.Steps {
		stepNode := newMappingNode()
		addMapKey(stepNode, "id", stringNode(step.ID))
		addMapKey(stepNode, "uses", stringNode(step.Uses))
		previousID := ""
		if index > 0 {
			previousID = model.Steps[index-1].ID
		}
		if shouldEmitNeeds(index, step.Needs, step.NeedsExplicit, previousID) {
			addMapKey(stepNode, "needs", flowStringListNode(step.Needs))
		}
		if len(step.With) > 0 {
			withNode, err := renderWithNode(step.With)
			if err != nil {
				return nil, err
			}
			addMapKey(stepNode, "with", withNode)
		}
		if step.Timeout > 0 {
			addMapKey(stepNode, "timeout", stringNode(formatCompactDuration(step.Timeout)))
		}
		if step.Retry != nil {
			addMapKey(stepNode, "retry", renderRetryNode(step.Retry))
		}
		if len(step.ContinueOn) > 0 {
			addMapKey(stepNode, "continue_on", stringNode(string(step.ContinueOn[0])))
		}
		steps.Content = append(steps.Content, stepNode)
	}
	addMapKey(root, "steps", steps)

	var buffer bytes.Buffer
	encoder := yaml.NewEncoder(&buffer)
	encoder.SetIndent(2)
	if err := encoder.Encode(root); err != nil {
		return nil, fmt.Errorf("%w: encode YAML: %v", ErrInvalidDefinition, err)
	}
	if err := encoder.Close(); err != nil {
		return nil, fmt.Errorf("%w: encode YAML: %v", ErrInvalidDefinition, err)
	}
	return buffer.Bytes(), nil
}

func needsIsLinear(index int, needs []string, previousID string) bool {
	if index == 0 {
		return len(needs) == 0
	}
	return len(needs) == 1 && needs[0] == previousID
}

func shouldEmitNeeds(index int, needs []string, explicit bool, previousID string) bool {
	if index == 0 && len(needs) == 0 && explicit {
		// Preserve an explicit parallel root declaration (`needs: []`) so a
		// canonical YAML document round-trips byte-for-byte.
		return true
	}
	return !needsIsLinear(index, needs, previousID)
}

func hasAnyHooks(hooks JobHooks) bool {
	return len(hooks.OnStart) > 0 || len(hooks.OnSuccess) > 0 || len(hooks.OnFailure) > 0
}

func newMappingNode() *yaml.Node {
	return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
}

func addMapKey(mapping *yaml.Node, key string, value *yaml.Node) {
	keyNode := stringNode(key)
	mapping.Content = append(mapping.Content, keyNode, value)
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

func flowStringListNode(values []string) *yaml.Node {
	node := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
	for _, value := range values {
		node.Content = append(node.Content, stringNode(value))
	}
	return node
}

func renderWithNode(with map[string]any) (*yaml.Node, error) {
	preferred := []string{"backup_name", "backup_id", "repo_name", "repo_id", "timeout"}
	seen := make(map[string]bool, len(with))
	keys := make([]string, 0, len(with))
	for _, key := range preferred {
		if _, ok := with[key]; ok {
			keys = append(keys, key)
			seen[key] = true
		}
	}
	rest := make([]string, 0, len(with))
	for key := range with {
		if !seen[key] {
			rest = append(rest, key)
		}
	}
	sort.Strings(rest)
	keys = append(keys, rest...)

	node := newMappingNode()
	for _, key := range keys {
		value, err := anyValueNode(with[key])
		if err != nil {
			return nil, fmt.Errorf("%w: with.%s: %v", ErrInvalidDefinition, key, err)
		}
		addMapKey(node, key, value)
	}
	return node, nil
}

func anyValueNode(value any) (*yaml.Node, error) {
	switch typed := value.(type) {
	case nil:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}, nil
	case string:
		return stringNode(typed), nil
	case bool:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(typed)}, nil
	case int:
		return intNode(typed), nil
	case int64:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.FormatInt(typed, 10)}, nil
	case float64:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!float", Value: strconv.FormatFloat(typed, 'g', -1, 64)}, nil
	case []any:
		node := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
		for _, item := range typed {
			child, err := anyValueNode(item)
			if err != nil {
				return nil, err
			}
			node.Content = append(node.Content, child)
		}
		return node, nil
	case []string:
		return flowStringListNode(typed), nil
	default:
		return stringNode(fmt.Sprint(typed)), nil
	}
}

func renderRetryNode(policy *RetryPolicy) *yaml.Node {
	node := newMappingNode()
	addMapKey(node, "limit", intNode(policy.Limit))
	if policy.IntervalSec > 0 {
		interval := time.Duration(policy.IntervalSec) * time.Second
		addMapKey(node, "interval", stringNode(formatCompactDuration(interval)))
	}
	if strings.TrimSpace(string(policy.Backoff)) != "" {
		addMapKey(node, "backoff", stringNode(string(policy.Backoff)))
	}
	return node
}

func formatCompactDuration(duration time.Duration) string {
	if duration == 0 {
		return "0s"
	}
	negative := duration < 0
	if negative {
		duration = -duration
	}
	if duration%time.Second != 0 {
		if negative {
			return "-" + duration.String()
		}
		return duration.String()
	}
	totalSeconds := int64(duration / time.Second)
	hours := totalSeconds / 3600
	minutes := (totalSeconds % 3600) / 60
	seconds := totalSeconds % 60
	var builder strings.Builder
	if negative {
		builder.WriteString("-")
	}
	if hours > 0 {
		builder.WriteString(strconv.FormatInt(hours, 10))
		builder.WriteString("h")
	}
	if minutes > 0 {
		builder.WriteString(strconv.FormatInt(minutes, 10))
		builder.WriteString("m")
	}
	if seconds > 0 || (hours == 0 && minutes == 0) {
		builder.WriteString(strconv.FormatInt(seconds, 10))
		builder.WriteString("s")
	}
	return builder.String()
}
