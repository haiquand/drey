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

	// Dangling copy_chunker_params_from reference rejected.
	danglingRepoYAML := `version: 1
repositories:
  - name: cold
    type: local
    location: /srv/cold
    password: pw2
    copy_chunker_params_from: missing-src
`
	if _, err := ParseFile("dangling-repo.yaml", []byte(danglingRepoYAML)); err == nil || !strings.Contains(err.Error(), "missing-src") {
		t.Fatalf("expected dangling copy_chunker_params_from error, got %v", err)
	}

	// Dangling uses: copy from_repo / to_repo rejected.
	danglingCopyJobYAML := `version: 1
repositories:
  - name: primary
    type: local
    location: /srv/primary
    password: pw1
jobs:
  - name: bad-copy
    steps:
      - id: c
        uses: copy
        with:
          from_repo: primary
          to_repo: missing-dst
`
	if _, err := ParseFile("dangling-job.yaml", []byte(danglingCopyJobYAML)); err == nil || !strings.Contains(err.Error(), "missing-dst") {
		t.Fatalf("expected dangling copy to_repo error, got %v", err)
	}

	// Cycle detection + topological ordering when target precedes source.
	reversed := []RepositorySpec{
		{Name: "cold", CopyChunkerParamsFrom: "primary"},
		{Name: "primary"},
	}
	ordered, err := SortRepositoriesByChunkerDeps(reversed)
	if err != nil {
		t.Fatalf("SortRepositoriesByChunkerDeps(reversed) error = %v", err)
	}
	if len(ordered) != 2 || ordered[0].Name != "primary" || ordered[1].Name != "cold" {
		t.Fatalf("ordered repos = %+v, want [primary cold]", ordered)
	}
	cycle := []RepositorySpec{
		{Name: "a", CopyChunkerParamsFrom: "b"},
		{Name: "b", CopyChunkerParamsFrom: "a"},
	}
	if _, err := SortRepositoriesByChunkerDeps(cycle); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("expected cycle error, got %v", err)
	}
}
