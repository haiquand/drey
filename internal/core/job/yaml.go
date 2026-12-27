package job

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
	"gopkg.in/yaml.v3"
)

const JobYAMLSchemaVersion = 1

// JobOn is the optional scheduled trigger section of a Job YAML document.
type JobOn struct {
	Cron     string `yaml:"cron,omitempty" json:"cron,omitempty"`
	Timezone string `yaml:"timezone,omitempty" json:"timezone,omitempty"`
	Overlap  string `yaml:"overlap,omitempty" json:"overlap,omitempty"`
}

// HookHTTP is the inline HTTP hook definition accepted in Job YAML hook lists
// and inline http steps. Secret may be a literal or a secret reference; the
// declarative validator resolves references before use.
type HookHTTP struct {
	URL          string            `yaml:"url" json:"url"`
	Method       string            `yaml:"method,omitempty" json:"method,omitempty"`
	Headers      map[string]string `yaml:"headers,omitempty" json:"headers,omitempty"`
	BodyTemplate string            `yaml:"body_template,omitempty" json:"body_template,omitempty"`
	SecretHeader string            `yaml:"secret_header,omitempty" json:"secret_header,omitempty"`
	SecretPrefix string            `yaml:"secret_prefix,omitempty" json:"secret_prefix,omitempty"`
	Secret       string            `yaml:"secret,omitempty" json:"secret,omitempty"`
}

// InlineHook is an inline `http:` hook node inside a Job hooks trigger list.
type InlineHook struct {
	Name    string   `yaml:"name,omitempty" json:"name,omitempty"`
	Enabled *bool    `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	HTTP    HookHTTP `yaml:"http" json:"http"`
}

// HookItem is one ordered hook binding: either a named reference or an inline
// HTTP hook definition.
type HookItem struct {
	Ref    string      `json:"ref,omitempty"`
	Inline *InlineHook `json:"inline,omitempty"`
}

// JobHooks lists lifecycle hook names in YAML form (or hook ids when compiled
// from storage). Items preserves ordering when inline http nodes are mixed
// with named references.
type JobHooks struct {
	OnStart        []string   `yaml:"on_start,omitempty" json:"on_start,omitempty"`
	OnSuccess      []string   `yaml:"on_success,omitempty" json:"on_success,omitempty"`
	OnFailure      []string   `yaml:"on_failure,omitempty" json:"on_failure,omitempty"`
	OnStartItems   []HookItem `yaml:"-" json:"-"`
	OnSuccessItems []HookItem `yaml:"-" json:"-"`
	OnFailureItems []HookItem `yaml:"-" json:"-"`
}

// Items returns the ordered bindings for one trigger, falling back to the
// named reference list when no inline-aware sequence was parsed.
func (h JobHooks) Items(trigger string) []HookItem {
	var items []HookItem
	var refs []string
	switch trigger {
	case "on_start":
		items, refs = h.OnStartItems, h.OnStart
	case "on_success":
		items, refs = h.OnSuccessItems, h.OnSuccess
	case "on_failure":
		items, refs = h.OnFailureItems, h.OnFailure
	default:
		return nil
	}
	if len(items) > 0 {
		return items
	}
	out := make([]HookItem, 0, len(refs))
	for _, ref := range refs {
		out = append(out, HookItem{Ref: ref})
	}
	return out
}

func (h *JobHooks) setItems(trigger string, items []HookItem) {
	if h == nil {
		return
	}
	var refs []string
	for _, item := range items {
		if item.Inline == nil && strings.TrimSpace(item.Ref) != "" {
			refs = append(refs, item.Ref)
		}
	}
	switch trigger {
	case "on_start":
		h.OnStartItems, h.OnStart = items, refs
	case "on_success":
		h.OnSuccessItems, h.OnSuccess = items, refs
	case "on_failure":
		h.OnFailureItems, h.OnFailure = items, refs
	}
}

// YAMLRetry is the YAML/JSON representation of a step retry policy. Interval
// is a Go duration string such as "30s"; Backoff is fixed or exponential.
type YAMLRetry struct {
	Limit    int    `yaml:"limit" json:"limit"`
	Interval string `yaml:"interval,omitempty" json:"interval,omitempty"`
	Backoff  string `yaml:"backoff,omitempty" json:"backoff,omitempty"`
}

// YAMLContinueOn accepts either a scalar string ("always") or a sequence of
// strings (["failure", "canceled"]) in YAML and JSON.
type YAMLContinueOn []string

// ParseContinueOnNode parses a YAML scalar or sequence continue_on field.
func ParseContinueOnNode(node *yaml.Node, field string) (YAMLContinueOn, error) {
	if node == nil || node.Tag == "!!null" {
		return nil, nil
	}
	if node.Kind == yaml.ScalarNode {
		text, err := nodeString(node, field)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(text) == "" {
			return nil, nil
		}
		return YAMLContinueOn{text}, nil
	}
	if node.Kind == yaml.SequenceNode {
		items, err := nodeStringList(node, field)
		if err != nil {
			return nil, err
		}
		return YAMLContinueOn(items), nil
	}
	return nil, fmt.Errorf("%w: %s must be a string or list of strings", ErrInvalidContinueOn, field)
}

func (c YAMLContinueOn) MarshalYAML() (any, error) {
	if len(c) == 0 {
		return nil, nil
	}
	if len(c) == 1 {
		return c[0], nil
	}
	return []string(c), nil
}

func (c YAMLContinueOn) MarshalJSON() ([]byte, error) {
	if len(c) == 0 {
		return []byte("null"), nil
	}
	if len(c) == 1 {
		return json.Marshal(c[0])
	}
	return json.Marshal([]string(c))
}

func (c *YAMLContinueOn) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*c = nil
		return nil
	}
	var list []string
	if err := json.Unmarshal(trimmed, &list); err == nil {
		*c = YAMLContinueOn(list)
		return nil
	}
	var single string
	if err := json.Unmarshal(trimmed, &single); err != nil {
		return fmt.Errorf("%w: continue_on must be a string or list of strings", ErrInvalidContinueOn)
	}
	*c = YAMLContinueOn{single}
	return nil
}

// YAMLStep is one step of a Job YAML document.
type YAMLStep struct {
	ID         string         `yaml:"id" json:"id"`
	Uses       string         `yaml:"uses" json:"uses"`
	Needs      []string       `yaml:"needs,omitempty" json:"needs,omitempty"`
	NeedsSet   bool           `yaml:"-" json:"-"`
	With       map[string]any `yaml:"with,omitempty" json:"with,omitempty"`
	Timeout    string         `yaml:"timeout,omitempty" json:"timeout,omitempty"`
	Retry      *YAMLRetry     `yaml:"retry,omitempty" json:"retry,omitempty"`
	ContinueOn YAMLContinueOn `yaml:"continue_on,omitempty" json:"continue_on,omitempty"`
}

// JobYAML is the canonical version 1 Job YAML schema.
type JobYAML struct {
	Version int        `yaml:"version" json:"version"`
	Name    string     `yaml:"name" json:"name"`
	On      *JobOn     `yaml:"on,omitempty" json:"on,omitempty"`
	Hooks   *JobHooks  `yaml:"hooks,omitempty" json:"hooks,omitempty"`
	Steps   []YAMLStep `yaml:"steps" json:"steps"`
}

// Convenience aliases matching the schema section names.
type (
	YAMLOn      = JobOn
	YAMLHooks   = JobHooks
	JobStepYAML = YAMLStep
	RawJobYAML  = JobYAML
)

// CompiledStep is a validated, DAG-resolved step ready for persistence and
// rendering. With/Params hold the resolved parameter map (for backup:
// backup_id). Needs always contains the effective dependency list, even when
// the source YAML omitted it and relied on implicit linear chaining.
type CompiledStep struct {
	ID              string
	Uses            string
	Action          Action
	Needs           []string
	NeedsExplicit   bool
	With            map[string]any
	Params          map[string]any
	Timeout         time.Duration
	ApprovalTimeout time.Duration
	Retry           *RetryPolicy
	ContinueOn      []ContinueCondition
}

// CompiledJob is the YAML -> DB representation of a job. Hooks carries hook ids
// after resolution; RenderYAML maps them back to current live names.
type CompiledJob struct {
	Version int
	Name    string
	On      *JobOn
	Hooks   JobHooks
	Steps   []CompiledStep
}

// Aliases for callers that prefer definition-oriented naming.
type (
	JobYAMLDefinition = CompiledJob
	CompiledJobYAML   = CompiledJob
)

// Parsing helpers ------------------------------------------------------------

var (
	stepIDPattern  = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]*$`)
	cronParser     = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
	errEmptyStream = errors.New("empty YAML document")
)

func derefNode(node *yaml.Node) *yaml.Node {
	for node != nil && node.Kind == yaml.AliasNode && node.Alias != nil {
		node = node.Alias
	}
	return node
}

func parseYAMLRoot(src []byte) (*yaml.Node, error) {
	if len(bytes.TrimSpace(src)) == 0 {
		return nil, fmt.Errorf("%w: %v", ErrInvalidDefinition, errEmptyStream)
	}
	decoder := yaml.NewDecoder(bytes.NewReader(src))
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		return nil, fmt.Errorf("%w: parse YAML: %v", ErrInvalidDefinition, err)
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: parse YAML: %v", ErrInvalidDefinition, err)
	} else if err == nil {
		return nil, fmt.Errorf("%w: multiple YAML documents are not supported", ErrInvalidDefinition)
	}
	if len(document.Content) == 0 {
		return nil, fmt.Errorf("%w: %v", ErrInvalidDefinition, errEmptyStream)
	}
	root := derefNode(document.Content[0])
	if root == nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidDefinition, errEmptyStream)
	}
	return root, nil
}

func nodeMapping(node *yaml.Node, context string, allowed ...string) (map[string]*yaml.Node, []string, error) {
	node = derefNode(node)
	if node == nil || node.Kind != yaml.MappingNode {
		return nil, nil, fmt.Errorf("%w: %s must be a mapping", ErrInvalidDefinition, context)
	}
	if len(node.Content)%2 != 0 {
		return nil, nil, fmt.Errorf("%w: %s is not a valid mapping", ErrInvalidDefinition, context)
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
			return nil, nil, fmt.Errorf("%w: %s keys must be strings", ErrInvalidDefinition, context)
		}
		key := keyNode.Value
		if _, duplicate := values[key]; duplicate {
			return nil, nil, fmt.Errorf("%w: duplicate field %q in %s", ErrInvalidDefinition, key, context)
		}
		if len(known) > 0 {
			if _, ok := known[key]; !ok {
				return nil, nil, fmt.Errorf("%w: unknown field %q in %s", ErrInvalidDefinition, key, context)
			}
		}
		values[key] = valueNode
		order = append(order, key)
	}
	return values, order, nil
}

func nodeString(node *yaml.Node, field string) (string, error) {
	node = derefNode(node)
	if node == nil || node.Kind != yaml.ScalarNode {
		return "", fmt.Errorf("%w: %s must be a string", ErrInvalidDefinition, field)
	}
	if node.Tag == "!!null" || node.Tag == "!!bool" || node.Tag == "!!int" || node.Tag == "!!float" {
		return "", fmt.Errorf("%w: %s must be a string", ErrInvalidDefinition, field)
	}
	return node.Value, nil
}

func nodeInt(node *yaml.Node, field string) (int, error) {
	node = derefNode(node)
	if node == nil || node.Kind != yaml.ScalarNode || node.Tag != "!!int" {
		return 0, fmt.Errorf("%w: %s must be an integer", ErrInvalidDefinition, field)
	}
	value, err := strconv.Atoi(strings.TrimSpace(node.Value))
	if err != nil {
		return 0, fmt.Errorf("%w: %s must be an integer", ErrInvalidDefinition, field)
	}
	return value, nil
}

func nodeStringList(node *yaml.Node, field string) ([]string, error) {
	node = derefNode(node)
	if node == nil || node.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("%w: %s must be a list of strings", ErrInvalidDefinition, field)
	}
	out := make([]string, 0, len(node.Content))
	for i, item := range node.Content {
		text, err := nodeString(item, fmt.Sprintf("%s[%d]", field, i))
		if err != nil {
			return nil, err
		}
		out = append(out, text)
	}
	return out, nil
}

func nodeBool(node *yaml.Node, field string) (bool, error) {
	node = derefNode(node)
	if node == nil || node.Kind != yaml.ScalarNode || node.Tag != "!!bool" {
		return false, fmt.Errorf("%w: %s must be a boolean", ErrInvalidDefinition, field)
	}
	value, err := strconv.ParseBool(strings.ToLower(strings.TrimSpace(node.Value)))
	if err != nil {
		return false, fmt.Errorf("%w: %s must be a boolean", ErrInvalidDefinition, field)
	}
	return value, nil
}

func parseHookHTTPNode(node *yaml.Node, context string) (HookHTTP, error) {
	fields, _, err := nodeMapping(node, context, "url", "method", "headers", "body_template", "secret_header", "secret_prefix", "secret")
	if err != nil {
		return HookHTTP{}, err
	}
	var http HookHTTP
	urlNode, ok := fields["url"]
	if !ok {
		return http, fmt.Errorf("%w: %s.url is required", ErrInvalidDefinition, context)
	}
	if http.URL, err = nodeString(urlNode, context+".url"); err != nil {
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
			if *item.dst, err = nodeString(raw, context+"."+item.key); err != nil {
				return http, err
			}
		}
	}
	if raw, ok := fields["headers"]; ok {
		headers, _, err := nodeMapping(raw, context+".headers")
		if err != nil {
			return http, err
		}
		http.Headers = make(map[string]string, len(headers))
		for key, value := range headers {
			text, err := nodeString(value, context+".headers."+key)
			if err != nil {
				return http, err
			}
			http.Headers[key] = text
		}
	}
	return http, nil
}

func parseHookListNode(node *yaml.Node, context string) ([]string, []HookItem, error) {
	node = derefNode(node)
	if node == nil || node.Kind != yaml.SequenceNode {
		return nil, nil, fmt.Errorf("%w: %s must be a list", ErrInvalidDefinition, context)
	}
	refs := make([]string, 0, len(node.Content))
	items := make([]HookItem, 0, len(node.Content))
	for index, item := range node.Content {
		itemNode := derefNode(item)
		itemContext := fmt.Sprintf("%s[%d]", context, index)
		if itemNode == nil {
			return nil, nil, fmt.Errorf("%w: %s must be a string or inline http hook", ErrInvalidDefinition, itemContext)
		}
		if itemNode.Kind == yaml.ScalarNode && itemNode.Tag == "!!str" {
			ref := strings.TrimSpace(itemNode.Value)
			if ref == "" {
				return nil, nil, fmt.Errorf("%w: %s must not be empty", ErrInvalidDefinition, itemContext)
			}
			refs = append(refs, ref)
			items = append(items, HookItem{Ref: ref})
			continue
		}
		if itemNode.Kind != yaml.MappingNode {
			return nil, nil, fmt.Errorf("%w: %s must be a string or inline http hook", ErrInvalidDefinition, itemContext)
		}
		fields, _, err := nodeMapping(itemNode, itemContext, "name", "http", "enabled")
		if err != nil {
			return nil, nil, err
		}
		httpNode, ok := fields["http"]
		if !ok {
			return nil, nil, fmt.Errorf("%w: %s.http is required", ErrInvalidDefinition, itemContext)
		}
		httpSpec, err := parseHookHTTPNode(httpNode, itemContext+".http")
		if err != nil {
			return nil, nil, err
		}
		inline := &InlineHook{HTTP: httpSpec}
		if raw, ok := fields["name"]; ok {
			if inline.Name, err = nodeString(raw, itemContext+".name"); err != nil {
				return nil, nil, err
			}
			inline.Name = strings.TrimSpace(inline.Name)
		}
		if raw, ok := fields["enabled"]; ok {
			enabled, err := nodeBool(raw, itemContext+".enabled")
			if err != nil {
				return nil, nil, err
			}
			inline.Enabled = &enabled
		}
		items = append(items, HookItem{Inline: inline})
	}
	return refs, items, nil
}

func hookHTTPToMap(http HookHTTP) map[string]any {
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

func hookHTTPFromAny(raw any) (HookHTTP, bool) {
	fields, ok := raw.(map[string]any)
	if !ok {
		return HookHTTP{}, false
	}
	var http HookHTTP
	for key, value := range fields {
		if text, ok := value.(string); ok {
			switch key {
			case "url":
				http.URL = text
			case "method":
				http.Method = text
			case "body_template":
				http.BodyTemplate = text
			case "secret_header":
				http.SecretHeader = text
			case "secret_prefix":
				http.SecretPrefix = text
			case "secret":
				http.Secret = text
			}
		} else if key == "headers" {
			if headers, ok := value.(map[string]any); ok {
				http.Headers = make(map[string]string, len(headers))
				for hk, hv := range headers {
					if text, ok := hv.(string); ok {
						http.Headers[hk] = text
					}
				}
			}
		}
	}
	return http, http.URL != ""
}

var inlineHeaderNamePattern = regexp.MustCompile(`^[!#$%&'*+.^_` + "`" + `|~0-9A-Za-z-]+$`)
var inlineEnvSecretPattern = regexp.MustCompile(`^DREY_SECRET_[A-Z0-9_]+$`)

var inlineForbiddenSecretPrefixes = []string{
	"DREY_ENCRYPTION_KEY",
	"DREY_ADMIN_TOKEN",
	"SOPS_AGE_KEY",
	"DREY_SETUP_TOKEN",
	"DREY_AGENT_TOKEN",
	"DREY_AGENT_TOKEN_FILE",
}

func validateInlineSecretReference(secret string) error {
	if secret == "" {
		return nil
	}
	if secret != strings.TrimSpace(secret) {
		return fmt.Errorf("secret reference must not have leading or trailing whitespace")
	}
	if strings.ContainsAny(secret, "\r\n") {
		return fmt.Errorf("secret reference must not contain line breaks")
	}
	lower := strings.ToLower(secret)
	if !strings.HasPrefix(lower, "env://") {
		return fmt.Errorf("secret must be an env://DREY_SECRET_* reference; literal secrets are not allowed")
	}
	name := secret[len("env://"):]
	if !strings.HasPrefix(name, "DREY_SECRET_") || !inlineEnvSecretPattern.MatchString(name) {
		return fmt.Errorf("secret env:// reference must name an allowed uppercase DREY_SECRET_* variable")
	}
	for _, prefix := range inlineForbiddenSecretPrefixes {
		if strings.HasPrefix(name, prefix) {
			return fmt.Errorf("secret env:// reference must not target a forbidden authority variable")
		}
	}
	return nil
}

func hasInlineControlChars(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i] < 0x20 || value[i] == 0x7f {
			return true
		}
	}
	return false
}

func normalizeInlineMethod(method string) (string, error) {
	trimmed := strings.ToUpper(strings.TrimSpace(method))
	if trimmed == "" {
		return MethodPostValue, nil
	}
	switch trimmed {
	case MethodGetValue, MethodPostValue, MethodPutValue:
		return trimmed, nil
	default:
		return "", fmt.Errorf("method %q must be GET, POST or PUT", method)
	}
}

const (
	// MethodGetValue, MethodPostValue, MethodPutValue mirror internal/hooks.
	MethodGetValue  = "GET"
	MethodPostValue = "POST"
	MethodPutValue  = "PUT"
)

func validateInlineHTTP(http HookHTTP, field string) error {
	if http.URL != strings.TrimSpace(http.URL) {
		return fmt.Errorf("%s.url must not have leading or trailing whitespace", field)
	}
	raw := http.URL
	if raw == "" {
		return fmt.Errorf("%s.url must not be empty", field)
	}
	if hasInlineControlChars(raw) {
		return fmt.Errorf("%s.url contains control characters", field)
	}
	if http.Method != strings.TrimSpace(http.Method) {
		return fmt.Errorf("%s.method must not have leading or trailing whitespace", field)
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%s.url is not a valid URL", field)
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
	default:
		return fmt.Errorf("%s.url must use http or https", field)
	}
	if parsed.Hostname() == "" {
		return fmt.Errorf("%s.url must include a host", field)
	}
	if parsed.User != nil {
		return fmt.Errorf("%s.url must not embed credentials", field)
	}
	if _, err := normalizeInlineMethod(http.Method); err != nil {
		return fmt.Errorf("%s.method: %v", field, err)
	}
	if len(http.BodyTemplate) > 64<<10 {
		return fmt.Errorf("%s.body_template exceeds 64KiB", field)
	}
	if len(http.Headers) > 32 {
		return fmt.Errorf("%s.headers must contain at most 32 headers", field)
	}
	if http.SecretHeader != strings.TrimSpace(http.SecretHeader) {
		return fmt.Errorf("%s.secret_header must not have leading or trailing whitespace", field)
	}
	secretHeader := http.SecretHeader
	if secretHeader == "" {
		secretHeader = "Authorization"
	}
	if !inlineHeaderNamePattern.MatchString(secretHeader) {
		return fmt.Errorf("%s.secret_header is not a valid header name", field)
	}
	if hasInlineControlChars(http.SecretPrefix) {
		return fmt.Errorf("%s.secret_prefix must not contain control characters or line breaks", field)
	}
	canonicalSecretHeader := strings.ToLower(secretHeader)
	for name, value := range http.Headers {
		if name != strings.TrimSpace(name) {
			return fmt.Errorf("%s.headers header name must not have leading or trailing whitespace", field)
		}
		if name == "" || !inlineHeaderNamePattern.MatchString(name) {
			return fmt.Errorf("%s.headers contains an invalid header name", field)
		}
		if hasInlineControlChars(value) {
			return fmt.Errorf("%s.headers.%s must not contain control characters or line breaks", field, name)
		}
		if strings.ToLower(name) == canonicalSecretHeader {
			return fmt.Errorf("%s.headers.%s is reserved for the hook secret", field, name)
		}
	}
	if err := validateInlineSecretReference(http.Secret); err != nil {
		return fmt.Errorf("%s.secret: %w", field, err)
	}
	return nil
}

func validateInlineHook(field string, inline *InlineHook) error {
	if inline == nil {
		return nil
	}
	if strings.TrimSpace(inline.Name) != "" && hasInlineControlChars(inline.Name) {
		return fmt.Errorf("%w: %s.name contains control characters", ErrInvalidDefinition, field)
	}
	if err := validateInlineHTTP(inline.HTTP, field+".http"); err != nil {
		return fmt.Errorf("%w: %s", ErrInvalidDefinition, err.Error())
	}
	return nil
}

// ParseHookHTTP parses and validates a raw inline http mapping. Literal
// secrets are rejected; only env://DREY_SECRET_* references are accepted.
func ParseHookHTTP(raw any) (HookHTTP, error) {
	return parseHookHTTP(raw, "http")
}

func parseHookHTTP(raw any, field string) (HookHTTP, error) {
	var http HookHTTP
	switch typed := raw.(type) {
	case HookHTTP:
		http = typed
	case *HookHTTP:
		if typed == nil {
			return HookHTTP{}, fmt.Errorf("%w: %s must be a mapping", ErrInvalidDefinition, field)
		}
		http = *typed
	case map[string]any:
		allowed := map[string]struct{}{
			"url": {}, "method": {}, "headers": {}, "body_template": {},
			"secret_header": {}, "secret_prefix": {}, "secret": {},
		}
		for key, value := range typed {
			if _, ok := allowed[key]; !ok {
				return HookHTTP{}, fmt.Errorf("%w: %s has unknown field %q", ErrInvalidDefinition, field, key)
			}
			switch key {
			case "headers":
				switch headers := value.(type) {
				case nil:
				case map[string]any:
					http.Headers = make(map[string]string, len(headers))
					for hk, hv := range headers {
						text, ok := hv.(string)
						if !ok {
							return HookHTTP{}, fmt.Errorf("%w: %s.headers.%s must be a string", ErrInvalidDefinition, field, hk)
						}
						http.Headers[hk] = text
					}
				case map[string]string:
					http.Headers = make(map[string]string, len(headers))
					for hk, hv := range headers {
						http.Headers[hk] = hv
					}
				default:
					return HookHTTP{}, fmt.Errorf("%w: %s.headers must be a mapping", ErrInvalidDefinition, field)
				}
			default:
				text, ok := value.(string)
				if !ok {
					return HookHTTP{}, fmt.Errorf("%w: %s.%s must be a string", ErrInvalidDefinition, field, key)
				}
				switch key {
				case "url":
					http.URL = text
				case "method":
					http.Method = text
				case "body_template":
					http.BodyTemplate = text
				case "secret_header":
					http.SecretHeader = text
				case "secret_prefix":
					http.SecretPrefix = text
				case "secret":
					http.Secret = text
				}
			}
		}
	default:
		return HookHTTP{}, fmt.Errorf("%w: %s must be a mapping", ErrInvalidDefinition, field)
	}
	if err := validateInlineHTTP(http, field); err != nil {
		return HookHTTP{}, fmt.Errorf("%w: %s", ErrInvalidDefinition, err.Error())
	}
	return http, nil
}

// ValidateHooksMap validates a raw stored/API job hooks map: named references
// must be non-empty and every inline http node must pass full validation
// (including secret-reference-only rules).
func ValidateHooksMap(hooks map[string]any) error {
	if hooks == nil {
		return nil
	}
	for key := range hooks {
		switch key {
		case "on_start", "on_success", "on_failure":
		default:
			return fmt.Errorf("%w: hooks has unknown trigger %q", ErrInvalidDefinition, key)
		}
	}
	for _, trigger := range []string{"on_start", "on_success", "on_failure"} {
		value, ok := hooks[trigger]
		if !ok || value == nil {
			continue
		}
		validateItem := func(raw any, index int) error {
			field := fmt.Sprintf("hooks.%s[%d]", trigger, index)
			switch item := raw.(type) {
			case string:
				if strings.TrimSpace(item) == "" {
					return fmt.Errorf("%w: %s must not be empty", ErrInvalidDefinition, field)
				}
				return nil
			case map[string]any:
				for key := range item {
					switch key {
					case "name", "http", "enabled":
					default:
						return fmt.Errorf("%w: %s has unknown field %q", ErrInvalidDefinition, field, key)
					}
				}
				httpRaw, ok := item["http"]
				if !ok {
					return fmt.Errorf("%w: %s.http is required", ErrInvalidDefinition, field)
				}
				httpSpec, err := parseHookHTTP(httpRaw, field+".http")
				if err != nil {
					return err
				}
				inline := &InlineHook{HTTP: httpSpec}
				if nameRaw, ok := item["name"]; ok {
					name, ok := nameRaw.(string)
					if !ok {
						return fmt.Errorf("%w: %s.name must be a string", ErrInvalidDefinition, field)
					}
					inline.Name = strings.TrimSpace(name)
				}
				if enabledRaw, ok := item["enabled"]; ok {
					enabled, ok := enabledRaw.(bool)
					if !ok {
						return fmt.Errorf("%w: %s.enabled must be a boolean", ErrInvalidDefinition, field)
					}
					inline.Enabled = &enabled
				}
				return validateInlineHook(field, inline)
			default:
				return fmt.Errorf("%w: %s must be a string or inline http hook", ErrInvalidDefinition, field)
			}
		}
		switch typed := value.(type) {
		case string:
			if err := validateItem(typed, 0); err != nil {
				return err
			}
		case []string:
			for i, item := range typed {
				if err := validateItem(item, i); err != nil {
					return err
				}
			}
		case []any:
			for i, item := range typed {
				if err := validateItem(item, i); err != nil {
					return err
				}
			}
		default:
			return fmt.Errorf("%w: hooks.%s must be a list", ErrInvalidDefinition, trigger)
		}
	}
	return nil
}

func nodeAny(node *yaml.Node) (any, error) {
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
			value, err := strconv.ParseBool(strings.ToLower(node.Value))
			if err != nil {
				return nil, fmt.Errorf("%w: invalid boolean %q", ErrInvalidDefinition, node.Value)
			}
			return value, nil
		case "!!int":
			value, err := strconv.ParseInt(node.Value, 0, 64)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid integer %q", ErrInvalidDefinition, node.Value)
			}
			return value, nil
		case "!!float":
			value, err := strconv.ParseFloat(node.Value, 64)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid float %q", ErrInvalidDefinition, node.Value)
			}
			return value, nil
		default:
			return node.Value, nil
		}
	case yaml.SequenceNode:
		out := make([]any, 0, len(node.Content))
		for _, item := range node.Content {
			value, err := nodeAny(item)
			if err != nil {
				return nil, err
			}
			out = append(out, value)
		}
		return out, nil
	case yaml.MappingNode:
		values, _, err := nodeMapping(node, "with")
		if err != nil {
			return nil, err
		}
		out := make(map[string]any, len(values))
		for key, item := range values {
			value, err := nodeAny(item)
			if err != nil {
				return nil, err
			}
			out[key] = value
		}
		return out, nil
	default:
		return nil, fmt.Errorf("%w: unsupported YAML node", ErrInvalidDefinition)
	}
}

// ParseJobYAML parses the strict version 1 schema without validating actions
// or resolving names. Unknown fields at every structural level are rejected.
func ParseJobYAML(src []byte) (*JobYAML, error) {
	root, err := parseYAMLRoot(src)
	if err != nil {
		return nil, err
	}
	top, _, err := nodeMapping(root, "job", "version", "name", "on", "hooks", "steps")
	if err != nil {
		return nil, err
	}
	job := &JobYAML{Version: JobYAMLSchemaVersion}
	if node, ok := top["version"]; ok {
		value, err := nodeInt(node, "version")
		if err != nil {
			return nil, err
		}
		job.Version = value
	} else {
		job.Version = 0
	}
	if node, ok := top["name"]; ok {
		value, err := nodeString(node, "name")
		if err != nil {
			return nil, err
		}
		job.Name = value
	}
	if node, ok := top["on"]; ok {
		onNode, _, err := nodeMapping(node, "on", "cron", "timezone", "overlap")
		if err != nil {
			return nil, err
		}
		on := &JobOn{}
		if item, ok := onNode["cron"]; ok {
			if on.Cron, err = nodeString(item, "on.cron"); err != nil {
				return nil, err
			}
		}
		if item, ok := onNode["timezone"]; ok {
			if on.Timezone, err = nodeString(item, "on.timezone"); err != nil {
				return nil, err
			}
		}
		if item, ok := onNode["overlap"]; ok {
			if on.Overlap, err = nodeString(item, "on.overlap"); err != nil {
				return nil, err
			}
		}
		job.On = on
	}
	if node, ok := top["hooks"]; ok {
		hookNode, _, err := nodeMapping(node, "hooks", "on_start", "on_success", "on_failure")
		if err != nil {
			return nil, err
		}
		hooks := &JobHooks{}
		for _, trigger := range []string{"on_start", "on_success", "on_failure"} {
			item, ok := hookNode[trigger]
			if !ok {
				continue
			}
			_, items, err := parseHookListNode(item, "hooks."+trigger)
			if err != nil {
				return nil, err
			}
			hooks.setItems(trigger, items)
		}
		job.Hooks = hooks
	}
	if node, ok := top["steps"]; ok {
		stepSeq := derefNode(node)
		if stepSeq == nil || stepSeq.Kind != yaml.SequenceNode {
			return nil, fmt.Errorf("%w: steps must be a list", ErrInvalidDefinition)
		}
		job.Steps = make([]YAMLStep, 0, len(stepSeq.Content))
		for index, item := range stepSeq.Content {
			context := fmt.Sprintf("steps[%d]", index)
			stepNode, _, err := nodeMapping(item, context, "id", "uses", "needs", "with", "timeout", "retry", "continue_on", "http")
			if err != nil {
				return nil, err
			}
			step := YAMLStep{}
			if value, ok := stepNode["id"]; ok {
				if step.ID, err = nodeString(value, context+".id"); err != nil {
					return nil, err
				}
			}
			if value, ok := stepNode["uses"]; ok {
				if step.Uses, err = nodeString(value, context+".uses"); err != nil {
					return nil, err
				}
			}
			if value, ok := stepNode["http"]; ok {
				httpSpec, err := parseHookHTTPNode(value, context+".http")
				if err != nil {
					return nil, err
				}
				if strings.TrimSpace(step.Uses) == "" {
					step.Uses = HTTPActionName
				}
				if strings.TrimSpace(step.Uses) != HTTPActionName {
					return nil, fmt.Errorf("%w: %s.http can only be used with uses: http or omitted uses", ErrInvalidDefinition, context)
				}
				if step.With == nil {
					step.With = map[string]any{}
				}
				step.With["http"] = hookHTTPToMap(httpSpec)
			}
			if value, ok := stepNode["needs"]; ok {
				if step.Needs, err = nodeStringList(value, context+".needs"); err != nil {
					return nil, err
				}
				if step.Needs == nil {
					step.Needs = []string{}
				}
				step.NeedsSet = true
			}
			if value, ok := stepNode["with"]; ok {
				withNode, _, err := nodeMapping(value, context+".with")
				if err != nil {
					return nil, err
				}
				if step.With == nil {
					step.With = make(map[string]any, len(withNode))
				}
				for key, raw := range withNode {
					decoded, err := nodeAny(raw)
					if err != nil {
						return nil, err
					}
					step.With[key] = decoded
				}
			}
			if value, ok := stepNode["timeout"]; ok {
				if step.Timeout, err = nodeString(value, context+".timeout"); err != nil {
					return nil, err
				}
			}
			if value, ok := stepNode["retry"]; ok {
				retryNode, _, err := nodeMapping(value, context+".retry", "limit", "interval", "backoff")
				if err != nil {
					return nil, err
				}
				retry := &YAMLRetry{}
				if item, ok := retryNode["limit"]; ok {
					if retry.Limit, err = nodeInt(item, context+".retry.limit"); err != nil {
						return nil, err
					}
				}
				if item, ok := retryNode["interval"]; ok {
					if retry.Interval, err = nodeString(item, context+".retry.interval"); err != nil {
						return nil, err
					}
				}
				if item, ok := retryNode["backoff"]; ok {
					if retry.Backoff, err = nodeString(item, context+".retry.backoff"); err != nil {
						return nil, err
					}
				}
				step.Retry = retry
			}
			if value, ok := stepNode["continue_on"]; ok {
				if step.ContinueOn, err = ParseContinueOnNode(value, context+".continue_on"); err != nil {
					return nil, err
				}
			}
			job.Steps = append(job.Steps, step)
		}
	}
	return job, nil
}

// ParseYAML parses and validates a Job YAML document with the default registry
// (offline: names are not resolved against storage).
func ParseYAML(src []byte) (*JobYAML, error) {
	job, err := ParseJobYAML(src)
	if err != nil {
		return nil, err
	}
	if err := ValidateJobYAML(job); err != nil {
		return nil, err
	}
	return job, nil
}

// ValidateJobYAML validates an already-parsed Job YAML v1 document with the
// default action registry without mutating its inputs.
func ValidateJobYAML(def *JobYAML) error {
	_, err := validateJobYAML(def, DefaultRegistry())
	return err
}

// ValidateJobYAMLWithRegistry validates an already-parsed Job YAML v1 document
// against an explicit action registry.
func ValidateJobYAMLWithRegistry(def *JobYAML, registry *Registry) error {
	_, err := validateJobYAML(def, registry)
	return err
}

// NormalizeOn validates and canonicalizes an optional `on` schedule block the
// same way for Job and Backup YAML documents. It returns nil when on is nil.
func NormalizeOn(on *JobOn) (*JobOn, error) {
	if on == nil {
		return nil, nil
	}
	normalized := &JobOn{
		Cron:     strings.TrimSpace(on.Cron),
		Timezone: strings.TrimSpace(on.Timezone),
		Overlap:  strings.TrimSpace(on.Overlap),
	}
	if normalized.Cron == "" {
		return nil, fmt.Errorf("%w: on.cron must not be empty", ErrInvalidDefinition)
	}
	if strings.HasPrefix(strings.ToUpper(normalized.Cron), "CRON_TZ=") {
		return nil, fmt.Errorf("%w: on.cron must not contain CRON_TZ; use on.timezone", ErrInvalidDefinition)
	}
	if _, err := cronParser.Parse(normalized.Cron); err != nil {
		return nil, fmt.Errorf("%w: on.cron %q must be a valid 5-field cron expression: %v", ErrInvalidDefinition, normalized.Cron, err)
	}
	if normalized.Timezone == "" {
		normalized.Timezone = "UTC"
	} else {
		location, err := time.LoadLocation(normalized.Timezone)
		if err != nil {
			return nil, fmt.Errorf("%w: on.timezone %q is not a valid IANA timezone", ErrInvalidDefinition, normalized.Timezone)
		}
		normalized.Timezone = location.String()
	}
	switch normalized.Overlap {
	case "":
		normalized.Overlap = "skip"
	case "skip", "queue":
	default:
		return nil, fmt.Errorf("%w: on.overlap %q must be skip or queue", ErrInvalidDefinition, normalized.Overlap)
	}
	return normalized, nil
}

// Prepared/validated representation -----------------------------------------

type preparedStep struct {
	ID            string
	Uses          string
	Needs         []string
	NeedsExplicit bool
	With          map[string]any
	Timeout       time.Duration
	Retry         *RetryPolicy
	ContinueOn    []ContinueCondition
}

type preparedJob struct {
	Version int
	Name    string
	On      *JobOn
	Hooks   JobHooks
	HasHook bool
	Steps   []preparedStep
}

func hasExplicitNeeds(step YAMLStep) bool {
	return step.NeedsSet || step.Needs != nil
}

func validateJobYAML(job *JobYAML, registry *Registry) (*preparedJob, error) {
	if job == nil {
		return nil, fmt.Errorf("%w: job definition is nil", ErrInvalidDefinition)
	}
	if registry == nil {
		registry = DefaultRegistry()
	}
	if job.Version != JobYAMLSchemaVersion {
		return nil, fmt.Errorf("%w: version must be %d (got %d)", ErrInvalidDefinition, JobYAMLSchemaVersion, job.Version)
	}
	name := strings.TrimSpace(job.Name)
	if name == "" {
		return nil, fmt.Errorf("%w: name must not be empty", ErrInvalidDefinition)
	}
	prepared := &preparedJob{Version: job.Version, Name: name}

	if job.On != nil {
		on, err := NormalizeOn(job.On)
		if err != nil {
			return nil, err
		}
		prepared.On = on
	}

	if job.Hooks != nil {
		prepared.HasHook = true
		for _, trigger := range []string{"on_start", "on_success", "on_failure"} {
			items := job.Hooks.Items(trigger)
			refs := make([]string, 0, len(items))
			for index, item := range items {
				if item.Inline != nil {
					if err := validateInlineHook(fmt.Sprintf("hooks.%s[%d]", trigger, index), item.Inline); err != nil {
						return nil, err
					}
					continue
				}
				ref := strings.TrimSpace(item.Ref)
				if ref == "" {
					return nil, fmt.Errorf("%w: hooks.%s[%d] must not be empty", ErrInvalidDefinition, trigger, index)
				}
				refs = append(refs, ref)
			}
			switch trigger {
			case "on_start":
				prepared.Hooks.OnStart = refs
				prepared.Hooks.OnStartItems = append([]HookItem(nil), items...)
			case "on_success":
				prepared.Hooks.OnSuccess = refs
				prepared.Hooks.OnSuccessItems = append([]HookItem(nil), items...)
			case "on_failure":
				prepared.Hooks.OnFailure = refs
				prepared.Hooks.OnFailureItems = append([]HookItem(nil), items...)
			}
		}
	}

	if len(job.Steps) == 0 {
		return nil, fmt.Errorf("%w: steps must not be empty", ErrInvalidDefinition)
	}
	seenIDs := make(map[string]int, len(job.Steps))
	prepared.Steps = make([]preparedStep, 0, len(job.Steps))
	for index, step := range job.Steps {
		id := strings.TrimSpace(step.ID)
		if id == "" {
			return nil, fmt.Errorf("%w: steps[%d].id must not be empty", ErrInvalidDefinition, index)
		}
		if !stepIDPattern.MatchString(id) {
			return nil, fmt.Errorf("%w: step id %q must match %s", ErrInvalidDefinition, id, stepIDPattern.String())
		}
		if previous, duplicate := seenIDs[id]; duplicate {
			return nil, fmt.Errorf("%w: %q (steps[%d] and steps[%d])", ErrDuplicateStep, id, previous, index)
		}
		seenIDs[id] = index
		uses := strings.TrimSpace(step.Uses)
		if uses == "" {
			return nil, fmt.Errorf("%w: step %q is missing uses", ErrInvalidDefinition, id)
		}
		spec, ok := registry.Get(uses)
		if !ok {
			return nil, fmt.Errorf("%w: step %q uses unregistered action %q (registered: %s)",
				ErrInvalidAction, id, uses, strings.Join(registry.Names(), ", "))
		}
		if err := spec.ValidateParams(step.With); err != nil {
			return nil, fmt.Errorf("step %q: %w", id, err)
		}
		normalizedWith := cloneAnyMap(step.With)
		if normalizer, ok := spec.(interface {
			NormalizeParams(map[string]any) (map[string]any, error)
		}); ok {
			normalized, err := normalizer.NormalizeParams(step.With)
			if err != nil {
				return nil, fmt.Errorf("step %q: %w", id, err)
			}
			normalizedWith = normalized
		}
		pstep := preparedStep{
			ID:            id,
			Uses:          uses,
			NeedsExplicit: hasExplicitNeeds(step),
			With:          normalizedWith,
		}
		if strings.TrimSpace(step.Timeout) != "" {
			duration, err := time.ParseDuration(strings.TrimSpace(step.Timeout))
			if err != nil {
				return nil, fmt.Errorf("%w: step %q timeout %q: %v", ErrInvalidTimeout, id, step.Timeout, err)
			}
			if duration <= 0 || duration%time.Second != 0 {
				return nil, fmt.Errorf("%w: step %q timeout %q must be a positive whole number of seconds", ErrInvalidTimeout, id, step.Timeout)
			}
			pstep.Timeout = duration
		}
		if step.Retry != nil {
			policy := &RetryPolicy{Limit: step.Retry.Limit}
			if policy.Limit < 0 {
				return nil, fmt.Errorf("%w: step %q retry.limit must not be negative", ErrInvalidRetryPolicy, id)
			}
			if strings.TrimSpace(step.Retry.Interval) != "" {
				duration, err := time.ParseDuration(strings.TrimSpace(step.Retry.Interval))
				if err != nil {
					return nil, fmt.Errorf("%w: step %q retry.interval %q: %v", ErrInvalidRetryPolicy, id, step.Retry.Interval, err)
				}
				if duration <= 0 || duration%time.Second != 0 {
					return nil, fmt.Errorf("%w: step %q retry.interval %q must be a positive whole number of seconds", ErrInvalidRetryPolicy, id, step.Retry.Interval)
				}
				policy.IntervalSec = int(duration / time.Second)
			}
			backoff := strings.TrimSpace(step.Retry.Backoff)
			switch backoff {
			case "", string(BackoffFixed), string(BackoffExponential):
				policy.Backoff = Backoff(backoff)
			default:
				return nil, fmt.Errorf("%w: step %q retry.backoff %q must be fixed or exponential", ErrInvalidRetryPolicy, id, backoff)
			}
			if err := validRetryPolicy(policy); err != nil {
				return nil, fmt.Errorf("step %q: %w", id, err)
			}
			pstep.Retry = policy
		}
		if len(step.ContinueOn) > 0 {
			rawConds := make([]ContinueCondition, 0, len(step.ContinueOn))
			for _, raw := range step.ContinueOn {
				trimmed := strings.TrimSpace(raw)
				if trimmed == "" {
					return nil, fmt.Errorf("%w: step %q continue_on must not contain empty entries", ErrInvalidContinueOn, id)
				}
				rawConds = append(rawConds, ContinueCondition(trimmed))
			}
			normalized, err := NormalizeContinueConditions(rawConds)
			if err != nil {
				return nil, fmt.Errorf("%w: step %q continue_on must be failure, error, skipped, canceled or always (aliases: failed, cancelled)",
					ErrInvalidContinueOn, id)
			}
			pstep.ContinueOn = normalized
		}
		prepared.Steps = append(prepared.Steps, pstep)
	}

	// Effective dependency compilation: omitted needs auto-chain to the previous
	// step; explicitly supplied needs (including []) drive an explicit DAG.
	for index := range prepared.Steps {
		step := &prepared.Steps[index]
		raw := job.Steps[index]
		if step.NeedsExplicit {
			needs := make([]string, 0, len(raw.Needs))
			seen := make(map[string]struct{}, len(raw.Needs))
			for _, dependency := range raw.Needs {
				trimmed := strings.TrimSpace(dependency)
				if trimmed == "" {
					return nil, fmt.Errorf("%w: step %q has an empty dependency", ErrInvalidDefinition, step.ID)
				}
				if _, duplicate := seen[trimmed]; duplicate {
					continue
				}
				seen[trimmed] = struct{}{}
				needs = append(needs, trimmed)
			}
			step.Needs = needs
		} else if index == 0 {
			step.Needs = []string{}
		} else {
			step.Needs = []string{prepared.Steps[index-1].ID}
		}
	}

	if err := validatePreparedDAG(prepared.Steps); err != nil {
		return nil, err
	}
	return prepared, nil
}

func validateHookNames(field string, values []string) ([]string, error) {
	out := make([]string, 0, len(values))
	for index, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			return nil, fmt.Errorf("%w: %s[%d] must not be empty", ErrInvalidDefinition, field, index)
		}
		out = append(out, trimmed)
	}
	return out, nil
}

func cloneAnyMap(source map[string]any) map[string]any {
	if source == nil {
		return nil
	}
	out := make(map[string]any, len(source))
	for key, value := range source {
		out[key] = value
	}
	return out
}

// validatePreparedDAG performs Kahn topological sorting over the effective
// step dependencies and rejects unknown references and cycles.
func validatePreparedDAG(steps []preparedStep) error {
	if len(steps) == 0 {
		return fmt.Errorf("%w: steps must not be empty", ErrInvalidDefinition)
	}
	index := make(map[string]struct{}, len(steps))
	for _, step := range steps {
		index[step.ID] = struct{}{}
	}
	dependents := make(map[string][]string, len(steps))
	indegree := make(map[string]int, len(steps))
	for _, step := range steps {
		for _, dependency := range step.Needs {
			if dependency == step.ID {
				return fmt.Errorf("%w: step %q depends on itself", ErrCycle, step.ID)
			}
			if _, exists := index[dependency]; !exists {
				return fmt.Errorf("%w: step %q depends on %q", ErrMissingDependency, step.ID, dependency)
			}
			indegree[step.ID]++
			dependents[dependency] = append(dependents[dependency], step.ID)
		}
	}
	processed := make(map[string]bool, len(steps))
	order := make([]string, 0, len(steps))
	for len(order) < len(steps) {
		next := ""
		for _, step := range steps {
			if !processed[step.ID] && indegree[step.ID] == 0 {
				next = step.ID
				break
			}
		}
		if next == "" {
			cycle := make([]string, 0, len(steps)-len(order))
			for _, step := range steps {
				if !processed[step.ID] {
					cycle = append(cycle, step.ID)
				}
			}
			sort.Strings(cycle)
			return fmt.Errorf("%w involving steps %s", ErrCycle, strings.Join(cycle, ", "))
		}
		processed[next] = true
		order = append(order, next)
		for _, dependent := range dependents[next] {
			indegree[dependent]--
		}
	}
	return nil
}

// Lint validates a Job YAML document completely offline using the default
// registry: schema/unknown fields, action whitelist, action params, cron,
// timezone, durations, retry, continue_on, unique ids, references and acyclicity.
func Lint(src any) error {
	return LintYAML(src)
}

// LintYAML is the []byte/string friendly alias of Lint.
func LintYAML(src any) error {
	return LintYAMLWithRegistry(src, DefaultRegistry())
}

// LintYAMLWithRegistry validates against a custom registry, useful for future
// actions and tests.
func LintYAMLWithRegistry(src any, registry *Registry) error {
	raw, err := yamlSourceBytes(src)
	if err != nil {
		return err
	}
	job, err := ParseJobYAML(raw)
	if err != nil {
		return err
	}
	_, err = validateJobYAML(job, registry)
	return err
}

// Lint validates a YAML document against this registry.
func (r *Registry) Lint(src any) error {
	return LintYAMLWithRegistry(src, r)
}

func yamlSourceBytes(src any) ([]byte, error) {
	switch value := src.(type) {
	case []byte:
		return value, nil
	case string:
		return []byte(value), nil
	default:
		return nil, fmt.Errorf("%w: YAML source must be a string or []byte", ErrInvalidDefinition)
	}
}

// CompileYAML parses, validates, resolves names to ids and compiles the DAG into
// the DB-ready representation.
func CompileYAML(ctx context.Context, src any, resolver Resolver) (*CompiledJob, error) {
	return CompileYAMLWithRegistry(ctx, src, resolver, DefaultRegistry())
}

// CompileYAMLWithRegistry is CompileYAML with an explicit action registry.
func CompileYAMLWithRegistry(ctx context.Context, src any, resolver Resolver, registry *Registry) (*CompiledJob, error) {
	raw, err := yamlSourceBytes(src)
	if err != nil {
		return nil, err
	}
	job, err := ParseJobYAML(raw)
	if err != nil {
		return nil, err
	}
	return CompileJobYAMLWithRegistry(ctx, job, resolver, registry)
}

// CompileJobYAML compiles an already-parsed JobYAML using the default registry.
func CompileJobYAML(ctx context.Context, def *JobYAML, resolver Resolver) (*CompiledJob, error) {
	return CompileJobYAMLWithRegistry(ctx, def, resolver, DefaultRegistry())
}

// CompileJobYAMLWithRegistry compiles an already-parsed JobYAML.
func CompileJobYAMLWithRegistry(ctx context.Context, def *JobYAML, resolver Resolver, registry *Registry) (*CompiledJob, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if registry == nil {
		registry = DefaultRegistry()
	}
	prepared, err := validateJobYAML(def, registry)
	if err != nil {
		return nil, err
	}
	compiled := &CompiledJob{
		Version: prepared.Version,
		Name:    prepared.Name,
		On:      prepared.On,
	}
	if prepared.HasHook {
		compiled.Hooks, err = resolveHooks(ctx, prepared.Hooks, resolver)
		if err != nil {
			return nil, err
		}
	}
	compiled.Steps = make([]CompiledStep, 0, len(prepared.Steps))
	for _, step := range prepared.Steps {
		spec, ok := registry.Get(step.Uses)
		if !ok {
			return nil, fmt.Errorf("%w: step %q uses unregistered action %q", ErrInvalidAction, step.ID, step.Uses)
		}
		resolved, err := spec.ResolveParams(ctx, cloneAnyMap(step.With), resolver)
		if err != nil {
			return nil, fmt.Errorf("step %q: %w", step.ID, err)
		}
		params := cloneAnyMap(resolved.ResolvedParams())
		if params == nil {
			params = map[string]any{}
		}
		compiled.Steps = append(compiled.Steps, CompiledStep{
			ID:              step.ID,
			Uses:            step.Uses,
			Action:          Action(step.Uses),
			Needs:           append([]string(nil), step.Needs...),
			NeedsExplicit:   step.NeedsExplicit,
			With:            params,
			Params:          params,
			Timeout:         step.Timeout,
			ApprovalTimeout: resolved.ApprovalTimeout,
			Retry:           cloneRetryPolicy(step.Retry),
			ContinueOn:      append([]ContinueCondition(nil), step.ContinueOn...),
		})
	}
	return compiled, nil
}

func resolveHooks(ctx context.Context, hooks JobHooks, resolver Resolver) (JobHooks, error) {
	resolveTrigger := func(trigger string) ([]HookItem, error) {
		items := hooks.Items(trigger)
		if len(items) == 0 {
			return []HookItem{}, nil
		}
		resolved := make([]HookItem, 0, len(items))
		for _, item := range items {
			if item.Inline != nil {
				if err := validateInlineHook("hooks."+trigger, item.Inline); err != nil {
					return nil, err
				}
				copyInline := *item.Inline
				resolved = append(resolved, HookItem{Inline: &copyInline})
				continue
			}
			name := strings.TrimSpace(item.Ref)
			if name == "" {
				return nil, fmt.Errorf("%w: hooks.%s contains an empty hook reference", ErrInvalidDefinition, trigger)
			}
			if resolver == nil {
				return nil, fmt.Errorf("%w: hook resolver is required for hooks.%s", ErrInvalidDefinition, trigger)
			}
			id, err := resolver.ResolveHookByName(ctx, name)
			if err != nil {
				return nil, fmt.Errorf("%w: resolve hook %q: %w", ErrInvalidDefinition, name, err)
			}
			id = strings.TrimSpace(id)
			if id == "" {
				return nil, fmt.Errorf("%w: hook %q resolved to an empty id", ErrInvalidDefinition, name)
			}
			resolved = append(resolved, HookItem{Ref: id})
		}
		return resolved, nil
	}
	var out JobHooks
	for _, trigger := range []string{"on_start", "on_success", "on_failure"} {
		items, err := resolveTrigger(trigger)
		if err != nil {
			return JobHooks{}, err
		}
		out.setItems(trigger, items)
	}
	return out, nil
}

func cloneRetryPolicy(policy *RetryPolicy) *RetryPolicy {
	if policy == nil {
		return nil
	}
	copy := *policy
	return &copy
}

// Definition converts a compiled job into the engine's graph definition.
func (c *CompiledJob) Definition() Definition {
	if c == nil {
		return Definition{}
	}
	steps := make([]Step, 0, len(c.Steps))
	for _, step := range c.Steps {
		action := step.Action
		if action == "" {
			action = Action(step.Uses)
		}
		params := step.Params
		if params == nil {
			params = step.With
		}
		var depends []string
		if len(step.Needs) > 0 {
			depends = append([]string(nil), step.Needs...)
		} else if step.NeedsExplicit {
			depends = []string{}
		}
		steps = append(steps, Step{
			ID:                 step.ID,
			Action:             action,
			Depends:            depends,
			Params:             cloneAnyMap(params),
			ContinueOn:         append([]ContinueCondition(nil), step.ContinueOn...),
			Timeout:            step.Timeout,
			TimeoutSec:         int(step.Timeout / time.Second),
			RetryPolicy:        cloneRetryPolicy(step.Retry),
			ApprovalTimeout:    step.ApprovalTimeout,
			ApprovalTimeoutSec: int(step.ApprovalTimeout / time.Second),
		})
	}
	return Definition{Steps: steps}
}

// DefinitionMap converts a compiled job into the JSON-object definition stored
// on a job row, preserving an explicit empty `depends: []` on root steps so a
// DB -> YAML render can round-trip explicit parallel roots losslessly.
func (c *CompiledJob) DefinitionMap() map[string]any {
	encoded, err := json.Marshal(c.Definition())
	out := map[string]any{}
	if err == nil {
		_ = json.Unmarshal(encoded, &out)
	}
	steps, _ := out["steps"].([]any)
	for index, step := range c.Steps {
		if index >= len(steps) || !step.NeedsExplicit || len(step.Needs) != 0 {
			continue
		}
		if stepMap, ok := steps[index].(map[string]any); ok {
			stepMap["depends"] = []any{}
		}
	}
	return out
}

// HooksMap converts resolved hooks into the map persisted on a job row.
func (c *CompiledJob) HooksMap() map[string]any {
	if c == nil {
		return map[string]any{}
	}
	return HooksMapFromLists(c.Hooks)
}

// HooksMapFromLists renders only non-empty hook trigger arrays as a JSON map.
// String-only lists stay []string for backward compatibility; inline http
// nodes are emitted as objects alongside named references.
func HooksMapFromLists(hooks JobHooks) map[string]any {
	out := map[string]any{}
	for _, trigger := range []string{"on_start", "on_success", "on_failure"} {
		items := hooks.Items(trigger)
		if len(items) == 0 {
			continue
		}
		hasInline := false
		refs := make([]string, 0, len(items))
		for _, item := range items {
			if item.Inline != nil {
				hasInline = true
				break
			}
			refs = append(refs, strings.TrimSpace(item.Ref))
		}
		if !hasInline {
			out[trigger] = refs
			continue
		}
		values := make([]any, 0, len(items))
		for _, item := range items {
			if item.Inline == nil {
				values = append(values, strings.TrimSpace(item.Ref))
				continue
			}
			entry := map[string]any{"http": hookHTTPToMap(item.Inline.HTTP)}
			if item.Inline.Name != "" {
				entry["name"] = item.Inline.Name
			}
			if item.Inline.Enabled != nil {
				entry["enabled"] = *item.Inline.Enabled
			}
			values = append(values, entry)
		}
		out[trigger] = values
	}
	return out
}

// HooksFromMap reads named references and inline http hook nodes from a stored
// job hooks map preserving order.
func HooksFromMap(hooks map[string]any) JobHooks {
	var out JobHooks
	for _, trigger := range []string{"on_start", "on_success", "on_failure"} {
		value, ok := hooks[trigger]
		if !ok || value == nil {
			continue
		}
		var rawItems []any
		switch typed := value.(type) {
		case []any:
			rawItems = typed
		case []string:
			items := make([]HookItem, 0, len(typed))
			for _, item := range typed {
				if trimmed := strings.TrimSpace(item); trimmed != "" {
					items = append(items, HookItem{Ref: trimmed})
				}
			}
			if len(items) > 0 {
				out.setItems(trigger, items)
			}
			continue
		case string:
			if trimmed := strings.TrimSpace(typed); trimmed != "" {
				out.setItems(trigger, []HookItem{{Ref: trimmed}})
			}
			continue
		default:
			continue
		}
		items := make([]HookItem, 0, len(rawItems))
		for _, raw := range rawItems {
			switch item := raw.(type) {
			case string:
				if trimmed := strings.TrimSpace(item); trimmed != "" {
					items = append(items, HookItem{Ref: trimmed})
				}
			case map[string]any:
				httpRaw, ok := item["http"]
				if !ok {
					continue
				}
				httpSpec, ok := hookHTTPFromAny(httpRaw)
				if !ok {
					continue
				}
				inline := &InlineHook{HTTP: httpSpec}
				if name, ok := item["name"].(string); ok {
					inline.Name = strings.TrimSpace(name)
				}
				if enabled, ok := item["enabled"].(bool); ok {
					copy := enabled
					inline.Enabled = &copy
				}
				items = append(items, HookItem{Inline: inline})
			}
		}
		if len(items) > 0 {
			out.setItems(trigger, items)
		}
	}
	return out
}

// HookListsFromMap reads hook id/name arrays from a stored job hooks map.
func HookListsFromMap(hooks map[string]any) JobHooks {
	stringList := func(key string) []string {
		value, ok := hooks[key]
		if !ok || value == nil {
			return nil
		}
		switch typed := value.(type) {
		case []string:
			out := make([]string, 0, len(typed))
			for _, item := range typed {
				if trimmed := strings.TrimSpace(item); trimmed != "" {
					out = append(out, trimmed)
				}
			}
			return out
		case []any:
			out := make([]string, 0, len(typed))
			for _, item := range typed {
				if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
					out = append(out, strings.TrimSpace(text))
				}
			}
			return out
		case string:
			if trimmed := strings.TrimSpace(typed); trimmed != "" {
				return []string{trimmed}
			}
		}
		return nil
	}
	return JobHooks{
		OnStart:   stringList("on_start"),
		OnSuccess: stringList("on_success"),
		OnFailure: stringList("on_failure"),
	}
}

// NewCompiledJobFromDefinition reconstructs a compiled job from an engine graph
// definition (used by DB -> YAML rendering). Names in Params/Hooks are still
// ids; RenderYAML resolves them live.
func NewCompiledJobFromDefinition(name string, def Definition) (*CompiledJob, error) {
	if len(def.Steps) == 0 {
		return nil, fmt.Errorf("%w: definition has no steps", ErrInvalidDefinition)
	}
	compiled := &CompiledJob{Version: JobYAMLSchemaVersion, Name: name, Steps: make([]CompiledStep, 0, len(def.Steps))}
	for _, step := range def.Steps {
		timeout := step.Timeout
		if timeout == 0 && step.TimeoutSec > 0 {
			timeout = time.Duration(step.TimeoutSec) * time.Second
		}
		approvalTimeout := step.ApprovalTimeout
		if approvalTimeout == 0 && step.ApprovalTimeoutSec > 0 {
			approvalTimeout = time.Duration(step.ApprovalTimeoutSec) * time.Second
		}
		params := cloneAnyMap(step.Params)
		compiled.Steps = append(compiled.Steps, CompiledStep{
			ID:              step.ID,
			Uses:            string(step.Action),
			Action:          step.Action,
			Needs:           append([]string(nil), step.Depends...),
			NeedsExplicit:   step.Depends != nil,
			With:            params,
			Params:          params,
			Timeout:         timeout,
			ApprovalTimeout: approvalTimeout,
			Retry:           cloneRetryPolicy(step.RetryPolicy),
			ContinueOn:      append([]ContinueCondition(nil), step.ContinueOn...),
		})
	}
	return compiled, nil
}
