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

func TestBackupSpecV014OptionsRoundTripAndValidation(t *testing.T) {
	t.Parallel()
	raw := `version: 1
repositories:
  - name: primary
    type: local
    location: /srv/primary
    password: pw1
backups:
  - name: full-opts
    repo_name: primary
    paths:
      - /srv/data
    excludes:
      - "*.tmp"
    iexcludes:
      - "*.BAK"
    exclude_files:
      - /etc/drey/exclude.txt
    exclude_caches: true
    exclude_if_present:
      - .nobackup
    exclude_larger_than: 100M
    one_file_system: true
    host: web-01
    compression: max
    skip_if_unchanged: true
    limit_upload: 1024
    limit_download: 2048
    read_concurrency: 8
    tags: [daily]
`
	bundle, err := ParseFile("bundle.yaml", []byte(raw))
	if err != nil {
		t.Fatalf("ParseFile() error = %v", err)
	}
	if err := ValidateBundle(bundle); err != nil {
		t.Fatalf("ValidateBundle() error = %v", err)
	}
	b := bundle.Backups[0]
	if len(b.IExcludes) != 1 || b.IExcludes[0] != "*.BAK" ||
		len(b.ExcludeFiles) != 1 || b.ExcludeFiles[0] != "/etc/drey/exclude.txt" ||
		!b.ExcludeCaches ||
		len(b.ExcludeIfPresent) != 1 || b.ExcludeIfPresent[0] != ".nobackup" ||
		b.ExcludeLargerThan != "100M" ||
		!b.OneFileSystem ||
		b.Host != "web-01" ||
		b.Compression != "max" ||
		!b.SkipIfUnchanged ||
		b.LimitUpload != 1024 ||
		b.LimitDownload != 2048 ||
		b.ReadConcurrency != 8 {
		t.Fatalf("parsed backup mismatch: %+v", b)
	}

	rendered1, err := RenderBundleYAML(bundle)
	if err != nil {
		t.Fatalf("RenderBundleYAML(1) error = %v", err)
	}
	reparsed, err := ParseFile("rendered.yaml", rendered1)
	if err != nil {
		t.Fatalf("ParseFile(rendered1) error = %v\n%s", err, rendered1)
	}
	rendered2, err := RenderBundleYAML(reparsed)
	if err != nil {
		t.Fatalf("RenderBundleYAML(2) error = %v", err)
	}
	if string(rendered1) != string(rendered2) {
		t.Fatalf("bundle render not idempotent:\n--- 1 ---\n%s\n--- 2 ---\n%s", rendered1, rendered2)
	}

	single, err := FormatBackupYAML(&b)
	if err != nil {
		t.Fatalf("FormatBackupYAML() error = %v", err)
	}
	for _, want := range []string{
		"iexcludes:", "exclude_files:", "exclude_caches: true", "exclude_if_present:",
		"exclude_larger_than: 100M", "one_file_system: true", "host: web-01",
		"compression: max", "skip_if_unchanged: true", "limit_upload: 1024",
		"limit_download: 2048", "read_concurrency: 8",
	} {
		if !strings.Contains(string(single), want) {
			t.Fatalf("single backup YAML missing %q:\n%s", want, single)
		}
	}

	// Default/zero values are omitted for concise output.
	minimal, err := FormatBackupYAML(&BackupSpec{
		Name: "minimal", RepoName: "primary", Paths: []string{"/srv/data"}, Compression: "auto",
	})
	if err != nil {
		t.Fatalf("FormatBackupYAML(minimal) error = %v", err)
	}
	for _, unwanted := range []string{
		"iexcludes:", "exclude_files:", "exclude_caches:", "exclude_if_present:",
		"exclude_larger_than:", "one_file_system:", "host:", "compression:",
		"skip_if_unchanged:", "limit_upload:", "limit_download:", "read_concurrency:",
	} {
		if strings.Contains(string(minimal), unwanted) {
			t.Fatalf("minimal backup YAML unexpectedly contains %q:\n%s", unwanted, minimal)
		}
	}

	// Validation rejects invalid values without echoing sensitive input.
	const sentinel = "SENSITIVE-VALUE-999"
	cases := []struct {
		name   string
		mutate func(*BackupSpec)
	}{
		{"invalid compression", func(s *BackupSpec) { s.Compression = sentinel }},
		{"read_concurrency too high", func(s *BackupSpec) { s.ReadConcurrency = 33 }},
		{"read_concurrency negative", func(s *BackupSpec) { s.ReadConcurrency = -1 }},
		{"limit_upload negative", func(s *BackupSpec) { s.LimitUpload = -1 }},
		{"limit_download negative", func(s *BackupSpec) { s.LimitDownload = -1 }},
		{"invalid exclude_larger_than", func(s *BackupSpec) { s.ExcludeLargerThan = sentinel }},
		{"iexcludes parent segment", func(s *BackupSpec) { s.IExcludes = []string{"../" + sentinel} }},
		{"exclude_files parent segment", func(s *BackupSpec) { s.ExcludeFiles = []string{"../" + sentinel} }},
		{"exclude_if_present parent segment", func(s *BackupSpec) { s.ExcludeIfPresent = []string{"../" + sentinel} }},
		{"host control chars", func(s *BackupSpec) { s.Host = "bad\n" + sentinel }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bad := BackupSpec{Name: "b", RepoName: "primary", Paths: []string{"/srv/data"}}
			tc.mutate(&bad)
			err := ValidateBundle(&Bundle{
				Version:      BundleYAMLSchemaVersion,
				Repositories: bundle.Repositories,
				Backups:      []BackupSpec{bad},
			})
			if err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
			if strings.Contains(err.Error(), sentinel) {
				t.Fatalf("validation error leaked sentinel %q: %v", sentinel, err)
			}
		})
	}
}
