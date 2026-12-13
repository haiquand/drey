package hooks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/textproto"
	"net/url"
	"regexp"
	"strings"
)

// Defaults and limits applied to hook configs.
const (
	// MethodGet, MethodPost and MethodPut are the supported HTTP methods.
	MethodGet  = "GET"
	MethodPost = "POST"
	MethodPut  = "PUT"

	// DefaultMethod is used when the config does not name a method.
	DefaultMethod = MethodPost
	// DefaultSecretHeader receives the decrypted hook secret.
	DefaultSecretHeader = "Authorization"
	// DefaultSecretPrefix is prepended to the secret for the default header,
	// producing the conventional `Authorization: Bearer <secret>` pair.
	DefaultSecretPrefix = "Bearer "

	// MaxBodyTemplateSize bounds the rendered body template in bytes.
	MaxBodyTemplateSize = 64 << 10
	// MaxHeaders bounds the number of custom headers per hook.
	MaxHeaders = 32
)

// Payload carries the procedure-run values available to a body template.
type Payload struct {
	ProcedureName string
	RunID         string
	Status        string
	ErrorMsg      string
}

// Config is the validated, generic HTTP hook configuration persisted in a
// hook's config_json object.
//
// SecretHeader names the request header that receives the decrypted sealed
// secret at send time; SecretPrefix is glued in front of it (for example
// "Bearer "). Both are configuration, not secrets.
type Config struct {
	Method       string            `json:"method,omitempty"`
	URL          string            `json:"url"`
	Headers      map[string]string `json:"headers,omitempty"`
	BodyTemplate string            `json:"body_template,omitempty"`
	SecretHeader string            `json:"secret_header,omitempty"`
	SecretPrefix string            `json:"secret_prefix,omitempty"`
}

// ParseConfig converts the stored config_json object into a validated Config.
// Unknown keys are rejected so typos cannot silently disable a setting.
func ParseConfig(raw map[string]any) (Config, error) {
	if raw == nil {
		return Config{}, fmt.Errorf("%w: config is empty", ErrInvalidConfig)
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return Config{}, fmt.Errorf("%w: config is not serializable", ErrInvalidConfig)
	}
	var cfg Config
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("%w: config values have the wrong shape", ErrInvalidConfig)
	}
	return cfg.Validate()
}

// WithDefaults returns a copy of cfg with the documented defaults applied.
func (c Config) WithDefaults() Config {
	c.Method = strings.ToUpper(strings.TrimSpace(c.Method))
	if c.Method == "" {
		c.Method = DefaultMethod
	}
	if strings.TrimSpace(c.SecretHeader) == "" {
		c.SecretHeader = DefaultSecretHeader
		if c.SecretPrefix == "" {
			c.SecretPrefix = DefaultSecretPrefix
		}
	} else {
		c.SecretHeader = strings.TrimSpace(c.SecretHeader)
	}
	return c
}

// Validate applies defaults and checks every config field. It returns a
// normalised copy; error messages name the offending field, never a secret
// value.
func (c Config) Validate() (Config, error) {
	c = c.WithDefaults()

	switch c.Method {
	case MethodGet, MethodPost, MethodPut:
	default:
		return Config{}, fmt.Errorf("%w: %q", ErrUnsupportedMethod, c.Method)
	}

	parsed, err := url.Parse(strings.TrimSpace(c.URL))
	if err != nil {
		return Config{}, fmt.Errorf("%w: URL is not parseable", ErrInvalidConfig)
	}
	switch parsed.Scheme {
	case "http", "https":
	default:
		return Config{}, fmt.Errorf("%w: %q", ErrUnsupportedScheme, parsed.Scheme)
	}
	if parsed.Hostname() == "" {
		return Config{}, fmt.Errorf("%w: %q", ErrMissingHost, parsed.Host)
	}
	if parsed.User != nil {
		return Config{}, ErrURLCredentials
	}
	c.URL = parsed.String()

	if len(c.Headers) > MaxHeaders {
		return Config{}, fmt.Errorf("%w: at most %d headers are allowed", ErrInvalidHeader, MaxHeaders)
	}
	secretHeader := textproto.CanonicalMIMEHeaderKey(c.SecretHeader)
	if !validHeaderName(c.SecretHeader) || secretHeader == "" {
		return Config{}, fmt.Errorf("%w: secret_header is not a valid header name", ErrInvalidHeader)
	}
	if strings.ContainsAny(c.SecretPrefix, "\r\n") {
		return Config{}, fmt.Errorf("%w: secret_prefix must not contain line breaks", ErrInvalidHeader)
	}
	c.SecretHeader = secretHeader

	headers := make(map[string]string, len(c.Headers))
	for name, value := range c.Headers {
		canonical := textproto.CanonicalMIMEHeaderKey(name)
		if !validHeaderName(name) || canonical == "" {
			return Config{}, fmt.Errorf("%w: %q is not a valid header name", ErrInvalidHeader, name)
		}
		if strings.ContainsAny(value, "\r\n") {
			return Config{}, fmt.Errorf("%w: header %q must not contain line breaks", ErrInvalidHeader, canonical)
		}
		if canonical == secretHeader {
			return Config{}, fmt.Errorf("%w: header %q is reserved for the hook secret", ErrInvalidHeader, canonical)
		}
		headers[canonical] = value
	}
	c.Headers = headers

	if len(c.BodyTemplate) > MaxBodyTemplateSize {
		return Config{}, fmt.Errorf("%w: body_template exceeds %d bytes", ErrInvalidConfig, MaxBodyTemplateSize)
	}
	return c, nil
}

// JSONBody reports whether the configured Content-Type announces a JSON body,
// which switches template values to JSON-string escaping.
func (c Config) JSONBody() bool {
	for name, value := range c.Headers {
		if !strings.EqualFold(name, "Content-Type") {
			continue
		}
		mediaType := strings.ToLower(value)
		return strings.Contains(mediaType, "application/json") || strings.Contains(mediaType, "+json")
	}
	return false
}

// Host returns the configured URL host without path or query, or "" when the
// URL cannot be parsed. Used to keep audit errors informative without echoing
// URLs that may carry operator-supplied query parameters.
func (c Config) Host() string {
	parsed, err := url.Parse(c.URL)
	if err != nil {
		return ""
	}
	return parsed.Host
}

// validHeaderName reports whether name is an RFC 7230 token. net/textproto
// returns malformed names unchanged instead of empty, so the check is explicit.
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

var placeholderPattern = regexp.MustCompile(`\{\{\s*(procedure_name|run_id|status|error_msg)\s*\}\}`)

// RenderBody substitutes the supported placeholders in a body template.
//
// Supported placeholders are {{procedure_name}}, {{run_id}}, {{status}} and
// {{error_msg}}; whitespace inside the braces is ignored and unknown
// placeholders are left untouched. When jsonBody is true the values are
// JSON-string-escaped so they can be embedded inside a JSON string literal
// without breaking the document; otherwise they are inserted verbatim for text
// bodies.
func RenderBody(template string, payload Payload, jsonBody bool) string {
	if template == "" || !strings.Contains(template, "{{") {
		return template
	}
	return placeholderPattern.ReplaceAllStringFunc(template, func(match string) string {
		key := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(match, "{{"), "}}"))
		var value string
		switch key {
		case "procedure_name":
			value = payload.ProcedureName
		case "run_id":
			value = payload.RunID
		case "status":
			value = payload.Status
		case "error_msg":
			value = payload.ErrorMsg
		default:
			return match
		}
		if jsonBody {
			return jsonEscape(value)
		}
		return value
	})
}

// jsonEscape returns s as the inside of a JSON string literal (no quotes).
func jsonEscape(s string) string {
	encoded, err := json.Marshal(s)
	if err != nil {
		return ""
	}
	return string(encoded[1 : len(encoded)-1])
}
