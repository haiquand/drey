package hooks

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/store"
)

func TestParseConfigDefaultsAndValidation(t *testing.T) {
	parsed, err := ParseConfig(map[string]any{"url": "https://hooks.example/notify"})
	if err != nil {
		t.Fatalf("ParseConfig() error = %v", err)
	}
	if parsed.Method != MethodPost {
		t.Fatalf("Method = %q, want %q", parsed.Method, MethodPost)
	}
	if parsed.SecretHeader != DefaultSecretHeader || parsed.SecretPrefix != DefaultSecretPrefix {
		t.Fatalf("secret header defaults = %q/%q, want %q/%q",
			parsed.SecretHeader, parsed.SecretPrefix, DefaultSecretHeader, DefaultSecretPrefix)
	}

	custom, err := ParseConfig(map[string]any{
		"method":        "put",
		"url":           "http://127.0.0.1:8080/hook?token=static-query-value",
		"headers":       map[string]any{"x-custom": "value"},
		"secret_header": "x-api-key",
	})
	if err != nil {
		t.Fatalf("ParseConfig(custom) error = %v", err)
	}
	if custom.Method != MethodPut {
		t.Fatalf("Method = %q, want %q", custom.Method, MethodPut)
	}
	if custom.SecretHeader != "X-Api-Key" {
		t.Fatalf("SecretHeader = %q, want canonical X-Api-Key", custom.SecretHeader)
	}
	if custom.SecretPrefix != "" {
		t.Fatalf("SecretPrefix = %q, want empty for a custom secret header", custom.SecretPrefix)
	}
	if custom.Headers["X-Custom"] != "value" {
		t.Fatalf("Headers = %+v, want canonical X-Custom", custom.Headers)
	}
}

func TestParseConfigRejectsInvalidInput(t *testing.T) {
	tests := []struct {
		name   string
		config map[string]any
		want   error
	}{
		{name: "nil config", config: nil, want: ErrInvalidConfig},
		{name: "empty config", config: map[string]any{}, want: ErrUnsupportedScheme},
		{name: "unsupported method", config: map[string]any{"method": "DELETE", "url": "https://example.com"}, want: ErrUnsupportedMethod},
		{name: "unsupported scheme", config: map[string]any{"url": "ftp://example.com/hook"}, want: ErrUnsupportedScheme},
		{name: "scheme relative", config: map[string]any{"url": "example.com/hook"}, want: ErrUnsupportedScheme},
		{name: "missing host", config: map[string]any{"url": "https://"}, want: ErrMissingHost},
		{name: "userinfo credentials", config: map[string]any{"url": "https://user:pass@example.com/hook"}, want: ErrURLCredentials},
		{name: "unknown key", config: map[string]any{"url": "https://example.com", "heders": map[string]any{}}, want: ErrInvalidConfig},
		{name: "non-string method", config: map[string]any{"url": "https://example.com", "method": 3}, want: ErrInvalidConfig},
		{name: "invalid header name", config: map[string]any{"url": "https://example.com", "headers": map[string]any{"bad header": "x"}}, want: ErrInvalidHeader},
		{name: "header value injection", config: map[string]any{"url": "https://example.com", "headers": map[string]any{"X-Test": "a\r\nX-Evil: b"}}, want: ErrInvalidHeader},
		{name: "secret header override", config: map[string]any{
			"url":     "https://example.com",
			"headers": map[string]any{"Authorization": "static"},
		}, want: ErrInvalidHeader},
		{name: "secret prefix injection", config: map[string]any{"url": "https://example.com", "secret_prefix": "Bearer\r\nX-Evil: "}, want: ErrInvalidHeader},
		{name: "invalid secret header", config: map[string]any{"url": "https://example.com", "secret_header": "bad header"}, want: ErrInvalidHeader},
		{name: "oversized body", config: map[string]any{"url": "https://example.com", "body_template": strings.Repeat("x", MaxBodyTemplateSize+1)}, want: ErrInvalidConfig},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseConfig(tt.config)
			if !errors.Is(err, tt.want) {
				t.Fatalf("ParseConfig() error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestRenderBodyText(t *testing.T) {
	payload := Payload{
		ProcedureName: "nightly backup",
		RunID:         "run-123",
		Status:        "completed",
		ErrorMsg:      "",
	}
	template := "procedure={{procedure_name}} run={{ run_id }} status={{status}} error={{error_msg}} {{unknown}}"
	got := RenderBody(template, payload, false)
	want := "procedure=nightly backup run=run-123 status=completed error= {{unknown}}"
	if got != want {
		t.Fatalf("RenderBody() = %q, want %q", got, want)
	}
	if got := RenderBody("", payload, false); got != "" {
		t.Fatalf("RenderBody(empty) = %q, want empty", got)
	}
}

func TestRenderBodyJSONEscapesValues(t *testing.T) {
	payload := Payload{
		ProcedureName: `nightly "quoted" backup`,
		RunID:         "run-123",
		Status:        "failed",
		ErrorMsg:      "line one\nline \"two\"\\end",
	}
	template := `{"procedure":"{{procedure_name}}","run_id":"{{run_id}}","status":"{{status}}","error":"{{error_msg}}"}`
	rendered := RenderBody(template, payload, true)

	var decoded map[string]string
	if err := json.Unmarshal([]byte(rendered), &decoded); err != nil {
		t.Fatalf("JSON-escaped body is not valid JSON: %v (%q)", err, rendered)
	}
	if decoded["procedure"] != payload.ProcedureName || decoded["error"] != payload.ErrorMsg {
		t.Fatalf("decoded payload = %+v, want values preserved", decoded)
	}

	raw := RenderBody(`{"error":"{{error_msg}}"}`, payload, false)
	if !strings.Contains(raw, "\n") {
		t.Fatalf("raw rendering should not escape newlines: %q", raw)
	}
}

func TestTriggerForStatus(t *testing.T) {
	tests := []struct {
		status string
		want   Trigger
		ok     bool
	}{
		{status: string(store.ProcedureRunCompleted), want: TriggerSuccess, ok: true},
		{status: string(store.ProcedureRunCompletedWithWarnings), want: TriggerSuccess, ok: true},
		{status: string(store.ProcedureRunFailed), want: TriggerFailure, ok: true},
		{status: "timed_out", want: TriggerFailure, ok: true},
		// canceled must never fire on_success (or anything else).
		{status: string(store.ProcedureRunCanceled), ok: false},
		{status: string(store.ProcedureRunInterrupted), ok: false},
		{status: string(store.ProcedureRunRunning), ok: false},
		{status: "unknown", ok: false},
	}
	for _, tt := range tests {
		t.Run(tt.status, func(t *testing.T) {
			got, ok := TriggerForStatus(tt.status)
			if ok != tt.ok || got != tt.want {
				t.Fatalf("TriggerForStatus(%q) = (%q, %v), want (%q, %v)", tt.status, got, ok, tt.want, tt.ok)
			}
		})
	}

	if _, ok := TriggerForRunStatus(store.ProcedureRunCanceled); ok {
		t.Fatal("TriggerForRunStatus(canceled) fired a trigger, want none")
	}
	for _, trigger := range []Trigger{TriggerStart, TriggerSuccess, TriggerFailure} {
		if !trigger.Valid() {
			t.Fatalf("Trigger(%q).Valid() = false, want true", trigger)
		}
	}
	if TriggerNone.Valid() || Trigger("on_whatever").Valid() {
		t.Fatal("unexpected trigger accepted by Valid()")
	}
}
