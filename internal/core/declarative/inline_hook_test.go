package declarative_test

import (
	"context"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/core/declarative"
)

func TestDeclarativeBundleInlineJobHooksAndStepsRoundTrip(t *testing.T) {
	t.Setenv("DREY_SECRET_INLINE_HOOK", "resolved-inline-secret")
	src := `version: 1
repositories:
  - name: repo
    type: local
    location: /tmp/repo
    password: pw
sources:
  - name: src
    paths:
      - /data
hooks:
  - name: alert
    http:
      url: https://hooks.example.com/alert
backups:
  - name: backup
    repo_name: repo
    source_name: src
jobs:
  - name: inline-job
    hooks:
      on_success:
        - alert
        - name: inline-hook
          http:
            url: https://hooks.example.com/inline
            method: POST
            body_template: '{"ok":true}'
            secret: env://DREY_SECRET_INLINE_HOOK
    steps:
      - id: run
        uses: backup
        with:
          backup_name: backup
      - id: notify
        http:
          url: https://hooks.example.com/step
          method: POST
          body_template: '{"done":true}'
`
	bundle, _, err := declarative.ParseDocumentWithOptions("bundle.yaml", []byte(src), declarative.ValidationOptions{})
	if err != nil {
		t.Fatalf("ParseDocumentWithOptions() error = %v", err)
	}
	if err := declarative.ValidateBundleWithOptions(context.Background(), bundle, declarative.ValidationOptions{}); err != nil {
		t.Fatalf("ValidateBundleWithOptions() error = %v", err)
	}
	if len(bundle.Jobs) != 1 || len(bundle.Jobs[0].Hooks.Items("on_success")) != 2 ||
		len(bundle.Jobs[0].Steps) != 2 || bundle.Jobs[0].Steps[1].Uses != "http" {
		t.Fatalf("parsed bundle jobs = %+v", bundle.Jobs)
	}
	formatted, err := declarative.FormatBundleYAML(bundle)
	if err != nil {
		t.Fatalf("FormatBundleYAML() error = %v", err)
	}
	text := string(formatted)
	if strings.Count(text, "http:") < 3 || !strings.Contains(text, "https://hooks.example.com/inline") ||
		!strings.Contains(text, "https://hooks.example.com/step") {
		t.Fatalf("formatted bundle lost inline hooks/steps:\n%s", text)
	}
	reparsed, _, err := declarative.ParseDocumentWithOptions("bundle.yaml", formatted, declarative.ValidationOptions{})
	if err != nil {
		t.Fatalf("reparse formatted bundle error = %v", err)
	}
	if err := declarative.ValidateBundleWithOptions(context.Background(), reparsed, declarative.ValidationOptions{}); err != nil {
		t.Fatalf("validate reparsed bundle error = %v", err)
	}
}
