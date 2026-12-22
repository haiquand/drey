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
		!strings.Contains(renderedText, "https://hooks.example.com/step") {
		t.Fatalf("rendered YAML lost inline hooks/steps:\n%s", renderedText)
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
