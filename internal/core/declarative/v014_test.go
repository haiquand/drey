package declarative

import (
	"strings"
	"testing"
)

func TestRepositoryCopyChunkerParamsFromRoundTripAndValidation(t *testing.T) {
	t.Parallel()
	raw := `version: 1
repositories:
  - name: primary
    type: local
    location: /srv/primary
    password: pw1
  - name: cold
    type: local
    location: /srv/cold
    password: pw2
    copy_chunker_params_from: primary
`
	bundle, err := ParseFile("bundle.yaml", []byte(raw))
	if err != nil {
		t.Fatalf("ParseFile() error = %v", err)
	}
	if len(bundle.Repositories) != 2 || bundle.Repositories[1].CopyChunkerParamsFrom != "primary" {
		t.Fatalf("repositories = %+v", bundle.Repositories)
	}
	if err := ValidateBundle(bundle); err != nil {
		t.Fatalf("ValidateBundle() error = %v", err)
	}
	rendered, err := RenderBundleYAML(bundle)
	if err != nil {
		t.Fatalf("RenderBundleYAML() error = %v", err)
	}
	if !strings.Contains(string(rendered), "copy_chunker_params_from: primary") {
		t.Fatalf("rendered bundle missing copy_chunker_params_from:\n%s", rendered)
	}

	single, err := FormatRepositoryYAML(&bundle.Repositories[1])
	if err != nil {
		t.Fatalf("FormatRepositoryYAML(repo) error = %v", err)
	}
	if !strings.Contains(string(single), "copy_chunker_params_from: primary") {
		t.Fatalf("rendered repo missing copy_chunker_params_from:\n%s", single)
	}

	// Self-reference rejected.
	selfYAML := `version: 1
repositories:
  - name: cold
    type: local
    location: /srv/cold
    password: pw2
    copy_chunker_params_from: cold
`
	_, err = ParseFile("self.yaml", []byte(selfYAML))
	if err == nil || !strings.Contains(err.Error(), "cannot reference itself") {
		t.Fatalf("ParseFile(self) error = %v, want self-reference error", err)
	}

	// Empty value rejected at parse time.
	emptyYAML := `version: 1
repositories:
  - name: cold
    type: local
    location: /srv/cold
    password: pw2
    copy_chunker_params_from: "   "
`
	if _, err := ParseFile("empty.yaml", []byte(emptyYAML)); err == nil {
		t.Fatal("expected error for blank copy_chunker_params_from")
	}
}
