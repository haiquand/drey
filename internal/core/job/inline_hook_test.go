package job_test

import (
	"context"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/core/job"
)

const inlineHookJobYAML = `version: 1
name: inline-hook-job
hooks:
  on_success:
    - alert
    - name: inline-alert
      enabled: true
      http:
        url: https://hooks.example.com/inline
        method: POST
        headers:
          Content-Type: application/json
        body_template: '{"run":"{{run_id}}"}'
        secret_header: X-Secret
        secret_prefix: "Token "
        secret: env://DREY_SECRET_INLINE
steps:
  - id: backup
    uses: backup
    with:
      backup_name: photos
  - id: notify
    http:
      url: https://hooks.example.com/step
      method: PUT
      body_template: "done"
`

func TestInlineHTTPHooksAndStepsParseValidateRenderRoundTrip(t *testing.T) {
	parsed, err := job.ParseJobYAML([]byte(inlineHookJobYAML))
	if err != nil {
		t.Fatalf("ParseJobYAML() error = %v", err)
	}
	if err := job.ValidateJobYAML(parsed); err != nil {
		t.Fatalf("ValidateJobYAML() error = %v", err)
	}
	items := parsed.Hooks.Items("on_success")
	if len(items) != 2 || items[0].Ref != "alert" || items[1].Inline == nil ||
		items[1].Inline.HTTP.URL != "https://hooks.example.com/inline" {
		t.Fatalf("parsed hook items = %+v", items)
	}
	if len(parsed.Steps) != 2 || parsed.Steps[1].Uses != "http" {
		t.Fatalf("parsed inline http step = %+v", parsed.Steps)
	}
	formatted, err := job.FormatYAML(inlineHookJobYAML)
	if err != nil {
		t.Fatalf("FormatYAML() error = %v", err)
	}
	text := string(formatted)
	if strings.Count(text, "http:") < 2 || !strings.Contains(text, "notify") {
		t.Fatalf("formatted YAML missing inline http definitions:\n%s", text)
	}
	reparsed, err := job.ParseYAML(formatted)
	if err != nil {
		t.Fatalf("reparse formatted YAML error = %v", err)
	}
	if len(reparsed.Hooks.Items("on_success")) != 2 {
		t.Fatalf("reparsed hook items = %+v", reparsed.Hooks.Items("on_success"))
	}

	resolver := newFakeResolver()
	resolver.addHook("alert", "hook-alert-id")
	resolver.addBackup("photos", "backup-photos-id")
	compiled, err := job.CompileYAML(context.Background(), inlineHookJobYAML, resolver)
	if err != nil {
		t.Fatalf("CompileYAML() error = %v", err)
	}
	hooksMap := compiled.HooksMap()
	rawList, ok := hooksMap["on_success"].([]any)
	if !ok || len(rawList) != 2 {
		t.Fatalf("compiled hooks map on_success = %#v", hooksMap["on_success"])
	}
	if ref, ok := rawList[0].(string); !ok || ref != "hook-alert-id" {
		t.Fatalf("compiled named hook = %#v, want resolved id", rawList[0])
	}
	inlineMap, ok := rawList[1].(map[string]any)
	if !ok {
		t.Fatalf("compiled inline hook = %#v", rawList[1])
	}
	httpMap, ok := inlineMap["http"].(map[string]any)
	if !ok || httpMap["url"] != "https://hooks.example.com/inline" {
		t.Fatalf("compiled inline http = %#v", inlineMap)
	}
	definition := compiled.DefinitionMap()
	steps := definition["steps"].([]any)
	second := steps[1].(map[string]any)
	if second["action"] != "http" {
		t.Fatalf("compiled inline step = %#v", second)
	}
	params := second["params"].(map[string]any)
	if _, ok := params["http"].(map[string]any); !ok {
		t.Fatalf("compiled inline step params = %#v", params)
	}

	rendered, err := job.RenderYAML(context.Background(), compiled, resolver)
	if err != nil {
		t.Fatalf("RenderYAML() error = %v", err)
	}
	renderedText := string(rendered)
	if !strings.Contains(renderedText, "alert") || strings.Count(renderedText, "http:") < 2 ||
		!strings.Contains(renderedText, "https://hooks.example.com/inline") ||
		!strings.Contains(renderedText, "https://hooks.example.com/step") ||
		!strings.Contains(renderedText, "secret: env://DREY_SECRET_INLINE") {
		t.Fatalf("rendered YAML lost inline hooks/steps/env secret ref:\n%s", renderedText)
	}
	roundTrip, err := job.ParseYAML(rendered)
	if err != nil {
		t.Fatalf("ParseYAML(rendered) error = %v\n%s", err, renderedText)
	}
	if len(roundTrip.Hooks.Items("on_success")) != 2 || len(roundTrip.Steps) != 2 || roundTrip.Steps[1].Uses != "http" {
		t.Fatalf("rendered YAML round-trip = %+v", roundTrip)
	}
}

func TestHooksFromMapRoundTripsInlineHooks(t *testing.T) {
	hooks := map[string]any{
		"on_failure": []any{
			"hook-id",
			map[string]any{
				"name": "inline-fail",
				"http": map[string]any{
					"url":    "https://hooks.example.com/fail",
					"method": "POST",
					"secret": "env://DREY_SECRET_FAIL",
				},
			},
		},
	}
	parsed := job.HooksFromMap(hooks)
	items := parsed.Items("on_failure")
	if len(items) != 2 || items[0].Ref != "hook-id" || items[1].Inline == nil ||
		items[1].Inline.HTTP.URL != "https://hooks.example.com/fail" {
		t.Fatalf("HooksFromMap items = %+v", items)
	}
	if rendered := job.HooksMapFromLists(parsed); len(rendered["on_failure"].([]any)) != 2 {
		t.Fatalf("HooksMapFromLists round-trip = %#v", rendered)
	}
}

func TestInlineHTTPValidationRejectsMalformedHooksAndSteps(t *testing.T) {
	cases := []struct {
		name string
		http string
	}{
		{"ftp scheme", "url: ftp://example.com/hook"},
		{"missing host", "url: https:///hook"},
		{"userinfo", "url: https://user:pass@example.com/hook"},
		{"bad method", "url: https://example.com/hook\n        method: DELETE"},
		{"header newline", "url: https://example.com/hook\n        headers:\n          X-Test: \"bad\\nvalue\""},
		{"reserved secret header", "url: https://example.com/hook\n        secret_header: X-Secret\n        headers:\n          X-Secret: value"},
		{"literal secret", "url: https://example.com/hook\n        secret: literal-inline-secret"},
		{"invalid secret env", "url: https://example.com/hook\n        secret: env://DREY_ENCRYPTION_KEY"},
	}
	for _, tc := range cases {
		t.Run(tc.name+"/hook", func(t *testing.T) {
			yamlDoc := "version: 1\nname: invalid-inline\nhooks:\n  on_success:\n    - name: inline\n      http:\n        " + strings.ReplaceAll(tc.http, "\n", "\n        ") + "\nsteps:\n  - id: a\n    uses: approval\n"
			if err := job.LintYAML([]byte(yamlDoc)); err == nil {
				t.Fatalf("LintYAML accepted malformed inline hook:\n%s", yamlDoc)
			}
		})
		t.Run(tc.name+"/step", func(t *testing.T) {
			yamlDoc := "version: 1\nname: invalid-inline-step\nsteps:\n  - id: notify\n    http:\n      " + strings.ReplaceAll(tc.http, "\n", "\n      ") + "\n"
			if err := job.LintYAML([]byte(yamlDoc)); err == nil {
				t.Fatalf("LintYAML accepted malformed inline step:\n%s", yamlDoc)
			}
			// Direct JSON-style definition compilation enforces the same rules.
			params := map[string]any{"http": map[string]any{
				"url": "https://example.com/hook",
			}}
			if tc.name == "ftp scheme" {
				params["http"].(map[string]any)["url"] = "ftp://example.com/hook"
			}
			if tc.name == "literal secret" {
				params["http"].(map[string]any)["secret"] = "literal-inline-secret"
			}
			if tc.name == "bad method" {
				params["http"].(map[string]any)["method"] = "DELETE"
			}
			if tc.name == "userinfo" {
				params["http"].(map[string]any)["url"] = "https://user:pass@example.com/hook"
			}
			if tc.name == "header newline" {
				params["http"].(map[string]any)["headers"] = map[string]any{"X-Test": "bad\nvalue"}
			}
			if tc.name == "reserved secret header" {
				params["http"].(map[string]any)["secret_header"] = "X-Secret"
				params["http"].(map[string]any)["headers"] = map[string]any{"X-Secret": "value"}
			}
			if tc.name == "missing host" {
				params["http"].(map[string]any)["url"] = "https:///hook"
			}
			if tc.name == "invalid secret env" {
				params["http"].(map[string]any)["secret"] = "env://DREY_ENCRYPTION_KEY"
			}
			if tc.name == "ftp scheme" || tc.name == "literal secret" || tc.name == "bad method" || tc.name == "userinfo" ||
				tc.name == "header newline" || tc.name == "reserved secret header" || tc.name == "missing host" || tc.name == "invalid secret env" {
				def := map[string]any{"steps": []any{map[string]any{"id": "notify", "action": "http", "params": params}}}
				if err := job.Validate(def); err == nil {
					t.Fatalf("job.Validate accepted malformed http definition: %#v", def)
				}
			}
		})
	}
	// Env reference is accepted.
	valid := "version: 1\nname: valid-inline\nsteps:\n  - id: notify\n    http:\n      url: https://example.com/hook\n      method: post\n      secret: env://DREY_SECRET_INLINE_OK\n"
	if err := job.LintYAML([]byte(valid)); err != nil {
		t.Fatalf("LintYAML rejected valid env:// inline step: %v", err)
	}
}

func TestValidateHooksMapRejectsLiteralInlineSecret(t *testing.T) {
	valid := map[string]any{
		"on_start": []any{},
		"on_success": []any{
			"named-hook-id",
			map[string]any{
				"name": "inline",
				"http": map[string]any{
					"url":    "https://example.com/hook",
					"secret": "env://DREY_SECRET_VALID",
				},
			},
		},
		"on_failure": []any{},
	}
	if err := job.ValidateHooksMap(valid); err != nil {
		t.Fatalf("ValidateHooksMap(valid) error = %v", err)
	}
	invalid := map[string]any{
		"on_success": []any{map[string]any{
			"http": map[string]any{"url": "https://example.com/hook", "secret": "plaintext-secret"},
		}},
	}
	if err := job.ValidateHooksMap(invalid); err == nil {
		t.Fatal("ValidateHooksMap accepted literal inline secret")
	}
}

func TestInlineHTTPWhitespaceRejectedConsistently(t *testing.T) {
	base := func() map[string]any {
		return map[string]any{"url": "https://example.com/hook", "method": "POST"}
	}
	cases := []struct {
		name string
		bad  map[string]any
	}{
		{"url whitespace", map[string]any{"url": " https://example.com/hook "}},
		{"method whitespace", map[string]any{"url": "https://example.com/hook", "method": " POST "}},
		{"header name whitespace", map[string]any{"url": "https://example.com/hook", "headers": map[string]any{" X-Test ": "v"}}},
		{"secret whitespace", map[string]any{"url": "https://example.com/hook", "secret": " env://DREY_SECRET_OK "}},
		{"secret header whitespace", map[string]any{"url": "https://example.com/hook", "secret_header": " X-Secret "}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := job.ParseHookHTTP(tc.bad); err == nil {
				t.Fatalf("ParseHookHTTP accepted whitespace-wrapped field: %#v", tc.bad)
			}
			hooksMap := map[string]any{
				"on_success": []any{map[string]any{"http": tc.bad}},
			}
			if err := job.ValidateHooksMap(hooksMap); err == nil {
				t.Fatalf("ValidateHooksMap accepted whitespace-wrapped inline hook: %#v", hooksMap)
			}
			def := map[string]any{"steps": []any{map[string]any{
				"id": "notify", "action": "http", "params": map[string]any{"http": tc.bad},
			}}}
			if err := job.Validate(def); err == nil {
				t.Fatalf("job.Validate accepted whitespace-wrapped inline step: %#v", def)
			}
		})
	}
	// Sanity: untouched base remains valid.
	if _, err := job.ParseHookHTTP(base()); err != nil {
		t.Fatalf("ParseHookHTTP(base) error = %v", err)
	}
}
